export type ApiEvent =
  | { type: 'unauthorized'; path: string }
  | { type: 'readonly'; reason: string }
  | { type: 'restore-in-progress' };

type ApiEventListener = (event: ApiEvent) => void;

const listeners = new Set<ApiEventListener>();

/** 请求层与 UI 的最小事件通道：426 只读、恢复期写入拦截等全局信号。 */
export const apiEvents = {
  emit(event: ApiEvent): void {
    listeners.forEach((listener) => listener(event));
  },
  subscribe(listener: ApiEventListener): () => void {
    listeners.add(listener);
    return () => {
      listeners.delete(listener);
    };
  },
};
