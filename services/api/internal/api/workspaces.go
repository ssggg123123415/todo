package api

import (
	"errors"
	"net/http"

	"todo/api/internal/store"
)

type workspaceNameRequest struct {
	Name string `json:"name"`
}

type workspaceUpdateRequest struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
}

func (s *Server) handleListWorkspaces(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	items, err := s.store.ListWorkspaces(r.Context())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var request workspaceNameRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	name, apiErr := normalizeName(request.Name, "name")
	if apiErr != nil {
		return apiErr
	}
	workspace, err := s.store.CreateWorkspace(r.Context(), name, s.now())
	if errors.Is(err, store.ErrDuplicateName) {
		return validationError("name", "workspace name already exists")
	}
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, workspace)
	return nil
}

func (s *Server) handleGetWorkspace(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	workspace, err := s.store.GetWorkspace(r.Context(), r.PathValue("workspaceId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	if workspace.DeletedAt != nil {
		return notFound()
	}
	writeJSON(w, s.logger, http.StatusOK, workspace)
	return nil
}

func (s *Server) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var request workspaceUpdateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}
	name, apiErr := normalizeName(request.Name, "name")
	if apiErr != nil {
		return apiErr
	}

	workspace, err := s.store.UpdateWorkspace(r.Context(), r.PathValue("workspaceId"), request.Version, name, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrVersionConflict):
		fields := []string{"version"}
		if workspace.Name != name {
			fields = append(fields, "name")
		}
		writeConflict(w, s.logger, workspace, map[string]any{
			"id":      workspace.ID,
			"version": request.Version,
			"name":    name,
		}, fields)
		return nil
	case errors.Is(err, store.ErrDuplicateName):
		return validationError("name", "workspace name already exists")
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, workspace)
	return nil
}

func (s *Server) handleDeleteWorkspace(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	version, apiErr := parseVersionQuery(r)
	if apiErr != nil {
		return apiErr
	}
	workspace, err := s.store.DeleteWorkspace(r.Context(), r.PathValue("workspaceId"), version, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, workspace, map[string]any{
			"id":      workspace.ID,
			"version": version,
		}, []string{"version"})
		return nil
	case errors.Is(err, store.ErrWorkspaceNotEmpty):
		return &apiError{
			status:  http.StatusConflict,
			code:    CodeWorkspaceNotEmpty,
			message: "workspace still contains projects",
		}
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
