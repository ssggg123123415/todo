package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"todo/api/internal/auth"
	"todo/api/internal/store"
)

type syncOperation struct {
	ClientOperationID string          `json:"clientOperationId"`
	EntityType        string          `json:"entityType"`
	Action            string          `json:"action"`
	Origin            *string         `json:"origin"`
	EntityID          *string         `json:"entityId"`
	TempID            *string         `json:"tempId"`
	BaseVersion       *int64          `json:"baseVersion"`
	Payload           json.RawMessage `json:"payload"`
}

type syncPushRequest struct {
	ClientBatchID string          `json:"clientBatchId"`
	Operations    []syncOperation `json:"operations"`
}

type syncResult struct {
	ClientOperationID string        `json:"clientOperationId"`
	Status            string        `json:"status"`
	EntityType        *string       `json:"entityType"`
	TempID            *string       `json:"tempId"`
	EntityID          *string       `json:"entityId"`
	Version           *int64        `json:"version"`
	Entity            any           `json:"entity"`
	Conflict          *conflictBody `json:"conflict"`
	Error             *errorBody    `json:"error"`
}

type idMapping struct {
	TempID     string `json:"tempId"`
	EntityID   string `json:"entityId"`
	EntityType string `json:"entityType"`
}

type syncChangeJSON struct {
	EntityType string `json:"entityType"`
	EntityID   string `json:"entityId"`
	Op         string `json:"op"`
	ChangeSeq  int64  `json:"changeSeq"`
	Version    *int64 `json:"version"`
	Entity     any    `json:"entity"`
}

type syncWorkspacePayload struct {
	Name string `json:"name"`
}

type syncProjectPayload struct {
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
}

type syncTaskPayload struct {
	Title           string  `json:"title"`
	ProjectID       *string `json:"projectId"`
	DueDate         *string `json:"dueDate"`
	DueTime         *string `json:"dueTime"`
	Priority        string  `json:"priority"`
	Notes           *string `json:"notes"`
	RecurrenceRule  string  `json:"recurrenceRule"`
	RecurrenceUntil *string `json:"recurrenceUntil"`
	SeriesID        *string `json:"seriesId"`
	Status          string  `json:"status"`
	CompletedAt     *string `json:"completedAt"`
}

type syncLedgerPayload struct {
	Type        string  `json:"type"`
	AmountCents *int64  `json:"amountCents"`
	Content     string  `json:"content"`
	Category    *string `json:"category"`
	OccurredAt  string  `json:"occurredAt"`
	Note        *string `json:"note"`
}

type syncMealPayload struct {
	MealType   string  `json:"mealType"`
	Content    string  `json:"content"`
	RecordedAt string  `json:"recordedAt"`
	Note       *string `json:"note"`
}

type syncWorkoutPayload struct {
	WorkoutType     string  `json:"workoutType"`
	DurationMinutes *int64  `json:"durationMinutes"`
	RecordedAt      string  `json:"recordedAt"`
	Note            *string `json:"note"`
}

type syncWeightPayload struct {
	WeightX10  *int64 `json:"weightX10"`
	RecordedAt string `json:"recordedAt"`
}

type syncBudgetPayload struct {
	AmountCents int64  `json:"amountCents"`
	StartDate   string `json:"startDate"`
	EndDate     string `json:"endDate"`
}

type syncFinanceConfigPayload struct {
	InitialBalanceCents *int64
}

type syncHealthGoalPayload struct {
	MealCountTarget      *int64
	WorkoutMinutesTarget *int64
}

type syncPlanOperation struct {
	op      syncOperation
	kind    string
	action  string
	source  string
	payload any
}

