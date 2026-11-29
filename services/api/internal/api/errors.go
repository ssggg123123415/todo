package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
)

// ErrorCode 与 openapi.yaml 中 Error.code 的闭集保持一致。
type ErrorCode string

const (
	CodeBadRequest           ErrorCode = "BAD_REQUEST"
	CodeMethodNotAllowed     ErrorCode = "METHOD_NOT_ALLOWED"
	CodeUnauthorized         ErrorCode = "UNAUTHORIZED"
	CodeNotFound             ErrorCode = "NOT_FOUND"
	CodeForbidden            ErrorCode = "FORBIDDEN"
	CodeValidation           ErrorCode = "VALIDATION_ERROR"
	CodeVersionConflict      ErrorCode = "VERSION_CONFLICT"
	CodeGone                 ErrorCode = "GONE"
	CodeModuleDisabled       ErrorCode = "MODULE_DISABLED"
	CodeAlreadyInitialized   ErrorCode = "ALREADY_INITIALIZED"
	CodeAccountLocked        ErrorCode = "ACCOUNT_LOCKED"
	CodeWorkspaceNotEmpty    ErrorCode = "WORKSPACE_NOT_EMPTY"
	CodeProjectNotEmpty      ErrorCode = "PROJECT_NOT_EMPTY"
	CodeDeviceAlreadyBound   ErrorCode = "DEVICE_ALREADY_BOUND"
	CodeDeviceNotBound       ErrorCode = "DEVICE_NOT_BOUND"
	CodeUnbindAlreadyPending ErrorCode = "UNBIND_ALREADY_PENDING"
	CodeUnbindNotPending     ErrorCode = "UNBIND_NOT_PENDING"
	CodeLocalDataPending     ErrorCode = "LOCAL_DATA_PENDING"
	CodeRateLimited          ErrorCode = "RATE_LIMITED"
	CodeVersionUnsupported   ErrorCode = "VERSION_UNSUPPORTED"
	CodeBackupInProgress     ErrorCode = "BACKUP_IN_PROGRESS"
	CodeRestoreInProgress    ErrorCode = "RESTORE_IN_PROGRESS"
	CodeRestoreRejected      ErrorCode = "RESTORE_REJECTED"
	CodeRestoreFailed        ErrorCode = "RESTORE_FAILED"
	CodeCredentialLimit      ErrorCode = "CREDENTIAL_LIMIT_REACHED"
	CodeInternal             ErrorCode = "INTERNAL_ERROR"
)

type apiError struct {
	status  int
	code    ErrorCode
	message string
	field   *string
	details map[string]any
}

func (e *apiError) Error() string {
	return string(e.code) + ": " + e.message
}

