import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { App } from './App';
import { AuthProvider } from './auth/AuthProvider';
import { HostProvider } from './host/HostProvider';
import { RouterProvider } from './router/RouterProvider';
import './styles/tokens.css';
import './styles/global.css';

const container = document.getElementById('root');
if (!container) {
  throw new Error('未找到 #root 挂载点');
}

createRoot(container).render(
  <StrictMode>
    <RouterProvider>
      <HostProvider>
        <AuthProvider>
          <App />
        </AuthProvider>
      </HostProvider>
    </RouterProvider>
  </StrictMode>,
);
