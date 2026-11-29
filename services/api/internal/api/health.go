package api

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"todo/api/internal/store"
)

type mealCreateRequest struct {
	MealType   string  `json:"mealType"`
	Content    string  `json:"content"`
	RecordedAt string  `json:"recordedAt"`
	Note       *string `json:"note"`
}

type mealUpdateRequest struct {
	Version    int               `json:"version"`
	MealType   optional[string]  `json:"mealType"`
	Content    optional[string]  `json:"content"`
	RecordedAt optional[string]  `json:"recordedAt"`
	Note       optional[*string] `json:"note"`
}

type workoutCreateRequest struct {
	WorkoutType     string  `json:"workoutType"`
	DurationMinutes int64   `json:"durationMinutes"`
	RecordedAt      string  `json:"recordedAt"`
	Note            *string `json:"note"`
}

type workoutUpdateRequest struct {
	Version         int               `json:"version"`
	WorkoutType     optional[string]  `json:"workoutType"`
	DurationMinutes optional[int64]   `json:"durationMinutes"`
	RecordedAt      optional[string]  `json:"recordedAt"`
	Note            optional[*string] `json:"note"`
}

type weightCreateRequest struct {
	WeightX10  int64  `json:"weightX10"`
	RecordedAt string `json:"recordedAt"`
}

type weightUpdateRequest struct {
	Version    int              `json:"version"`
	WeightX10  optional[int64]  `json:"weightX10"`
	RecordedAt optional[string] `json:"recordedAt"`
}

func (s *Server) handleListMeals(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "health")
	if apiErr != nil {
		return apiErr
	}
	filter, limit, offset, apiErr := s.healthListQuery(r, session)
	if apiErr != nil {
		return apiErr
	}
	items, err := s.store.ListMeals(r.Context(), filter)
	if err != nil {
		return s.internal(err)
	}
	return s.writeRecordList(w, items, limit, offset)
}

func (s *Server) handleCreateMeal(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	var request mealCreateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	mealType, apiErr := normalizeMealType(request.MealType)
	if apiErr != nil {
		return apiErr
	}
	content, apiErr := normalizeHealthContent(request.Content)
	if apiErr != nil {
		return apiErr
	}
	recordedAt, apiErr := normalizeDateTime(request.RecordedAt, "recordedAt", s.now())
	if apiErr != nil {
		return apiErr
	}
	if apiErr := validateLongNote(request.Note); apiErr != nil {
		return apiErr
	}
	source, credentialID, credentialName := s.writeSource(r)
	meal, err := s.store.CreateMeal(r.Context(), mealType, content, recordedAt, request.Note,
		source, credentialID, credentialName, s.now())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, meal)
	return nil
}

func (s *Server) handleUpdateMeal(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	var request mealUpdateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}

	current, apiErr := s.getMeal(r)
	if apiErr != nil {
		return apiErr
	}
	if current.Version != request.Version {
		writeConflict(w, s.logger, current, map[string]any{"id": current.ID, "version": request.Version}, []string{"version"})
		return nil
	}
	mealType := current.MealType
	if request.MealType.Set {
		normalized, apiErr := normalizeMealType(request.MealType.Value)
		if apiErr != nil {
			return apiErr
		}
		mealType = normalized
	}
	content := current.Content
	if request.Content.Set {
		normalized, apiErr := normalizeHealthContent(request.Content.Value)
		if apiErr != nil {
			return apiErr
		}
		content = normalized
	}
	recordedAt := current.RecordedAt
	if request.RecordedAt.Set {
		normalized, apiErr := normalizeDateTime(request.RecordedAt.Value, "recordedAt", s.now())
		if apiErr != nil {
			return apiErr
		}
		recordedAt = normalized
	}
	note := current.Note
	if request.Note.Set {
		if apiErr := validateLongNote(request.Note.Value); apiErr != nil {
			return apiErr
		}
		note = request.Note.Value
	}

	source, credentialID, credentialName := s.writeSource(r)
	updated, err := s.store.UpdateMeal(r.Context(), current.ID, request.Version,
		mealType, content, recordedAt, note, source, credentialID, credentialName, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, updated, map[string]any{"id": updated.ID, "version": request.Version}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, updated)
	return nil
}

