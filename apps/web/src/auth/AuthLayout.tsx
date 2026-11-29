import type { ReactNode } from 'react';
import { t } from '../i18n/messages';

export function AuthLayout({ children }: { children: ReactNode }) {
  return (
    <div className="auth-shell">
      <div className="auth-card">
        <div className="auth-brand">
          <span className="brand-mark" aria-hidden="true">
            中
          </span>
          <div>
            <div className="brand-name">{t('app.name')}</div>
            <div className="brand-sub">{t('app.tagline')}</div>
          </div>
        </div>
        {children}
        <div className="auth-footer">{t('app.contract')}</div>
      </div>
    </div>
  );
}
