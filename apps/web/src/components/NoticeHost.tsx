import { t } from '../i18n/messages';
import { useHost } from '../host/HostProvider';

export function NoticeHost() {
  const { notices, dismissNotice } = useHost();
  if (notices.length === 0) return null;

  return (
    <div className="notice-host" aria-live="polite">
      {notices.map((notice) => (
        <div className={`notice notice-${notice.kind}`} key={notice.id} role="status">
          <span className="notice-text">{t(notice.messageKey)}</span>
          <button
            type="button"
            className="notice-close"
            aria-label={t('common.dismiss')}
            onClick={() => dismissNotice(notice.id)}
          >
            ×
          </button>
        </div>
      ))}
    </div>
  );
}
