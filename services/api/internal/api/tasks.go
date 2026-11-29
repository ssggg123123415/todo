package api

import (
	"errors"
	"net/http"
	"strconv"

	"todo/api/internal/auth"
	"todo/api/internal/store"
)

type taskCreateRequest struct {
	Title           string  `json:"title"`
	ProjectID       *string `json:"projectId"`
	DueDate         *string `json:"dueDate"`
	DueTime         *string `json:"dueTime"`
	Priority        string  `json:"priority"`
	Notes           *string `json:"notes"`
	RecurrenceRule  string  `json:"recurrenceRule"`
	RecurrenceUntil *string `json:"recurrenceUntil"`
	SeriesID        *string `json:"seriesId"`
}

type taskUpdateRequest struct {
	Version         int               `json:"version"`
	Title           optional[string]  `json:"title"`
	ProjectID       optional[*string] `json:"projectId"`
	DueDate         optional[*string] `json:"dueDate"`
	DueTime         optional[*string] `json:"dueTime"`
	Priority        optional[string]  `json:"priority"`
	Notes           optional[*string] `json:"notes"`
	RecurrenceRule  optional[string]  `json:"recurrenceRule"`
	RecurrenceUntil optional[*string] `json:"recurrenceUntil"`
}

type completeTaskRequest struct {
	Version int `json:"version"`
}

