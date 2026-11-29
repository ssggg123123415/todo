import type { ReactNode } from 'react';
import { NavIcon } from '../components/Icon';
import { SyncBadge } from '../components/SyncBadge';
import { useHost } from '../host/HostProvider';
import { t, type MessageKey } from '../i18n/messages';
import { Link, useRouter } from '../router/RouterProvider';
import type { RouteName } from '../router/paths';

const NAV_ITEMS: Array<{ name: RouteName; labelKey: MessageKey }> = [
  { name: 'today', labelKey: 'nav.today' },
  { name: 'tasks', labelKey: 'nav.tasks' },
  { name: 'capture', labelKey: 'nav.capture' },
  { name: 'finance', labelKey: 'nav.finance' },
  { name: 'health', labelKey: 'nav.health' },
  { name: 'backup', labelKey: 'nav.backup' },
  { name: 'mcp', labelKey: 'nav.mcp' },
  { name: 'settings', labelKey: 'nav.settings' },
];

export function AppShell({ children }: { children: ReactNode }) {
  const { route } = useRouter();
  const { readOnly } = useHost();
  const current = NAV_ITEMS.find((item) => item.name === route.name);

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <div className="brand">
          <span className="brand-mark" aria-hidden="true">
            中
          </span>
          <div className="brand-text">
            <div className="brand-name">{t('app.name')}</div>
            <div className="brand-sub">{t('app.tagline')}</div>
          </div>
        </div>

        <nav className="nav" aria-label={t('nav.label')}>
          {NAV_ITEMS.map((item) => (
            <Link
              key={item.name}
              to={`/${item.name}`}
              className="nav-link"
              current={route.name === item.name}
            >
              <NavIcon name={item.name} />
              <span>{t(item.labelKey)}</span>
            </Link>
          ))}
        </nav>

        <div className="sidebar-foot">{t('app.contract')}</div>
      </aside>

      <div className="main">
        <header className="topbar">
          <div className="topbar-title">{current ? t(current.labelKey) : t('app.name')}</div>
          <div className="topbar-meta">
            <Link className="btn btn-primary btn-sm" to="/capture">
              {t('topbar.quickAdd')}
            </Link>
            {readOnly ? <span className="badge badge-disabled">{t('common.readOnly')}</span> : null}
            <SyncBadge />
          </div>
        </header>

        <main className="content">{children}</main>
      </div>
    </div>
  );
}
