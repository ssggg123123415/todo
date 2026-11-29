const RETURN_TO_KEY = 'todo.auth.returnTo';

/** 只允许站内绝对路径，且不回跳登录/初始化页，避免开放重定向与循环。 */
export function isSafeReturnTo(path: string | null | undefined): path is string {
  if (!path || !path.startsWith('/') || path.startsWith('//')) return false;
  const pathname = path.split('?')[0];
  return pathname !== '/login' && pathname !== '/setup';
}

export function rememberReturnTo(path: string): void {
  if (!isSafeReturnTo(path)) return;
  try {
    window.sessionStorage.setItem(RETURN_TO_KEY, path);
  } catch {
    // 隐私模式下不可写时仅依赖 query 参数
  }
}

export function clearReturnTo(): void {
  try {
    window.sessionStorage.removeItem(RETURN_TO_KEY);
  } catch {
    // 忽略
  }
}

export function consumeReturnTo(queryValue?: string | null): string {
  const candidates = [queryValue, readStored()];
  for (const candidate of candidates) {
    if (isSafeReturnTo(candidate)) {
      clearReturnTo();
      return candidate;
    }
  }
  clearReturnTo();
  return '/today';
}

function readStored(): string | null {
  try {
    return window.sessionStorage.getItem(RETURN_TO_KEY);
  } catch {
    return null;
  }
}
