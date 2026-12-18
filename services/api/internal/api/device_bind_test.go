package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"todo/api/internal/auth"
)

type boundDevice struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func setupOwner(t *testing.T, handler http.Handler, password string) string {
	t.Helper()
	recorder := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/setup", "",
		`{"password":"`+password+`","confirmPassword":"`+password+`","timezone":"Asia/Shanghai"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("setup status = %d, want 201 (body %q)", recorder.Code, recorder.Body.String())
	}
	return decodeSessionToken(t, recorder)
}

func loginSession(t *testing.T, handler http.Handler, password string) string {
	t.Helper()
	recorder := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/auth/login", "",
		`{"password":"`+password+`"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200 (body %q)", recorder.Code, recorder.Body.String())
	}
	return decodeSessionToken(t, recorder)
}

// bindDeviceExpectOK 断言设备绑定返回 201 并解析响应体。
func bindDeviceExpectOK(t *testing.T, handler http.Handler, token, deviceKey, displayName string) boundDevice {
	t.Helper()
	recorder := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/bind", token,
		`{"deviceKey":"`+deviceKey+`","displayName":"`+displayName+`"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("bind %s status = %d, want 201 (body %q)", deviceKey, recorder.Code, recorder.Body.String())
	}
	var device boundDevice
	if err := json.Unmarshal(recorder.Body.Bytes(), &device); err != nil {
		t.Fatalf("decode device %q: %v", recorder.Body.String(), err)
	}
	return device
}

func assertDeviceReused(t *testing.T, step string, got boundDevice, wantID string) {
	t.Helper()
	if got.ID != wantID {
		t.Fatalf("%s: device id = %q, want reused %q", step, got.ID, wantID)
	}
	if got.Status != "active" {
		t.Fatalf("%s: device status = %q, want active", step, got.Status)
	}
}

// TestDeviceBindRecoversSameDeviceKey 覆盖 GAP-03：唯一激活槽被同一 device_key_hash 占用时，
// 同一设备可重新绑定并恢复同步（复用原设备行、返回 201），另一把设备密钥仍返回 409。
func TestDeviceBindRecoversSameDeviceKey(t *testing.T) {
	const (
		password   = "bind-pass-1"
		newPass    = "bind-pass-2"
		deviceKeyA = "device-key-a"
		deviceKeyB = "device-key-b"
	)
	handler, st := newTestServer(t)
	token := setupOwner(t, handler, password)

	first := bindDeviceExpectOK(t, handler, token, deviceKeyA, "PC-A")
	if first.ID == "" || first.Status != "active" {
		t.Fatalf("首次绑定: device = %+v, want non-empty id and active status", first)
	}

	// ① 同一会话对同一设备键重复 bind：幂等成功，复用原设备行。
	assertDeviceReused(t, "同键重复绑定", bindDeviceExpectOK(t, handler, token, deviceKeyA, "PC-A"), first.ID)

	// ② 另一把设备密钥：单设备约束未放宽，仍 409。
	bindB := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/bind",
		loginSession(t, handler, password), `{"deviceKey":"`+deviceKeyB+`","displayName":"PC-B"}`)
	assertJSONError(t, bindB, http.StatusConflict, "DEVICE_ALREADY_BOUND", "another device is already bound")

	// ③ 客户端丢失本地设备令牌后重新登录：bind 同键 201，同步恢复。
	afterTokenLoss := loginSession(t, handler, password)
	assertDeviceReused(t, "丢令牌后重登重绑",
		bindDeviceExpectOK(t, handler, afterTokenLoss, deviceKeyA, "PC-A"), first.ID)
	pull := doAuthenticatedRequest(t, handler, http.MethodGet, "/api/sync/pull?sinceSeq=0&limit=50", afterTokenLoss, "")
	if pull.Code != http.StatusOK {
		t.Fatalf("sync pull after rebind status = %d, want 200 (body %q)", pull.Code, pull.Body.String())
	}

	// ④ 会话 logout 吊销后重登：bind 同键 201。
	if rec := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/auth/logout", afterTokenLoss, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204 (body %q)", rec.Code, rec.Body.String())
	}
	afterLogout := loginSession(t, handler, password)
	assertDeviceReused(t, "logout 后重登重绑",
		bindDeviceExpectOK(t, handler, afterLogout, deviceKeyA, "PC-A"), first.ID)

	// ⑤ 完成解绑（request + confirm）后同键 bind：201 且复用原设备行（GAP-02 行为不回退）。
	if rec := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/unbind-requests", afterLogout, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("request unbind status = %d, want 202 (body %q)", rec.Code, rec.Body.String())
	}
	if rec := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/unbind-confirmations", afterLogout,
		`{"localQueueEmpty":true,"draftEmpty":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("confirm unbind status = %d, want 204 (body %q)", rec.Code, rec.Body.String())
	}
	afterUnbind := loginSession(t, handler, password)
	assertDeviceReused(t, "解绑后重绑",
		bindDeviceExpectOK(t, handler, afterUnbind, deviceKeyA, "PC-A"), first.ID)

	// ⑥ 重置密码（GAP-02）后原设备用新密码重登：bind 同键 201。
	passwordHash, passwordAlgo, err := auth.HashPassword(newPass)
	if err != nil {
		t.Fatalf("hash new password: %v", err)
	}
	if _, err := st.ResetPassword(context.Background(), passwordHash, passwordAlgo, time.Now().UTC()); err != nil {
		t.Fatalf("reset password: %v", err)
	}
	afterReset := loginSession(t, handler, newPass)
	assertDeviceReused(t, "改密码后重绑",
		bindDeviceExpectOK(t, handler, afterReset, deviceKeyA, "PC-A"), first.ID)

	// 单设备约束在恢复后依旧生效：另一把设备密钥仍 409。
	bindBAfter := doAuthenticatedRequest(t, handler, http.MethodPost, "/api/device/bind",
		loginSession(t, handler, newPass), `{"deviceKey":"`+deviceKeyB+`","displayName":"PC-B"}`)
	assertJSONError(t, bindBAfter, http.StatusConflict, "DEVICE_ALREADY_BOUND", "another device is already bound")
}
