import type { ApiErrorBody } from './types';

export type ClientErrorCode = ApiErrorBody['code'] | 'NETWORK_ERROR' | 'UNKNOWN_ERROR';

interface ApiErrorOptions {
  field?: string | null;
  details?: Record<string, unknown>;
  body?: unknown;
}

/**
 * 统一错误：HTTP 非 2xx 一律转成 ApiError，保留契约错误码与字段。
 * 页面只需要按 code / status 分支，不直接解析响应体。
 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: ClientErrorCode;
  readonly field: string | null;
  readonly details?: Record<string, unknown>;
  readonly body?: unknown;

  constructor(status: number, code: ClientErrorCode, message: string, options: ApiErrorOptions = {}) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.field = options.field ?? null;
    this.details = options.details;
    this.body = options.body;
  }

  static fromResponse(status: number, body: unknown): ApiError {
    const envelope = readErrorEnvelope(body);
    if (!envelope) {
      return new ApiError(status, 'UNKNOWN_ERROR', `请求失败（HTTP ${status}）`, { body });
    }
    return new ApiError(status, envelope.code, envelope.message, {
      field: envelope.field ?? null,
      details: envelope.details,
      body,
    });
  }
}

function readErrorEnvelope(body: unknown): ApiErrorBody | null {
  if (typeof body !== 'object' || body === null) return null;
  const record = body as Record<string, unknown>;
  if (typeof record.code !== 'string' || typeof record.message !== 'string') return null;
  return body as ApiErrorBody;
}

export function isApiError(error: unknown): error is ApiError {
  return error instanceof ApiError;
}

export function isModuleDisabledError(error: unknown): boolean {
  return isApiError(error) && error.code === 'MODULE_DISABLED';
}
