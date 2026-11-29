import type { ClientErrorCode } from '../api/errors';
import { isApiError } from '../api/errors';
import { t, type MessageKey } from '../i18n/messages';

/**
 * 错误码 → 用户文案的唯一映射表。
 * 新增错误码时只改这里，页面不再各自维护兜底文案。
 */
const ERROR_TABLE: Record<ClientErrorCode, MessageKey> = {
  BAD_REQUEST: 'error.BAD_REQUEST',
  METHOD_NOT_ALLOWED: 'error.METHOD_NOT_ALLOWED',
  UNAUTHORIZED: 'error.UNAUTHORIZED',
  FORBIDDEN: 'error.FORBIDDEN',
  NOT_FOUND: 'error.NOT_FOUND',
  VALIDATION_ERROR: 'error.VALIDATION_ERROR',
  VERSION_CONFLICT: 'error.VERSION_CONFLICT',
  GONE: 'error.GONE',
  MODULE_DISABLED: 'error.MODULE_DISABLED',
  ALREADY_INITIALIZED: 'error.ALREADY_INITIALIZED',
  ACCOUNT_LOCKED: 'error.ACCOUNT_LOCKED',
  DEVICE_ALREADY_BOUND: 'error.DEVICE_ALREADY_BOUND',
  DEVICE_NOT_BOUND: 'error.DEVICE_NOT_BOUND',
  UNBIND_ALREADY_PENDING: 'error.UNBIND_ALREADY_PENDING',
  UNBIND_NOT_PENDING: 'error.UNBIND_NOT_PENDING',
  LOCAL_DATA_PENDING: 'error.LOCAL_DATA_PENDING',
  RATE_LIMITED: 'error.RATE_LIMITED',
  VERSION_UNSUPPORTED: 'error.VERSION_UNSUPPORTED',
  WORKSPACE_NOT_EMPTY: 'error.WORKSPACE_NOT_EMPTY',
  PROJECT_NOT_EMPTY: 'error.PROJECT_NOT_EMPTY',
  CREDENTIAL_LIMIT_REACHED: 'error.CREDENTIAL_LIMIT_REACHED',
  BACKUP_IN_PROGRESS: 'error.BACKUP_IN_PROGRESS',
  RESTORE_IN_PROGRESS: 'error.RESTORE_IN_PROGRESS',
  RESTORE_REJECTED: 'error.RESTORE_REJECTED',
  RESTORE_FAILED: 'error.RESTORE_FAILED',
  INTERNAL_ERROR: 'error.INTERNAL_ERROR',
  NETWORK_ERROR: 'error.NETWORK_ERROR',
  UNKNOWN_ERROR: 'error.UNKNOWN_ERROR',
};

export interface ErrorInfo {
  code: ClientErrorCode | null;
  message: string;
  /** 契约字段级错误的字段名；页面据此把文案落到对应表单项。 */
  field: string | null;
}

function readField(source: unknown): string | null {
  if (typeof source !== 'object' || source === null) return null;
  const record = source as Record<string, unknown>;
  if (typeof record.field === 'string' && record.field) return record.field;
  if (typeof record.details === 'object' && record.details !== null) {
    const details = record.details as Record<string, unknown>;
    if (typeof details.field === 'string' && details.field) return details.field;
  }
  if (typeof record.body === 'object' && record.body !== null) {
    return readField(record.body);
  }
  return null;
}

function messageForCode(code: string): string | null {
  const key = ERROR_TABLE[code as ClientErrorCode];
  return key ? t(key) : null;
}

export function errorInfo(error: unknown): ErrorInfo {
  if (isApiError(error)) {
    return {
      code: error.code,
      message: messageForCode(error.code) ?? error.message ?? t('error.UNKNOWN_ERROR'),
      field: error.field ?? readField(error.body) ?? null,
    };
  }

  // 今日聚合等场景直接透传契约 Error 体，而不是 ApiError 实例。
  if (typeof error === 'object' && error !== null) {
    const record = error as Record<string, unknown>;
    const code = typeof record.code === 'string' ? record.code : null;
    const mapped = code ? messageForCode(code) : null;
    const message =
      mapped ??
      (typeof record.message === 'string' && record.message
        ? record.message
        : t('error.UNKNOWN_ERROR'));
    return {
      code: (code as ClientErrorCode | null) ?? null,
      message,
      field: readField(error),
    };
  }

  if (error instanceof Error) {
    return { code: null, message: error.message, field: null };
  }
  return { code: null, message: t('error.UNKNOWN_ERROR'), field: null };
}

export function errorMessage(error: unknown): string {
  return errorInfo(error).message;
}

/** 字段级错误：仅当服务端把错误归到该字段时返回文案。 */
export function fieldError(error: unknown, field: string): string | null {
  if (error === null || error === undefined) return null;
  const info = errorInfo(error);
  return info.field === field ? info.message : null;
}
