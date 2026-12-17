package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"todo/api/internal/auth"
)

// doAuthenticatedRequest 在基线 doRequest 基础上补齐 X-Api-Version 与 Bearer 会话。
func doAuthenticatedRequest(t *testing.T, handler http.Handler, method, target, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, target, reader)
	request.Header.Set("X-Api-Version", "1")
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func decodeSessionToken(t *testing.T, recorder *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode session body %q: %v", recorder.Body.String(), err)
	}
	if body.Token == "" {
		t.Fatalf("session body has no token: %q", recorder.Body.String())
	}
	return body.Token
}

// TestResetPasswordReleasesDeviceBinding 覆盖 GAP-02：
// 重置密码后原设备用新密码登录即可重新绑定并恢复同步，且单设备限制不被放宽。
func TestResetPasswordReleasesDeviceBinding(t *testing.T) {
	const (
		oldPassword = "old-pass-1"
		newPassword = "new-pass-1"
		deviceKeyA  = "device-key-a"
		deviceKeyB  = "device-key-b"
	)
	handler, st := newTestServer(t)

	setup := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/setup", "",
		`{"password":"`+oldPassword+`","confirmPassword":"`+oldPassword+`","timezone":"Asia/Shanghai"}`)
	if setup.Code != http.StatusCreated {
		t.Fatalf("setup status = %d, want 201 (body %q)", setup.Code, setup.Body.String())
	}
	webToken := decodeSessionToken(t, setup)

	created := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/tasks", webToken, `{"title":"重置前的任务"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create task status = %d, want 201 (body %q)", created.Code, created.Body.String())
	}

	bindA := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/bind", webToken,
		`{"deviceKey":"`+deviceKeyA+`","displayName":"PC-A"}`)
	if bindA.Code != http.StatusCreated {
		t.Fatalf("bind device A status = %d, want 201 (body %q)", bindA.Code, bindA.Body.String())
	}
	var deviceA struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(bindA.Body.Bytes(), &deviceA); err != nil {
		t.Fatalf("decode device A %q: %v", bindA.Body.String(), err)
	}
	if deviceA.Status != "active" {
		t.Fatalf("device A status = %q, want active", deviceA.Status)
	}

	// 重置前：设备会话可同步，且业务数据已存在。
	pullBefore := doAuthenticatedRequest(t, handler, http.MethodGet, "/api/sync/pull?sinceSeq=0&limit=50", webToken, "")
	if pullBefore.Code != http.StatusOK {
		t.Fatalf("sync pull before reset status = %d, want 200 (body %q)", pullBefore.Code, pullBefore.Body.String())
	}
	if !strings.Contains(pullBefore.Body.String(), "重置前的任务") {
		t.Fatalf("sync pull before reset missing task: %q", pullBefore.Body.String())
	}

	// 单设备限制：槽位被 A 占用时，第二台设备不能顶替。
	loginForB := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/auth/login", "",
		`{"password":"`+oldPassword+`"}`)
	if loginForB.Code != http.StatusOK {
		t.Fatalf("login for device B status = %d, want 200 (body %q)", loginForB.Code, loginForB.Body.String())
	}
	tokenForB := decodeSessionToken(t, loginForB)
	bindB := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/bind", tokenForB,
		`{"deviceKey":"`+deviceKeyB+`","displayName":"PC-B"}`)
	assertJSONError(t, bindB, http.StatusConflict, "DEVICE_ALREADY_BOUND", "another device is already bound")

	// 模拟 todo-admin reset-password：同事务更新密码、吊销会话并释放设备槽。
	passwordHash, passwordAlgo, err := auth.HashPassword(newPassword)
	if err != nil {
		t.Fatalf("hash new password: %v", err)
	}
	revoked, err := st.ResetPassword(context.Background(), passwordHash, passwordAlgo, time.Now().UTC())
	if err != nil {
		t.Fatalf("reset password: %v", err)
	}
	if revoked < 2 {
		t.Fatalf("revoked sessions = %d, want at least 2", revoked)
	}

	// 旧会话立即失效，业务数据未被删除。
	if rec := doAuthenticatedRequest(t, handler, http.MethodGet, "/api/device", webToken, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old session device status = %d, want 401 (body %q)", rec.Code, rec.Body.String())
	}
	if rec := doAuthenticatedRequest(t, handler, http.MethodGet, "/api/sync/pull?sinceSeq=0&limit=50", webToken, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old session sync status = %d, want 401 (body %q)", rec.Code, rec.Body.String())
	}

	// 原设备用新密码登录后即可重新绑定，无需 unbind-device。
	loginNew := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/auth/login", "",
		`{"password":"`+newPassword+`"}`)
	if loginNew.Code != http.StatusOK {
		t.Fatalf("login with new password status = %d, want 200 (body %q)", loginNew.Code, loginNew.Body.String())
	}
	newToken := decodeSessionToken(t, loginNew)

	rebindA := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/bind", newToken,
		`{"deviceKey":"`+deviceKeyA+`","displayName":"PC-A"}`)
	if rebindA.Code != http.StatusCreated {
		t.Fatalf("rebind device A status = %d, want 201 (body %q)", rebindA.Code, rebindA.Body.String())
	}
	var rebound struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(rebindA.Body.Bytes(), &rebound); err != nil {
		t.Fatalf("decode rebound device %q: %v", rebindA.Body.String(), err)
	}
	if rebound.ID != deviceA.ID {
		t.Fatalf("rebound device id = %q, want reused %q", rebound.ID, deviceA.ID)
	}
	if rebound.Status != "active" {
		t.Fatalf("rebound device status = %q, want active", rebound.Status)
	}

	// 同步恢复，重置前的本地待同步数据仍可由服务端拉取到。
	pullAfter := doAuthenticatedRequest(t, handler, http.MethodGet, "/api/sync/pull?sinceSeq=0&limit=50", newToken, "")
	if pullAfter.Code != http.StatusOK {
		t.Fatalf("sync pull after rebind status = %d, want 200 (body %q)", pullAfter.Code, pullAfter.Body.String())
	}
	if !strings.Contains(pullAfter.Body.String(), "重置前的任务") {
		t.Fatalf("sync pull after rebind missing task: %q", pullAfter.Body.String())
	}

	// 单设备限制仍然生效：A 重新占用槽位后，第二台设备依旧不能顶替。
	loginForBAfter := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/auth/login", "",
		`{"password":"`+newPassword+`"}`)
	if loginForBAfter.Code != http.StatusOK {
		t.Fatalf("second login for device B status = %d, want 200 (body %q)", loginForBAfter.Code, loginForBAfter.Body.String())
	}
	bindBAfter := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/bind",
		decodeSessionToken(t, loginForBAfter), `{"deviceKey":"`+deviceKeyB+`","displayName":"PC-B"}`)
	assertJSONError(t, bindBAfter, http.StatusConflict, "DEVICE_ALREADY_BOUND", "another device is already bound")
}