type completeTaskResponse struct {
	Task             store.Task  `json:"task"`
	NextTask         *store.Task `json:"nextTask"`
	AlreadyCompleted bool        `json:"alreadyCompleted"`
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeTaskDomain(r)
	if apiErr != nil {
		return apiErr
	}
	query := r.URL.Query()

	scope := query.Get("scope")
	if scope == "" {
		scope = "today"
	}
	switch scope {
	case "today", "due", "overdue", "inbox", "project", "completed", "all":
	default:
		return validationError("scope", "scope is invalid")
	}

	status := query.Get("status")
	if status == "" {
		status = "active"
	}
	switch status {
	case "active", "completed":
	default:
		return validationError("status", "status is invalid")
	}

	limit := 20
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			return validationError("limit", "limit must be between 1 and 100")
		}
		limit = parsed
	}

	offset := 0
	if raw := query.Get("cursor"); raw != "" {
		decoded, apiErr := decodeCursor(raw)
		if apiErr != nil {
			return apiErr
		}
		offset = decoded
	}

	var projectID *string
	if raw := query.Get("projectId"); raw != "" {
		projectID = &raw
	}

	now, _, apiErr := ownerClock(session)
	if apiErr != nil {
		return apiErr
	}

	items, err := s.store.ListTasks(r.Context(), store.TaskListQuery{
		Scope:     scope,
		Status:    status,
		ProjectID: projectID,
		Today:     now.Format("2006-01-02"),
		NowTime:   now.Format("15:04"),
		Limit:     limit + 1,
		Offset:    offset,
	})
	if err != nil {
		return s.internal(err)
	}

	var nextCursor *string
	if len(items) > limit {
		items = items[:limit]
		cursor := encodeCursor(offset + limit)
		nextCursor = &cursor
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"items":      items,
		"nextCursor": nextCursor,
	})
	return nil
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var request taskCreateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}

	title, apiErr := normalizeTitle(request.Title)
	if apiErr != nil {
		return apiErr
	}
	if apiErr := validateOptionalDate(request.DueDate, "dueDate"); apiErr != nil {
		return apiErr
	}
	if apiErr := validateOptionalTime(request.DueTime, "dueTime"); apiErr != nil {
		return apiErr
	}
	if request.DueTime != nil && request.DueDate == nil {
		return validationError("dueTime", "dueTime requires dueDate")
	}
	priority, apiErr := normalizePriority(request.Priority)
	if apiErr != nil {
		return apiErr
	}
	rule, apiErr := normalizeRecurrence(request.RecurrenceRule)
	if apiErr != nil {
		return apiErr
	}
	if apiErr := validateOptionalDate(request.RecurrenceUntil, "recurrenceUntil"); apiErr != nil {
		return apiErr
	}
	if apiErr := validateNotes(request.Notes); apiErr != nil {
		return apiErr
	}
	if apiErr := s.validateProjectRef(r.Context(), request.ProjectID); apiErr != nil {
		return apiErr
	}

	var seriesID, occurrenceDate *string
	var anchorDay *int64
	if rule != "none" {
		if request.DueDate == nil {
			return validationError("dueDate", "recurring task requires dueDate")
		}
		if request.SeriesID != nil {
			if *request.SeriesID == "" {
				return validationError("seriesId", "seriesId must not be empty")
			}
			seriesID = request.SeriesID
		} else {
			generated, err := auth.NewID()
			if err != nil {
				return s.internal(err)
			}
			seriesID = &generated
		}
		occurrenceDate = request.DueDate
		anchorDay = dayOfDate(*request.DueDate)
	}

	source, credentialID, credentialName := s.writeSource(r)
	task, err := s.store.CreateTask(r.Context(), store.NewTask{
		ProjectID:       request.ProjectID,
		SeriesID:        seriesID,
		OccurrenceDate:  occurrenceDate,
		Title:           title,
		DueDate:         request.DueDate,
		DueTime:         request.DueTime,
		Priority:        priority,
		Notes:           request.Notes,
		RecurrenceRule:  rule,
		RecurrenceUntil: request.RecurrenceUntil,
		AnchorDay:       anchorDay,
		Source:          source,
		CredentialID:    credentialID,
		CredentialName:  credentialName,
	}, s.now())
	if errors.Is(err, store.ErrSeriesOccurrence) {
		return validationError("seriesId", "series already has an instance for this occurrence")
	}
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, task)
	return nil
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	task, err := s.store.GetTask(r.Context(), r.PathValue("taskId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	if task.DeletedAt != nil {
		return gone()
	}
	writeJSON(w, s.logger, http.StatusOK, task)
	return nil
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var request taskUpdateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}

	current, err := s.store.GetTask(r.Context(), r.PathValue("taskId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	if current.DeletedAt != nil {
		return gone()
	}
	if current.Version != request.Version {
		writeConflict(w, s.logger, current, taskClientRecord(current.ID, request), taskConflictFields(current, request))
		return nil
	}

	working := current
	if request.Title.Set {
		title, apiErr := normalizeTitle(request.Title.Value)
		if apiErr != nil {
			return apiErr
		}
		working.Title = title
	}
	if request.ProjectID.Set {
		if apiErr := s.validateProjectRef(r.Context(), request.ProjectID.Value); apiErr != nil {
			return apiErr
		}
		working.ProjectID = request.ProjectID.Value
	}
	if request.DueDate.Set {
		if apiErr := validateOptionalDate(request.DueDate.Value, "dueDate"); apiErr != nil {
			return apiErr
		}
		working.DueDate = request.DueDate.Value
	}
	if request.DueTime.Set {
		if apiErr := validateOptionalTime(request.DueTime.Value, "dueTime"); apiErr != nil {
			return apiErr
		}
		working.DueTime = request.DueTime.Value
	}
	if working.DueTime != nil && working.DueDate == nil {
		return validationError("dueTime", "dueTime requires dueDate")
	}
	if request.Priority.Set {
		priority, apiErr := normalizePriority(request.Priority.Value)
		if apiErr != nil {
			return apiErr
		}
		working.Priority = priority
	}
	if request.Notes.Set {
		if apiErr := validateNotes(request.Notes.Value); apiErr != nil {
			return apiErr
		}
		working.Notes = request.Notes.Value
	}
	if request.RecurrenceRule.Set {
		rule, apiErr := normalizeRecurrence(request.RecurrenceRule.Value)
		if apiErr != nil {
			return apiErr
		}
		working.RecurrenceRule = rule
	}
	if request.RecurrenceUntil.Set {
		if apiErr := validateOptionalDate(request.RecurrenceUntil.Value, "recurrenceUntil"); apiErr != nil {
			return apiErr
		}
		working.RecurrenceUntil = request.RecurrenceUntil.Value
	}

	if request.RecurrenceRule.Set {
		switch {
		case working.RecurrenceRule == "none":
			working.SeriesID = nil
			working.OccurrenceDate = nil
			working.RecurrenceAnchorDay = nil
		case current.RecurrenceRule == "none":
			if working.DueDate == nil {
				return validationError("dueDate", "recurring task requires dueDate")
			}
			if working.SeriesID == nil {
				seriesID, err := auth.NewID()
				if err != nil {
					return s.internal(err)
				}
				working.SeriesID = &seriesID
			}
			working.OccurrenceDate = working.DueDate
			working.RecurrenceAnchorDay = dayOfDate(*working.DueDate)
		default:
			// 改规则保持 seriesId 与锚点；同请求改变 dueDate 的日号才重设锚点。
			if request.DueDate.Set && dayChanged(current.DueDate, working.DueDate) {
				working.RecurrenceAnchorDay = dayOfDate(*working.DueDate)
				working.OccurrenceDate = working.DueDate
			}
			if working.RecurrenceAnchorDay == nil {
				if working.DueDate == nil {
					return validationError("dueDate", "recurring task requires dueDate")
				}
				working.RecurrenceAnchorDay = dayOfDate(*working.DueDate)
			}
		}
	} else if working.RecurrenceRule != "none" {
		if working.DueDate == nil {
			return validationError("dueDate", "recurring task requires dueDate")
		}
		if working.RecurrenceAnchorDay == nil {
			working.RecurrenceAnchorDay = dayOfDate(*working.DueDate)
		}
	} else {
		working.SeriesID = nil
		working.OccurrenceDate = nil
		working.RecurrenceAnchorDay = nil
	}
	if working.RecurrenceRule != "none" && working.DueDate == nil {
		return validationError("dueDate", "recurring task requires dueDate")
	}

	source, credentialID, credentialName := s.writeSource(r)
	updated, err := s.store.UpdateTask(r.Context(), current.ID, request.Version, store.TaskUpdate{
		Title:           working.Title,
		ProjectID:       working.ProjectID,
		SeriesID:        working.SeriesID,
		OccurrenceDate:  working.OccurrenceDate,
		DueDate:         working.DueDate,
		DueTime:         working.DueTime,
		Priority:        working.Priority,
		Notes:           working.Notes,
		RecurrenceRule:  working.RecurrenceRule,
		RecurrenceUntil: working.RecurrenceUntil,
		AnchorDay:       working.RecurrenceAnchorDay,
		Source:          source,
		CredentialID:    credentialID,
		CredentialName:  credentialName,
	}, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, updated, taskClientRecord(updated.ID, request), taskConflictFields(updated, request))
		return nil
	case errors.Is(err, store.ErrSeriesOccurrence):
		return validationError("seriesId", "series already has an instance for this occurrence")
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, updated)
	return nil
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	version, apiErr := parseVersionQuery(r)
	if apiErr != nil {
		return apiErr
	}
	task, err := s.store.DeleteTask(r.Context(), r.PathValue("taskId"), version, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, task, map[string]any{
			"id":      task.ID,
			"version": version,
		}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleCompleteTask(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var request completeTaskRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}

	source, credentialID, credentialName := s.writeSource(r)
	task, next, alreadyCompleted, err := s.store.CompleteTask(
		r.Context(), r.PathValue("taskId"), request.Version, source, credentialID, credentialName, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, task, map[string]any{
			"id":      task.ID,
			"version": request.Version,
		}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, completeTaskResponse{
		Task:             task,
		NextTask:         next,
		AlreadyCompleted: alreadyCompleted,
	})
	return nil
}

