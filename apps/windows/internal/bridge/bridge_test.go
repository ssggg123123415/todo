package bridge

import (
	"context"
	"strings"
	"testing"
	"time"

	"todo/windows/internal/capture"
	"todo/windows/internal/connection"
)

type fakeBackend struct {
	consumed      bool
	savedURL      string
	savedPassword string
	hotkeyErr     error
	readyCalls    int
	moduleCalls   []string
	lastCommit    capture.CommitOptions
}

func (f *fakeBackend) HostInfo() map[string]any {
	return map[string]any{"bridgeVersion": 1, "platform": "windows"}
}

func (f *fakeBackend) SyncState(context.Context) (map[string]any, error) {
	return map[string]any{"state": "synced", "pendingCount": 0}, nil
}

func (f *fakeBackend) Queue(_ context.Context, limit, offset int) (map[string]any, error) {
	return map[string]any{"items": []any{}, "total": 0, "limit": limit, "offset": offset}, nil
}

func (f *fakeBackend) ConsumeNotice(string) (bool, error) {
	if f.consumed {
		return false, nil
	}
	f.consumed = true
	return true, nil
}

func (f *fakeBackend) OpenDeepLink(raw string) map[string]any {
	return map[string]any{"routed": true, "url": raw}
}

func (f *fakeBackend) AppReady() { f.readyCalls++ }

func (f *fakeBackend) Settings() map[string]any {
	return map[string]any{"serverUrl": f.savedURL, "autostart": true}
}

func (f *fakeBackend) SaveConnection(serverURL, password string) error {
	f.savedURL = serverURL
	f.savedPassword = password
	return nil
}

func (f *fakeBackend) TestConnection(context.Context, string, string) (any, error) {
	return map[string]any{"authenticated": true}, nil
}

func (f *fakeBackend) SetAutostart(enabled bool) (bool, error) { return enabled, nil }

func (f *fakeBackend) RetryFailed(context.Context) (int, bool, error) { return 0, false, nil }

func (f *fakeBackend) SetHotkey(text string) (string, bool, error) {
	if f.hotkeyErr != nil {
		return "Ctrl+Alt+Space", false, f.hotkeyErr
	}
	return text, true, nil
}

func (f *fakeBackend) CaptureParse(context.Context, string, ...capture.Selection) (any, error) {
	return map[string]any{"module": "tasks", "complete": true}, nil
}

func (f *fakeBackend) CaptureCommit(context.Context, string, ...capture.Selection) (any, error) {
	return map[string]any{"queued": true, "pendingCount": 1}, nil
}

func (f *fakeBackend) CaptureCommitWithOptions(_ context.Context, _ string, options capture.CommitOptions) (any, error) {
	f.lastCommit = options
	return map[string]any{"queued": true, "pendingCount": 1}, nil
}

func (f *fakeBackend) ResolveConflict(context.Context, string, string, string) (any, error) {
	return map[string]any{"accepted": true}, nil
}

func (f *fakeBackend) CaptureDraft() string { return "" }

func (f *fakeBackend) SaveCaptureDraft(string) error { return nil }

func (f *fakeBackend) ClearCaptureDraft() error { return nil }

func (f *fakeBackend) CloseCapture() {}

func (f *fakeBackend) OpenMain(string) {}

func (f *fakeBackend) ListLocalTasks(context.Context) (any, error) {
	return map[string]any{"items": []any{}, "total": 0}, nil
}

func (f *fakeBackend) SetLocalTaskStatus(context.Context, string, string) (any, error) {
	return map[string]any{"status": "completed"}, nil
}

func (f *fakeBackend) RemindersState(context.Context) (map[string]any, error) {
	return map[string]any{"available": true, "missedCount": 0}, nil
}

func (f *fakeBackend) Modules(context.Context) (any, error) {
	return map[string]any{"available": true, "items": []any{}}, nil
}

func (f *fakeBackend) SetModuleEnabled(_ context.Context, module string, enabled bool, _ ...bool) (any, error) {
	f.moduleCalls = append(f.moduleCalls, module+":"+map[bool]string{true: "on", false: "off"}[enabled])
	return map[string]any{"applied": true, "items": []any{}}, nil
}

func (f *fakeBackend) ConfirmUnbind(context.Context) (any, error) {
	return map[string]any{"confirmed": true}, nil
}

type response struct {
	id      int64
	ok      bool
	result  any
	code    string
	message string
}

type fakeResponder struct {
	ch chan response
}

func newFakeResponder() *fakeResponder {
	return &fakeResponder{ch: make(chan response, 8)}
}

func (r *fakeResponder) SendResponse(id int64, ok bool, result any, code, message string) {
	r.ch <- response{id: id, ok: ok, result: result, code: code, message: message}
}

func (r *fakeResponder) Emit(string, any) {}

func waitResponse(t *testing.T, responder *fakeResponder) response {
	t.Helper()
	select {
	case got := <-responder.ch:
		return got
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for bridge response")
		return response{}
	}
}

