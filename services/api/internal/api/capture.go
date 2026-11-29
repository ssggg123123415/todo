package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"todo/api/internal/store"
)

type captureParseRequest struct {
	Text string  `json:"text"`
	Now  *string `json:"now"`
}

type captureOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type captureAmbiguity struct {
	Field   string          `json:"field"`
	Options []captureOption `json:"options"`
}

type captureTaskFields struct {
	Title       string  `json:"title"`
	DueDate     *string `json:"dueDate"`
	DueTime     *string `json:"dueTime"`
	Priority    *string `json:"priority"`
	ProjectName *string `json:"projectName"`
	ProjectID   *string `json:"projectId"`
	WorkspaceID *string `json:"workspaceId"`
}

type captureFinanceFields struct {
	Type        string  `json:"type"`
	AmountCents *int64  `json:"amountCents"`
	Content     string  `json:"content"`
	Category    *string `json:"category"`
	OccurredAt  *string `json:"occurredAt"`
}

type captureHealthFields struct {
	Kind            string  `json:"kind"`
	MealType        *string `json:"mealType"`
	Content         *string `json:"content"`
	DurationMinutes *int64  `json:"durationMinutes"`
	WeightX10       *int64  `json:"weightX10"`
	RecordedAt      *string `json:"recordedAt"`
}

type captureParseResponse struct {
	Raw           string             `json:"raw"`
	Module        any                `json:"module"`
	Fields        any                `json:"fields"`
	Missing       []string           `json:"missing"`
	Ambiguous     []captureAmbiguity `json:"ambiguous"`
	ModuleEnabled bool               `json:"moduleEnabled"`
}

type captureCommitRequest struct {
	Module string          `json:"module"`
	Fields json.RawMessage `json:"fields"`
}

