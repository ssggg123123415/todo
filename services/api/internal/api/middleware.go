package api

import (
	"net/http"
	"runtime/debug"
	"sort"
	"strings"
	"time"
)

type handlerFunc func(http.ResponseWriter, *http.Request) error

type versionPolicy int

const (
	versionNone versionPolicy = iota
	versionOptional
	versionRequired
)

const supportedMajorVersion = "1"

func (s *Server) handle(fn handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			writeError(w, s.logger, err)
		}
	})
}

// dispatch 按方法分发；路径存在但方法不符时返回统一错误体 405。
func (s *Server) dispatch(policy versionPolicy, handlers map[string]handlerFunc) http.Handler {
	methods := make([]string, 0, len(handlers))
	for method := range handlers {
		methods = append(methods, method)
	}
	sort.Strings(methods)
	allow := strings.Join(methods, ", ")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fn, ok := handlers[r.Method]
		if !ok {
			w.Header().Set("Allow", allow)
			writeError(w, s.logger, methodNotAllowed())
			return
		}
		s.withVersion(policy, s.withAuthentication(policy, s.handle(fn))).ServeHTTP(w, r)
	})
}

// only 用于非 /api 路由（文档与契约文件）的 405 兜底。
func (s *Server) only(method string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeError(w, s.logger, methodNotAllowed())
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withVersion 按端点声明校验 X-Api-Version：缺失（必填时 422）、非数字（422）、大版本不匹配（426）。
func (s *Server) withVersion(policy versionPolicy, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := strings.TrimSpace(r.Header.Get("X-Api-Version"))
		if raw == "" {
			if policy == versionRequired {
				writeError(w, s.logger, validationError("X-Api-Version", "X-Api-Version header is required"))
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if !isDigits(raw) {
			writeError(w, s.logger, validationError("X-Api-Version", "X-Api-Version must be a major version number"))
			return
		}
		if major := strings.TrimLeft(raw, "0"); major != supportedMajorVersion {
			writeError(w, s.logger, &apiError{
				status:  http.StatusUpgradeRequired,
				code:    CodeVersionUnsupported,
				message: "unsupported API major version",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (s *Server) withRateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.limiter.allow(time.Now()) {
			writeError(w, s.logger, &apiError{
				status:  http.StatusTooManyRequests,
				code:    CodeRateLimited,
				message: "too many requests",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withRestoreGuard 在恢复期间拦截业务写入；读取、登录与设备操作放行。
func (s *Server) withRestoreGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.restoring.Load() {
			next.ServeHTTP(w, r)
			return
		}
		path := r.URL.Path
		if path == "/api/export" {
			writeError(w, s.logger, restoreInProgress())
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(path, "/api/auth/") || strings.HasPrefix(path, "/api/device/") {
			next.ServeHTTP(w, r)
			return
		}
		writeError(w, s.logger, restoreInProgress())
	})
}

func (s *Server) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		s.logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration", time.Since(start).Round(time.Millisecond).String(),
		)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger.Error("panic while handling request",
					"panic", recovered,
					"path", r.URL.Path,
					"stack", string(debug.Stack()),
				)
				writeError(w, s.logger, &apiError{
					status:  http.StatusInternalServerError,
					code:    CodeInternal,
					message: "internal server error",
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(body []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(body)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}
