package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"todo/api/internal/auth"
	"todo/api/internal/store"
)

const (
	maxLoginFailures  = 5
	loginLockDuration = 15 * time.Minute
)

type setupRequest struct {
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirmPassword"`
	Timezone        string `json:"timezone"`
}

type loginRequest struct {
	Password string `json:"password"`
}

type ownerInfo struct {
	Timezone string `json:"timezone"`
}

type sessionResponse struct {
	Token     string     `json:"token"`
	CreatedAt string     `json:"createdAt"`
	Owner     *ownerInfo `json:"owner,omitempty"`
}

type currentSessionResponse struct {
	Owner  ownerInfo `json:"owner"`
	Device any       `json:"device"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) error {
	var request setupRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := validatePasswordLength(request.Password); apiErr != nil {
		return apiErr
	}
	if request.Password != request.ConfirmPassword {
		return validationError("confirmPassword", "passwords do not match")
	}
	timezone := strings.TrimSpace(request.Timezone)
	if timezone == "" {
		return validationError("timezone", "timezone is required")
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return validationError("timezone", "timezone is not a valid IANA timezone")
	}

	passwordHash, passwordAlgo, err := auth.HashPassword(request.Password)
	if err != nil {
		return s.internal(err)
	}
	sessionID, err := auth.NewID()
	if err != nil {
		return s.internal(err)
	}
	token, tokenHash, err := auth.NewToken()
	if err != nil {
		return s.internal(err)
	}

	now := s.now()
	err = s.store.Initialize(r.Context(), passwordHash, passwordAlgo, timezone, sessionID, tokenHash, now)
	if errors.Is(err, store.ErrAlreadyInitialized) {
		return &apiError{
			status:  http.StatusConflict,
			code:    CodeAlreadyInitialized,
			message: "owner is already initialized",
		}
	}
	if err != nil {
		return s.internal(err)
	}

	s.lockout.success()
	writeJSON(w, s.logger, http.StatusCreated, sessionResponse{
		Token:     token,
		CreatedAt: formatTime(now),
		Owner:     &ownerInfo{Timezone: timezone},
	})
	return nil
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) error {
	var request loginRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if apiErr := validatePasswordLength(request.Password); apiErr != nil {
		return apiErr
	}

	now := s.now()
	if s.lockout.isLocked(now) {
		return accountLocked()
	}

	owner, err := s.store.Owner(r.Context())
	if errors.Is(err, store.ErrNotFound) {
		return unauthorized()
	}
	if err != nil {
		return s.internal(err)
	}
	if owner.PasswordAlgo != auth.AlgoArgon2id {
		return s.internal(fmt.Errorf("unsupported password algorithm %q", owner.PasswordAlgo))
	}

	if err := auth.VerifyPassword(request.Password, owner.PasswordHash); err != nil {
		if !errors.Is(err, auth.ErrPasswordMismatch) {
			return s.internal(err)
		}
		if s.lockout.failure(now) {
			return accountLocked()
		}
		return unauthorized()
	}
	s.lockout.success()

	sessionID, err := auth.NewID()
	if err != nil {
		return s.internal(err)
	}
	token, tokenHash, err := auth.NewToken()
	if err != nil {
		return s.internal(err)
	}
	if err := s.store.CreateSession(r.Context(), sessionID, tokenHash, now); err != nil {
		return s.internal(err)
	}

	writeJSON(w, s.logger, http.StatusOK, sessionResponse{
		Token:     token,
		CreatedAt: formatTime(now),
		Owner:     &ownerInfo{Timezone: owner.Timezone},
	})
	return nil
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authenticate(r)
	if apiErr != nil {
		return apiErr
	}
	if err := s.store.RevokeSession(r.Context(), session.ID, "logout", s.now()); err != nil {
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleCurrentSession(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authenticate(r)
	if apiErr != nil {
		return apiErr
	}
	device, err := s.sessionDevice(r.Context(), session)
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, currentSessionResponse{
		Owner:  ownerInfo{Timezone: session.OwnerTimezone},
		Device: device,
	})
	return nil
}

// authenticate 校验 Bearer 会话令牌；令牌不透明，数据库只保存摘要。
// 已经过 dispatch 认证的请求直接从上下文取主体，避免同一请求重复查库。
func (s *Server) authenticate(r *http.Request) (store.Session, *apiError) {
	if subject, ok := principalFrom(r.Context()); ok {
		if subject.session != nil {
			return *subject.session, nil
		}
		return store.Session{OwnerTimezone: subject.mcp.OwnerTimezone}, nil
	}
	token, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok {
		return store.Session{}, unauthorized()
	}
	session, err := s.store.SessionByTokenHash(r.Context(), auth.HashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return store.Session{}, unauthorized()
	}
	if err != nil {
		return store.Session{}, s.internal(err)
	}
	if err := s.store.TouchSession(r.Context(), session.ID, s.now()); err != nil {
		s.logger.Warn("touch session failed", "err", err)
	}
	return session, nil
}

func bearerToken(header string) (string, bool) {
	header = strings.TrimSpace(header)
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	return token, token != ""
}

func validatePasswordLength(password string) *apiError {
	length := utf8.RuneCountInString(password)
	if length < 12 || length > 128 {
		return validationError("password", "password must be 12-128 characters")
	}
	return nil
}

func accountLocked() *apiError {
	return &apiError{
		status:  http.StatusLocked,
		code:    CodeAccountLocked,
		message: "too many failed login attempts, try again in 15 minutes",
	}
}

// loginLockout 记录连续登录失败次数。连续失败 5 次锁定 15 分钟，成功登录后清零。
type loginLockout struct {
	mu          sync.Mutex
	failures    int
	lockedUntil time.Time
}

func newLoginLockout() *loginLockout {
	return &loginLockout{}
}

func (l *loginLockout) isLocked(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return now.Before(l.lockedUntil)
}

func (l *loginLockout) failure(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Before(l.lockedUntil) {
		return true
	}
	l.failures++
	if l.failures >= maxLoginFailures {
		l.failures = 0
		l.lockedUntil = now.Add(loginLockDuration)
		return true
	}
	return false
}

func (l *loginLockout) success() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failures = 0
	l.lockedUntil = time.Time{}
}