func (s *Server) handleDeleteMeal(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	version, apiErr := parseVersionQuery(r)
	if apiErr != nil {
		return apiErr
	}
	meal, err := s.store.DeleteMeal(r.Context(), r.PathValue("recordId"), version, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, meal, map[string]any{"id": meal.ID, "version": version}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleListWorkouts(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "health")
	if apiErr != nil {
		return apiErr
	}
	filter, limit, offset, apiErr := s.healthListQuery(r, session)
	if apiErr != nil {
		return apiErr
	}
	items, err := s.store.ListWorkouts(r.Context(), filter)
	if err != nil {
		return s.internal(err)
	}
	return s.writeRecordList(w, items, limit, offset)
}

func (s *Server) handleCreateWorkout(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	var request workoutCreateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	workoutType, apiErr := normalizeWorkoutType(request.WorkoutType)
	if apiErr != nil {
		return apiErr
	}
	if request.DurationMinutes < 1 || request.DurationMinutes > 1440 {
		return validationError("durationMinutes", "durationMinutes must be between 1 and 1440")
	}
	recordedAt, apiErr := normalizeDateTime(request.RecordedAt, "recordedAt", s.now())
	if apiErr != nil {
		return apiErr
	}
	if apiErr := validateLongNote(request.Note); apiErr != nil {
		return apiErr
	}
	source, credentialID, credentialName := s.writeSource(r)
	workout, err := s.store.CreateWorkout(r.Context(), workoutType, request.DurationMinutes,
		recordedAt, request.Note, source, credentialID, credentialName, s.now())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, workout)
	return nil
}

func (s *Server) handleUpdateWorkout(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	var request workoutUpdateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}

	current, apiErr := s.getWorkout(r)
	if apiErr != nil {
		return apiErr
	}
	if current.Version != request.Version {
		writeConflict(w, s.logger, current, map[string]any{"id": current.ID, "version": request.Version}, []string{"version"})
		return nil
	}
	workoutType := current.WorkoutType
	if request.WorkoutType.Set {
		normalized, apiErr := normalizeWorkoutType(request.WorkoutType.Value)
		if apiErr != nil {
			return apiErr
		}
		workoutType = normalized
	}
	duration := current.DurationMinutes
	if request.DurationMinutes.Set {
		if request.DurationMinutes.Value < 1 || request.DurationMinutes.Value > 1440 {
			return validationError("durationMinutes", "durationMinutes must be between 1 and 1440")
		}
		duration = request.DurationMinutes.Value
	}
	recordedAt := current.RecordedAt
	if request.RecordedAt.Set {
		normalized, apiErr := normalizeDateTime(request.RecordedAt.Value, "recordedAt", s.now())
		if apiErr != nil {
			return apiErr
		}
		recordedAt = normalized
	}
	note := current.Note
	if request.Note.Set {
		if apiErr := validateLongNote(request.Note.Value); apiErr != nil {
			return apiErr
		}
		note = request.Note.Value
	}

	source, credentialID, credentialName := s.writeSource(r)
	updated, err := s.store.UpdateWorkout(r.Context(), current.ID, request.Version,
		workoutType, duration, recordedAt, note, source, credentialID, credentialName, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, updated, map[string]any{"id": updated.ID, "version": request.Version}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, updated)
	return nil
}

