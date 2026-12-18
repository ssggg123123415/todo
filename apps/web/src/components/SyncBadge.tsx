import { t } from '../i18n/messages';
import { useHost } from '../host/HostProvider';
import { syncStatusLabel } from '../utils/labels';
import { resolveSyncStatus } from '../utils/syncStatus';

export function SyncBadge() {
  const { syncState } = useHost();
  // GAP-05：认证暂停期间徽标显示暂停与原因，不再单独显示「已同步」。
  const display = resolveSyncStatus(syncState);
  const label = syncState ? syncStatusLabel(display) : t('sync.offline');
  const pending = syncState?.pendingCount ?? 0;
  const dotState = display.paused ? 'paused' : display.state;

  return (
    <span
      className="sync-badge"
      title={
        pending > 0 ? `${label} · ${t('settings.pendingCount')}：${pending}` : label
      }
    >
      <span className={`sync-dot sync-dot-${dotState}`} aria-hidden="true" />
      {label}
      {pending > 0 ? ` · ${pending}` : ''}
    </span>
  );
}
