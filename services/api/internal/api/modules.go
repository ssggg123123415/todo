package api

import (
	"net/http"
)

func (s *Server) handleListModules(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	items, err := s.store.ListModules(r.Context())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) handleUpdateModule(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	module := r.PathValue("module")
	switch module {
	case "tasks", "finance", "health":
	default:
		return validationError("module", "module must be tasks, finance or health")
	}
	var request struct {
		Enabled optional[bool] `json:"enabled"`
	}
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if !request.Enabled.Set {
		return validationError("enabled", "enabled is required")
	}
	setting, err := s.store.UpdateModule(r.Context(), module, request.Enabled.Value, s.now())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, setting)
	return nil
}
