export type RouterMode = 'history' | 'hash';

function normalizeBase(base: string): string {
  if (!base || base === '/') return '';
  return base.replace(/\/+$/, '');
}

/** D-7 §1.2：basePath 优先取壳层注入，其次取 <base href>。 */
export function detectBasePath(): string {
  if (typeof window === 'undefined') return '';
  const injected = window.__TODO_BASE_PATH__;
  if (typeof injected === 'string') return normalizeBase(injected);
  const baseHref = document.querySelector('base')?.getAttribute('href');
  if (baseHref) {
    try {
      return normalizeBase(new URL(baseHref, window.location.origin).pathname);
    } catch {
      return '';
    }
  }
  return '';
}

/** 文件协议与已有 #/ 前缀使用 hash 路由，其余使用 history 路由。 */
export function detectMode(): RouterMode {
  if (typeof window === 'undefined') return 'history';
  if (window.location.protocol === 'file:') return 'hash';
  if (window.location.hash.startsWith('#/')) return 'hash';
  return 'history';
}

/** 同时解析 history 与 hash 两种形态；history 形态先剥离 basePath。 */
export function readPath(): string {
  if (typeof window === 'undefined') return '/today';
  const { pathname, hash } = window.location;
  if (hash.startsWith('#/')) return hash.slice(1);

  const base = detectBasePath();
  let path = pathname || '/';
  if (base && (path === base || path.startsWith(`${base}/`))) {
    path = path.slice(base.length) || '/';
  }
  // /tasks?taskId=xxx 这类深链依赖查询参数，history 形态必须保留 search。
  return `${path}${window.location.search}`;
}

export function buildHref(path: string, mode: RouterMode, basePath: string): string {
  if (mode === 'hash') return `#${path}`;
  return `${basePath}${path}` || '/';
}