var reTempID = regexp.MustCompile(`^tmp_[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

var syncEntityTypes = map[string]bool{
	"workspace": true, "project": true, "task": true, "ledgerEntry": true,
	"budget": true, "financeConfig": true, "mealRecord": true, "workoutRecord": true,
	"weightRecord": true, "healthGoal": true, "moduleSetting": true,
}

var syncSingletonIDs = map[string]string{
	"budget": "owner", "financeConfig": "owner", "healthGoal": "owner",
}

func syncModuleOf(entityType string) string {
	switch entityType {
	case "workspace", "project", "task":
		return "tasks"
	case "ledgerEntry", "budget", "financeConfig":
		return "finance"
	case "mealRecord", "workoutRecord", "weightRecord", "healthGoal":
		return "health"
	default:
		return ""
	}
}

func (s *Server) handleSyncPull(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authenticate(r)
	if apiErr != nil {
		return apiErr
	}
	if session.DeviceID == nil {
		return forbiddenDeviceSession()
	}
	query := r.URL.Query()
	sinceRaw := query.Get("sinceSeq")
	if sinceRaw == "" {
		return validationError("sinceSeq", "sinceSeq is required")
	}
	sinceSeq, err := strconv.ParseInt(sinceRaw, 10, 64)
	if err != nil || sinceSeq < 0 {
		return validationError("sinceSeq", "sinceSeq must be a non-negative integer")
	}
	limit := 200
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 500 {
			return validationError("limit", "limit must be between 1 and 500")
		}
		limit = parsed
	}
	changes, nextSeq, hasMore, err := s.store.PullChanges(r.Context(), sinceSeq, limit)
	if err != nil {
		return s.internal(err)
	}
	epoch, err := s.store.SyncEpoch(r.Context())
	if err != nil {
		return s.internal(err)
	}
	items := make([]syncChangeJSON, 0, len(changes))
	for _, change := range changes {
		items = append(items, syncChangeJSON{
			EntityType: change.EntityType,
			EntityID:   change.EntityID,
			Op:         change.Op,
			ChangeSeq:  change.ChangeSeq,
			Version:    change.Version,
			Entity:     change.Entity,
		})
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"nextSeq":    nextSeq,
		"hasMore":    hasMore,
		"syncEpoch":  epoch,
		"serverTime": formatTime(s.now()),
		"changes":    items,
	})
	return nil
}

func (s *Server) handleSyncPush(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authenticate(r)
	if apiErr != nil {
		return apiErr
	}
	if session.DeviceID == nil {
		return forbiddenDeviceSession()
	}
	// 批量推送整批持共享锁，恢复排他锁在共享锁未释放前拿不到。
	s.backupMu.RLock()
	defer s.backupMu.RUnlock()
	var request syncPushRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	plans, apiErr := s.validateSyncBatch(request)
	if apiErr != nil {
		return apiErr
	}

	seqBefore, err := s.store.SyncSeq(r.Context())
	if err != nil {
		return s.internal(err)
	}
	ctx := r.Context()
	tempMap := map[string]string{}
	results := make([]syncResult, 0, len(plans))
	mappings := make([]idMapping, 0)
	failed := false
	for _, plan := range plans {
		if failed {
			results = append(results, syncSkipped(plan.op))
			continue
		}
		result, admitted := s.runSyncOperation(ctx, plan, tempMap)
		results = append(results, result)
		if result.Status == "applied" || result.Status == "duplicate" {
			if plan.action == "create" && result.TempID != nil && result.EntityID != nil {
				tempMap[*result.TempID] = *result.EntityID
				mappings = append(mappings, idMapping{
					TempID: *result.TempID, EntityID: *result.EntityID, EntityType: plan.kind,
				})
			}
		} else if admitted {
			failed = true
		}
	}
	seqAfter, err := s.store.SyncSeq(r.Context())
	if err != nil {
		return s.internal(err)
	}
	serverSeq := seqBefore
	if seqAfter > seqBefore {
		serverSeq = seqAfter
	}
	epoch, err := s.store.SyncEpoch(r.Context())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"clientBatchId": request.ClientBatchID,
		"results":       results,
		"idMappings":    mappings,
		"serverSeq":     serverSeq,
		"serverTime":    formatTime(s.now()),
		"syncEpoch":     epoch,
	})
	return nil
}

func (s *Server) validateSyncBatch(request syncPushRequest) ([]syncPlanOperation, *apiError) {
	if len(request.Operations) < 1 || len(request.Operations) > 100 {
		return nil, validationError("operations", "operations must contain 1-100 items")
	}
	createdTemp := map[string]string{}
	plans := make([]syncPlanOperation, 0, len(request.Operations))
	for _, op := range request.Operations {
		plan, apiErr := s.validateSyncOperation(op, createdTemp)
		if apiErr != nil {
			return nil, apiErr
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

func (s *Server) validateSyncOperation(op syncOperation, createdTemp map[string]string) (syncPlanOperation, *apiError) {
	plan := syncPlanOperation{op: op}
	if strings.TrimSpace(op.ClientOperationID) == "" {
		return plan, validationError("clientOperationId", "clientOperationId is required")
	}
	if !syncEntityTypes[op.EntityType] {
		return plan, validationError("entityType", "unknown entityType")
	}
	if op.Action != "create" && op.Action != "update" && op.Action != "delete" {
		return plan, validationError("action", "action must be create, update or delete")
	}
	plan.kind = op.EntityType
	plan.action = op.Action

	payloadPresent := len(op.Payload) > 0 && string(op.Payload) != "null"
	if op.Action == "delete" {
		if payloadPresent {
			return plan, validationError("payload", "delete must not carry payload")
		}
	} else if !payloadPresent {
		return plan, validationError("payload", "payload is required")
	}

	if fixedID, singleton := syncSingletonIDs[op.EntityType]; singleton {
		if op.TempID != nil {
			return plan, validationError("tempId", "singleton entity must not carry tempId")
		}
		if op.EntityID == nil || *op.EntityID != fixedID {
			return plan, validationError("entityId", "entityId must be "+fixedID)
		}
		switch op.Action {
		case "create":
			// 单例允许首次 create；已存在时在执行阶段按 conflict 返回。
		case "update":
			if op.EntityType == "budget" && op.BaseVersion == nil {
				return plan, validationError("baseVersion", "baseVersion is required")
			}
		default:
			// 单例不允许 delete，执行阶段按 rejected 返回。
		}
	} else if op.EntityType == "moduleSetting" {
		if op.TempID != nil {
			return plan, validationError("tempId", "moduleSetting must not carry tempId")
		}
		if op.EntityID == nil || (*op.EntityID != "tasks" && *op.EntityID != "finance" && *op.EntityID != "health") {
			return plan, validationError("entityId", "entityId must be tasks, finance or health")
		}
	} else {
		switch op.Action {
		case "create":
			if op.TempID == nil || !reTempID.MatchString(*op.TempID) {
				return plan, validationError("tempId", "tempId must match tmp_ + UUIDv4")
			}
			if op.EntityID == nil || *op.EntityID != *op.TempID {
				return plan, validationError("entityId", "entityId must equal tempId for create")
			}
			if _, exists := createdTemp[*op.TempID]; exists {
				return plan, validationError("tempId", "duplicate tempId in batch")
			}
		case "update", "delete":
			if op.EntityID == nil || strings.TrimSpace(*op.EntityID) == "" {
				return plan, validationError("entityId", "entityId is required")
			}
			if strings.HasPrefix(*op.EntityID, "tmp_") {
				entityType, ok := createdTemp[*op.EntityID]
				if !ok || entityType != op.EntityType {
					return plan, validationError("entityId", "tempId must reference an earlier create in the same batch")
				}
			}
			if op.BaseVersion == nil || *op.BaseVersion < 1 {
				return plan, validationError("baseVersion", "baseVersion is required")
			}
		}
	}

	if op.Action != "delete" && needsOrigin(op.EntityType, op.Action) {
		if op.Origin == nil || (*op.Origin != "windows_capture" && *op.Origin != "windows_detail") {
			return plan, validationError("origin", "origin must be windows_capture or windows_detail")
		}
		plan.source = *op.Origin
	}

	if op.Action != "delete" {
		payload, apiErr := s.validateSyncPayload(op, createdTemp)
		if apiErr != nil {
			return plan, apiErr
		}
		plan.payload = payload
	}
	if op.Action == "create" && op.TempID != nil {
		createdTemp[*op.TempID] = op.EntityType
	}
	if op.Action == "delete" {
		plan.payload = zeroSyncPayload(op.EntityType)
	}
	return plan, nil
}

func zeroSyncPayload(entityType string) any {
	switch entityType {
	case "workspace":
		return syncWorkspacePayload{}
	case "project":
		return syncProjectPayload{}
	case "task":
		return syncTaskPayload{}
	case "ledgerEntry":
		return syncLedgerPayload{}
	case "mealRecord":
		return syncMealPayload{}
	case "workoutRecord":
		return syncWorkoutPayload{}
	case "weightRecord":
		return syncWeightPayload{}
	case "budget":
		return syncBudgetPayload{}
	case "financeConfig":
		return syncFinanceConfigPayload{}
	case "healthGoal":
		return syncHealthGoalPayload{}
	case "moduleSetting":
		return false
	default:
		return nil
	}
}

func needsOrigin(entityType, action string) bool {
	if action == "delete" {
		return false
	}
	switch entityType {
	case "task", "ledgerEntry", "mealRecord", "workoutRecord", "weightRecord":
		return true
	default:
		return false
	}
}

func (s *Server) validateSyncPayload(op syncOperation, createdTemp map[string]string) (any, *apiError) {
	switch op.EntityType {
	case "workspace":
		var payload syncWorkspacePayload
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		name, apiErr := normalizeName(payload.Name, "name")
		if apiErr != nil {
			return nil, apiErr
		}
		payload.Name = name
		return payload, nil
	case "project":
		var payload syncProjectPayload
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		if strings.TrimSpace(payload.WorkspaceID) == "" {
			return nil, validationError("workspaceId", "workspaceId is required")
		}
		if strings.HasPrefix(payload.WorkspaceID, "tmp_") {
			if createdTemp[payload.WorkspaceID] != "workspace" {
				return nil, validationError("workspaceId", "workspaceId must reference an earlier workspace create")
			}
		}
		name, apiErr := normalizeName(payload.Name, "name")
		if apiErr != nil {
			return nil, apiErr
		}
		payload.Name = name
		return payload, nil
	case "task":
		var payload syncTaskPayload
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		title, apiErr := normalizeTitle(payload.Title)
		if apiErr != nil {
			return nil, apiErr
		}
		payload.Title = title
		if apiErr := validateOptionalDate(payload.DueDate, "dueDate"); apiErr != nil {
			return nil, apiErr
		}
		if apiErr := validateOptionalTime(payload.DueTime, "dueTime"); apiErr != nil {
			return nil, apiErr
		}
		if payload.DueTime != nil && payload.DueDate == nil {
			return nil, validationError("dueTime", "dueTime requires dueDate")
		}
		priority := "none"
		if payload.Priority != "" {
			normalized, apiErr := normalizePriority(payload.Priority)
			if apiErr != nil {
				return nil, apiErr
			}
			priority = normalized
		}
		payload.Priority = priority
		rule := "none"
		if payload.RecurrenceRule != "" {
			normalized, apiErr := normalizeRecurrence(payload.RecurrenceRule)
			if apiErr != nil {
				return nil, apiErr
			}
			rule = normalized
		}
		payload.RecurrenceRule = rule
		if apiErr := validateNotes(payload.Notes); apiErr != nil {
			return nil, apiErr
		}
		if payload.RecurrenceUntil != nil {
			if apiErr := validateDate(*payload.RecurrenceUntil, "recurrenceUntil"); apiErr != nil {
				return nil, apiErr
			}
		}
		if rule != "none" && payload.DueDate == nil {
			return nil, validationError("dueDate", "dueDate is required when recurrenceRule is not none")
		}
		if payload.SeriesID != nil && strings.TrimSpace(*payload.SeriesID) == "" {
			return nil, validationError("seriesId", "seriesId must not be empty")
		}
		if payload.ProjectID != nil && strings.HasPrefix(*payload.ProjectID, "tmp_") {
			if createdTemp[*payload.ProjectID] != "project" {
				return nil, validationError("projectId", "projectId must reference an earlier project create")
			}
		}
		if payload.Status != "active" && payload.Status != "completed" {
			return nil, validationError("status", "status must be active or completed")
		}
		var completedAt *string
		if payload.CompletedAt != nil {
			normalized, apiErr := normalizeDateTime(*payload.CompletedAt, "completedAt", s.now())
			if apiErr != nil {
				return nil, apiErr
			}
			completedAt = &normalized
		}
		if payload.Status == "completed" && completedAt == nil {
			return nil, validationError("completedAt", "completedAt is required when status is completed")
		}
		if payload.Status == "active" && completedAt != nil {
			return nil, validationError("completedAt", "completedAt must be null when status is active")
		}
		if op.Action == "create" {
			if payload.Status != "active" {
				return nil, validationError("status", "create requires status active")
			}
			if completedAt != nil {
				return nil, validationError("completedAt", "create requires completedAt null")
			}
		}
		payload.CompletedAt = completedAt
		return payload, nil
	case "ledgerEntry":
		var payload syncLedgerPayload
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		if payload.Type != "income" && payload.Type != "expense" {
			return nil, validationError("type", "type must be income or expense")
		}
		if payload.AmountCents == nil || *payload.AmountCents < 1 || *payload.AmountCents > 99999999999 {
			return nil, validationError("amountCents", "amountCents is out of range")
		}
		content, apiErr := normalizeLedgerContent(payload.Content)
		if apiErr != nil {
			return nil, apiErr
		}
		payload.Content = content
		category, apiErr := normalizeCategory(payload.Category)
		if apiErr != nil {
			return nil, apiErr
		}
		payload.Category = category
		if apiErr := validateLongNote(payload.Note); apiErr != nil {
			return nil, apiErr
		}
		occurredAt, apiErr := normalizeDateTime(payload.OccurredAt, "occurredAt", s.now())
		if apiErr != nil {
			return nil, apiErr
		}
		payload.OccurredAt = occurredAt
		return payload, nil
	case "mealRecord":
		var payload syncMealPayload
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		mealType, apiErr := normalizeMealType(payload.MealType)
		if apiErr != nil {
			return nil, apiErr
		}
		payload.MealType = mealType
		content, apiErr := normalizeHealthContent(payload.Content)
		if apiErr != nil {
			return nil, apiErr
		}
		payload.Content = content
		if apiErr := validateLongNote(payload.Note); apiErr != nil {
			return nil, apiErr
		}
		recordedAt, apiErr := normalizeDateTime(payload.RecordedAt, "recordedAt", s.now())
		if apiErr != nil {
			return nil, apiErr
		}
		payload.RecordedAt = recordedAt
		return payload, nil
	case "workoutRecord":
		var payload syncWorkoutPayload
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		workoutType, apiErr := normalizeWorkoutType(payload.WorkoutType)
		if apiErr != nil {
			return nil, apiErr
		}
		payload.WorkoutType = workoutType
		if payload.DurationMinutes == nil || *payload.DurationMinutes < 1 || *payload.DurationMinutes > 1440 {
			return nil, validationError("durationMinutes", "durationMinutes must be between 1 and 1440")
		}
		if apiErr := validateLongNote(payload.Note); apiErr != nil {
			return nil, apiErr
		}
		recordedAt, apiErr := normalizeDateTime(payload.RecordedAt, "recordedAt", s.now())
		if apiErr != nil {
			return nil, apiErr
		}
		payload.RecordedAt = recordedAt
		return payload, nil
	case "weightRecord":
		var payload syncWeightPayload
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		if payload.WeightX10 == nil || *payload.WeightX10 < 1 || *payload.WeightX10 > 5000 {
			return nil, validationError("weightX10", "weightX10 must be between 1 and 5000")
		}
		recordedAt, apiErr := normalizeDateTime(payload.RecordedAt, "recordedAt", s.now())
		if apiErr != nil {
			return nil, apiErr
		}
		payload.RecordedAt = recordedAt
		return payload, nil
	case "budget":
		var payload syncBudgetPayload
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		if payload.AmountCents < 1 || payload.AmountCents > 99999999999 {
			return nil, validationError("amountCents", "amountCents is out of range")
		}
		if apiErr := validateDate(payload.StartDate, "startDate"); apiErr != nil {
			return nil, apiErr
		}
		if apiErr := validateDate(payload.EndDate, "endDate"); apiErr != nil {
			return nil, apiErr
		}
		if payload.EndDate < payload.StartDate {
			return nil, validationError("endDate", "endDate must not be before startDate")
		}
		return payload, nil
	case "financeConfig":
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(op.Payload, &raw); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		valueRaw, ok := raw["initialBalanceCents"]
		if !ok {
			return nil, validationError("initialBalanceCents", "initialBalanceCents is required")
		}
		var value *int64
		if string(valueRaw) != "null" {
			var parsed int64
			if err := json.Unmarshal(valueRaw, &parsed); err != nil {
				return nil, validationError("initialBalanceCents", "initialBalanceCents must be an integer or null")
			}
			if parsed < -99999999999 || parsed > 99999999999 {
				return nil, validationError("initialBalanceCents", "initialBalanceCents is out of range")
			}
			value = &parsed
		}
		return syncFinanceConfigPayload{InitialBalanceCents: value}, nil
	case "healthGoal":
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(op.Payload, &raw); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		meal, apiErr := optionalNullableInt(raw, "mealCountTarget", 1, 1<<31-1)
		if apiErr != nil {
			return nil, apiErr
		}
		workout, apiErr := optionalNullableInt(raw, "workoutMinutesTarget", 1, 1440)
		if apiErr != nil {
			return nil, apiErr
		}
		return syncHealthGoalPayload{MealCountTarget: meal, WorkoutMinutesTarget: workout}, nil
	case "moduleSetting":
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(op.Payload, &raw); err != nil {
			return nil, validationError("payload", "payload is malformed")
		}
		flagRaw, ok := raw["enabled"]
		if !ok {
			return nil, validationError("enabled", "enabled is required")
		}
		var enabled bool
		if err := json.Unmarshal(flagRaw, &enabled); err != nil {
			return nil, validationError("enabled", "enabled must be a boolean")
		}
		return enabled, nil
	default:
		return nil, validationError("entityType", "unknown entityType")
	}
}

func optionalNullableInt(raw map[string]json.RawMessage, field string, min, max int64) (*int64, *apiError) {
	valueRaw, ok := raw[field]
	if !ok {
		return nil, validationError(field, field+" is required")
	}
	if string(valueRaw) == "null" {
		return nil, nil
	}
	var parsed int64
	if err := json.Unmarshal(valueRaw, &parsed); err != nil {
		return nil, validationError(field, field+" must be an integer or null")
	}
	if parsed < min || parsed > max {
		return nil, validationError(field, field+" is out of range")
	}
	return &parsed, nil
}

func syncSkipped(op syncOperation) syncResult {
	result := syncResult{
		ClientOperationID: op.ClientOperationID,
		Status:            "skipped",
		EntityType:        stringPtr(op.EntityType),
		TempID:            op.TempID,
		EntityID:          op.EntityID,
	}
	return result
}

func (s *Server) runSyncOperation(ctx context.Context, plan syncPlanOperation, tempMap map[string]string) (syncResult, bool) {
	op := plan.op
	claimed, stored, err := s.store.ClaimIdempotency(ctx, "sync:op", op.ClientOperationID, s.now())
	if err != nil {
		return syncRejected(op, s.classifySyncError(err)), true
	}
	if !claimed {
		var previous syncResult
		if len(stored.Body) > 0 {
			_ = json.Unmarshal(stored.Body, &previous)
		}
		previous.Status = "duplicate"
		previous.ClientOperationID = op.ClientOperationID
		if previous.TempID != nil && previous.EntityID != nil {
			tempMap[*previous.TempID] = *previous.EntityID
		}
		return previous, true
	}
	result, admitted := s.executeSyncOperation(ctx, plan, tempMap)
	if result.Status == "applied" || result.Status == "duplicate" {
		body, marshalErr := json.Marshal(result)
		if marshalErr == nil {
			_ = s.store.FinishIdempotency(ctx, "sync:op", op.ClientOperationID, http.StatusOK, body)
		}
	} else {
		_ = s.store.AbortIdempotency(ctx, "sync:op", op.ClientOperationID)
	}
	return result, admitted
}

func (s *Server) executeSyncOperation(ctx context.Context, plan syncPlanOperation, tempMap map[string]string) (syncResult, bool) {
	op := plan.op
	if module := syncModuleOf(op.EntityType); module != "" {
		enabled, err := s.store.ModuleEnabled(ctx, module)
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		if !enabled {
			return syncRejected(op, moduleDisabled(module)), true
		}
	}

	switch op.EntityType {
	case "workspace":
		return s.execSyncWorkspace(ctx, plan, tempMap)
	case "project":
		return s.execSyncProject(ctx, plan, tempMap)
	case "task":
		return s.execSyncTask(ctx, plan, tempMap)
	case "ledgerEntry":
		return s.execSyncLedger(ctx, plan)
	case "mealRecord":
		return s.execSyncMeal(ctx, plan)
	case "workoutRecord":
		return s.execSyncWorkout(ctx, plan)
	case "weightRecord":
		return s.execSyncWeight(ctx, plan)
	case "budget":
		return s.execSyncBudget(ctx, plan)
	case "financeConfig":
		return s.execSyncFinanceConfig(ctx, plan)
	case "healthGoal":
		return s.execSyncHealthGoal(ctx, plan)
	case "moduleSetting":
		return s.execSyncModuleSetting(ctx, plan)
	default:
		return syncRejected(op, validationError("entityType", "unknown entityType")), true
	}
}

func (s *Server) execSyncWorkspace(ctx context.Context, plan syncPlanOperation, tempMap map[string]string) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncWorkspacePayload)
	switch op.Action {
	case "create":
		item, err := s.store.CreateWorkspace(ctx, payload.Name, s.now())
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	case "update":
		id := resolveSyncID(*op.EntityID, tempMap)
		item, err := s.store.UpdateWorkspace(ctx, id, int(*op.BaseVersion), payload.Name, s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	default:
		id := resolveSyncID(*op.EntityID, tempMap)
		item, err := s.store.DeleteWorkspace(ctx, id, int(*op.BaseVersion), s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncDeleted(op, item.ID, versionOf(item.Version)), true
	}
}

func (s *Server) execSyncProject(ctx context.Context, plan syncPlanOperation, tempMap map[string]string) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncProjectPayload)
	workspaceID := resolveSyncID(payload.WorkspaceID, tempMap)
	switch op.Action {
	case "create":
		item, err := s.store.CreateProject(ctx, workspaceID, payload.Name, s.now())
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	case "update":
		id := resolveSyncID(*op.EntityID, tempMap)
		name := payload.Name
		item, err := s.store.UpdateProject(ctx, id, int(*op.BaseVersion), &name, &workspaceID, s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	default:
		id := resolveSyncID(*op.EntityID, tempMap)
		item, err := s.store.DeleteProject(ctx, id, int(*op.BaseVersion), s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncDeleted(op, item.ID, versionOf(item.Version)), true
	}
}

func (s *Server) execSyncTask(ctx context.Context, plan syncPlanOperation, tempMap map[string]string) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncTaskPayload)
	projectID := resolveSyncRef(payload.ProjectID, tempMap)
	switch op.Action {
	case "create":
		var seriesID *string
		var occurrence *string
		var anchor *int64
		if payload.RecurrenceRule != "none" {
			seriesID = payload.SeriesID
			if seriesID == nil {
				generated, err := auth.NewID()
				if err != nil {
					return syncRejected(op, s.internal(err)), true
				}
				seriesID = &generated
			}
			occurrence = payload.DueDate
			anchor = dayOfDate(*payload.DueDate)
		}
		item, err := s.store.CreateTask(ctx, store.NewTask{
			ProjectID:       projectID,
			SeriesID:        seriesID,
			OccurrenceDate:  occurrence,
			Title:           payload.Title,
			DueDate:         payload.DueDate,
			DueTime:         payload.DueTime,
			Priority:        payload.Priority,
			Notes:           payload.Notes,
			RecurrenceRule:  payload.RecurrenceRule,
			RecurrenceUntil: payload.RecurrenceUntil,
			AnchorDay:       anchor,
			Source:          plan.source,
		}, s.now())
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	case "update":
		id := resolveSyncID(*op.EntityID, tempMap)
		current, err := s.store.GetTask(ctx, id)
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		update, apiErr := buildSyncTaskUpdate(current, payload)
		if apiErr != nil {
			return syncRejected(op, apiErr), true
		}
		update.ProjectID = projectID
		item, err := s.store.SyncUpdateTask(ctx, id, int(*op.BaseVersion), update,
			payload.Status, payload.CompletedAt, plan.source, nil, nil, s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	default:
		id := resolveSyncID(*op.EntityID, tempMap)
		item, err := s.store.DeleteTask(ctx, id, int(*op.BaseVersion), s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncDeleted(op, item.ID, versionOf(item.Version)), true
	}
}

func buildSyncTaskUpdate(current store.Task, payload syncTaskPayload) (store.TaskUpdate, *apiError) {
	update := store.TaskUpdate{
		Title:           payload.Title,
		ProjectID:       payload.ProjectID,
		DueDate:         payload.DueDate,
		DueTime:         payload.DueTime,
		Priority:        payload.Priority,
		Notes:           payload.Notes,
		RecurrenceRule:  payload.RecurrenceRule,
		RecurrenceUntil: payload.RecurrenceUntil,
	}
	if payload.RecurrenceRule == "none" {
		return update, nil
	}
	due := *payload.DueDate
	anchor := dayOfDate(due)
	sameDay := current.RecurrenceRule != "none" && current.DueDate != nil &&
		dayOfDate(*current.DueDate) != nil && *dayOfDate(*current.DueDate) == *anchor
	if sameDay && current.RecurrenceAnchorDay != nil {
		anchor = current.RecurrenceAnchorDay
	}
	seriesID := payload.SeriesID
	if seriesID == nil {
		if current.RecurrenceRule != "none" && current.SeriesID != nil {
			seriesID = current.SeriesID
		} else {
			generated, err := auth.NewID()
			if err != nil {
				return update, &apiError{status: http.StatusInternalServerError, code: CodeInternal, message: "cannot generate series id"}
			}
			seriesID = &generated
		}
	}
	occurrence := payload.DueDate
	if sameDay && current.SeriesID != nil && *current.SeriesID == *seriesID && current.OccurrenceDate != nil {
		occurrence = current.OccurrenceDate
	}
	update.SeriesID = seriesID
	update.OccurrenceDate = occurrence
	update.AnchorDay = anchor
	return update, nil
}

func (s *Server) execSyncLedger(ctx context.Context, plan syncPlanOperation) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncLedgerPayload)
	input := store.LedgerInput{
		Type:        payload.Type,
		AmountCents: *payload.AmountCents,
		Content:     payload.Content,
		Category:    payload.Category,
		OccurredAt:  payload.OccurredAt,
		Note:        payload.Note,
		Source:      plan.source,
	}
	switch op.Action {
	case "create":
		item, err := s.store.CreateLedger(ctx, input, s.now())
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	case "update":
		item, err := s.store.UpdateLedger(ctx, *op.EntityID, int(*op.BaseVersion), input, s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	default:
		item, err := s.store.DeleteLedger(ctx, *op.EntityID, int(*op.BaseVersion), s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncDeleted(op, item.ID, versionOf(item.Version)), true
	}
}

func (s *Server) execSyncMeal(ctx context.Context, plan syncPlanOperation) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncMealPayload)
	switch op.Action {
	case "create":
		item, err := s.store.CreateMeal(ctx, payload.MealType, payload.Content, payload.RecordedAt, payload.Note, plan.source, nil, nil, s.now())
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	case "update":
		item, err := s.store.UpdateMeal(ctx, *op.EntityID, int(*op.BaseVersion),
			payload.MealType, payload.Content, payload.RecordedAt, payload.Note, plan.source, nil, nil, s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	default:
		item, err := s.store.DeleteMeal(ctx, *op.EntityID, int(*op.BaseVersion), s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncDeleted(op, item.ID, versionOf(item.Version)), true
	}
}

func (s *Server) execSyncWorkout(ctx context.Context, plan syncPlanOperation) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncWorkoutPayload)
	switch op.Action {
	case "create":
		item, err := s.store.CreateWorkout(ctx, payload.WorkoutType, *payload.DurationMinutes, payload.RecordedAt, payload.Note, plan.source, nil, nil, s.now())
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	case "update":
		item, err := s.store.UpdateWorkout(ctx, *op.EntityID, int(*op.BaseVersion),
			payload.WorkoutType, *payload.DurationMinutes, payload.RecordedAt, payload.Note, plan.source, nil, nil, s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	default:
		item, err := s.store.DeleteWorkout(ctx, *op.EntityID, int(*op.BaseVersion), s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncDeleted(op, item.ID, versionOf(item.Version)), true
	}
}

func (s *Server) execSyncWeight(ctx context.Context, plan syncPlanOperation) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncWeightPayload)
	switch op.Action {
	case "create":
		item, err := s.store.CreateWeight(ctx, *payload.WeightX10, payload.RecordedAt, plan.source, nil, nil, s.now())
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	case "update":
		item, err := s.store.UpdateWeight(ctx, *op.EntityID, int(*op.BaseVersion), *payload.WeightX10, payload.RecordedAt, plan.source, nil, nil, s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncApplied(op, item.ID, versionOf(item.Version), item), true
	default:
		item, err := s.store.DeleteWeight(ctx, *op.EntityID, int(*op.BaseVersion), s.now())
		if err != nil {
			return s.syncStoreFailure(op, err, item, payload), true
		}
		return syncDeleted(op, item.ID, versionOf(item.Version)), true
	}
}

func (s *Server) execSyncBudget(ctx context.Context, plan syncPlanOperation) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncBudgetPayload)
	if op.Action == "delete" {
		return syncSingletonDeleteRejected(op), true
	}
	if op.Action == "create" {
		current, err := s.store.GetBudget(ctx)
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		if current != nil {
			return syncSingletonConflict(op, current, payload), true
		}
	}
	var baseVersion *int
	if op.BaseVersion != nil {
		value := int(*op.BaseVersion)
		baseVersion = &value
	}
	item, err := s.store.PutBudget(ctx, payload.AmountCents, payload.StartDate, payload.EndDate, baseVersion, s.now())
	if err != nil {
		return s.syncStoreFailure(op, err, item, payload), true
	}
	return syncApplied(op, "owner", versionOf(item.Version), item), true
}

func (s *Server) execSyncFinanceConfig(ctx context.Context, plan syncPlanOperation) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncFinanceConfigPayload)
	if op.Action == "delete" {
		return syncSingletonDeleteRejected(op), true
	}
	if op.Action == "create" {
		current, err := s.store.GetFinanceConfig(ctx)
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		if current != nil {
			return syncSingletonConflict(op, map[string]any{"initialBalanceCents": current}, payload), true
		}
	}
	if err := s.store.PutFinanceConfig(ctx, payload.InitialBalanceCents, s.now()); err != nil {
		return syncRejected(op, s.classifySyncError(err)), true
	}
	entity := map[string]any{"initialBalanceCents": payload.InitialBalanceCents}
	return syncApplied(op, "owner", nil, entity), true
}

func (s *Server) execSyncHealthGoal(ctx context.Context, plan syncPlanOperation) (syncResult, bool) {
	op := plan.op
	payload := plan.payload.(syncHealthGoalPayload)
	if op.Action == "delete" {
		return syncSingletonDeleteRejected(op), true
	}
	if op.Action == "create" {
		current, err := s.store.GetHealthGoal(ctx)
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		if current.MealCountTarget != nil || current.WorkoutMinutesTarget != nil {
			return syncSingletonConflict(op, current, payload), true
		}
	}
	goal, err := s.store.PutHealthGoal(ctx, payload.MealCountTarget, payload.WorkoutMinutesTarget, s.now())
	if err != nil {
		return syncRejected(op, s.classifySyncError(err)), true
	}
	return syncApplied(op, "owner", nil, goal), true
}

func (s *Server) execSyncModuleSetting(ctx context.Context, plan syncPlanOperation) (syncResult, bool) {
	op := plan.op
	enabled := plan.payload.(bool)
	if op.Action == "delete" {
		return syncSingletonDeleteRejected(op), true
	}
	if op.Action == "create" {
		current, err := s.store.GetModule(ctx, *op.EntityID)
		if err != nil {
			return syncRejected(op, s.classifySyncError(err)), true
		}
		return syncSingletonConflict(op, current, enabled), true
	}
	item, err := s.store.UpdateModule(ctx, *op.EntityID, enabled, s.now())
	if err != nil {
		return syncRejected(op, s.classifySyncError(err)), true
	}
	return syncApplied(op, item.Module, nil, item), true
}

func syncSingletonDeleteRejected(op syncOperation) syncResult {
	return syncRejected(op, validationError("action", "singleton entity does not support delete"))
}

func syncSingletonConflict(op syncOperation, serverRecord any, clientPayload any) syncResult {
	clientRecord := map[string]any{"entityId": valueOrEmpty(op.EntityID)}
	if mapped, ok := toMap(clientPayload); ok {
		for key, value := range mapped {
			clientRecord[key] = value
		}
	}
	return syncResult{
		ClientOperationID: op.ClientOperationID,
		Status:            "conflict",
		EntityType:        stringPtr(op.EntityType),
		TempID:            op.TempID,
		EntityID:          op.EntityID,
		Entity:            nil,
		Conflict: &conflictBody{
			Code:           CodeVersionConflict,
			Message:        "singleton already exists, use update",
			ServerRecord:   serverRecord,
			ClientRecord:   clientRecord,
			ConflictFields: []string{"entityId"},
		},
		Error: &errorBody{Code: CodeVersionConflict, Message: "singleton already exists, use update"},
	}
}

func syncApplied(op syncOperation, entityID string, version *int64, entity any) syncResult {
	return syncResult{
		ClientOperationID: op.ClientOperationID,
		Status:            "applied",
		EntityType:        stringPtr(op.EntityType),
		TempID:            op.TempID,
		EntityID:          stringPtr(entityID),
		Version:           version,
		Entity:            entity,
	}
}

func syncDeleted(op syncOperation, entityID string, version *int64) syncResult {
	return syncResult{
		ClientOperationID: op.ClientOperationID,
		Status:            "applied",
		EntityType:        stringPtr(op.EntityType),
		TempID:            op.TempID,
		EntityID:          stringPtr(entityID),
		Version:           version,
		Entity:            nil,
	}
}

func syncRejected(op syncOperation, apiErr *apiError) syncResult {
	return syncResult{
		ClientOperationID: op.ClientOperationID,
		Status:            "rejected",
		EntityType:        stringPtr(op.EntityType),
		TempID:            op.TempID,
		EntityID:          op.EntityID,
		Error:             &errorBody{Code: apiErr.code, Message: apiErr.message, Field: apiErr.field, Details: apiErr.details},
	}
}

func (s *Server) syncStoreFailure(op syncOperation, err error, serverRecord any, clientPayload any) syncResult {
	if errors.Is(err, store.ErrVersionConflict) {
		fields := []string{"version"}
		clientRecord := map[string]any{"id": valueOrEmpty(op.EntityID), "version": valueOrZero(op.BaseVersion)}
		if payloadMap, ok := toMap(clientPayload); ok {
			for key, value := range payloadMap {
				clientRecord[key] = value
			}
		}
		return syncResult{
			ClientOperationID: op.ClientOperationID,
			Status:            "conflict",
			EntityType:        stringPtr(op.EntityType),
			TempID:            op.TempID,
			EntityID:          op.EntityID,
			Version:           op.BaseVersion,
			Entity:            nil,
			Conflict: &conflictBody{
				Code:           CodeVersionConflict,
				Message:        "record has been modified by another client",
				ServerRecord:   serverRecord,
				ClientRecord:   clientRecord,
				ConflictFields: fields,
			},
			Error: &errorBody{Code: CodeVersionConflict, Message: "record has been modified by another client"},
		}
	}
	return syncRejected(op, s.classifySyncError(err))
}

func (s *Server) classifySyncError(err error) *apiError {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.Is(err, store.ErrGone):
		return gone()
	case errors.Is(err, store.ErrDuplicateName):
		return validationError("name", "name already exists")
	case errors.Is(err, store.ErrInvalidWorkspace):
		return validationError("workspaceId", "workspace does not exist")
	case errors.Is(err, store.ErrInvalidProject):
		return validationError("projectId", "project does not exist")
	case errors.Is(err, store.ErrWorkspaceNotEmpty):
		return &apiError{status: http.StatusConflict, code: CodeWorkspaceNotEmpty, message: "workspace is not empty"}
	case errors.Is(err, store.ErrProjectNotEmpty):
		return &apiError{status: http.StatusConflict, code: CodeProjectNotEmpty, message: "project is not empty"}
	case errors.Is(err, store.ErrSeriesOccurrence):
		return validationError("occurrenceDate", "task already exists for this occurrence")
	case errors.Is(err, store.ErrVersionConflict):
		return &apiError{status: http.StatusConflict, code: CodeVersionConflict, message: "record has been modified by another client"}
	default:
		return s.internal(err)
	}
}

func resolveSyncID(raw string, tempMap map[string]string) string {
	if strings.HasPrefix(raw, "tmp_") {
		if real, ok := tempMap[raw]; ok {
			return real
		}
		return ""
	}
	return raw
}

func resolveSyncRef(raw *string, tempMap map[string]string) *string {
	if raw == nil {
		return nil
	}
	if strings.HasPrefix(*raw, "tmp_") {
		resolved := resolveSyncID(*raw, tempMap)
		return &resolved
	}
	return raw
}

func toMap(value any) (map[string]any, bool) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, false
	}
	return result, true
}

func versionOf(value int) *int64 {
	version := int64(value)
	return &version
}

func stringPtr(value string) *string {
	return &value
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func valueOrZero(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}
