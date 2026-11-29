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
import { api } from '../api/endpoints';
import { isApiError } from '../api/errors';
import { apiEvents } from '../api/events';
import { sessionStore } from '../api/session';
import type { Bootstrap, SessionInfo, SetupRequest } from '../api/types';
import { useHost } from '../host/HostProvider';
import { clearReturnTo } from './returnTo';

export type AuthStatus =
  | 'loading'
  | 'uninitialized'
  | 'unverified'
  | 'verified'
  | 'unsupported'
  | 'error';

interface AuthContextValue {
  status: AuthStatus;
  bootstrap: Bootstrap | null;
  session: SessionInfo | null;
  error: unknown;
  login: (password: string) => Promise<void>;
  setup: (payload: SetupRequest) => Promise<void>;
  logout: () => Promise<void>;
  refresh: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

function deviceTimezone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai';
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const { showNotice } = useHost();
  const [status, setStatus] = useState<AuthStatus>('loading');
  const [bootstrap, setBootstrap] = useState<Bootstrap | null>(null);
  const [session, setSession] = useState<SessionInfo | null>(null);
  const [error, setError] = useState<unknown>(null);

  const refresh = useCallback(async () => {
    setStatus('loading');
    setError(null);
    try {
      const boot = await api.getBootstrap();
      setBootstrap(boot);

      if (boot.state === 'uninitialized') {
        sessionStore.clear();
        setSession(null);
        setStatus('uninitialized');
        return;
      }
      if (boot.state === 'unverified') {
        sessionStore.clear();
        setSession(null);
        setStatus('unverified');
        return;
      }

      // verified 时再确认会话，顺带拿到 owner/device。
      const current = await api.getSession();
      setSession(current);
      setStatus('verified');
    } catch (caught) {
      if (isApiError(caught) && caught.code === 'UNAUTHORIZED') {
        sessionStore.clear();
        setSession(null);
        setStatus('unverified');
        return;
      }
      if (isApiError(caught) && caught.code === 'VERSION_UNSUPPORTED') {
        setError(caught);
        setStatus('unsupported');
        return;
      }
      setError(caught);
      setStatus('error');
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  useEffect(
    () =>
      apiEvents.subscribe((event) => {
        if (event.type !== 'unauthorized') return;
        sessionStore.clear();
        setSession(null);
        setStatus('unverified');
        showNotice('error.UNAUTHORIZED', 'warning');
      }),
    [showNotice],
  );

  // 会话过期兜底：窗口重新可见时校验一次会话，401 由全局事件统一清令牌并跳登录。
  const checkingRef = useRef(false);
  useEffect(() => {
    if (status !== 'verified') return;
    const check = async () => {
      if (document.visibilityState !== 'visible' || checkingRef.current) return;
      checkingRef.current = true;
      try {
        const current = await api.getSession();
        setSession(current);
      } catch {
        // 401 / 网络错误由全局事件或页面自身处理，这里不覆盖界面状态。
      } finally {
        checkingRef.current = false;
      }
    };
    window.addEventListener('focus', check);
    document.addEventListener('visibilitychange', check);
    return () => {
      window.removeEventListener('focus', check);
      document.removeEventListener('visibilitychange', check);
    };
  }, [status]);

  const login = useCallback(async (password: string) => {
    const response = await api.login(password);
    sessionStore.set(response.token);
    setSession({
      owner: { timezone: response.owner?.timezone ?? deviceTimezone() },
      device: null,
    });
    setBootstrap((previous) =>
      previous ? { ...previous, state: 'verified', timezone: response.owner?.timezone ?? previous.timezone } : previous,
    );
    setStatus('verified');
  }, []);

  const setup = useCallback(
    async (payload: SetupRequest) => {
      try {
        const response = await api.setupOwner(payload);
        sessionStore.set(response.token);
        setSession({
          owner: { timezone: response.owner?.timezone ?? payload.timezone },
          device: null,
        });
        setBootstrap((previous) =>
          previous ? { ...previous, state: 'verified', timezone: payload.timezone } : previous,
        );
        setStatus('verified');
      } catch (caught) {
        if (isApiError(caught) && caught.code === 'ALREADY_INITIALIZED') {
          await refresh();
        }
        throw caught;
      }
    },
    [refresh],
  );

  const logout = useCallback(async () => {
    try {
      await api.logout();
    } catch {
      // 本地退出优先；服务端会话不可达时也必须清空本地令牌
    } finally {
      sessionStore.clear();
      setSession(null);
      clearReturnTo();
      setBootstrap((previous) => (previous ? { ...previous, state: 'unverified' } : previous));
      setStatus('unverified');
    }
  }, []);

  const value = useMemo<AuthContextValue>(
    () => ({ status, bootstrap, session, error, login, setup, logout, refresh }),
    [status, bootstrap, session, error, login, setup, logout, refresh],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const context = useContext(AuthContext);
  if (!context) {
    throw new Error('useAuth 必须在 AuthProvider 内使用');
  }
  return context;
}
