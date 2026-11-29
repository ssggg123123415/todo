package api

import (
	"errors"
	"net/http"

	"todo/api/internal/store"
)

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) error {
	writeJSON(w, s.logger, http.StatusOK, map[string]string{
		"status":  "ok",
		"version": s.version,
	})
	return nil
}

// bootstrapResponse 对应 openapi.yaml 的 Bootstrap；timezone 与 device 可空但必须出现。
type bootstrapResponse struct {
	State      string  `json:"state"`
	Timezone   *string `json:"timezone"`
	Device     any     `json:"device"`
	ServerTime string  `json:"serverTime"`
}

// handleBootstrap 返回访问三态：无 owner 为 uninitialized，有 owner 但无有效会话为 unverified，
// 携带有效会话令牌为 verified。
func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) error {
	now := s.now()
	if _, err := s.store.Owner(r.Context()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, s.logger, http.StatusOK, bootstrapResponse{
				State:      "uninitialized",
				ServerTime: formatTime(now),
			})
			return nil
		}
		return s.internal(err)
	}

	response := bootstrapResponse{State: "unverified", ServerTime: formatTime(now)}
	session, apiErr := s.authenticate(r)
	if apiErr == nil {
		timezone := session.OwnerTimezone
		device, err := s.sessionDevice(r.Context(), session)
		if err != nil {
			return s.internal(err)
		}
		response.State = "verified"
		response.Timezone = &timezone
		response.Device = device
	} else if apiErr.code == CodeInternal {
		return apiErr
	}
	writeJSON(w, s.logger, http.StatusOK, response)
	return nil
}

func (s *Server) handleRootNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, s.logger, notFound())
}

func (s *Server) handleOpenAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(s.openapi); err != nil {
		s.logger.Warn("write openapi spec", "err", err)
	}
}

const docsHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>个人待办与生活管理服务 API</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    SwaggerUIBundle({url: "/openapi.yaml", dom_id: "#swagger-ui", deepLinking: true});
  </script>
</body>
</html>
`

func (s *Server) handleDocs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write([]byte(docsHTML)); err != nil {
		s.logger.Warn("write docs page", "err", err)
	}
}
