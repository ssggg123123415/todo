// Package capture 实现 Windows 客户的离线简化解析（AC-FR04-07）。
// 在线解析由服务端 /capture/parse 负责；本地只处理完整且无歧义的捕获，
// 其余保留为草稿，不写入待同步队列。
package capture

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxTextRunes 对应 openapi /capture/parse 的 text.maxLength。
	MaxTextRunes = 2000
	// MaxTitleRunes 对应 TaskCreate.title.maxLength。
	MaxTitleRunes = 200
)

var (
	// ErrTextTooLong 表示捕获文本超过 2000 码点。
	ErrTextTooLong = errors.New("捕获文本不能超过 2000 字")
	// ErrTitleTooLong 表示解析出的任务标题超过 200 码点。
	ErrTitleTooLong = errors.New("任务标题不能超过 200 字")
	// ErrInvalidFields 表示确认表单显式回传的任务字段不合法（GAP-01 W2）。
	ErrInvalidFields = errors.New("任务字段不合法")
)

var (
	priorityPattern = regexp.MustCompile(`!([^\s!，,。；;、]+)`)
	projectPattern  = regexp.MustCompile(`#([^\s#，,。；;、]+)`)
	timePattern     = regexp.MustCompile(`\b([01]?[0-9]|2[0-3]):([0-5][0-9])\b`)
	relativePattern = regexp.MustCompile(`(大后天|后天|明天|今天)`)
	absolutePattern = regexp.MustCompile(`([0-9]{1,2})月([0-9]{1,2})日`)
)

// AmbiguousOption 对应 CaptureTaskParseResult.ambiguous[].options[]。
type AmbiguousOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Ambiguous 对应 CaptureTaskParseResult.ambiguous[]。
type Ambiguous struct {
	Field   string            `json:"field"`
	Options []AmbiguousOption `json:"options"`
}

// TaskFields 对应 CaptureTaskFields；projectId/workspaceId 为 CR-007 新增字段。
type TaskFields struct {
	Title       string  `json:"title"`
	DueDate     *string `json:"dueDate"`
	DueTime     *string `json:"dueTime"`
	Priority    *string `json:"priority"`
	ProjectName *string `json:"projectName"`
	ProjectID   *string `json:"projectId"`
	WorkspaceID *string `json:"workspaceId"`
}

// Selection 是用户消歧选择；用于把歧义项目名定位到具体工作区/项目。
type Selection struct {
	ProjectID   string
	WorkspaceID string
}

// CommitOptions 是 capture.commit 的可选扩展参数（GAP-01）：
// Fields 非空表示直接采用用户在确认表单里改过的字段，不再重解析文本；
// ClientOperationID 非空时用作队列行的 client_operation_id，用于重试幂等。
type CommitOptions struct {
	Selection
	Fields            *TaskFields
	ClientOperationID string
}

// FinanceFields 对应 CaptureFinanceFields。
type FinanceFields struct {
	Type        string  `json:"type"`
	AmountCents *int64  `json:"amountCents"`
	Content     string  `json:"content"`
	Category    *string `json:"category"`
	OccurredAt  *string `json:"occurredAt"`
}

// HealthFields 对应 CaptureHealthFields。
type HealthFields struct {
	Kind            string  `json:"kind"`
	MealType        *string `json:"mealType"`
	Content         *string `json:"content"`
	DurationMinutes *int    `json:"durationMinutes"`
	WeightX10       *int    `json:"weightX10"`
	RecordedAt      *string `json:"recordedAt"`
}

