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
  at?: string;
}

/** D-7 §2.3 队列按状态实时计数 */
export interface SyncCounts {
  pending: number;
  submitting: number;
  failed: number;
  conflict: number;
  total: number;
}

/** 后台自动认证暂停：invalid_password 为凭据错误，account_locked 为账号锁定 */
export interface SyncAuthError {
  code: string;
  message: string;
  source?: string;
  retryAt?: string | null;
  retryAfterSeconds?: number;
}

/** D-7 §2.3 六态 + 游标 */
export interface SyncState {
  state: SyncStatus;
  pendingCount: number;
  counts?: SyncCounts;
  conflict: SyncConflict | null;
  lastError: SyncError | null;
  authError?: SyncAuthError | null;
  pullSeq: number;
  epoch: number;
  lastSyncedAt: string | null;
  /** GAP-04：本机已确认解绑并停止自动同步（客户端扩展字段，非 D-7）。 */
  deviceUnbound?: boolean;
}

/** D-7 §2.7 */
export interface SettingsSnapshot {
  serverUrl: string;
  autostart: boolean;
  autostartError: string | null;
  hotkey: string;
  hotkeyActive: boolean;
  hotkeyError: string | null;
  basePath: string;
  locale: string;
  timezone: string | null;
  hasPassword: boolean;
}

/** D-7 §2.7 连接测试错误码闭集 */
export type ConnectionErrorCode =
  | 'invalid_url'
  | 'insecure_url'
  | 'unreachable'
  | 'version_unsupported'
  | 'server_uninitialized'
  | 'invalid_password'
  | 'account_locked'
  | 'rate_limited'
  | 'unexpected';

export interface ConnectionTestSuccess {
  ok: true;
  serverUrl: string;
  latencyMs: number;
  apiCompatible: boolean;
  state: string;
  timezone: string | null;
  serverTime: string;
  authenticated: boolean;
}

export interface ConnectionTestFailure {
  ok: false;
  code: ConnectionErrorCode;
  message: string;
  retryAfterSeconds?: number;
}

export type ConnectionTestResult = ConnectionTestSuccess | ConnectionTestFailure;

/** CAP-GAP-06：模块开关桥命令（客户端扩展）。 */
export interface ModuleItemState {
  module: string;
  enabled: boolean | null;
  updatedAt: string | null;
}

export interface ModuleListResult {
  available: boolean;
  reason?: string;
  message?: string;
  items: ModuleItemState[];
}

export interface ModuleSetResult {
  applied: boolean;
  blocked?: boolean;
  reason?: string;
  message?: string;
  pendingCount?: number;
  hasDraft?: boolean;
  items: ModuleItemState[];
}

/** GAP-04：确认解绑的本地断言结果（客户端扩展，非 D-7）。 */
export interface DeviceUnbindCounts {
  pending: number;
  submitting: number;
  failed: number;
  conflict: number;
  total: number;
}

export interface DeviceConfirmUnbindResult {
  confirmed: boolean;
  /** true 表示本地队列/草稿非空或服务端否决断言，未发起或未完成解绑。 */
  blocked?: boolean;
  reason?: string;
  message?: string;
  /** 阻断时的本地排队总数（pending + submitting + failed + conflict）。 */
  pendingCount?: number;
  counts?: DeviceUnbindCounts;
  hasDraft?: boolean;
  /** 解绑已生效但本地解绑状态保存失败时的提示。 */
  warning?: string;
}

/** D-7 §2.4 capture.parse：ParserOutput 加本地判定字段 */
export interface CapturePreview {
  raw: string;
  module: string | null;
  fields: unknown;
  missing: string[];
  ambiguous: Array<{ field: string; options: Array<{ value: string; label: string }> }>;
  moduleEnabled: boolean;
  complete: boolean;
  source: 'server' | 'local' | string;
  pendingConfirmation?: boolean;
  unresolved?: string[];
  note?: string;
}

/** D-7 §2.4 capture.commit 的入队操作摘要 */
export interface CaptureOperation {
  clientOperationId: string;
  entityType: string;
  action: string;
  entityId: string;
  tempId: string;
}

/** GAP-01：确认表单回传的任务字段（客户端扩展，非契约） */
export type CaptureCommitFields = {
  title: string;
  dueDate?: string | null;
  dueTime?: string | null;
  priority?: string | null;
  projectId?: string | null;
  workspaceId?: string | null;
  projectName?: string | null;
};

/** GAP-01：capture.commit 可选参数；缺省时不传 fields，壳层保持原重解析行为 */
export type CaptureCommitParams = {
  text: string;
  projectId?: string;
  workspaceId?: string;
  clientOperationId?: string;
  fields?: CaptureCommitFields;
};

