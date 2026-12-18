import type { SyncAuthError } from '../host/bridge';

/**
 * GAP-05：认证暂停期间的状态展示判定（D-7 §2.14 呈现要求）。
 * 只决定状态区与徽标显示「自动同步已暂停」还是六态，不改 D-4 六态枚举，
 * 也不改写 `syncState.state` 语义；纯函数便于直接单测。
 */
export type SyncPauseReason = 'invalid_password' | 'account_locked' | 'other';

export interface SyncStatusDisplay {
  /** true 表示后台自动同步已暂停：状态区与徽标必须以暂停文案为主。 */
  paused: boolean;
  /** 原六态原样透出，暂停时不改写。 */
  state: string;
  reason: SyncPauseReason | null;
  /** 暂停的可重试时间（ISO），无期限时为 null。 */
  retryAt: string | null;
  /** 账号锁定解除的剩余秒数；未锁定、无解除时间或已到期时为 0。 */
  remainingSeconds: number;
  /** 锁定倒计时未结束时置灰 `sync.retry`（D-7 §2.14）。 */
  retryDisabled: boolean;
}

export function resolveSyncStatus(
  syncState: { state: string; authError?: SyncAuthError | null } | null | undefined,
  now: number = Date.now(),
): SyncStatusDisplay {
  const state = syncState?.state ?? 'offline';
  const authError = syncState?.authError ?? null;
  if (!authError) {
    return {
      paused: false,
      state,
      reason: null,
      retryAt: null,
      remainingSeconds: 0,
      retryDisabled: false,
    };
  }

  const reason: SyncPauseReason =
    authError.code === 'invalid_password' || authError.code === 'account_locked'
      ? authError.code
      : 'other';
  const retryAt = authError.retryAt ?? null;
  const retryMs = retryAt ? Date.parse(retryAt) : Number.NaN;
  const remainingSeconds =
    Number.isFinite(retryMs) && retryMs > now ? Math.ceil((retryMs - now) / 1000) : 0;

  return {
    paused: true,
    state,
    reason,
    retryAt,
    remainingSeconds,
    retryDisabled: reason === 'account_locked' && remainingSeconds > 0,
  };
}
