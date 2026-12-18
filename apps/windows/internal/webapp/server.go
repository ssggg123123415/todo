// Package webapp 托管内嵌的 Web 静态资源，并把 basePath 注入到 WebView2 页面。
package webapp

import (
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"

	"todo/windows/internal/config"
)

//go:generate powershell -NoProfile -ExecutionPolicy Bypass -File ../../scripts/build-embedded-web.ps1

//go:embed all:dist
var distFS embed.FS

// Server 是仅监听 127.0.0.1 的静态资源服务。
type Server struct {
	listener net.Listener
	http     *http.Server
	basePath string
}

// Start 在随机回环端口启动静态资源服务；apiTarget 返回服务端地址时同源反代 /api。
// onSetupSuccess 可选：Web UI 经同源反代成功完成 POST /api/setup（201）后回调，
// 供壳层解除“服务端未初始化”期间误登记的认证暂停。
func Start(basePath string, apiTarget func() string, onSetupSuccess ...func()) (*Server, error) {
	var setupHook func()
	if len(onSetupSuccess) > 0 {
		setupHook = onSetupSuccess[0]
	}
	handler, normalized, err := newHandler(basePath, apiTarget, setupHook)
	if err != nil {
		return nil, err
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("启动本地静态资源服务失败：%w", err)
	}

	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}

	go func() {
		_ = server.Serve(listener)
	}()

	return &Server{listener: listener, http: server, basePath: normalized}, nil
}

// NewHandler 构造静态资源处理器，便于测试。
// apiTarget 可选；返回非空服务端地址时，/api/* 同源反代到该地址（Web UI 直接复用 REST）。
func NewHandler(basePath string, apiTarget ...func() string) (http.Handler, string, error) {
	var target func() string
	if len(apiTarget) > 0 {
		target = apiTarget[0]
	}
	return newHandler(basePath, target, nil)
}

// newHandler 是 NewHandler / Start 的共同实现；onSetupSuccess 为可选的初始化完成回调。
func newHandler(basePath string, apiTarget func() string, onSetupSuccess func()) (http.Handler, string, error) {
	normalized, err := config.NormalizeBasePath(basePath)
	if err != nil {
		return nil, "", err
	}
	assets, err := fs.Sub(distFS, "dist")
	if err != nil {
		return nil, "", fmt.Errorf("读取内嵌前端资源失败：%w", err)
	}
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, "", fmt.Errorf("读取内嵌 index.html 失败：%w", err)
	}

	return &handler{
		assets:         assets,
		index:          index,
		base:           normalized,
		prefix:         normalized + "/",
		apiTarget:      apiTarget,
		onSetupSuccess: onSetupSuccess,
	}, normalized, nil
}

// URL 返回回环服务地址，例如 http://127.0.0.1:53211。
func (s *Server) URL() string {
	return "http://" + s.listener.Addr().String()
}

// BasePath 返回规范化后的 basePath，例如 /app。
func (s *Server) BasePath() string {
	return s.basePath
}

// Close 优雅关闭静态资源服务。
func (s *Server) Close(ctx context.Context) error {
	if s == nil || s.http == nil {
		return nil
	}
	return s.http.Shutdown(ctx)
}

type handler struct {
	assets         fs.FS
	index          []byte
	base           string
	prefix         string
	apiTarget      func() string
	onSetupSuccess func()
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// /api 同源反代：Web UI 的 REST/SSE 请求经壳层转发到配置的服务端，
	// 既避免 extra CSP/CORS 放行，又不把服务地址暴露到页面。
	if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
		h.serveAPI(w, r)
		return
	}

	setSecurityHeaders(w)

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	requestPath := r.URL.Path
	if requestPath == "/" || requestPath == h.base {
		http.Redirect(w, r, h.prefix, http.StatusFound)
		return
	}
	if !strings.HasPrefix(requestPath, h.prefix) {
		http.NotFound(w, r)
		return
	}

	relative := strings.TrimPrefix(requestPath, h.prefix)
	if relative == "" {
		h.serveIndex(w, r)
		return
	}
	if strings.Contains(relative, "..") {
		http.NotFound(w, r)
		return
	}

	cleaned := path.Clean(relative)
	if cleaned == "." || cleaned == "/" {
		h.serveIndex(w, r)
		return
	}

	// 带扩展名的请求按静态文件处理；缺失时返回 404，避免把 HTML 当 JS 返回。
	if path.Ext(cleaned) != "" {
		h.serveAsset(w, r, cleaned)
		return
	}

	// history 路由回退到 index.html，保证刷新后停留在同一路由（D-7 §1.2）。
	h.serveIndex(w, r)
}

// serveAPI 把 /api/* 同源反代到当前配置的服务端地址。
func (h *handler) serveAPI(w http.ResponseWriter, r *http.Request) {
	if h.apiTarget == nil {
		writeProxyError(w, http.StatusServiceUnavailable, "服务地址未配置")
		return
	}
	raw := strings.TrimSpace(h.apiTarget())
	if raw == "" {
		writeProxyError(w, http.StatusServiceUnavailable, "服务地址未配置")
		return
	}
	target, err := url.Parse(raw)
	if err != nil || target.Scheme == "" || target.Host == "" {
		writeProxyError(w, http.StatusServiceUnavailable, "服务地址无效")
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api")
	// 初始化只可能在 owner 不存在时成功；此刻登记的密码错误暂停不成立，交给壳层解除。
	setupRequest := h.onSetupSuccess != nil && r.Method == http.MethodPost && r.URL.Path == "/api/setup"
	proxy := &httputil.ReverseProxy{
		Director: func(request *http.Request) {
			request.URL.Scheme = target.Scheme
			request.URL.Host = target.Host
			request.URL.Path = strings.TrimRight(target.Path, "/") + rest
			request.Host = target.Host
		},
		ModifyResponse: func(response *http.Response) error {
			if setupRequest && response.StatusCode == http.StatusCreated {
				h.onSetupSuccess()
			}
			return nil
		},
		ErrorHandler: func(writer http.ResponseWriter, _ *http.Request, proxyErr error) {
			writeProxyError(writer, http.StatusBadGateway, "服务暂不可达")
		},
	}
	proxy.ServeHTTP(w, r)
}

func writeProxyError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"code":"UPSTREAM_UNAVAILABLE","message":%q}`, message)
}

func (h *handler) serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(h.index)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(h.index)
	}
}

func (h *handler) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	data, err := fs.ReadFile(h.assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	contentType := mime.TypeByExtension(path.Ext(name))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", strings.Join([]string{
		"default-src 'self'",
		"img-src 'self' data:",
		"style-src 'self' 'unsafe-inline'",
		"script-src 'self' 'unsafe-inline'",
		"font-src 'self' data:",
		"connect-src 'self'",
		"object-src 'none'",
		"base-uri 'self'",
		"form-action 'none'",
		"frame-ancestors 'none'",
	}, "; "))
}
