import type { InjectedHost, WebView2Host } from '../host/bridge';

declare global {
  interface Window {
    /** D-7 §1.2：壳层注入的 Web 资源基础路径（如 /app） */
    __TODO_BASE_PATH__?: string;
    /** D-7 §2.1：文档就绪前注入的备用宿主桥 */
    __TODO_HOST__?: InjectedHost;
    /** WebView2 运行时注入 */
    chrome?: {
      webview?: WebView2Host;
    };
  }
}

export {};
