package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"todo/api/internal/store"
)

type optional[T any] struct {
	Set   bool
	Value T
}

func (o *optional[T]) UnmarshalJSON(data []byte) error {
	o.Set = true
	return json.Unmarshal(data, &o.Value)
}

func (s *Server) authorizeTaskDomain(r *http.Request) (store.Session, *apiError) {
	return s.authorizeModule(r, "tasks")
}

func (s *Server) authorizeModule(r *http.Request, module string) (store.Session, *apiError) {
	session, apiErr := s.authenticate(r)
	if apiErr != nil {
		return store.Session{}, apiErr
	}
	enabled, err := s.store.ModuleEnabled(r.Context(), module)
	if err != nil {
		return store.Session{}, s.internal(err)
	}
	if !enabled {
		return store.Session{}, moduleDisabled(module)
	}
	return session, nil
}

// validateDateParam 校验可选日期参数，返回空字符串表示未提供。
func validateDateParam(raw, field string) *apiError {
	if raw == "" {
		return nil
	}
	return validateDate(raw, field)
}

// normalizeDateTime 校验 RFC3339 时间并转为 UTC；拒绝晚于当前时间 5 分钟以上的值。
func normalizeDateTime(raw, field string, now time.Time) (string, *apiError) {
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return "", validationError(field, field+" must be an RFC3339 date-time")
	}
	if parsed.After(now.Add(5 * time.Minute)) {
		return "", validationError(field, field+" must not be later than 5 minutes in the future")
	}
	return parsed.UTC().Format(time.RFC3339), nil
}

// dayBounds 返回所有者时区某日的左闭右开 UTC 时间区间。
func dayBounds(date string, location *time.Location) (string, string, *apiError) {
	start, err := time.ParseInLocation("2006-01-02", date, location)
	if err != nil {
		return "", "", validationError("date", "date must be a valid date")
	}
	return formatTime(start), formatTime(start.AddDate(0, 0, 1)), nil
}

// rangeBounds 返回闭区间日期的左闭右开 UTC 时间区间。
func rangeBounds(from, to string, location *time.Location) (string, string, *apiError) {
	start, err := time.ParseInLocation("2006-01-02", from, location)
	if err != nil {
		return "", "", validationError("from", "from must be a valid date")
	}
	end, err := time.ParseInLocation("2006-01-02", to, location)
	if err != nil {
		return "", "", validationError("to", "to must be a valid date")
	}
	if end.Before(start) {
		return "", "", validationError("to", "to must not be earlier than from")
	}
	return formatTime(start), formatTime(end.AddDate(0, 0, 1)), nil
}

func parseLimit(raw string) (int, *apiError) {
	if raw == "" {
		return 20, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > 100 {
		return 0, validationError("limit", "limit must be between 1 and 100")
	}
	return limit, nil
}

func parseOffset(raw string) (int, *apiError) {
	if raw == "" {
		return 0, nil
	}
	return decodeCursor(raw)
}

func ownerClock(session store.Session) (time.Time, *time.Location, *apiError) {
	location, err := time.LoadLocation(session.OwnerTimezone)
	if err != nil {
		return time.Time{}, nil, &apiError{
			status:  http.StatusInternalServerError,
			code:    CodeInternal,
			message: "owner timezone is invalid",
		}
	}
	return time.Now().In(location), location, nil
}

func normalizeName(raw, field string) (string, *apiError) {
	name := strings.TrimSpace(raw)
	if length := utf8.RuneCountInString(name); length < 1 || length > 50 {
		return "", validationError(field, field+" must be 1-50 characters")
	}
	return name, nil
}

func normalizeTitle(raw string) (string, *apiError) {
	title := strings.TrimSpace(raw)
	if length := utf8.RuneCountInString(title); length < 1 || length > 200 {
		return "", validationError("title", "title must be 1-200 characters")
	}
	return title, nil
}

func validateDate(raw, field string) *apiError {
	if len(raw) != 10 {
		return validationError(field, field+" must be a date in YYYY-MM-DD")
	}
	parsed, err := time.Parse("2006-01-02", raw)
	if err != nil || parsed.Format("2006-01-02") != raw {
		return validationError(field, field+" must be a valid date")
	}
	return nil
}

func validateOptionalDate(value *string, field string) *apiError {
	if value == nil {
		return nil
	}
	return validateDate(*value, field)
}

func dayOfDate(date string) *int64 {
	parsed, err := time.Parse("2006-01-02", date)
	if err != nil {
		return nil
	}
	day := int64(parsed.Day())
	return &day
}

func dayChanged(left, right *string) bool {
	if left == nil || right == nil {
		return false
	}
	leftDay := dayOfDate(*left)
	rightDay := dayOfDate(*right)
	return leftDay != nil && rightDay != nil && *leftDay != *rightDay
}

func validateOptionalTime(value *string, field string) *apiError {
	if value == nil {
		return nil
	}
	if len(*value) != 5 {
		return validationError(field, field+" must be HH:MM")
	}
	parsed, err := time.Parse("15:04", *value)
	if err != nil || parsed.Format("15:04") != *value {
		return validationError(field, field+" must be HH:MM")
	}
	return nil
}

func normalizePriority(raw string) (string, *apiError) {
	if raw == "" {
		return "none", nil
	}
	switch raw {
	case "none", "low", "medium", "high":
		return raw, nil
	default:
		return "", validationError("priority", "priority must be none, low, medium or high")
	}
}

func normalizeRecurrence(raw string) (string, *apiError) {
	if raw == "" {
		return "none", nil
	}
	switch raw {
	case "none", "daily", "weekly", "monthly":
		return raw, nil
	default:
		return "", validationError("recurrenceRule", "recurrenceRule must be none, daily, weekly or monthly")
	}
}

func validateNotes(notes *string) *apiError {
	if notes == nil {
		return nil
	}
	if utf8.RuneCountInString(strings.TrimSpace(*notes)) > 10000 {
		return validationError("notes", "notes must not exceed 10000 characters")
	}
	return nil
}

func parseVersionQuery(r *http.Request) (int, *apiError) {
	raw := r.URL.Query().Get("version")
	if raw == "" {
		return 0, validationError("version", "version is required")
	}
	version, err := strconv.Atoi(raw)
	if err != nil || version < 1 {
		return 0, validationError("version", "version must be a positive integer")
	}
	return version, nil
}

func requireVersionField(version int) *apiError {
	if version < 1 {
		return validationError("version", "version must be a positive integer")
	}
	return nil
}

func encodeCursor(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodeCursor(raw string) (int, *apiError) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, validationError("cursor", "cursor is invalid")
	}
	offset, err := strconv.Atoi(string(decoded))
	if err != nil || offset < 0 {
		return 0, validationError("cursor", "cursor is invalid")
	}
	return offset, nil
}

func (s *Server) validateProjectRef(ctx context.Context, projectID *string) *apiError {
	if projectID == nil {
		return nil
	}
	project, err := s.store.GetProject(ctx, *projectID)
	if err == store.ErrNotFound || (err == nil && project.DeletedAt != nil) {
		return validationError("projectId", "project does not exist")
	}
	if err != nil {
		return s.internal(err)
	}
	return nil
}

func equalStringPtr(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
