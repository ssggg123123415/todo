import assert from 'node:assert/strict';
import test from 'node:test';

import { captureCommitDisabled, isOfflineReadOnly } from '../src/utils/captureCommit.ts';

/** T1：Windows 客户端离线解析后确认写入的判定基线（主窗与紧凑小窗同一 CapturePage）。 */
const DESKTOP_OFFLINE = {
  hostKind: 'webview2',
  readOnly: true,
  readOnlyReason: 'offline',
  committing: false,
  moduleEnabled: true,
  projectRequired: false,
  projectId: '',
};

test('T1 回归：桌面离线只读时确认写入可用，离线结果可经本地入队桥提交', () => {
  assert.equal(captureCommitDisabled(DESKTOP_OFFLINE), false);
});

test('T1 回归：紧凑小窗（注入桥）与主窗判定一致', () => {
  assert.equal(isOfflineReadOnly('webview2', true, 'offline'), true);
  assert.equal(isOfflineReadOnly('injected', true, 'offline'), true);
  assert.equal(captureCommitDisabled({ ...DESKTOP_OFFLINE, hostKind: 'injected' }), false);
});

test('非离线只读（版本不兼容、恢复中、解绑）仍禁用', () => {
  for (const reason of ['version_unsupported', 'restore_in_progress', 'device_unbound', '']) {
    assert.equal(
      captureCommitDisabled({ ...DESKTOP_OFFLINE, readOnlyReason: reason }),
      true,
      `reason=${reason}`,
    );
  }
});

test('浏览器模式没有本地队列，只读一律禁用', () => {
  assert.equal(isOfflineReadOnly('browser', true, 'offline'), false);
  assert.equal(
    captureCommitDisabled({ ...DESKTOP_OFFLINE, hostKind: 'browser', readOnlyReason: 'version_unsupported' }),
    true,
  );
  assert.equal(
    captureCommitDisabled({ ...DESKTOP_OFFLINE, hostKind: 'browser' }),
    true,
  );
});

test('在线且无其它限制时可用', () => {
  assert.equal(captureCommitDisabled({ ...DESKTOP_OFFLINE, readOnly: false, readOnlyReason: '' }), false);
});

test('模块停用在离线也只保留草稿', () => {
  assert.equal(captureCommitDisabled({ ...DESKTOP_OFFLINE, moduleEnabled: false }), true);
});

test('项目歧义未选择时禁用', () => {
  assert.equal(captureCommitDisabled({ ...DESKTOP_OFFLINE, projectRequired: true }), true);
  assert.equal(
    captureCommitDisabled({ ...DESKTOP_OFFLINE, projectRequired: true, projectId: 'p1' }),
    false,
  );
});

test('提交中禁用，避免重复触发', () => {
  assert.equal(captureCommitDisabled({ ...DESKTOP_OFFLINE, committing: true }), true);
});