func (s *Server) handleReopenTask(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeTaskDomain(r); apiErr != nil {
		return apiErr
	}
	var request completeTaskRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}

	source, credentialID, credentialName := s.writeSource(r)
	task, err := s.store.ReopenTask(r.Context(), r.PathValue("taskId"), request.Version, source, credentialID, credentialName, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, task, map[string]any{
			"id":      task.ID,
			"version": request.Version,
		}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, task)
	return nil
}

func taskClientRecord(id string, request taskUpdateRequest) map[string]any {
	record := map[string]any{"id": id, "version": request.Version}
	if request.Title.Set {
		record["title"] = request.Title.Value
	}
	if request.ProjectID.Set {
		record["projectId"] = request.ProjectID.Value
	}
	if request.DueDate.Set {
		record["dueDate"] = request.DueDate.Value
	}
	if request.DueTime.Set {
		record["dueTime"] = request.DueTime.Value
	}
	if request.Priority.Set {
		record["priority"] = request.Priority.Value
	}
	if request.Notes.Set {
		record["notes"] = request.Notes.Value
	}
	if request.RecurrenceRule.Set {
		record["recurrenceRule"] = request.RecurrenceRule.Value
	}
	if request.RecurrenceUntil.Set {
		record["recurrenceUntil"] = request.RecurrenceUntil.Value
	}
	return record
}

func taskConflictFields(task store.Task, request taskUpdateRequest) []string {
	fields := []string{"version"}
	if request.Title.Set && request.Title.Value != task.Title {
		fields = append(fields, "title")
	}
	if request.ProjectID.Set && !equalStringPtr(request.ProjectID.Value, task.ProjectID) {
		fields = append(fields, "projectId")
	}
	if request.DueDate.Set && !equalStringPtr(request.DueDate.Value, task.DueDate) {
		fields = append(fields, "dueDate")
	}
	if request.DueTime.Set && !equalStringPtr(request.DueTime.Value, task.DueTime) {
		fields = append(fields, "dueTime")
	}
	if request.Priority.Set && request.Priority.Value != task.Priority {
		fields = append(fields, "priority")
	}
	if request.Notes.Set && !equalStringPtr(request.Notes.Value, task.Notes) {
		fields = append(fields, "notes")
	}
	if request.RecurrenceRule.Set && request.RecurrenceRule.Value != task.RecurrenceRule {
		fields = append(fields, "recurrenceRule")
	}
	if request.RecurrenceUntil.Set && !equalStringPtr(request.RecurrenceUntil.Value, task.RecurrenceUntil) {
		fields = append(fields, "recurrenceUntil")
	}
	return fields
}
