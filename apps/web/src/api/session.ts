const TOKEN_KEY = 'todo.sessionToken';

/**
 * 会话令牌存储。契约只规定 Bearer 令牌，未规定 Web 端持久化位置；
 * 这里统一收口，后续如改 HttpOnly Cookie，只需替换本模块。
 */
export const sessionStore = {
  get(): string | null {
    try {
      return window.localStorage.getItem(TOKEN_KEY);
    } catch {
      return null;
    }
  },
  set(token: string): void {
    try {
      window.localStorage.setItem(TOKEN_KEY, token);
    } catch {
      // 隐私模式下不可写时保持内存态即可
    }
  },
  clear(): void {
    try {
      window.localStorage.removeItem(TOKEN_KEY);
    } catch {
      // 忽略
    }
  },
};
