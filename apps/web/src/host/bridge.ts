import { detectBasePath } from '../router/location';

export const SUPPORTED_BRIDGE_VERSION = 1;

/** D-7 §2.2 */
export interface HostInfo {
  hostVersion: string;
  apiVersion: string;
  bridgeVersion: number;
  platform: string;
  locale: string;
  timezone: string;
  basePath: string;
  isReadOnly: boolean;
}

export type SyncStatus = 'synced' | 'offline' | 'pending' | 'syncing' | 'conflict' | 'failed';

export interface SyncConflict {
  entityType: string;
  entityId: string;
  conflictFields: string[];
}

export interface SyncError {
  code: string;
  message: string;
  at: string;
}

/** D-7 §2.3 六态 + 游标 */
export interface SyncState {
  state: SyncStatus;
  pendingCount: number;
  conflict: SyncConflict | null;
  lastError: SyncError | null;
  pullSeq: number;
  epoch: number;
  lastSyncedAt: string | null;
}

/** D-7 §2.4 */
export interface HostMethodMap {
  'host.getInfo': HostInfo;
  'sync.getState': SyncState;
  'sync.retry': { accepted: boolean; reason?: string };
  'sync.resolveConflict': { accepted: boolean };
  'sync.getQueue': { items: unknown[]; total: number };
  'notice.consume': { consumed: boolean };
  'deeplink.open': { routed: boolean };
}

export type HostMethod = keyof HostMethodMap;

/** D-7 §2.5 */
export interface HostEventMap {
  'sync.stateChanged': SyncState;
  'deeplink.open': { url: string; route?: string };
  'notice.show': { noticeId: string; kind: string; messageKey: string };
  'host.readOnlyChanged': { isReadOnly: boolean; reason: string };
}

export type HostEventName = keyof HostEventMap;

export interface HostTransport {
  readonly kind: 'webview2' | 'injected' | 'browser';
  call<M extends HostMethod>(method: M, params?: Record<string, unknown>): Promise<HostMethodMap[M]>;
  subscribe<E extends HostEventName>(
    event: E,
    handler: (payload: HostEventMap[E]) => void,
  ): () => void;
}

/** WebView2 在宿主侧注入的最小接口 */
export interface WebView2MessageEvent {
  data: unknown;
}

export interface WebView2Host {
  postMessage(message: string): void;
  addEventListener(type: 'message', listener: (event: WebView2MessageEvent) => void): void;
  removeEventListener(type: 'message', listener: (event: WebView2MessageEvent) => void): void;
}

/** 壳层在文档就绪前注入的备用桥（D-7 §2.1） */
export interface InjectedHost {
  getHostInfo(): HostInfo;
  getSyncState?(): SyncState;
  call?<M extends HostMethod>(method: M, params?: Record<string, unknown>): Promise<HostMethodMap[M]>;
  subscribe?(event: HostEventName, handler: (payload: unknown) => void): () => void;
}

type EventHandler = (payload: unknown) => void;

function parseMessage(data: unknown): Record<string, unknown> | null {
  if (typeof data === 'string') {
    try {
      const parsed = JSON.parse(data) as unknown;
      return typeof parsed === 'object' && parsed !== null
        ? (parsed as Record<string, unknown>)
        : null;
    } catch {
      return null;
    }
  }
  return typeof data === 'object' && data !== null ? (data as Record<string, unknown>) : null;
}

function createWebView2Transport(webview: WebView2Host): HostTransport {
  let sequence = 0;
  const pending = new Map<
    number,
    { resolve: (value: unknown) => void; reject: (error: Error) => void; timer: number }
  >();
  const listeners = new Map<HostEventName, Set<EventHandler>>();

  webview.addEventListener('message', (event) => {
    const message = parseMessage(event.data);
    if (!message) return;

    if (message.type === 'event' && typeof message.event === 'string') {
      listeners.get(message.event as HostEventName)?.forEach((handler) => handler(message.payload));
      return;
    }

    if (typeof message.id !== 'number') return;
    const entry = pending.get(message.id);
    if (!entry) return;
    pending.delete(message.id);
    window.clearTimeout(entry.timer);

    if (message.ok === true) {
      entry.resolve(message.result);
      return;
    }
    const error = message.error as { code?: string; message?: string } | undefined;
    entry.reject(new Error(error?.message ?? error?.code ?? '宿主命令失败'));
  });

  return {
    kind: 'webview2',
    call<M extends HostMethod>(method: M, params?: Record<string, unknown>) {
      return new Promise<HostMethodMap[M]>((resolve, reject) => {
        sequence += 1;
        const id = sequence;
        const timer = window.setTimeout(() => {
          pending.delete(id);
          reject(new Error(`宿主命令超时：${method}`));
        }, 8000);
        pending.set(id, { resolve: resolve as (value: unknown) => void, reject, timer });
        webview.postMessage(JSON.stringify({ id, type: 'request', method, params }));
      });
    },
    subscribe<E extends HostEventName>(
      event: E,
      handler: (payload: HostEventMap[E]) => void,
    ): () => void {
      let handlers = listeners.get(event);
      if (!handlers) {
        handlers = new Set();
        listeners.set(event, handlers);
      }
      const wrapped = handler as EventHandler;
      handlers.add(wrapped);
      return () => {
        handlers?.delete(wrapped);
      };
    },
  };
}