func (s *Server) handleDeleteWorkout(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	version, apiErr := parseVersionQuery(r)
	if apiErr != nil {
		return apiErr
	}
	workout, err := s.store.DeleteWorkout(r.Context(), r.PathValue("recordId"), version, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, workout, map[string]any{"id": workout.ID, "version": version}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleListWeights(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authorizeModule(r, "health")
	if apiErr != nil {
		return apiErr
	}
	filter, limit, offset, apiErr := s.healthListQuery(r, session)
	if apiErr != nil {
		return apiErr
	}
	items, err := s.store.ListWeights(r.Context(), filter)
	if err != nil {
		return s.internal(err)
	}
	return s.writeRecordList(w, items, limit, offset)
}

func (s *Server) handleCreateWeight(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	var request weightCreateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if request.WeightX10 < 1 || request.WeightX10 > 5000 {
		return validationError("weightX10", "weightX10 must be between 1 and 5000")
	}
	recordedAt, apiErr := normalizeDateTime(request.RecordedAt, "recordedAt", s.now())
	if apiErr != nil {
		return apiErr
	}
	source, credentialID, credentialName := s.writeSource(r)
	weight, err := s.store.CreateWeight(r.Context(), request.WeightX10, recordedAt,
		source, credentialID, credentialName, s.now())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, weight)
	return nil
}

func (s *Server) handleUpdateWeight(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	var request weightUpdateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := requireVersionField(request.Version); apiErr != nil {
		return apiErr
	}

	current, apiErr := s.getWeight(r)
	if apiErr != nil {
		return apiErr
	}
	if current.Version != request.Version {
		writeConflict(w, s.logger, current, map[string]any{"id": current.ID, "version": request.Version}, []string{"version"})
		return nil
	}
	weightX10 := current.WeightX10
	if request.WeightX10.Set {
		if request.WeightX10.Value < 1 || request.WeightX10.Value > 5000 {
			return validationError("weightX10", "weightX10 must be between 1 and 5000")
		}
		weightX10 = request.WeightX10.Value
	}
	recordedAt := current.RecordedAt
	if request.RecordedAt.Set {
		normalized, apiErr := normalizeDateTime(request.RecordedAt.Value, "recordedAt", s.now())
		if apiErr != nil {
			return apiErr
		}
		recordedAt = normalized
	}

	source, credentialID, credentialName := s.writeSource(r)
	updated, err := s.store.UpdateWeight(r.Context(), current.ID, request.Version, weightX10, recordedAt,
		source, credentialID, credentialName, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, updated, map[string]any{"id": updated.ID, "version": request.Version}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, updated)
	return nil
}

func (s *Server) handleDeleteWeight(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	version, apiErr := parseVersionQuery(r)
	if apiErr != nil {
		return apiErr
	}
	weight, err := s.store.DeleteWeight(r.Context(), r.PathValue("recordId"), version, s.now())
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrVersionConflict):
		writeConflict(w, s.logger, weight, map[string]any{"id": weight.ID, "version": version}, []string{"version"})
		return nil
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleGetHealthGoal(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	goal, err := s.store.GetHealthGoal(r.Context())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, goal)
	return nil
}

func (s *Server) handlePutHealthGoal(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authorizeModule(r, "health"); apiErr != nil {
		return apiErr
	}
	var request struct {
		MealCountTarget      optional[*int64] `json:"mealCountTarget"`
		WorkoutMinutesTarget optional[*int64] `json:"workoutMinutesTarget"`
	}
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if !request.MealCountTarget.Set || !request.WorkoutMinutesTarget.Set {
		return validationError("mealCountTarget", "mealCountTarget and workoutMinutesTarget are required")
	}
	if request.MealCountTarget.Value != nil && *request.MealCountTarget.Value < 1 {
		return validationError("mealCountTarget", "mealCountTarget must be at least 1")
	}
	if request.WorkoutMinutesTarget.Value != nil &&
		(*request.WorkoutMinutesTarget.Value < 1 || *request.WorkoutMinutesTarget.Value > 1440) {
		return validationError("workoutMinutesTarget", "workoutMinutesTarget must be between 1 and 1440")
	}
	goal, err := s.store.PutHealthGoal(r.Context(), request.MealCountTarget.Value,
		request.WorkoutMinutesTarget.Value, s.now())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, goal)
	return nil
}

