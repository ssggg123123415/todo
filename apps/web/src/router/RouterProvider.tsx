import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type AnchorHTMLAttributes,
  type ReactNode,
} from 'react';
import { buildHref, detectBasePath, detectMode, readPath, type RouterMode } from './location';
import { parseRoute, type AppRoute } from './paths';

interface NavigateOptions {
  replace?: boolean;
}

interface RouterContextValue {
  route: AppRoute;
  mode: RouterMode;
  basePath: string;
  navigate: (to: string, options?: NavigateOptions) => void;
  href: (to: string) => string;
}

const RouterContext = createContext<RouterContextValue | null>(null);

export function RouterProvider({ children }: { children: ReactNode }) {
  const basePath = useMemo(detectBasePath, []);
  const mode = useMemo(detectMode, []);
  const [path, setPath] = useState(readPath);

  useEffect(() => {
    const sync = () => setPath(readPath());
    window.addEventListener('popstate', sync);
    window.addEventListener('hashchange', sync);
    return () => {
      window.removeEventListener('popstate', sync);
      window.removeEventListener('hashchange', sync);
    };
  }, []);

  const navigate = useCallback(
    (to: string, options?: NavigateOptions) => {
      if (mode === 'hash') {
        if (options?.replace) {
          const next = `${window.location.pathname}${window.location.search}#${to}`;
          window.history.replaceState(null, '', next);
          setPath(readPath());
        } else {
          // 赋值 hash 会触发 hashchange，由监听器统一更新路由状态。
          window.location.hash = to;
        }
        return;
      }

      const next = `${basePath}${to}` || '/';
      if (options?.replace) {
        window.history.replaceState(null, '', next);
      } else {
        window.history.pushState(null, '', next);
      }
      setPath(readPath());
    },
    [mode, basePath],
  );

  const href = useCallback((to: string) => buildHref(to, mode, basePath), [mode, basePath]);

  const value = useMemo<RouterContextValue>(
    () => ({ route: parseRoute(path), mode, basePath, navigate, href }),
    [path, mode, basePath, navigate, href],
  );

  return <RouterContext.Provider value={value}>{children}</RouterContext.Provider>;
}

export function useRouter(): RouterContextValue {
  const context = useContext(RouterContext);
  if (!context) {
    throw new Error('useRouter 必须在 RouterProvider 内使用');
  }
  return context;
}

interface LinkProps extends Omit<AnchorHTMLAttributes<HTMLAnchorElement>, 'href'> {
  to: string;
  current?: boolean;
}

export function Link({ to, current, onClick, children, ...rest }: LinkProps) {
  const { href, navigate } = useRouter();

  return (
    <a
      {...rest}
      href={href(to)}
      aria-current={current ? 'page' : undefined}
      onClick={(event) => {
        onClick?.(event);
        if (
          event.defaultPrevented ||
          event.button !== 0 ||
          event.metaKey ||
          event.ctrlKey ||
          event.shiftKey ||
          event.altKey
        ) {
          return;
        }
        event.preventDefault();
        navigate(to);
      }}
    >
      {children}
    </a>
  );
}
