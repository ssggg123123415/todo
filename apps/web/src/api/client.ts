import { createHttpTransport } from './http';
import type { ApiRequest, ApiTransport } from './http';
import { createMockTransport } from './mock/transport';

/** 默认 mock；显式设置 VITE_API_MODE=http 时走真实服务。 */
export const API_MODE: 'mock' | 'http' = import.meta.env.VITE_API_MODE === 'http' ? 'http' : 'mock';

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