func (s *Server) healthListQuery(r *http.Request, session store.Session) (store.HealthRecordQuery, int, int, *apiError) {
	query := r.URL.Query()
	limit, apiErr := parseLimit(query.Get("limit"))
	if apiErr != nil {
		return store.HealthRecordQuery{}, 0, 0, apiErr
	}
	offset, apiErr := parseOffset(query.Get("cursor"))
	if apiErr != nil {
		return store.HealthRecordQuery{}, 0, 0, apiErr
	}
	filter := store.HealthRecordQuery{Limit: limit + 1, Offset: offset}
	date := query.Get("date")
	if date != "" {
		if apiErr := validateDate(date, "date"); apiErr != nil {
			return store.HealthRecordQuery{}, 0, 0, apiErr
		}
		_, location, apiErr := ownerClock(session)
		if apiErr != nil {
			return store.HealthRecordQuery{}, 0, 0, apiErr
		}
		from, to, apiErr := dayBounds(date, location)
		if apiErr != nil {
			return store.HealthRecordQuery{}, 0, 0, apiErr
		}
		filter.From = &from
		filter.To = &to
	}
	return filter, limit, offset, nil
}

func (s *Server) writeRecordList(w http.ResponseWriter, items any, limit, offset int) error {
	var nextCursor *string
	switch typed := items.(type) {
	case []store.MealRecord:
		if len(typed) > limit {
			typed = typed[:limit]
			cursor := encodeCursor(offset + limit)
			nextCursor = &cursor
		}
		writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": typed, "nextCursor": nextCursor})
	case []store.WorkoutRecord:
		if len(typed) > limit {
			typed = typed[:limit]
			cursor := encodeCursor(offset + limit)
			nextCursor = &cursor
		}
		writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": typed, "nextCursor": nextCursor})
	case []store.WeightRecord:
		if len(typed) > limit {
			typed = typed[:limit]
			cursor := encodeCursor(offset + limit)
			nextCursor = &cursor
		}
		writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": typed, "nextCursor": nextCursor})
	default:
		return s.internal(errors.New("unsupported record list type"))
	}
	return nil
}

func (s *Server) getMeal(r *http.Request) (store.MealRecord, *apiError) {
	item, err := s.store.GetMeal(r.Context(), r.PathValue("recordId"))
	if errors.Is(err, store.ErrNotFound) {
		return store.MealRecord{}, notFound()
	}
	if err != nil {
		return store.MealRecord{}, s.internal(err)
	}
	if item.DeletedAt != nil {
		return store.MealRecord{}, gone()
	}
	return item, nil
}

func (s *Server) getWorkout(r *http.Request) (store.WorkoutRecord, *apiError) {
	item, err := s.store.GetWorkout(r.Context(), r.PathValue("recordId"))
	if errors.Is(err, store.ErrNotFound) {
		return store.WorkoutRecord{}, notFound()
	}
	if err != nil {
		return store.WorkoutRecord{}, s.internal(err)
	}
	if item.DeletedAt != nil {
		return store.WorkoutRecord{}, gone()
	}
	return item, nil
}

func (s *Server) getWeight(r *http.Request) (store.WeightRecord, *apiError) {
	item, err := s.store.GetWeight(r.Context(), r.PathValue("recordId"))
	if errors.Is(err, store.ErrNotFound) {
		return store.WeightRecord{}, notFound()
	}
	if err != nil {
		return store.WeightRecord{}, s.internal(err)
	}
	if item.DeletedAt != nil {
		return store.WeightRecord{}, gone()
	}
	return item, nil
}

func normalizeMealType(raw string) (string, *apiError) {
	switch raw {
	case "breakfast", "lunch", "dinner", "snack":
		return raw, nil
	default:
		return "", validationError("mealType", "mealType must be breakfast, lunch, dinner or snack")
	}
}

func normalizeHealthContent(raw string) (string, *apiError) {
	content := strings.TrimSpace(raw)
	if length := utf8.RuneCountInString(content); length < 1 || length > 500 {
		return "", validationError("content", "content must be 1-500 characters")
	}
	return content, nil
}

func normalizeWorkoutType(raw string) (string, *apiError) {
	value := strings.TrimSpace(raw)
	if length := utf8.RuneCountInString(value); length < 1 || length > 50 {
		return "", validationError("workoutType", "workoutType must be 1-50 characters")
	}
	return value, nil
}