// Result 是本地简化解析结果，字段与 ParserOutput 对齐并附加本地判定字段。
type Result struct {
	Raw           string      `json:"raw"`
	Module        string      `json:"module"`
	Fields        any         `json:"fields"`
	Missing       []string    `json:"missing"`
	Ambiguous     []Ambiguous `json:"ambiguous"`
	ModuleEnabled bool        `json:"moduleEnabled"`
	// Complete 表示完整且无歧义，可以写入离线队列（AC-FR04-07）。
	Complete bool `json:"complete"`
	// Source 固定为 local/server，便于 Web 区分在线/离线解析。
	Source string `json:"source"`
	// PendingConfirmation 表示离线本地简化解析，结果需标注“待确认”。
	PendingConfirmation bool `json:"pendingConfirmation,omitempty"`
	// Unresolved 列出需要联网确认的字段（如项目名），非契约字段。
	Unresolved []string `json:"unresolved,omitempty"`
	// Note 是本地简化解析的说明文案键，非契约字段。
	Note string `json:"note,omitempty"`
}

// TaskCreatePayload 是 SyncOperation.payload 中的 TaskCreate。
// CR-007 起 create 必须显式带 status=active。
type TaskCreatePayload struct {
	Title     string  `json:"title"`
	DueDate   *string `json:"dueDate,omitempty"`
	DueTime   *string `json:"dueTime,omitempty"`
	Priority  string  `json:"priority"`
	ProjectID *string `json:"projectId,omitempty"`
	Status    string  `json:"status"`
}

// TaskUpdatePayload 是全量替换的 TaskUpdate（CR-007 增加 status/completedAt）。
type TaskUpdatePayload struct {
	Title           string  `json:"title"`
	DueDate         *string `json:"dueDate"`
	DueTime         *string `json:"dueTime"`
	Priority        string  `json:"priority"`
	ProjectID       *string `json:"projectId"`
	Notes           *string `json:"notes"`
	RecurrenceRule  string  `json:"recurrenceRule"`
	RecurrenceUntil *string `json:"recurrenceUntil"`
	SeriesID        *string `json:"seriesId"`
	Status          string  `json:"status"`
	CompletedAt     *string `json:"completedAt"`
}

// Parse 解析捕获文本。now 与 loc 决定相对日期的口径。
func Parse(raw string, now time.Time, loc *time.Location) (Result, error) {
	if loc == nil {
		loc = time.Local
	}
	raw = strings.TrimSpace(raw)
	result := Result{
		Raw:           raw,
		Module:        "tasks",
		ModuleEnabled: true,
		Source:        "local",
		Missing:       []string{},
		Ambiguous:     []Ambiguous{},
	}
	if utf8.RuneCountInString(raw) > MaxTextRunes {
		return result, ErrTextTooLong
	}

	module, body := detectModule(raw)
	result.Module = module
	switch module {
	case "finance":
		return parseFinance(result, body)
	case "health":
		return parseHealth(result, body)
	default:
		return parseTask(result, body, now.In(loc))
	}
}

func detectModule(raw string) (string, string) {
	value := strings.TrimSpace(raw)
	prefixes := []struct {
		prefix string
		module string
	}{
		{"支出", "finance"},
		{"收入", "finance"},
		{"饮食", "health"},
		{"训练", "health"},
		{"体重", "health"},
	}
	for _, candidate := range prefixes {
		if strings.HasPrefix(value, candidate.prefix) {
			body := strings.TrimSpace(strings.TrimLeft(value[len(candidate.prefix):], "：:，, "))
			return candidate.module, body
		}
	}
	return "tasks", value
}

func parseFinance(result Result, body string) (Result, error) {
	fields := FinanceFields{Type: "expense"}
	if strings.HasPrefix(strings.TrimSpace(result.Raw), "收入") {
		fields.Type = "income"
	}
	fields.Content = strings.TrimSpace(body)
	result.Fields = fields
	result.Missing = []string{"amountCents"}
	if fields.Content == "" {
		result.Missing = append(result.Missing, "content")
	}
	result.Complete = false
	result.Note = "capture.local.finance_preview_only"
	return result, nil
}