export type CaptureCommitResult =
  | {
      queued: true;
      preview: CapturePreview;
      pendingCount: number;
      operation: CaptureOperation;
      /** 同一 clientOperationId 重试命中既有队列行时为 true，不新增行 */
      duplicate?: boolean;
    }
  | {
      queued: false;
      draft: true;
      preview: CapturePreview;
      pendingCount?: number;
      error?: string;
    };

/** D-7 §2.4 */
export interface HostMethodMap {
  'host.getInfo': HostInfo;
  'sync.getState': SyncState;
  'sync.retry': { accepted: true; retried: number } | { accepted: false; reason: string };
  'sync.resolveConflict': { accepted: boolean };
  'sync.getQueue': { items: unknown[]; total: number };
  'capture.parse': CapturePreview;
  'capture.commit': CaptureCommitResult;
  'capture.getDraft': { text: string };
  'capture.saveDraft': { saved: boolean };
  'capture.clearDraft': { cleared: boolean };
  'capture.close': { closed: boolean };
  'capture.openMain': { opened: boolean };
  'notice.consume': { consumed: boolean };
  'deeplink.open': { routed: boolean };
  'app.ready': { ready: boolean };
  'settings.get': SettingsSnapshot;
  'settings.saveConnection': { saved: boolean };
  'settings.testConnection': ConnectionTestResult;
  'settings.setAutostart': { enabled: boolean; error?: string };
  'settings.setHotkey': { hotkey: string; active: boolean; error?: string };
  'modules.list': ModuleListResult;
  'modules.setEnabled': ModuleSetResult;
  'device.confirmUnbind': DeviceConfirmUnbindResult;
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
        // 注入桥回推的是 {type:'event', event, payload} 信封，需解包后再交给订阅方。
        return host.subscribe(event, (payload: unknown) => {
          const envelope = payload as { type?: unknown; payload?: unknown } | null;
          const value =
            envelope && typeof envelope === 'object' && envelope.type === 'event'
              ? envelope.payload
              : payload;
          handler(value as HostEventMap[E]);
        });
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

  const capturePreview = (text: string): CapturePreview => ({
    raw: text,
    module: text.trim() ? 'tasks' : null,
    fields: {},
    missing: [],
    ambiguous: [],
    moduleEnabled: true,
    complete: text.trim() !== '',
    source: 'local',
  });

  return {
    kind: 'browser',
    async call<M extends HostMethod>(
      method: M,
      params?: Record<string, unknown>,
    ): Promise<HostMethodMap[M]> {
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
          return { accepted: true, retried: 0 } as HostMethodMap[M];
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
        case 'app.ready':
          return { ready: true } as HostMethodMap[M];
        case 'settings.setAutostart':
          return { enabled: params?.enabled === true } as HostMethodMap[M];
        case 'settings.setHotkey': {
          const hotkey = typeof params?.hotkey === 'string' ? params.hotkey.trim() : '';
          return { hotkey, active: hotkey !== '' } as HostMethodMap[M];
        }
        case 'capture.parse': {
          const text = typeof params?.text === 'string' ? params.text : '';
          return capturePreview(text) as HostMethodMap[M];
        }
        case 'capture.commit': {
          const text = typeof params?.text === 'string' ? params.text : '';
          const preview = capturePreview(text);
          if (!preview.complete) {
            return {
              queued: false,
              draft: true,
              preview,
              pendingCount: 0,
            } as HostMethodMap[M];
          }
          const operationId = `mock-${Date.now().toString(36)}`;
          return {
            queued: true,
            preview,
            pendingCount: 0,
            operation: {
              clientOperationId: operationId,
              entityType: 'task',
              action: 'create',
              entityId: `tmp_${operationId}`,
              tempId: `tmp_${operationId}`,
            },
          } as HostMethodMap[M];
        }
        case 'capture.getDraft':
          return { text: '' } as HostMethodMap[M];
        case 'capture.saveDraft':
          return { saved: true } as HostMethodMap[M];
        case 'capture.clearDraft':
          return { cleared: true } as HostMethodMap[M];
        case 'capture.close':
          return { closed: true } as HostMethodMap[M];
        case 'capture.openMain':
          return { opened: false } as HostMethodMap[M];
      }
      // settings.get / saveConnection / testConnection 只在桌面壳层可用；
      // 浏览器模式由页面按 transport.kind 隐藏入口。
      throw new Error(`浏览器模式不支持宿主命令：${method}`);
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
  const injected = window.__TODO_HOST__;
  // D-7 §2.1：壳层经 __TODO_HOST_DISPATCH__ 回推响应，只有注入桥的 request
  // 持有对应的 pending 表；此时必须走注入桥，否则所有调用都会超时。
  if (injected && typeof injected.call === 'function') return createInjectedTransport(injected);
  const webview = window.chrome?.webview;
  if (webview) return createWebView2Transport(webview);
  if (injected) return createInjectedTransport(injected);
  return createBrowserTransport();
}
