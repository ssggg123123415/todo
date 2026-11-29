import { t } from '../i18n/messages';
import { useHost } from '../host/HostProvider';

export function ReadOnlyBanner() {
  const { readOnly } = useHost();
  if (!readOnly) return null;

  return (
    <div className="banner banner-warning" role="status">
      <strong>{t('common.readOnly')}</strong>
      <span>{t('notice.version_unsupported')}</span>
    </div>
  );
}
