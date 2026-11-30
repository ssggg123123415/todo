import { defineConfig, loadEnv } from 'vite';
import react from '@vitejs/plugin-react';

// basePath 由 Windows 壳层在运行时注入（window.__TODO_BASE_PATH__）；
// 构建产物部署在子路径时，用 `vite build --base=/app/` 覆盖静态资源前缀。
export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '');
  const proxyTarget = env.API_PROXY_TARGET || process.env.API_PROXY_TARGET || 'http://127.0.0.1:8081';

  return {
    // 壳层把产物嵌到任意 basePath 下，使用相对资源路径；路由为扁平路径 + 查询参数。
    base: './',
    plugins: [react()],
    server: {
      // 显式绑定 IPv4 回环：Windows 下 Node 默认把 localhost 解析为 ::1，
      // 只监听 [::1] 会导致 http://127.0.0.1:5173 连接被拒（UI 验收现场已复现）。
      // 浏览器访问 localhost 时会对 ::1 失败后回退到 127.0.0.1，两种写法均可用。
      host: '127.0.0.1',
      port: 5173,
      proxy: {
        // 真实联调时把 /api 转发到本机任务域服务；mock 模式不经过代理。
        '/api': {
          target: proxyTarget,
          changeOrigin: true,
        },
      },
    },
  };
});
