import assert from 'node:assert/strict';
import test from 'node:test';

import { resolveSyncStatus } from '../src/utils/syncStatus.ts';
import { messages } from '../src/i18n/messages.ts';

const BASE = {
  state: 'synced',
  pendingCount: 0,
  conflict: null,
  lastError: null,
};

test('authError 为空时沿用六态，不误报暂停', () => {
  const display = resolveSyncStatus({ ...BASE, authError: null }, 1_000_000);
  assert.equal(display.paused, false);
  assert.equal(display.state, 'synced');
  assert.equal(display.reason, null);
  assert.equal(display.remainingSeconds, 0);
  assert.equal(display.retryDisabled, false);
});

test('syncState 为空时按离线处理，不误报暂停', () => {
  const display = resolveSyncStatus(null, 1_000_000);
  assert.equal(display.paused, false);
  assert.equal(display.state, 'offline');
});

test('invalid_password 暂停时 state 仍为 synced，但展示判定为暂停', () => {
  const display = resolveSyncStatus(
    {
      ...BASE,
      authError: { code: 'invalid_password', message: '密码错误', retryAt: null },
    },
    1_000_000,
  );
  assert.equal(display.paused, true);
  assert.equal(display.reason, 'invalid_password');
  assert.equal(display.retryAt, null);
  assert.equal(display.remainingSeconds, 0);
  // D-7 §2.14：authError 不改变六态口径，state 原样保留。
  assert.equal(display.state, 'synced');
  // 凭据错误不置灰重试，用户可显式 sync.retry 解除暂停。
  assert.equal(display.retryDisabled, false);
});

test('account_locked 锁定期内给出剩余秒数并置灰重试', () => {
  const now = Date.parse('2026-12-18T10:00:00Z');
  const display = resolveSyncStatus(
    {
      ...BASE,
      authError: {
        code: 'account_locked',
        message: '账号已锁定',
        retryAt: '2026-12-18T10:15:00Z',
      },
    },
    now,
  );
  assert.equal(display.paused, true);
  assert.equal(display.reason, 'account_locked');
  assert.equal(display.retryAt, '2026-12-18T10:15:00Z');
  assert.equal(display.remainingSeconds, 900);
  assert.equal(display.retryDisabled, true);
});

test('account_locked 倒计时结束后不再置灰，按现有逻辑恢复', () => {
  const now = Date.parse('2026-12-18T10:15:01Z');
  const display = resolveSyncStatus(
    {
      ...BASE,
      authError: {
        code: 'account_locked',
        message: '账号已锁定',
        retryAt: '2026-12-18T10:15:00Z',
      },
    },
    now,
  );
  assert.equal(display.remainingSeconds, 0);
  assert.equal(display.retryDisabled, false);
});

test('account_locked 缺少 retryAt 时退化为无时间暂停', () => {
  const display = resolveSyncStatus(
    { ...BASE, authError: { code: 'account_locked', message: '' } },
    1_000_000,
  );
  assert.equal(display.paused, true);
  assert.equal(display.reason, 'account_locked');
  assert.equal(display.retryAt, null);
  assert.equal(display.retryDisabled, false);
});

test('未知暂停码仍判定为暂停，原因归为 other', () => {
  const display = resolveSyncStatus(
    { ...BASE, authError: { code: 'unexpected', message: '' } },
    1_000_000,
  );
  assert.equal(display.paused, true);
  assert.equal(display.reason, 'other');
});

test('暂停文案明确写出「自动同步已暂停」，不复用六态的「已同步」', () => {
  for (const key of [
    'sync.paused.invalidPassword',
    'sync.paused.accountLocked',
    'sync.paused.other',
  ]) {
    assert.ok(messages[key].startsWith('自动同步已暂停'), `${key}：${messages[key]}`);
    assert.notEqual(messages[key], messages['sync.synced']);
  }
});