func newTestBridge(t *testing.T) (*Bridge, *fakeBackend, *fakeResponder) {
	t.Helper()
	backend := &fakeBackend{}
	responder := newFakeResponder()
	bridge := New(backend)
	bridge.SetResponder(responder)
	return bridge, backend, responder
}

func TestHostGetInfo(t *testing.T) {
	bridge, _, responder := newTestBridge(t)
	bridge.Handle(`{"id":7,"type":"request","method":"host.getInfo","params":{}}`)

	got := waitResponse(t, responder)
	if !got.ok || got.id != 7 {
		t.Fatalf("unexpected response: %+v", got)
	}
	info, ok := got.result.(map[string]any)
	if !ok || info["platform"] != "windows" {
		t.Fatalf("unexpected result: %+v", got.result)
	}
}

func TestUnknownMethodAndEcho(t *testing.T) {
	bridge, _, responder := newTestBridge(t)
	bridge.Handle(`{"id":1,"type":"event","event":"noop"}`)
	select {
	case got := <-responder.ch:
		t.Fatalf("event should not receive response: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}

	bridge.Handle(`{"id":2,"type":"request","method":"no.such.method","params":{}}`)
	got := waitResponse(t, responder)
	if got.ok || got.code != "method_not_found" {
		t.Fatalf("unexpected response: %+v", got)
	}
}

func TestNoticeConsumeAndParams(t *testing.T) {
	bridge, _, responder := newTestBridge(t)
	bridge.Handle(`{"id":1,"type":"request","method":"notice.consume","params":{"noticeId":"deeplink_invalid"}}`)
	got := waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("unexpected response: %+v", got)
	}
	result := got.result.(map[string]any)
	if result["consumed"] != true {
		t.Fatalf("first consume = %+v", result)
	}

	bridge.Handle(`{"id":2,"type":"request","method":"notice.consume","params":{"noticeId":""}}`)
	got = waitResponse(t, responder)
	if got.ok || got.code != "invalid_params" {
		t.Fatalf("unexpected empty notice response: %+v", got)
	}

	bridge.Handle(`{"id":3,"type":"request","method":"notice.consume","params":{"noticeId":"x","extra":1}}`)
	got = waitResponse(t, responder)
	if got.ok || got.code != "invalid_params" {
		t.Fatalf("unknown field should be rejected: %+v", got)
	}
}

func TestResolveConflictParams(t *testing.T) {
	bridge, _, responder := newTestBridge(t)
	bridge.Handle(`{"id":1,"type":"request","method":"sync.resolveConflict","params":{"entityType":"task","entityId":"t_1","keep":"local"}}`)
	got := waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("unexpected response: %+v", got)
	}
	if got.result.(map[string]any)["accepted"] != true {
		t.Fatalf("unexpected result: %+v", got.result)
	}

	bridge.Handle(`{"id":2,"type":"request","method":"sync.resolveConflict","params":{"entityType":"task","entityId":"t_1","keep":"both"}}`)
	got = waitResponse(t, responder)
	if got.ok || got.code != "invalid_params" {
		t.Fatalf("invalid keep should be rejected: %+v", got)
	}

	bridge.Handle(`{"id":3,"type":"request","method":"sync.resolveConflict","params":{"entityType":"","entityId":"t_1","keep":"server"}}`)
	got = waitResponse(t, responder)
	if got.ok || got.code != "invalid_params" {
		t.Fatalf("empty entityType should be rejected: %+v", got)
	}
}

func TestQueueValidation(t *testing.T) {
	bridge, _, responder := newTestBridge(t)
	bridge.Handle(`{"id":1,"type":"request","method":"sync.getQueue","params":{"limit":201,"offset":0}}`)
	got := waitResponse(t, responder)
	if got.ok || got.code != "invalid_params" {
		t.Fatalf("unexpected response: %+v", got)
	}

	bridge.Handle(`{"id":2,"type":"request","method":"sync.getQueue","params":{"limit":10,"offset":0}}`)
	got = waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("unexpected response: %+v", got)
	}
	result := got.result.(map[string]any)
	if result["limit"] != 10 {
		t.Fatalf("limit not passed: %+v", result)
	}
}

