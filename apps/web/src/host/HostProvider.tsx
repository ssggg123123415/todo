import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { apiEvents } from '../api/events';
import { messages, type MessageKey } from '../i18n/messages';
import { useRouter } from '../router/RouterProvider';
import { parseDeeplink } from '../router/deeplink';
import {
  createHostTransport,
  SUPPORTED_BRIDGE_VERSION,
  type HostInfo,
  type HostMethod,
  type HostMethodMap,
  type HostTransport,
  type SyncState,
} from './bridge';

export type NoticeKind = 'info' | 'warning' | 'error';

export interface UiNotice {
  id: number;
  messageKey: MessageKey;
  kind: NoticeKind;
}

interface HostContextValue {
  hostInfo: HostInfo | null;
  hostKind: HostTransport['kind'];
  syncState: SyncState | null;
  readOnly: boolean;
  readOnlyReason: string;
  notices: UiNotice[];
  showNotice: (messageKey: MessageKey, kind?: NoticeKind) => void;
  dismissNotice: (id: number) => void;
  retrySync: () => Promise<void>;
  callHost: <M extends HostMethod>(
    method: M,
    params?: Record<string, unknown>,
  ) => Promise<HostMethodMap[M]>;
}

const HostContext = createContext<HostContextValue | null>(null);

function isMessageKey(value: string): value is MessageKey {
  return value in messages;
}

function toNoticeKind(kind: string): NoticeKind {
  if (kind === 'error') return 'error';
  if (kind === 'warning') return 'warning';
  return 'info';
}

export function HostProvider({ children }: { children: ReactNode }) {
  const { navigate } = useRouter();
  const [transport] = useState(createHostTransport);
  const [hostInfo, setHostInfo] = useState<HostInfo | null>(null);
  const [syncState, setSyncState] = useState<SyncState | null>(null);
  const [readOnly, setReadOnly] = useState(false);
  const [readOnlyReason, setReadOnlyReason] = useState('');
  const [notices, setNotices] = useState<UiNotice[]>([]);
  const noticeSequence = useRef(0);
  const timers = useRef<number[]>([]);

  const showNotice = useCallback((messageKey: MessageKey, kind: NoticeKind = 'info') => {
    noticeSequence.current += 1;
    const id = noticeSequence.current;
    setNotices((previous) => {
      if (previous.some((notice) => notice.messageKey === messageKey)) return previous;
      return [...previous, { id, messageKey, kind }];
    });
    const timer = window.setTimeout(() => {
      setNotices((previous) => previous.filter((notice) => notice.id !== id));
      timers.current = timers.current.filter((item) => item !== timer);
    }, 7000);
    timers.current.push(timer);
  }, []);

  const dismissNotice = useCallback((id: number) => {
    setNotices((previous) => previous.filter((notice) => notice.id !== id));
  }, []);

  useEffect(
    () => () => {
      timers.current.forEach((timer) => window.clearTimeout(timer));
    },
    [],
  );

  useEffect(() => {
    let cancelled = false;

    transport
      .call('host.getInfo')
      .then((info) => {
        if (cancelled) return;
        setHostInfo(info);
        if (info.bridgeVersion !== SUPPORTED_BRIDGE_VERSION) {
          // D7-9：桥版本不匹配降级只读，不白屏。
          setReadOnly(true);
          setReadOnlyReason('version_unsupported');
          showNotice('notice.bridge_version_mismatch', 'warning');
        } else if (info.isReadOnly) {
          setReadOnly(true);
        }
      })
      .catch(() => {
        if (cancelled) return;
        setReadOnly(true);
        showNotice('notice.bridge_version_mismatch', 'warning');
      });

    transport
      .call('sync.getState')
      .then((state) => {
        if (!cancelled) setSyncState(state);
      })
      .catch(() => {
        // 同步状态不可用不阻塞页面
      })
      .finally(() => {
        // D-7 §2.4：首屏可交互后通知壳层，壳层才会投递待处理深链与一次性 notice。
        // 缺失该调用会导致运行中深链只入待处理队列、界面不跳转。
        void transport.call('app.ready').catch(() => {
          // 壳层未实现或暂不可用时保持页面可用
        });
      });

    const unsubscribe = [
      transport.subscribe('sync.stateChanged', (state) => setSyncState(state)),
      transport.subscribe('host.readOnlyChanged', (payload) => {
        setReadOnly(payload.isReadOnly);
        setReadOnlyReason(payload.reason ?? '');
        if (payload.isReadOnly && payload.reason !== 'offline') {
          showNotice('notice.version_unsupported', 'warning');
        }
      }),
      transport.subscribe('notice.show', (payload) => {
        const key = isMessageKey(payload.messageKey) ? payload.messageKey : 'error.UNKNOWN_ERROR';
        showNotice(key, toNoticeKind(payload.kind));
        // D-7 §2.6：展示后消费，首次 true，重复 false。
        void transport.call('notice.consume', { noticeId: payload.noticeId }).catch(() => {
          // 消费失败不阻塞页面
        });
      }),
      transport.subscribe('deeplink.open', (payload) => {
        const directRoute =
          payload.route && payload.route.startsWith('/') && !payload.route.startsWith('//')
            ? payload.route
            : null;
        const parsed = parseDeeplink(payload.url);
        const path = directRoute ?? (parsed.ok ? parsed.path : null);
        if (!path) {
          showNotice('notice.deeplink_invalid', 'warning');
          navigate('/today', { replace: true });
          return;
        }
        navigate(path, { replace: true });
      }),
    ];

    return () => {
      cancelled = true;
      unsubscribe.forEach((off) => off());
    };
  }, [transport, navigate, showNotice]);

  useEffect(
    () =>
      apiEvents.subscribe((event) => {
        if (event.type === 'readonly') {
          setReadOnly(true);
          setReadOnlyReason('version_unsupported');
          showNotice('notice.version_unsupported', 'warning');
        }
        if (event.type === 'restore-in-progress') {
          showNotice('notice.restore_in_progress', 'info');
        }
      }),
    [showNotice],
  );

  const retrySync = useCallback(async () => {
    try {
      const result = await transport.call('sync.retry');
      if (!result.accepted) showNotice('sync.syncing', 'info');
    } catch {
      showNotice('error.INTERNAL_ERROR', 'error');
    }
  }, [transport, showNotice]);

  const value = useMemo<HostContextValue>(
    () => ({
      hostInfo,
      hostKind: transport.kind,
      syncState,
      readOnly,
      readOnlyReason,
      notices,
      showNotice,
      dismissNotice,
      retrySync,
      callHost: transport.call,
    }),
    [
      hostInfo,
      transport,
      transport.kind,
      syncState,
      readOnly,
      readOnlyReason,
      notices,
      showNotice,
      dismissNotice,
      retrySync,
    ],
  );

  return <HostContext.Provider value={value}>{children}</HostContext.Provider>;
}

export function useHost(): HostContextValue {
  const context = useContext(HostContext);
  if (!context) {
    throw new Error('useHost 必须在 HostProvider 内使用');
  }
  return context;
}