func parseHealth(result Result, body string) (Result, error) {
	kind := "meal"
	raw := strings.TrimSpace(result.Raw)
	switch {
	case strings.HasPrefix(raw, "训练"):
		kind = "workout"
	case strings.HasPrefix(raw, "体重"):
		kind = "weight"
	}
	content := strings.TrimSpace(body)
	fields := HealthFields{Kind: kind}
	if content != "" {
		fields.Content = &content
	} else {
		result.Missing = append(result.Missing, "content")
	}
	switch kind {
	case "workout":
		result.Missing = append(result.Missing, "durationMinutes")
	case "weight":
		result.Missing = append(result.Missing, "weightX10")
	default:
		result.Missing = append(result.Missing, "mealType")
	}
	result.Fields = fields
	result.Complete = false
	result.Note = "capture.local.health_preview_only"
	return result, nil
}

type span struct {
	start int
	end   int
}

func parseTask(result Result, body string, now time.Time) (Result, error) {
	var spans []span
	remove := func(start, end int) { spans = append(spans, span{start, end}) }

	priorityValues := []string{}
	for _, match := range priorityPattern.FindAllStringSubmatchIndex(body, -1) {
		value := strings.TrimSpace(body[match[2]:match[3]])
		if mapped, ok := mapPriority(value); ok {
			priorityValues = append(priorityValues, mapped)
			remove(match[0], match[1])
		}
	}

	projectValues := []string{}
	for _, match := range projectPattern.FindAllStringSubmatchIndex(body, -1) {
		value := strings.TrimSpace(body[match[2]:match[3]])
		if value != "" {
			projectValues = append(projectValues, value)
			remove(match[0], match[1])
		}
	}

	timeValues := []string{}
	for _, match := range timePattern.FindAllStringSubmatchIndex(body, -1) {
		hour := body[match[2]:match[3]]
		minute := body[match[4]:match[5]]
		timeValues = append(timeValues, padHour(hour)+":"+minute)
		remove(match[0], match[1])
	}

	dateValues := []string{}
	for _, match := range relativePattern.FindAllStringSubmatchIndex(body, -1) {
		token := body[match[2]:match[3]]
		dateValues = append(dateValues, relativeDate(now, token))
		remove(match[0], match[1])
	}
	for _, match := range absolutePattern.FindAllStringSubmatchIndex(body, -1) {
		month := body[match[2]:match[3]]
		day := body[match[4]:match[5]]
		if date, ok := absoluteDate(now, month, day); ok {
			dateValues = append(dateValues, date)
			remove(match[0], match[1])
		}
	}

	fields := TaskFields{Title: cleanTitle(body, spans)}
	if fields.Title == "" {
		result.Missing = append(result.Missing, "title")
	}
	if utf8.RuneCountInString(fields.Title) > MaxTitleRunes {
		return result, ErrTitleTooLong
	}

	uniquePriorities := uniqueValues(priorityValues)
	switch len(uniquePriorities) {
	case 0:
	case 1:
		fields.Priority = stringPtr(uniquePriorities[0])
	default:
		result.Ambiguous = append(result.Ambiguous, Ambiguous{
			Field:   "priority",
			Options: optionsFrom(priorityValues, priorityLabel),
		})
	}

	if count := len(uniqueValues(projectValues)); count > 1 {
		result.Ambiguous = append(result.Ambiguous, Ambiguous{
			Field:   "projectName",
			Options: optionsFrom(projectValues, func(value string) string { return value }),
		})
	} else if count == 1 {
		fields.ProjectName = stringPtr(projectValues[0])
		// 离线无法确认项目在工作区中的唯一性，必须联网确认后才能入队。
		result.Unresolved = append(result.Unresolved, "projectName")
	}

	if count := len(uniqueValues(dateValues)); count > 1 {
		result.Ambiguous = append(result.Ambiguous, Ambiguous{
			Field:   "dueDate",
			Options: optionsFrom(dateValues, func(value string) string { return value }),
		})
	}

	if count := len(uniqueValues(timeValues)); count > 1 {
		result.Ambiguous = append(result.Ambiguous, Ambiguous{
			Field:   "dueTime",
			Options: optionsFrom(timeValues, func(value string) string { return value }),
		})
	}

	uniqueDates := uniqueValues(dateValues)
	uniqueTimes := uniqueValues(timeValues)
	switch {
	case len(uniqueDates) == 1 && len(uniqueTimes) == 1:
		fields.DueDate = stringPtr(uniqueDates[0])
		fields.DueTime = stringPtr(uniqueTimes[0])
	case len(uniqueDates) == 1:
		fields.DueDate = stringPtr(uniqueDates[0])
	case len(uniqueTimes) == 1:
		// 只有时间没有日期：属于歧义，保留草稿等待确认。
		result.Ambiguous = append(result.Ambiguous, Ambiguous{
			Field: "dueDate",
			Options: []AmbiguousOption{
				{Value: now.Format("2006-01-02"), Label: "今天 " + uniqueTimes[0]},
				{Value: now.AddDate(0, 0, 1).Format("2006-01-02"), Label: "明天 " + uniqueTimes[0]},
			},
		})
	}

	result.Fields = fields
	result.Complete = len(result.Missing) == 0 && len(result.Ambiguous) == 0 && len(result.Unresolved) == 0
	if !result.Complete {
		result.Note = "capture.local.draft_only"
	}
	return result, nil
}