function createInjectedTransport(host: InjectedHost): HostTransport {
  const listeners = new Map<HostEventName, Set<EventHandler>>();
  return {
    kind: 'injected',
    async call<M extends HostMethod>(
      method: M,
      params?: Record<string, unknown>,
    ): Promise<HostMethodMap[M]> {
      if (host.call) {
        return host.call(method, params);
      }
      if (method === 'host.getInfo') {
        return host.getHostInfo() as HostMethodMap[M];
      }
      if (method === 'sync.getState' && host.getSyncState) {
        return host.getSyncState() as HostMethodMap[M];
      }
      if (method === 'notice.consume') {
        return { consumed: true } as HostMethodMap[M];
      }
      throw new Error(`注入宿主未提供命令：${method}`);
    },
    subscribe<E extends HostEventName>(
      event: E,
      handler: (payload: HostEventMap[E]) => void,
    ): () => void {
      if (host.subscribe) {
        return host.subscribe(event, handler as EventHandler);
      }
      let handlers = listeners.get(event);
      if (!handlers) {
        handlers = new Set();
        listeners.set(event, handlers);
      }
      const wrapped = handler as EventHandler;
      handlers.add(wrapped);
      return () => {
        handlers?.delete(wrapped);
      };
    },
  };
}

function createBrowserTransport(): HostTransport {
  const listeners = new Map<HostEventName, Set<EventHandler>>();
  const hostInfo: HostInfo = {
    hostVersion: 'dev-browser',
    apiVersion: import.meta.env.VITE_API_VERSION ?? '1',
    bridgeVersion: SUPPORTED_BRIDGE_VERSION,
    platform: 'windows',
    locale: 'zh-CN',
    timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai',
    basePath: detectBasePath(),
    isReadOnly: false,
  };
  let syncState: SyncState = {
    state: 'synced',
    pendingCount: 0,
    conflict: null,
    lastError: null,
    pullSeq: 124,
    epoch: 3,
    lastSyncedAt: new Date().toISOString(),
  };

  const emit = (event: HostEventName, payload: unknown) => {
    listeners.get(event)?.forEach((handler) => handler(payload));
  };

  return {
    kind: 'browser',
    async call<M extends HostMethod>(
      method: M,
      params?: Record<string, unknown>,
    ): Promise<HostMethodMap[M]> {
      void params;
      switch (method) {
        case 'host.getInfo':
          return hostInfo as HostMethodMap[M];
        case 'sync.getState':
          return syncState as HostMethodMap[M];
        case 'sync.retry': {
          if (syncState.state === 'syncing') {
            return { accepted: false, reason: 'running' } as HostMethodMap[M];
          }
          syncState = {
            ...syncState,
            state: 'synced',
            lastError: null,
            lastSyncedAt: new Date().toISOString(),
          };
          emit('sync.stateChanged', syncState);
          return { accepted: true } as HostMethodMap[M];
        }
        case 'sync.resolveConflict':
          syncState = {
            ...syncState,
            state: 'synced',
            conflict: null,
            lastSyncedAt: new Date().toISOString(),
          };
          emit('sync.stateChanged', syncState);
          return { accepted: true } as HostMethodMap[M];
        case 'sync.getQueue':
          return { items: [] as unknown[], total: 0 } as unknown as HostMethodMap[M];
        case 'notice.consume':
          return { consumed: true } as HostMethodMap[M];
        case 'deeplink.open':
          return { routed: false } as HostMethodMap[M];
      }
    },
    subscribe<E extends HostEventName>(
      event: E,
      handler: (payload: HostEventMap[E]) => void,
    ): () => void {
      let handlers = listeners.get(event);
      if (!handlers) {
        handlers = new Set();
        listeners.set(event, handlers);
      }
      const wrapped = handler as EventHandler;
      handlers.add(wrapped);
      return () => {
        handlers?.delete(wrapped);
      };
    },
  };
}

export function createHostTransport(): HostTransport {
  const webview = window.chrome?.webview;
  if (webview) return createWebView2Transport(webview);
  if (window.__TODO_HOST__) return createInjectedTransport(window.__TODO_HOST__);
  return createBrowserTransport();
}
