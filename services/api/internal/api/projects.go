package api

import (
	"errors"
	"net/http"

	"todo/api/internal/store"
)

type projectCreateRequest struct {
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
}

type projectUpdateRequest struct {
	Version     int               `json:"version"`
	Name        optional[string]  `json:"name"`
	WorkspaceID optional[*string] `json:"workspaceId"`
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var workspaceID *string
	if raw := r.URL.Query().Get("workspaceId"); raw != "" {
		workspaceID = &raw
	}
	items, err := s.store.ListProjects(r.Context(), workspaceID)
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var request projectCreateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	name, apiErr := normalizeName(request.Name, "name")
	if apiErr != nil {
		return apiErr
	}
	if request.WorkspaceID == "" {
		return validationError("workspaceId", "workspaceId is required")
	}

	project, err := s.store.CreateProject(r.Context(), request.WorkspaceID, name, s.now())
	switch {
	case errors.Is(err, store.ErrInvalidWorkspace):
		return validationError("workspaceId", "workspace does not exist")
	case errors.Is(err, store.ErrDuplicateName):
		return validationError("name", "project name already exists in this workspace")
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, project)
	return nil
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	project, err := s.store.GetProject(r.Context(), r.PathValue("projectId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	if project.DeletedAt != nil {
		return notFound()
	}
	writeJSON(w, s.logger, http.StatusOK, project)
	return nil
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var request projectUpdateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}

	var name *string
	if request.Name.Set {
		normalized, apiErr := normalizeName(request.Name.Value, "name")
		if apiErr != nil {
			return apiErr
		}
		name = &normalized
	}
	var workspaceID *string
	if request.WorkspaceID.Set {
		if request.WorkspaceID.Value == nil || *request.WorkspaceID.Value == "" {
			return validationError("workspaceId", "workspaceId must be a non-empty string")
		}
		workspaceID = request.WorkspaceID.Value
	}

	project, err := s.store.UpdateProject(r.Context(), r.PathValue("projectId"), request.Version, name, workspaceID, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, project, projectClientRecord(request), projectConflictFields(project, request))
		return nil
	case errors.Is(err, store.ErrInvalidWorkspace):
		return validationError("workspaceId", "workspace does not exist")
	case errors.Is(err, store.ErrDuplicateName):
		return validationError("name", "project name already exists in this workspace")
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, project)
	return nil
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	version, apiErr := parseVersionQuery(r)
	if apiErr != nil {
		return apiErr
	}
	project, err := s.store.DeleteProject(r.Context(), r.PathValue("projectId"), version, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, project, map[string]any{
			"id":      project.ID,
			"version": version,
		}, []string{"version"})
		return nil
	case errors.Is(err, store.ErrProjectNotEmpty):
		return &apiError{
			status:  http.StatusConflict,
			code:    CodeProjectNotEmpty,
			message: "project still contains tasks",
		}
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func projectClientRecord(request projectUpdateRequest) map[string]any {
	record := map[string]any{"version": request.Version}
	if request.Name.Set {
		record["name"] = request.Name.Value
	}
	if request.WorkspaceID.Set {
		record["workspaceId"] = request.WorkspaceID.Value
	}
	return record
}

func projectConflictFields(project store.Project, request projectUpdateRequest) []string {
	fields := []string{"version"}
	if request.Name.Set && request.Name.Value != project.Name {
		fields = append(fields, "name")
	}
	if request.WorkspaceID.Set && (request.WorkspaceID.Value == nil || *request.WorkspaceID.Value != project.WorkspaceID) {
		fields = append(fields, "workspaceId")
	}
	return fields
}