// TaskPayload 从完整解析结果构造 TaskCreate payload；仅 Complete 时可用。
func (r Result) TaskPayload() (TaskCreatePayload, bool) {
	if r.Module != "tasks" || !r.Complete {
		return TaskCreatePayload{}, false
	}
	fields, ok := r.Fields.(TaskFields)
	if !ok {
		return TaskCreatePayload{}, false
	}
	payload, err := BuildTaskPayload(fields)
	if err != nil {
		return TaskCreatePayload{}, false
	}
	return payload, true
}

// BuildTaskPayload 由显式字段构造 TaskCreate payload，并做入队前校验（GAP-01 W2）。
// 校验失败返回包装 ErrInvalidFields 或 ErrTitleTooLong 的错误，调用方不得写队列。
func BuildTaskPayload(fields TaskFields) (TaskCreatePayload, error) {
	title := strings.TrimSpace(fields.Title)
	if title == "" {
		return TaskCreatePayload{}, fmt.Errorf("%w：标题不能为空", ErrInvalidFields)
	}
	if utf8.RuneCountInString(title) > MaxTitleRunes {
		return TaskCreatePayload{}, ErrTitleTooLong
	}

	priority := "none"
	if fields.Priority != nil && strings.TrimSpace(*fields.Priority) != "" {
		priority = strings.ToLower(strings.TrimSpace(*fields.Priority))
		switch priority {
		case "none", "low", "medium", "high":
		default:
			return TaskCreatePayload{}, fmt.Errorf("%w：优先级必须是 none/low/medium/high", ErrInvalidFields)
		}
	}

	dueDate, err := optionalDate(fields.DueDate)
	if err != nil {
		return TaskCreatePayload{}, err
	}
	dueTime, err := optionalClock(fields.DueTime)
	if err != nil {
		return TaskCreatePayload{}, err
	}

	return TaskCreatePayload{
		Title:     title,
		DueDate:   dueDate,
		DueTime:   dueTime,
		Priority:  priority,
		ProjectID: optionalTrimmed(fields.ProjectID),
		Status:    "active",
	}, nil
}

// optionalDate 校验 YYYY-MM-DD；空值表示不设置。
func optionalDate(value *string) (*string, error) {
	trimmed := optionalTrimmed(value)
	if trimmed == nil {
		return nil, nil
	}
	parsed, err := time.Parse("2006-01-02", *trimmed)
	if err != nil || parsed.Format("2006-01-02") != *trimmed {
		return nil, fmt.Errorf("%w：截止日期必须是 YYYY-MM-DD", ErrInvalidFields)
	}
	return trimmed, nil
}

// optionalClock 校验 HH:MM；空值表示不设置。
func optionalClock(value *string) (*string, error) {
	trimmed := optionalTrimmed(value)
	if trimmed == nil {
		return nil, nil
	}
	parsed, err := time.Parse("15:04", *trimmed)
	if err != nil || parsed.Format("15:04") != *trimmed {
		return nil, fmt.Errorf("%w：截止时间必须是 HH:MM", ErrInvalidFields)
	}
	return trimmed, nil
}

