import { t } from '../i18n/messages';
import { useHost } from '../host/HostProvider';

export function ReadOnlyBanner() {
  const { readOnly, readOnlyReason } = useHost();
  if (!readOnly) return null;

  return (
    <div className="banner banner-warning" role="status">
      <strong>{t('common.readOnly')}</strong>
      <span>
        {readOnlyReason === 'offline'
          ? t('notice.offlineReadOnly')
          : t('notice.version_unsupported')}
      </span>
    </div>
  );
}