func TestCaptureCommitOptionalFields(t *testing.T) {
	bridge, backend, responder := newTestBridge(t)

	bridge.Handle(`{"id":1,"type":"request","method":"capture.commit","params":{"text":"明天 10:00 买牛奶","clientOperationId":"op-1","fields":{"title":"买牛奶（离线）","dueDate":"2026-12-20","dueTime":"10:00","priority":"high","projectId":"p-1","workspaceId":"ws-1","projectName":"课程"}}}`)
	got := waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("unexpected response: %+v", got)
	}
	if backend.lastCommit.ClientOperationID != "op-1" {
		t.Fatalf("clientOperationId = %q", backend.lastCommit.ClientOperationID)
	}
	fields := backend.lastCommit.Fields
	if fields == nil || fields.Title != "买牛奶（离线）" || fields.Priority == nil || *fields.Priority != "high" {
		t.Fatalf("fields not passed: %+v", fields)
	}
	if fields.ProjectID == nil || *fields.ProjectID != "p-1" || fields.DueTime == nil || *fields.DueTime != "10:00" {
		t.Fatalf("unexpected fields: %+v", fields)
	}

	// 缺省调用保持旧行为：不传 fields 时仍由壳层重新解析文本。
	bridge.Handle(`{"id":2,"type":"request","method":"capture.commit","params":{"text":"买牛奶"}}`)
	if got = waitResponse(t, responder); !got.ok {
		t.Fatalf("unexpected response: %+v", got)
	}
	if backend.lastCommit.Fields != nil || backend.lastCommit.ClientOperationID != "" {
		t.Fatalf("default path should keep legacy behaviour: %+v", backend.lastCommit)
	}

	// 超长标题在桥层拒绝，不下发到后端。
	bridge.Handle(`{"id":3,"type":"request","method":"capture.commit","params":{"text":"买牛奶","fields":{"title":"` + strings.Repeat("a", 201) + `"}}}`)
	got = waitResponse(t, responder)
	if got.ok || got.code != "invalid_params" {
		t.Fatalf("unexpected long title response: %+v", got)
	}
}

func TestSaveConnectionAndHotkeyError(t *testing.T) {
	bridge, backend, responder := newTestBridge(t)
	bridge.Handle(`{"id":1,"type":"request","method":"settings.saveConnection","params":{"serverUrl":"http://127.0.0.1:8080","password":"abcdefghijkl"}}`)
	got := waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("unexpected response: %+v", got)
	}
	if backend.savedURL != "http://127.0.0.1:8080" || backend.savedPassword != "abcdefghijkl" {
		t.Fatalf("backend not called: %+v", backend)
	}

	backend.hotkeyErr = &Error{Code: "hotkey_conflict", Message: "占用"}
	bridge.Handle(`{"id":2,"type":"request","method":"settings.setHotkey","params":{"hotkey":"Ctrl+Alt+Space"}}`)
	got = waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("hotkey conflict should resolve as result: %+v", got)
	}
	result := got.result.(map[string]any)
	if result["active"] != false || result["error"] != "hotkey_conflict" || result["hotkey"] != "Ctrl+Alt+Space" {
		t.Fatalf("unexpected hotkey result: %+v", result)
	}
}

func TestConnectionErrorMapping(t *testing.T) {
	backend := &fakeBackend{}
	bridge := New(&connectionFailingBackend{fakeBackend: backend})
	responder := newFakeResponder()
	bridge.SetResponder(responder)

	bridge.Handle(`{"id":1,"type":"request","method":"settings.testConnection","params":{"serverUrl":"http://127.0.0.1:8080","password":"abcdefghijkl"}}`)
	got := waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("connection failure should resolve as result: %+v", got)
	}
	result, ok := got.result.(map[string]any)
	if !ok || result["ok"] != false || result["code"] != connection.CodeVersionUnsupport {
		t.Fatalf("unexpected connection result: %+v", got.result)
	}
}

func TestModulesCommands(t *testing.T) {
	bridge, backend, responder := newTestBridge(t)

	bridge.Handle(`{"id":1,"type":"request","method":"modules.list","params":{}}`)
	got := waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("unexpected list response: %+v", got)
	}

	bridge.Handle(`{"id":2,"type":"request","method":"modules.setEnabled","params":{"module":"tasks","enabled":false}}`)
	got = waitResponse(t, responder)
	if !got.ok || len(backend.moduleCalls) != 1 || backend.moduleCalls[0] != "tasks:off" {
		t.Fatalf("unexpected setEnabled response: %+v calls=%v", got, backend.moduleCalls)
	}

	bridge.Handle(`{"id":3,"type":"request","method":"modules.setEnabled","params":{"module":"bogus","enabled":true}}`)
	got = waitResponse(t, responder)
	if got.ok || got.code != "invalid_params" {
		t.Fatalf("unknown module should be rejected: %+v", got)
	}
}

func TestDeviceConfirmUnbindCommand(t *testing.T) {
	bridge, _, responder := newTestBridge(t)

	bridge.Handle(`{"id":1,"type":"request","method":"device.confirmUnbind","params":{}}`)
	got := waitResponse(t, responder)
	if !got.ok {
		t.Fatalf("unexpected response: %+v", got)
	}
	result, ok := got.result.(map[string]any)
	if !ok || result["confirmed"] != true {
		t.Fatalf("unexpected result: %+v", got.result)
	}
}

type connectionFailingBackend struct {
	*fakeBackend
}

func (f *connectionFailingBackend) TestConnection(context.Context, string, string) (any, error) {
	return nil, &connection.Error{Code: connection.CodeVersionUnsupport, Message: "版本不兼容"}
}