func optionalTrimmed(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// NewUUID 生成 RFC 4122 v4 UUID，用作 clientOperationId。
func NewUUID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("生成操作标识失败：%w", err)
	}
	buffer[6] = (buffer[6] & 0x0f) | 0x40
	buffer[8] = (buffer[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(buffer)
	return encoded[0:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:32], nil
}

// NewTempID 生成 create 操作的临时标识。
// 必须保持 tmp_ + 带连字符 UUIDv4，与服务端 D-4 §三 的正则一致。
func NewTempID() (string, error) {
	value, err := NewUUID()
	if err != nil {
		return "", err
	}
	return "tmp_" + value, nil
}

// NewBatchID 生成离线提交批次标识。
func NewBatchID() (string, error) {
	value, err := NewUUID()
	if err != nil {
		return "", err
	}
	return "batch_" + strings.ReplaceAll(value, "-", ""), nil
}

func mapPriority(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "高", "high", "1", "h":
		return "high", true
	case "中", "medium", "2", "m":
		return "medium", true
	case "低", "low", "3", "l":
		return "low", true
	case "无", "none", "0", "n":
		return "none", true
	default:
		return "", false
	}
}

func priorityLabel(value string) string {
	switch value {
	case "high":
		return "高"
	case "medium":
		return "中"
	case "low":
		return "低"
	case "none":
		return "无"
	default:
		return value
	}
}

func relativeDate(now time.Time, token string) string {
	switch token {
	case "今天":
		return now.Format("2006-01-02")
	case "明天":
		return now.AddDate(0, 0, 1).Format("2006-01-02")
	case "后天":
		return now.AddDate(0, 0, 2).Format("2006-01-02")
	case "大后天":
		return now.AddDate(0, 0, 3).Format("2006-01-02")
	default:
		return now.Format("2006-01-02")
	}
}

func absoluteDate(now time.Time, month, day string) (string, bool) {
	var monthValue, dayValue int
	if _, err := fmt.Sscanf(month, "%d", &monthValue); err != nil {
		return "", false
	}
	if _, err := fmt.Sscanf(day, "%d", &dayValue); err != nil {
		return "", false
	}
	if monthValue < 1 || monthValue > 12 || dayValue < 1 || dayValue > 31 {
		return "", false
	}
	candidate := time.Date(now.Year(), time.Month(monthValue), dayValue, 0, 0, 0, 0, now.Location())
	if candidate.Day() != dayValue {
		return "", false
	}
	return candidate.Format("2006-01-02"), true
}

func cleanTitle(body string, spans []span) string {
	if len(spans) == 0 {
		return normalizeTitle(body)
	}
	sortSpans(spans)
	var builder strings.Builder
	position := 0
	for _, span := range spans {
		if span.start > position {
			builder.WriteString(body[position:span.start])
		}
		if span.end > position {
			position = span.end
		}
	}
	if position < len(body) {
		builder.WriteString(body[position:])
	}
	return normalizeTitle(builder.String())
}

func sortSpans(spans []span) {
	for i := 1; i < len(spans); i++ {
		for j := i; j > 0 && spans[j].start < spans[j-1].start; j-- {
			spans[j], spans[j-1] = spans[j-1], spans[j]
		}
	}
}

func normalizeTitle(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	return strings.Trim(value, " \t\r\n，,。;；、：:")
}

func uniqueValues(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func optionsFrom(values []string, label func(string) string) []AmbiguousOption {
	unique := uniqueValues(values)
	options := make([]AmbiguousOption, 0, len(unique))
	for _, value := range unique {
		options = append(options, AmbiguousOption{Value: value, Label: label(value)})
	}
	return options
}

func padHour(value string) string {
	if len(value) == 1 {
		return "0" + value
	}
	return value
}

func stringPtr(value string) *string { return &value }
