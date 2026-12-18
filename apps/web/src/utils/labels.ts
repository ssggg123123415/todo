import type {
  BackupKind,
  CredentialAction,
  CredentialModule,
  JobKind,
  JobState,
  MealRecord,
  ModuleName,
  Task,
  TaskPriority,
  TaskSource,
  TaskStatus,
} from '../api/types';
import { t, type MessageKey } from '../i18n/messages';
import { formatDateTime } from './format';
import type { SyncPauseReason, SyncStatusDisplay } from './syncStatus';

const MODULE_KEYS: Record<ModuleName, MessageKey> = {
  tasks: 'settings.module.tasks',
  finance: 'settings.module.finance',
  health: 'settings.module.health',
};

const PRIORITY_KEYS: Record<TaskPriority, MessageKey> = {
  none: 'tasks.priority.none',
  low: 'tasks.priority.low',
  medium: 'tasks.priority.medium',
  high: 'tasks.priority.high',
};

const SOURCE_KEYS: Record<TaskSource, MessageKey> = {
  web: 'tasks.source.web',
  windows_capture: 'tasks.source.windows_capture',
  windows_detail: 'tasks.source.windows_detail',
  mcp: 'tasks.source.mcp',
};

const MEAL_TYPE_KEYS: Record<MealRecord['mealType'], MessageKey> = {
  breakfast: 'health.mealType.breakfast',
  lunch: 'health.mealType.lunch',
  dinner: 'health.mealType.dinner',
  snack: 'health.mealType.snack',
};

const STATUS_KEYS: Record<TaskStatus, MessageKey> = {
  active: 'tasks.scope.due',
  completed: 'tasks.scope.completed',
};

const SYNC_KEYS: Record<string, MessageKey> = {
  synced: 'sync.synced',
  offline: 'sync.offline',
  pending: 'sync.pending',
  syncing: 'sync.syncing',
  conflict: 'sync.conflict',
  failed: 'sync.failed',
};

const BUDGET_STATUS_KEYS: Record<string, MessageKey> = {
  not_started: 'finance.budgetStatus.not_started',
  active: 'finance.budgetStatus.active',
  ended: 'finance.budgetStatus.ended',
};

const RECURRENCE_KEYS: Record<Task['recurrenceRule'], MessageKey> = {
  none: 'tasks.recurrence.none',
  daily: 'tasks.recurrence.daily',
  weekly: 'tasks.recurrence.weekly',
  monthly: 'tasks.recurrence.monthly',
};

const CONFLICT_FIELD_KEYS: Record<string, MessageKey> = {
  version: 'tasks.conflict.field.version',
  title: 'tasks.conflict.field.title',
  dueDate: 'tasks.conflict.field.dueDate',
  priority: 'tasks.conflict.field.priority',
  recurrenceRule: 'tasks.conflict.field.recurrenceRule',
  notes: 'tasks.conflict.field.notes',
  projectId: 'tasks.conflict.field.projectId',
};

export function moduleLabel(module: ModuleName): string {
  return t(MODULE_KEYS[module]);
}

export function priorityLabel(priority: TaskPriority): string {
  return t(PRIORITY_KEYS[priority]);
}

export function sourceLabel(source: TaskSource): string {
  return t(SOURCE_KEYS[source]);
}

export function mealTypeLabel(mealType: MealRecord['mealType']): string {
  return t(MEAL_TYPE_KEYS[mealType]);
}

export function taskStatusLabel(status: TaskStatus): string {
  return t(STATUS_KEYS[status]);
}

export function syncLabel(state: string): string {
  return t(SYNC_KEYS[state] ?? 'sync.failed');
}

/** D-7 §2.14：暂停期间状态区与徽标不得只显示六态里的「已同步」。 */
const SYNC_PAUSE_KEYS: Record<SyncPauseReason, MessageKey> = {
  invalid_password: 'sync.paused.invalidPassword',
  account_locked: 'sync.paused.accountLocked',
  other: 'sync.paused.other',
};

