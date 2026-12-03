import { useEffect, type ReactNode } from 'react';
import { AuthLayout } from './auth/AuthLayout';
import { useAuth } from './auth/AuthProvider';
import { consumeReturnTo, rememberReturnTo } from './auth/returnTo';
import { NoticeHost } from './components/NoticeHost';
import { ReadOnlyBanner } from './components/ReadOnlyBanner';
import { LoadingState } from './components/states';
import { useHost } from './host/HostProvider';
import { AppShell } from './layout/AppShell';
import { BackupPage } from './pages/BackupPage';
import { CapturePage } from './pages/CapturePage';
import { FinancePage } from './pages/FinancePage';
import { HealthPage } from './pages/HealthPage';
import { LoginPage } from './pages/LoginPage';
import { McpPage } from './pages/McpPage';
import { SettingsPage } from './pages/SettingsPage';
import { SetupPage } from './pages/SetupPage';
import { TasksPage } from './pages/TasksPage';
import { TodayPage } from './pages/TodayPage';
import { t } from './i18n/messages';
import { useRouter } from './router/RouterProvider';
import { isPageRouteName, type RouteName } from './router/paths';
import { errorMessage } from './utils/errorText';

function pageFor(name: RouteName) {
  switch (name) {
    case 'today':
      return <TodayPage />;
    case 'tasks':
      return <TasksPage />;
    case 'capture':
      return <CapturePage />;
    case 'finance':
      return <FinancePage />;
    case 'health':
      return <HealthPage />;
    case 'backup':
      return <BackupPage />;
    case 'mcp':
      return <McpPage />;
    case 'settings':
      return <SettingsPage />;
  }
}

function AuthStatusCard({
  title,
  description,
  hint,
  action,
  children,
}: {
  title: string;
  description?: string;
  hint?: string;
  action?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <AuthLayout>
      <h1 className="auth-title">{title}</h1>
      {description ? <p className="auth-subtitle">{description}</p> : null}
      {hint ? <p className="auth-hint">{hint}</p> : null}
      {children}
      {action}
    </AuthLayout>
  );
}

export function App() {
  const { route, navigate } = useRouter();
  const { hostKind } = useHost();
  const auth = useAuth();
  const queryString = route.query.toString();
  const fullPath = queryString ? `${route.path}?${queryString}` : route.path;

  useEffect(() => {
    if (auth.status === 'verified') {
      if (route.name === 'unknown') {
        navigate('/today', { replace: true });
        return;
      }
      if (route.name === 'login' || route.name === 'setup') {
        navigate(consumeReturnTo(route.query.get('returnTo')), { replace: true });
      }
      return;
    }

    if (auth.status === 'unverified') {
      if (route.name === 'login') return;
      const returnTo = isPageRouteName(route.name) ? fullPath : null;
      if (returnTo) rememberReturnTo(returnTo);
      const search = returnTo ? `?returnTo=${encodeURIComponent(returnTo)}` : '';
      navigate(`/login${search}`, { replace: true });
      return;
    }

    if (auth.status === 'uninitialized' && route.name !== 'setup') {
      if (isPageRouteName(route.name)) rememberReturnTo(fullPath);
      navigate('/setup', { replace: true });
    }
  }, [auth.status, route.name, route.path, queryString, fullPath, navigate, route.query]);

  let content: ReactNode;

  switch (auth.status) {
    case 'loading':
      content = (
        <AuthStatusCard title={t('auth.loading')}>
          <LoadingState rows={2} />
        </AuthStatusCard>
      );
      break;
    case 'uninitialized':
      content = (
        <AuthLayout>
          <SetupPage />
        </AuthLayout>
      );
      break;
    case 'unverified':
      content = (
        <AuthLayout>
          <LoginPage />
        </AuthLayout>
      );
      break;
    case 'unsupported':
      content = (
        <AuthStatusCard
          title={t('auth.unsupportedTitle')}
          description={errorMessage(auth.error)}
          hint={t('auth.unsupportedHint')}
        />
      );
      break;
    case 'error':
      // 桌面壳层首启无服务地址时仍要能进入设置页配置连接（WIN-CONN-01 C6）。
      content =
        hostKind !== 'browser' && route.name === 'settings' ? (
          <AppShell>
            <ReadOnlyBanner />
            <SettingsPage />
          </AppShell>
        ) : (
          <AuthStatusCard
            title={t('auth.errorTitle')}
            description={errorMessage(auth.error)}
            action={
              <button type="button" className="btn btn-primary" onClick={() => void auth.refresh()}>
                {t('common.retry')}
              </button>
            }
          />
        );
      break;
    case 'verified': {
      const mainName = isPageRouteName(route.name) ? route.name : null;
      if (mainName === 'capture' && route.query.get('compact') === '1') {
        content = <CapturePage compact />;
      } else {
        content = mainName ? (
          <AppShell>
            <ReadOnlyBanner />
            {pageFor(mainName)}
          </AppShell>
        ) : (
          <AuthLayout>
            <LoadingState rows={2} />
          </AuthLayout>
        );
      }
      break;
    }
  }

  return (
    <>
      {content}
      <NoticeHost />
    </>
  );
}