type errorBody struct {
	Code    ErrorCode      `json:"code"`
	Message string         `json:"message"`
	Field   *string        `json:"field,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

type conflictBody struct {
	Code           ErrorCode `json:"code"`
	Message        string    `json:"message"`
	ServerRecord   any       `json:"serverRecord"`
	ClientRecord   any       `json:"clientRecord"`
	ConflictFields []string  `json:"conflictFields"`
}

func badRequest(message string) *apiError {
	return &apiError{status: http.StatusBadRequest, code: CodeBadRequest, message: message}
}

func methodNotAllowed() *apiError {
	return &apiError{status: http.StatusMethodNotAllowed, code: CodeMethodNotAllowed, message: "method not allowed"}
}

func validationError(field, message string) *apiError {
	return &apiError{status: http.StatusUnprocessableEntity, code: CodeValidation, message: message, field: &field}
}

func unauthorized() *apiError {
	return &apiError{status: http.StatusUnauthorized, code: CodeUnauthorized, message: "authentication required"}
}

func notFound() *apiError {
	return &apiError{status: http.StatusNotFound, code: CodeNotFound, message: "resource not found"}
}

func gone() *apiError {
	return &apiError{status: http.StatusGone, code: CodeGone, message: "resource has been deleted"}
}

func moduleDisabled(module string) *apiError {
	return &apiError{status: http.StatusConflict, code: CodeModuleDisabled, message: module + " module is disabled"}
}

func deviceAlreadyBound() *apiError {
	return &apiError{status: http.StatusConflict, code: CodeDeviceAlreadyBound, message: "another device is already bound"}
}

func deviceNotBound() *apiError {
	return &apiError{status: http.StatusConflict, code: CodeDeviceNotBound, message: "no device is currently bound"}
}

func unbindAlreadyPending() *apiError {
	return &apiError{status: http.StatusConflict, code: CodeUnbindAlreadyPending, message: "unbind is already pending"}
}

func unbindNotPending() *apiError {
	return &apiError{status: http.StatusConflict, code: CodeUnbindNotPending, message: "no pending unbind request"}
}

func forbiddenDeviceSession() *apiError {
	return &apiError{
		status:  http.StatusForbidden,
		code:    CodeForbidden,
		message: "sync requires a device session",
		details: map[string]any{"reason": "device_session_required"},
	}
}

func localDataPending() *apiError {
	return &apiError{status: http.StatusConflict, code: CodeLocalDataPending, message: "local queue or draft is not empty"}
}

func backupInProgress() *apiError {
	return &apiError{status: http.StatusConflict, code: CodeBackupInProgress, message: "another backup is already running"}
}

func restoreInProgress() *apiError {
	return &apiError{status: http.StatusConflict, code: CodeRestoreInProgress, message: "data restore is in progress"}
}

func restoreRejected(reason string) *apiError {
	return &apiError{
		status:  http.StatusConflict,
		code:    CodeRestoreRejected,
		message: "backup file cannot be restored",
		details: map[string]any{"reason": reason},
	}
}

// forbiddenReason 用于 MCP 权限判定的 403，details.reason 取 D-5 的 module_scope 或 action。
func forbiddenReason(reason string) *apiError {
	message := "mcp credential is not allowed to perform this operation"
	if reason == "module_scope" {
		message = "module is outside the credential scope"
	} else if reason == "action" {
		message = "credential does not grant the required action"
	}
	return &apiError{
		status:  http.StatusForbidden,
		code:    CodeForbidden,
		message: message,
		details: map[string]any{"reason": reason},
	}
}

// credentialRevoked 按 D-5 §五：撤销的凭据返回 401 而非 403。
func credentialRevoked() *apiError {
	return &apiError{
		status:  http.StatusUnauthorized,
		code:    CodeUnauthorized,
		message: "mcp credential has been revoked",
		details: map[string]any{"reason": "credential_revoked"},
	}
}

func credentialLimitReached() *apiError {
	return &apiError{
		status:  http.StatusConflict,
		code:    CodeCredentialLimit,
		message: "active mcp credential limit reached",
	}
}

func rateLimited() *apiError {
	return &apiError{status: http.StatusTooManyRequests, code: CodeRateLimited, message: "too many requests"}
}

func writeError(w http.ResponseWriter, logger *slog.Logger, err error) {
	var apiErr *apiError
	if !errors.As(err, &apiErr) {
		logger.Error("unhandled request error", "err", err)
		apiErr = &apiError{status: http.StatusInternalServerError, code: CodeInternal, message: "internal server error"}
	}
	writeJSON(w, logger, apiErr.status, errorBody{
		Code:    apiErr.code,
		Message: apiErr.message,
		Field:   apiErr.field,
		Details: apiErr.details,
	})
}

func writeConflict(w http.ResponseWriter, logger *slog.Logger, serverRecord, clientRecord any, fields []string) {
	if len(fields) == 0 {
		fields = []string{"version"}
	}
	writeJSON(w, logger, http.StatusConflict, conflictBody{
		Code:           CodeVersionConflict,
		Message:        "record has been modified by another client",
		ServerRecord:   serverRecord,
		ClientRecord:   clientRecord,
		ConflictFields: fields,
	})
}

func writeJSON(w http.ResponseWriter, logger *slog.Logger, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		logger.Error("write response", "err", err)
	}
}
