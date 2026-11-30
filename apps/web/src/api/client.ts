import { createHttpTransport } from './http';
import type { ApiRequest, ApiTransport } from './http';
import { createMockTransport } from './mock/transport';

/**
 * 默认走真实服务；显式设置 VITE_API_MODE=mock 才启用内存假数据。
 * 历史上默认 mock 导致验收时页面完全不发请求：数据只存在当前标签页内存、
 * 刷新即回种子数据、跨标签页/跨浏览器互不可见（PW-01）。
 */
export const API_MODE: 'mock' | 'http' = import.meta.env.VITE_API_MODE === 'mock' ? 'mock' : 'http';

export interface ApiClient {
  readonly mode: 'mock' | 'http';
  request<T>(request: ApiRequest): Promise<T>;
}

let singleton: ApiClient | null = null;

let transport: ApiTransport | null = null;

export function getApiClient(): ApiClient {
  if (!singleton) {
    transport = API_MODE === 'http' ? createHttpTransport() : createMockTransport();
    singleton = {
      mode: API_MODE,
      request: <T,>(request: ApiRequest) => transport!.request<T>(request),
    };
  }
  return singleton;
}