export function syncStatusLabel(display: SyncStatusDisplay): string {
  if (!display.paused) return syncLabel(display.state);
  return t(SYNC_PAUSE_KEYS[display.reason ?? 'other']);
}

/** 暂停原因横幅：凭据错误引导更新访问密码，账号锁定给出可重试时间。 */
export function syncPauseReasonLabel(display: SyncStatusDisplay): string | null {
  if (!display.paused) return null;
  if (display.reason === 'account_locked') {
    return display.retryAt
      ? t('settings.sync.authLocked').replace('{time}', formatDateTime(display.retryAt))
      : t('settings.sync.authLockedNoTime');
  }
  if (display.reason === 'invalid_password') {
    return t('settings.sync.authInvalidPassword');
  }
  return t('settings.sync.authPausedUnknown');
}

/** D-4 §五 错误到状态映射的原因码；未知码回落壳层 message。 */
const SYNC_ERROR_KEYS: Record<string, MessageKey> = {
  MODULE_DISABLED: 'common.moduleDisabled',
  VERSION_CONFLICT: 'sync.error.versionConflict',
  GONE: 'sync.error.gone',
  RESTORE_IN_PROGRESS: 'sync.error.restoreInProgress',
  BACKUP_IN_PROGRESS: 'sync.error.backupInProgress',
  RATE_LIMITED: 'sync.error.rateLimited',
  VERSION_UNSUPPORTED: 'sync.error.versionUnsupported',
  REJECTED: 'sync.error.rejected',
};

export function syncErrorLabel(error: { code?: string; message?: string }): string {
  const key = SYNC_ERROR_KEYS[(error.code ?? '').trim()];
  if (key) return t(key);
  const message = (error.message ?? '').trim();
  return message || t('sync.error.unknown');
}

export function budgetStatusLabel(status: string): string {
  return t(BUDGET_STATUS_KEYS[status] ?? 'finance.budgetStatus.ended');
}

export function recurrenceLabel(rule: Task['recurrenceRule']): string {
  return t(RECURRENCE_KEYS[rule]);
}

export function conflictFieldLabel(field: string): string {
  const key = CONFLICT_FIELD_KEYS[field];
  return key ? t(key) : field;
}

const BACKUP_KIND_KEYS: Record<BackupKind, MessageKey> = {
  manual: 'backup.kind.manual',
  pre_restore: 'backup.kind.pre_restore',
};

const JOB_KIND_KEYS: Record<JobKind, MessageKey> = {
  backup: 'backup.job.kind.backup',
  restore: 'backup.job.kind.restore',
  export: 'backup.job.kind.export',
};

const JOB_STATE_KEYS: Record<JobState, MessageKey> = {
  running: 'backup.job.state.running',
  succeeded: 'backup.job.state.succeeded',
  failed: 'backup.job.state.failed',
  restore_failed: 'backup.job.state.restore_failed',
};

const CREDENTIAL_MODULE_KEYS: Record<CredentialModule, MessageKey> = {
  tasks: 'mcp.module.tasks',
  finance: 'mcp.module.finance',
  health: 'mcp.module.health',
};

const CREDENTIAL_ACTION_KEYS: Record<CredentialAction, MessageKey> = {
  read: 'mcp.action.read',
  create: 'mcp.action.create',
  update: 'mcp.action.update',
};

export function backupKindLabel(kind: BackupKind): string {
  return t(BACKUP_KIND_KEYS[kind]);
}

export function jobKindLabel(kind: JobKind): string {
  return t(JOB_KIND_KEYS[kind]);
}

export function jobStateLabel(state: JobState): string {
  return t(JOB_STATE_KEYS[state]);
}

export function credentialModuleLabel(module: CredentialModule): string {
  return t(CREDENTIAL_MODULE_KEYS[module]);
}

export function credentialActionLabel(action: CredentialAction): string {
  return t(CREDENTIAL_ACTION_KEYS[action]);
}
