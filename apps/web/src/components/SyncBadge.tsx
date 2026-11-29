import { t } from '../i18n/messages';
import { useHost } from '../host/HostProvider';
import { syncLabel } from '../utils/labels';

export function SyncBadge() {
  const { syncState } = useHost();
  const state = syncState?.state ?? 'offline';
  const label = syncState ? syncLabel(state) : t('sync.offline');
  const pending = syncState?.pendingCount ?? 0;

  return (
    <span
      className="sync-badge"
      title={pending > 0 ? `${t('settings.pendingCount')}：${pending}` : label}
    >
      <span className={`sync-dot sync-dot-${state}`} aria-hidden="true" />
      {label}
      {pending > 0 ? ` · ${pending}` : ''}
    </span>
  );
}
