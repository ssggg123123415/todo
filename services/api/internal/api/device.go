package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"todo/api/internal/auth"
	"todo/api/internal/store"
)

func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	device, err := s.store.GetDevice(r.Context())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, device)
	return nil
}

func (s *Server) handleBindDevice(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authenticate(r)
	if apiErr != nil {
		return apiErr
	}
	var request struct {
		DeviceKey   string `json:"deviceKey"`
		DisplayName string `json:"displayName"`
	}
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	deviceKey := strings.TrimSpace(request.DeviceKey)
	if deviceKey == "" || len(deviceKey) > 512 {
		return validationError("deviceKey", "deviceKey must be 1-512 characters")
	}
	displayName, apiErr := normalizeName(request.DisplayName, "displayName")
	if apiErr != nil {
		return apiErr
	}
	device, err := s.store.BindDevice(r.Context(), session.ID, auth.HashToken(deviceKey), displayName, s.now())
	switch {
	case errors.Is(err, store.ErrDeviceAlreadyBound):
		return deviceAlreadyBound()
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, device)
	return nil
}

func (s *Server) handleRequestUnbind(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	device, err := s.store.RequestUnbind(r.Context(), s.now())
	switch {
	case errors.Is(err, store.ErrDeviceNotBound):
		return deviceNotBound()
	case errors.Is(err, store.ErrUnbindAlreadyPending):
		return unbindAlreadyPending()
	case err != nil:
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusAccepted, device)
	return nil
}

func (s *Server) handleCancelUnbind(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	err := s.store.CancelUnbind(r.Context())
	switch {
	case errors.Is(err, store.ErrUnbindNotPending):
		return unbindNotPending()
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleConfirmUnbind(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	var request struct {
		LocalQueueEmpty *bool `json:"localQueueEmpty"`
		DraftEmpty      *bool `json:"draftEmpty"`
	}
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if request.LocalQueueEmpty == nil {
		return validationError("localQueueEmpty", "localQueueEmpty is required")
	}
	if request.DraftEmpty == nil {
		return validationError("draftEmpty", "draftEmpty is required")
	}
	_, err := s.store.ConfirmUnbind(r.Context(), *request.LocalQueueEmpty, *request.DraftEmpty, s.now())
	switch {
	case errors.Is(err, store.ErrLocalDataPending):
		return localDataPending()
	case errors.Is(err, store.ErrUnbindNotPending):
		return unbindNotPending()
	case err != nil:
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// sessionDevice 返回会话所绑定的设备；Web 会话或设备已不存在时为 null。
func (s *Server) sessionDevice(ctx context.Context, session store.Session) (any, error) {
	if session.DeviceID == nil {
		return nil, nil
	}
	device, err := s.store.GetDeviceByID(ctx, *session.DeviceID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return device, nil
}