var (
	reCaptureProject  = regexp.MustCompile(`#(?:"([^"]*)"|“([^”]*)”|([^\s#!]+))`)
	reCapturePriority = regexp.MustCompile(`!([^\s#!]+)`)
	reCaptureCategory = regexp.MustCompile(`^分类[:：](.*)$`)
	reISODate         = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})$`)
	reMonthDay        = regexp.MustCompile(`^(\d{1,2})月(\d{1,2})[日号]$`)
	reShortDate       = regexp.MustCompile(`^(\d{1,2})-(\d{1,2})$`)
	reWeekday         = regexp.MustCompile(`^(?:周|星期|礼拜)([一二三四五六日天])$`)
	reClock           = regexp.MustCompile(`^([01]?\d|2[0-3])[:：]([0-5]\d)$`)
	reClockCN         = regexp.MustCompile(`^([01]?\d|2[0-3])点(?:(\d{1,2})分?)?$`)
	reAmount          = regexp.MustCompile(`^\d+(?:\.\d{1,2})?$`)
	reInteger         = regexp.MustCompile(`^\d+$`)
)

func (s *Server) handleCaptureParse(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authenticate(r)
	if apiErr != nil {
		return apiErr
	}
	var request captureParseRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	text := strings.TrimSpace(request.Text)
	if text == "" {
		return validationError("text", "text is required")
	}
	if utf8.RuneCountInString(text) > 2000 {
		return validationError("text", "text must not exceed 2000 characters")
	}
	now := s.now()
	if request.Now != nil {
		parsed, err := time.Parse(time.RFC3339, *request.Now)
		if err != nil {
			return validationError("now", "now must be an RFC3339 date-time")
		}
		now = parsed
	}
	_, location, apiErr := ownerClock(session)
	if apiErr != nil {
		return apiErr
	}
	localNow := now.In(location)

	var module string
	var fields any
	var missing []string
	var ambiguous []captureAmbiguity
	switch {
	case strings.HasPrefix(text, "支出"):
		module = "finance"
		fields, missing, ambiguous = s.parseCaptureFinance("expense", strings.TrimPrefix(text, "支出"))
	case strings.HasPrefix(text, "收入"):
		module = "finance"
		fields, missing, ambiguous = s.parseCaptureFinance("income", strings.TrimPrefix(text, "收入"))
	case strings.HasPrefix(text, "饮食"):
		module = "health"
		fields, missing, ambiguous = parseCaptureMeal(strings.TrimPrefix(text, "饮食"))
	case strings.HasPrefix(text, "训练"):
		module = "health"
		fields, missing, ambiguous = parseCaptureWorkout(strings.TrimPrefix(text, "训练"))
	case strings.HasPrefix(text, "体重"):
		module = "health"
		fields, missing, ambiguous = parseCaptureWeight(strings.TrimPrefix(text, "体重"))
	default:
		module = "tasks"
		fields, missing, ambiguous = s.parseCaptureTask(r.Context(), text, localNow)
	}

	enabled, err := s.store.ModuleEnabled(r.Context(), module)
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, captureParseResponse{
		Raw:           text,
		Module:        module,
		Fields:        fields,
		Missing:       ensureStringSlice(missing),
		Ambiguous:     ensureAmbiguities(ambiguous),
		ModuleEnabled: enabled,
	})
	return nil
}

func (s *Server) parseCaptureTask(ctx context.Context, text string, localNow time.Time) (captureTaskFields, []string, []captureAmbiguity) {
	fields := captureTaskFields{}
	missing := []string{}
	ambiguous := []captureAmbiguity{}

	priorityValues := []string{}
	text = reCapturePriority.ReplaceAllStringFunc(text, func(match string) string {
		value, ok := capturePriorityAlias(strings.TrimPrefix(match, "!"))
		if !ok {
			return match
		}
		priorityValues = append(priorityValues, value)
		return " "
	})
	priorityValues = uniqueStrings(priorityValues)
	if len(priorityValues) > 0 {
		value := priorityValues[0]
		fields.Priority = &value
		if len(priorityValues) > 1 {
			options := make([]captureOption, 0, len(priorityValues))
			for _, item := range priorityValues {
				options = append(options, captureOption{Value: item, Label: capturePriorityLabel(item)})
			}
			ambiguous = append(ambiguous, captureAmbiguity{Field: "priority", Options: options})
		}
	}

	projectNames := []string{}
	text = reCaptureProject.ReplaceAllStringFunc(text, func(match string) string {
		groups := reCaptureProject.FindStringSubmatch(match)
		name := ""
		for i := 1; i < len(groups); i++ {
			if groups[i] != "" {
				name = groups[i]
				break
			}
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return match
		}
		projectNames = append(projectNames, name)
		return " "
	})
	projectNames = uniqueStrings(projectNames)
	if len(projectNames) > 0 {
		value := projectNames[0]
		fields.ProjectName = &value
		if len(projectNames) > 1 {
			options := make([]captureOption, 0, len(projectNames))
			for _, item := range projectNames {
				options = append(options, captureOption{Value: item, Label: item})
			}
			ambiguous = append(ambiguous, captureAmbiguity{Field: "projectName", Options: options})
		} else {
			matches, err := s.store.FindProjectsByName(ctx, value)
			if err == nil && len(matches) > 1 {
				options := make([]captureOption, 0, len(matches))
				for _, item := range matches {
					options = append(options, captureOption{Value: item.WorkspaceID, Label: item.WorkspaceName})
				}
				ambiguous = append(ambiguous, captureAmbiguity{Field: "projectName", Options: options})
			}
		}
	}

	tokens := strings.Fields(text)
	index := 0
	var dueDate, dueTime string
	if index < len(tokens) {
		if value, ok := captureDateToken(tokens[index], localNow); ok {
			dueDate = value
			index++
		}
	}
	if index < len(tokens) {
		if value, ok := captureTimeToken(tokens[index]); ok {
			dueTime = value
			index++
		}
	}
	if dueDate == "" && dueTime != "" {
		dueDate = localNow.Format("2006-01-02")
	}
	if dueDate != "" {
		fields.DueDate = &dueDate
	}
	if dueTime != "" {
		fields.DueTime = &dueTime
	}

	fields.Title = strings.TrimSpace(strings.Join(tokens[index:], " "))
	if fields.Title == "" {
		missing = append(missing, "title")
	}
	return fields, missing, ambiguous
}

func (s *Server) parseCaptureFinance(entryType, rest string) (captureFinanceFields, []string, []captureAmbiguity) {
	fields := captureFinanceFields{Type: entryType}
	missing := []string{}
	ambiguous := []captureAmbiguity{}

	tokens := strings.Fields(rest)
	categories := []string{}
	remaining := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if token == "分类:" || token == "分类：" {
			if i+1 < len(tokens) {
				categories = append(categories, tokens[i+1])
				i++
			}
			continue
		}
		if match := reCaptureCategory.FindStringSubmatch(token); match != nil {
			if name := strings.TrimSpace(match[1]); name != "" {
				categories = append(categories, name)
				continue
			}
		}
		remaining = append(remaining, token)
	}

	if len(remaining) > 0 {
		if cents, ok := captureParseAmount(remaining[0]); ok {
			fields.AmountCents = &cents
			remaining = remaining[1:]
		}
	}
	if fields.AmountCents == nil {
		missing = append(missing, "amountCents")
	}

	categories = uniqueStrings(categories)
	if len(categories) > 0 {
		value := categories[0]
		fields.Category = &value
		if len(categories) > 1 {
			options := make([]captureOption, 0, len(categories))
			for _, item := range categories {
				options = append(options, captureOption{Value: item, Label: item})
			}
			ambiguous = append(ambiguous, captureAmbiguity{Field: "category", Options: options})
		}
	}

	fields.Content = strings.TrimSpace(strings.Join(remaining, " "))
	if fields.Content == "" {
		missing = append(missing, "content")
	}
	return fields, missing, ambiguous
}

func parseCaptureMeal(rest string) (captureHealthFields, []string, []captureAmbiguity) {
	fields := captureHealthFields{Kind: "meal"}
	missing := []string{}
	ambiguous := []captureAmbiguity{}

	tokens := strings.Fields(rest)
	consumed := 0
	mealTypes := []string{}
	if len(tokens) > 0 {
		if value, ok := captureMealType(tokens[0]); ok {
			mealTypes = append(mealTypes, value)
			consumed = 1
		}
	}
	for _, token := range tokens[consumed:] {
		if value, ok := captureMealType(token); ok {
			mealTypes = append(mealTypes, value)
		}
	}
	mealTypes = uniqueStrings(mealTypes)
	if len(mealTypes) > 0 {
		value := mealTypes[0]
		fields.MealType = &value
		if len(mealTypes) > 1 {
			options := make([]captureOption, 0, len(mealTypes))
			for _, item := range mealTypes {
				options = append(options, captureOption{Value: item, Label: item})
			}
			ambiguous = append(ambiguous, captureAmbiguity{Field: "mealType", Options: options})
		}
	} else {
		missing = append(missing, "mealType")
	}

	content := strings.TrimSpace(strings.Join(tokens[consumed:], " "))
	if content == "" {
		missing = append(missing, "content")
	} else {
		fields.Content = &content
	}
	return fields, missing, ambiguous
}

func parseCaptureWorkout(rest string) (captureHealthFields, []string, []captureAmbiguity) {
	fields := captureHealthFields{Kind: "workout"}
	missing := []string{}
	ambiguous := []captureAmbiguity{}

	tokens := strings.Fields(rest)
	if len(tokens) > 0 && (tokens[len(tokens)-1] == "分钟" || tokens[len(tokens)-1] == "分") {
		tokens = tokens[:len(tokens)-1]
	}
	durations := []int64{}
	durationIndex := -1
	for i, token := range tokens {
		raw := strings.TrimSuffix(strings.TrimSuffix(token, "分钟"), "分")
		if !reInteger.MatchString(raw) {
			continue
		}
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			continue
		}
		durations = append(durations, value)
		durationIndex = i
	}
	if durationIndex >= 0 {
		value := durations[len(durations)-1]
		fields.DurationMinutes = &value
		tokens = append(tokens[:durationIndex], tokens[durationIndex+1:]...)
		if len(uniqueInt64(durations)) > 1 {
			options := make([]captureOption, 0, len(durations))
			for _, item := range uniqueInt64(durations) {
				text := strconv.FormatInt(item, 10)
				options = append(options, captureOption{Value: text, Label: text + " 分钟"})
			}
			ambiguous = append(ambiguous, captureAmbiguity{Field: "durationMinutes", Options: options})
		}
	} else {
		missing = append(missing, "durationMinutes")
	}

	content := strings.TrimSpace(strings.Join(tokens, " "))
	if content == "" {
		missing = append(missing, "content")
	} else {
		fields.Content = &content
	}
	return fields, missing, ambiguous
}

func parseCaptureWeight(rest string) (captureHealthFields, []string, []captureAmbiguity) {
	fields := captureHealthFields{Kind: "weight"}
	missing := []string{}
	tokens := strings.Fields(rest)
	if len(tokens) > 0 {
		raw := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(tokens[0], "kg"), "公斤"), "KG")
		if reAmount.MatchString(raw) {
			if value, err := strconv.ParseFloat(raw, 64); err == nil {
				weight := int64(math.Round(value * 10))
				if weight >= 1 && weight <= 5000 {
					fields.WeightX10 = &weight
				}
			}
		}
	}
	if fields.WeightX10 == nil {
		missing = append(missing, "weightX10")
	}
	return fields, missing, []captureAmbiguity{}
}

func (s *Server) handleCaptureCommit(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	var request captureCommitRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	switch request.Module {
	case "tasks", "finance", "health":
	default:
		return validationError("module", "module must be tasks, finance or health")
	}
	enabled, err := s.store.ModuleEnabled(r.Context(), request.Module)
	if err != nil {
		return s.internal(err)
	}
	if !enabled {
		return moduleDisabled(request.Module)
	}
	switch request.Module {
	case "tasks":
		return s.commitCaptureTask(w, r, request.Fields)
	case "finance":
		return s.commitCaptureFinance(w, r, request.Fields)
	default:
		return s.commitCaptureHealth(w, r, request.Fields)
	}
}

func (s *Server) commitCaptureTask(w http.ResponseWriter, r *http.Request, raw json.RawMessage) error {
	var fields captureTaskFields
	if err := json.Unmarshal(raw, &fields); err != nil {
		return validationError("fields", "fields is malformed")
	}
	title, apiErr := normalizeTitle(fields.Title)
	if apiErr != nil {
		return apiErr
	}
	if apiErr := validateOptionalDate(fields.DueDate, "dueDate"); apiErr != nil {
		return apiErr
	}
	if apiErr := validateOptionalTime(fields.DueTime, "dueTime"); apiErr != nil {
		return apiErr
	}
	if fields.DueTime != nil && fields.DueDate == nil {
		return validationError("dueTime", "dueTime requires dueDate")
	}
	priority := "none"
	if fields.Priority != nil {
		normalized, apiErr := normalizePriority(*fields.Priority)
		if apiErr != nil {
			return apiErr
		}
		priority = normalized
	}
	projectID, apiErr := s.resolveCaptureProject(r.Context(), fields.ProjectID, fields.WorkspaceID, fields.ProjectName)
	if apiErr != nil {
		return apiErr
	}
	task, err := s.store.CreateTask(r.Context(), store.NewTask{
		ProjectID:      projectID,
		Title:          title,
		DueDate:        fields.DueDate,
		DueTime:        fields.DueTime,
		Priority:       priority,
		RecurrenceRule: "none",
		Source:         "web",
	}, s.now())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, map[string]any{
		"entityType": "task", "entityId": task.ID, "entity": task,
	})
	return nil
}

func (s *Server) commitCaptureFinance(w http.ResponseWriter, r *http.Request, raw json.RawMessage) error {
	var fields captureFinanceFields
	if err := json.Unmarshal(raw, &fields); err != nil {
		return validationError("fields", "fields is malformed")
	}
	if fields.Type != "income" && fields.Type != "expense" {
		return validationError("type", "type must be income or expense")
	}
	if fields.AmountCents == nil {
		return validationError("amountCents", "amountCents is required")
	}
	content, apiErr := normalizeLedgerContent(fields.Content)
	if apiErr != nil {
		return apiErr
	}
	category, apiErr := normalizeCategory(fields.Category)
	if apiErr != nil {
		return apiErr
	}
	occurredAt := formatTime(s.now())
	if fields.OccurredAt != nil {
		normalized, apiErr := normalizeDateTime(*fields.OccurredAt, "occurredAt", s.now())
		if apiErr != nil {
			return apiErr
		}
		occurredAt = normalized
	}
	entry, err := s.store.CreateLedger(r.Context(), store.LedgerInput{
		Type:        fields.Type,
		AmountCents: *fields.AmountCents,
		Content:     content,
		Category:    category,
		OccurredAt:  occurredAt,
		Source:      "web",
	}, s.now())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, map[string]any{
		"entityType": "ledgerEntry", "entityId": entry.ID, "entity": entry,
	})
	return nil
}

func (s *Server) commitCaptureHealth(w http.ResponseWriter, r *http.Request, raw json.RawMessage) error {
	var fields captureHealthFields
	if err := json.Unmarshal(raw, &fields); err != nil {
		return validationError("fields", "fields is malformed")
	}
	recordedAt := formatTime(s.now())
	if fields.RecordedAt != nil {
		normalized, apiErr := normalizeDateTime(*fields.RecordedAt, "recordedAt", s.now())
		if apiErr != nil {
			return apiErr
		}
		recordedAt = normalized
	}

	switch fields.Kind {
	case "meal":
		if fields.MealType == nil {
			return validationError("mealType", "mealType is required")
		}
		mealType, apiErr := normalizeMealType(*fields.MealType)
		if apiErr != nil {
			return apiErr
		}
		if fields.Content == nil {
			return validationError("content", "content is required")
		}
		content, apiErr := normalizeHealthContent(*fields.Content)
		if apiErr != nil {
			return apiErr
		}
		meal, err := s.store.CreateMeal(r.Context(), mealType, content, recordedAt, nil, "web", nil, nil, s.now())
		if err != nil {
			return s.internal(err)
		}
		writeJSON(w, s.logger, http.StatusCreated, map[string]any{
			"entityType": "mealRecord", "entityId": meal.ID, "entity": meal,
		})
		return nil
	case "workout":
		if fields.Content == nil {
			return validationError("content", "content is required")
		}
		workoutType, apiErr := normalizeWorkoutType(*fields.Content)
		if apiErr != nil {
			return apiErr
		}
		if fields.DurationMinutes == nil {
			return validationError("durationMinutes", "durationMinutes is required")
		}
		workout, err := s.store.CreateWorkout(r.Context(), workoutType, *fields.DurationMinutes, recordedAt, nil, "web", nil, nil, s.now())
		if err != nil {
			return s.internal(err)
		}
		writeJSON(w, s.logger, http.StatusCreated, map[string]any{
			"entityType": "workoutRecord", "entityId": workout.ID, "entity": workout,
		})
		return nil
	case "weight":
		if fields.WeightX10 == nil {
			return validationError("weightX10", "weightX10 is required")
		}
		weight, err := s.store.CreateWeight(r.Context(), *fields.WeightX10, recordedAt, "web", nil, nil, s.now())
		if err != nil {
			return s.internal(err)
		}
		writeJSON(w, s.logger, http.StatusCreated, map[string]any{
			"entityType": "weightRecord", "entityId": weight.ID, "entity": weight,
		})
		return nil
	default:
		return validationError("kind", "kind must be meal, workout or weight")
	}
}

// resolveCaptureProject 按 projectId → workspaceId+projectName → 全局唯一 projectName 解析。
func (s *Server) resolveCaptureProject(ctx context.Context, projectID, workspaceID, projectName *string) (*string, *apiError) {
	if projectID != nil && strings.TrimSpace(*projectID) != "" {
		project, err := s.store.GetProject(ctx, strings.TrimSpace(*projectID))
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrGone) {
			return nil, validationError("projectId", "projectId does not reference an active project")
		}
		if err != nil {
			return nil, s.internal(err)
		}
		if project.DeletedAt != nil {
			return nil, validationError("projectId", "projectId references a deleted project")
		}
		if workspaceID != nil && strings.TrimSpace(*workspaceID) != "" && project.WorkspaceID != strings.TrimSpace(*workspaceID) {
			return nil, validationError("projectId", "projectId does not belong to workspaceId")
		}
		if _, err := s.store.GetWorkspace(ctx, project.WorkspaceID); err != nil {
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrGone) {
				return nil, validationError("projectId", "projectId references a deleted workspace")
			}
			return nil, s.internal(err)
		}
		id := project.ID
		return &id, nil
	}

	name := ""
	if projectName != nil {
		name = strings.TrimSpace(*projectName)
	}
	workspace := ""
	if workspaceID != nil {
		workspace = strings.TrimSpace(*workspaceID)
	}
	if name == "" {
		if workspace != "" {
			return nil, validationError("projectId", "projectName is required when workspaceId is provided")
		}
		return nil, nil
	}

	matches, err := s.store.FindProjectsByName(ctx, name)
	if err != nil {
		return nil, s.internal(err)
	}
	if workspace != "" {
		filtered := make([]store.ProjectMatch, 0, 1)
		for _, item := range matches {
			if item.WorkspaceID == workspace {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) != 1 {
			return nil, validationError("projectId", "projectId does not match an active project in workspaceId")
		}
		id := filtered[0].ProjectID
		return &id, nil
	}
	if len(matches) == 0 {
		return nil, validationError("projectId", "projectName does not match any active project")
	}
	if len(matches) > 1 {
		return nil, validationError("projectName", "projectName matches multiple projects; provide projectId")
	}
	id := matches[0].ProjectID
	return &id, nil
}

func capturePriorityAlias(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "高", "high", "h":
		return "high", true
	case "中", "medium", "m":
		return "medium", true
	case "低", "low", "l":
		return "low", true
	case "无", "none":
		return "none", true
	default:
		return "", false
	}
}

func capturePriorityLabel(value string) string {
	switch value {
	case "high":
		return "高"
	case "medium":
		return "中"
	case "low":
		return "低"
	default:
		return "无"
	}
}

func captureMealType(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "早餐", "早饭", "早点", "breakfast":
		return "breakfast", true
	case "午餐", "午饭", "中饭", "lunch":
		return "lunch", true
	case "晚餐", "晚饭", "dinner":
		return "dinner", true
	case "加餐", "零食", "夜宵", "snack":
		return "snack", true
	default:
		return "", false
	}
}

func captureDateToken(token string, localNow time.Time) (string, bool) {
	switch token {
	case "今天":
		return localNow.Format("2006-01-02"), true
	case "明天":
		return localNow.AddDate(0, 0, 1).Format("2006-01-02"), true
	case "后天":
		return localNow.AddDate(0, 0, 2).Format("2006-01-02"), true
	case "大后天":
		return localNow.AddDate(0, 0, 3).Format("2006-01-02"), true
	}
	if reISODate.MatchString(token) {
		if _, err := time.Parse("2006-01-02", token); err == nil {
			return token, true
		}
		return "", false
	}
	if match := reMonthDay.FindStringSubmatch(token); match != nil {
		return captureBuildDate(localNow.Year(), match[1], match[2])
	}
	if match := reShortDate.FindStringSubmatch(token); match != nil {
		return captureBuildDate(localNow.Year(), match[1], match[2])
	}
	if match := reWeekday.FindStringSubmatch(token); match != nil {
		offset := map[string]int{"日": 0, "天": 0, "一": 1, "二": 2, "三": 3, "四": 4, "五": 5, "六": 6}[match[1]]
		diff := (offset - int(localNow.Weekday()) + 7) % 7
		return localNow.AddDate(0, 0, diff).Format("2006-01-02"), true
	}
	return "", false
}

func captureBuildDate(year int, monthRaw, dayRaw string) (string, bool) {
	month, err := strconv.Atoi(monthRaw)
	if err != nil {
		return "", false
	}
	day, err := strconv.Atoi(dayRaw)
	if err != nil {
		return "", false
	}
	value := fmt.Sprintf("%04d-%02d-%02d", year, month, day)
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return "", false
	}
	return value, true
}

func captureTimeToken(token string) (string, bool) {
	if match := reClock.FindStringSubmatch(token); match != nil {
		hour, _ := strconv.Atoi(match[1])
		minute, _ := strconv.Atoi(match[2])
		return fmt.Sprintf("%02d:%02d", hour, minute), true
	}
	if match := reClockCN.FindStringSubmatch(token); match != nil {
		hour, _ := strconv.Atoi(match[1])
		minute := 0
		if match[2] != "" {
			minute, _ = strconv.Atoi(match[2])
		}
		if minute > 59 {
			return "", false
		}
		return fmt.Sprintf("%02d:%02d", hour, minute), true
	}
	return "", false
}

func captureParseAmount(raw string) (int64, bool) {
	value := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(raw, "元"), "块"), "圆")
	if !reAmount.MatchString(value) {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, false
	}
	cents := int64(math.Round(parsed * 100))
	if cents < 1 || cents > 99999999999 {
		return 0, false
	}
	return cents, true
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, item := range values {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		result = append(result, item)
	}
	return result
}

func uniqueInt64(values []int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	result := make([]int64, 0, len(values))
	for _, item := range values {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		result = append(result, item)
	}
	return result
}

func ensureStringSlice(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func ensureAmbiguities(values []captureAmbiguity) []captureAmbiguity {
	if values == nil {
		return []captureAmbiguity{}
	}
	return values
}
