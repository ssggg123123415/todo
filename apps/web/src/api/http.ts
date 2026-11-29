import { ApiError } from './errors';
import { apiEvents } from './events';
import { sessionStore } from './session';

export type HttpMethod = 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE';

export type QueryValue = string | number | boolean | null | undefined;

export interface ApiRequest {
  method: HttpMethod;
  path: string;
  query?: Record<string, QueryValue>;
  body?: unknown;
  /** 文件上传等非 JSON 请求体；提供时忽略 body 与 JSON Content-Type。 */
  rawBody?: BodyInit;
  /** 下载类接口返回二进制。 */
  responseType?: 'json' | 'blob';
  idempotencyKey?: string;
}

export interface ApiTransport {
  readonly kind: 'mock' | 'http';
  request<T>(request: ApiRequest): Promise<T>;
}

function safeJson(text: string): unknown {
  try {
    return JSON.parse(text) as unknown;
  } catch {
    return text;
  }
}

/** 登录/初始化/引导请求的 401 属于业务结果，不触发全局跳登录。 */
function isAuthEntryPoint(path: string): boolean {
  return path === '/auth/login' || path === '/setup' || path === '/bootstrap';
}

export function newIdempotencyKey(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `web-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

export function createHttpTransport(): ApiTransport {
  const baseUrl = import.meta.env.VITE_API_BASE_URL ?? '/api';
  const apiVersion = import.meta.env.VITE_API_VERSION ?? '1';

  return {
    kind: 'http',
    async request<T>(request: ApiRequest): Promise<T> {
      const url = new URL(`${baseUrl}${request.path}`, window.location.origin);
      if (request.query) {
        Object.entries(request.query).forEach(([key, value]) => {
          if (value !== undefined && value !== null) {
            url.searchParams.set(key, String(value));
          }
        });
      }

      const headers = new Headers();
      // D-3：业务端点必填 X-Api-Version，由客户端壳层统一注入。
      headers.set('X-Api-Version', apiVersion);
      const token = sessionStore.get();
      if (token) headers.set('Authorization', `Bearer ${token}`);
      const useRawBody = request.rawBody !== undefined;
      if (request.body !== undefined && !useRawBody) {
        headers.set('Content-Type', 'application/json');
      }
      if (request.idempotencyKey) headers.set('Idempotency-Key', request.idempotencyKey);

      let response: Response;
      try {
        response = await fetch(url.toString(), {
          method: request.method,
          headers,
          body: useRawBody
            ? request.rawBody
            : request.body === undefined
              ? undefined
              : JSON.stringify(request.body),
        });
      } catch {
        throw new ApiError(0, 'NETWORK_ERROR', '无法连接到服务');
      }

      if (response.status === 204) {
        return undefined as T;
      }

      if (!response.ok) {
        const text = await response.text();
        const data = text ? safeJson(text) : undefined;
        const error = ApiError.fromResponse(response.status, data);
        if (response.status === 401 && !isAuthEntryPoint(request.path)) {
          apiEvents.emit({ type: 'unauthorized', path: request.path });
        }
        if (response.status === 426) {
          apiEvents.emit({ type: 'readonly', reason: error.code });
        }
        if (error.code === 'RESTORE_IN_PROGRESS') {
          apiEvents.emit({ type: 'restore-in-progress' });
        }
        throw error;
      }

      if (request.responseType === 'blob') {
        return (await response.blob()) as T;
      }

      const text = await response.text();
      const data = text ? safeJson(text) : undefined;
      return data as T;
    },
  };
}
