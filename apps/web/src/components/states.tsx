import type { ReactNode } from 'react';
import type { ModuleName } from '../api/types';
import { t } from '../i18n/messages';
import { Link } from '../router/RouterProvider';
import { errorMessage } from '../utils/errorText';
import { moduleLabel } from '../utils/labels';

export function LoadingState({ label, rows = 3 }: { label?: string; rows?: number }) {
  return (
    <div className="state state-loading" role="status" aria-live="polite">
      <span className="sr-only">{label ?? t('state.loading')}</span>
      <div className="skeleton-stack" aria-hidden="true">
        {Array.from({ length: rows }, (_, index) => (
          <div className="skeleton" key={index} />
        ))}
      </div>
    </div>
  );
}

export function ErrorState({
  error,
  onRetry,
  title,
}: {
  error: unknown;
  onRetry?: () => void;
  title?: string;
}) {
  return (
    <div className="state state-error" role="alert">
      <div className="state-title">{title ?? t('state.errorTitle')}</div>
      <p className="state-desc">{errorMessage(error)}</p>
      {onRetry ? (
        <button type="button" className="btn btn-ghost btn-sm" onClick={onRetry}>
          {t('common.retry')}
        </button>
      ) : null}
    </div>
  );
}

export function EmptyState({
  title,
  description,
  action,
}: {
  title?: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="state state-empty">
      <div className="state-title">{title ?? t('state.emptyTitle')}</div>
      {description ? <p className="state-desc">{description}</p> : null}
      {action}
    </div>
  );
}

export function ModuleDisabledState({ module }: { module: ModuleName }) {
  return (
    <div className="state state-disabled">
      <div className="state-title">{t('state.disabledTitle')}</div>
      <p className="state-desc">
        {moduleLabel(module)}
        {t('common.moduleDisabled')}
      </p>
      <Link className="btn btn-ghost btn-sm" to="/today">
        {t('state.backToToday')}
      </Link>
    </div>
  );
}
