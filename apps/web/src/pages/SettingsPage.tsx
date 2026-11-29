import { useEffect, useState } from 'react';
import { API_MODE } from '../api/client';
import { api } from '../api/endpoints';
import type { Device, ModuleName } from '../api/types';
import { readMockScenario } from '../api/mock/transport';
import { useAuth } from '../auth/AuthProvider';
import { Card, PageHeader } from '../components/Card';
import { ErrorState, LoadingState } from '../components/states';
import { useHost } from '../host/HostProvider';
import { t, type MessageKey } from '../i18n/messages';
import { useRouter } from '../router/RouterProvider';
import { errorMessage } from '../utils/errorText';
import { formatDateTime } from '../utils/format';
import { moduleLabel, syncLabel } from '../utils/labels';
import { useAsync } from '../utils/useAsync';

function isValidTimezone(timezone: string): boolean {
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: timezone });
    return true;
  } catch {
    return false;
  }
}

const DEVICE_STATUS_KEYS: Record<Device['status'], MessageKey> = {
  active: 'settings.deviceStatus.active',
  pending_unbind: 'settings.deviceStatus.pending_unbind',
  unbound: 'settings.deviceStatus.unbound',
};

export function SettingsPage() {
  const { hostInfo, hostKind, syncState, readOnly, retrySync, showNotice } = useHost();
  const auth = useAuth();
  const { logout } = auth;
  const { navigate } = useRouter();
  const modules = useAsync(() => api.listModules(), []);
  const device = useAsync(() => api.getDevice(), []);
  const [busyModule, setBusyModule] = useState<ModuleName | null>(null);
  const [toggleError, setToggleError] = useState<unknown>(null);
  const [timezone, setTimezone] = useState('');
  const [timezoneBusy, setTimezoneBusy] = useState(false);
  const [timezoneError, setTimezoneError] = useState<string | null>(null);
  const [deviceBusy, setDeviceBusy] = useState(false);
  const [deviceError, setDeviceError] = useState<unknown>(null);
  const scenario = readMockScenario();

  useEffect(() => {
    const current = auth.session?.owner.timezone ?? hostInfo?.timezone ?? '';
    if (current) setTimezone((previous) => previous || current);
  }, [auth.session, hostInfo]);

  async function toggle(module: ModuleName, enabled: boolean) {
    setBusyModule(module);
    setToggleError(null);
    try {
      await api.updateModule(module, enabled);
      modules.reload();
    } catch (error) {
      setToggleError(error);
    } finally {
      setBusyModule(null);
    }
  }

  async function handleTimezoneSave() {
    const next = timezone.trim();
    if (!isValidTimezone(next)) {
      setTimezoneError(t('auth.timezoneInvalid'));
      return;
    }
    if (next === (auth.session?.owner.timezone ?? hostInfo?.timezone)) return;
    if (!window.confirm(t('settings.timezoneConfirm'))) return;
    setTimezoneBusy(true);
    setTimezoneError(null);
    try {
      await api.updateOwnerTimezone(next);
      await auth.refresh();
      showNotice('settings.timezoneUpdated', 'info');
    } catch (error) {
      setTimezoneError(errorMessage(error));
    } finally {
      setTimezoneBusy(false);
    }
  }

  async function handleRequestUnbind() {
    if (!window.confirm(t('settings.requestUnbindConfirm'))) return;
    setDeviceBusy(true);
    setDeviceError(null);
    try {
      await api.requestUnbind();
      device.reload();
    } catch (error) {
      setDeviceError(error);
    } finally {
      setDeviceBusy(false);
    }
  }

  async function handleCancelUnbind() {
    setDeviceBusy(true);
    setDeviceError(null);
    try {
      await api.cancelUnbind();
      device.reload();
    } catch (error) {
      setDeviceError(error);
    } finally {
      setDeviceBusy(false);
    }
  }

  async function handleLogout() {
    // 先回今日，避免退出后被登录页当作“回跳原页面”再次记住设置页。
    navigate('/today', { replace: true });
    await logout();
  }

  const hostKindKey: MessageKey =
    hostKind === 'webview2'
      ? 'settings.hostKind.webview2'
      : hostKind === 'injected'
        ? 'settings.hostKind.injected'
        : 'settings.hostKind.browser';

  return (
    <div className="page">
      <PageHeader
        title={t('settings.title')}
        subtitle={t('settings.subtitle')}
        actions={
          <button type="button" className="btn btn-ghost" onClick={() => void handleLogout()}>
            {t('auth.logout')}
          </button>
        }
      />

      <div style={{ marginBottom: 'var(--space-4)' }}>
        <Card title={t('settings.ownerAccess')} subtitle={t('settings.ownerAccessHint')}>
        <div className="kv">
          <span className="kv-key">{t('settings.timezone')}</span>
          <span className="kv-value">{auth.session?.owner.timezone ?? '—'}</span>
        </div>
        <div className="form-actions" style={{ marginTop: 'var(--space-3)' }}>
          <input
            className="input"
            style={{ maxWidth: 280 }}
            value={timezone}
            aria-label={t('settings.timezone')}
            onChange={(event) => {
              setTimezone(event.target.value);
              setTimezoneError(null);
            }}
            disabled={timezoneBusy}
          />
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={() => void handleTimezoneSave()}
            disabled={readOnly || timezoneBusy || !timezone.trim()}
          >
            {timezoneBusy ? t('common.loading') : t('settings.timezoneSave')}
          </button>
        </div>
        {timezoneError ? (
          <p className="field-error" role="alert">
            {timezoneError}
          </p>
        ) : null}

        <div
          style={{
            height: 1,
            background: 'var(--color-border)',
            margin: 'var(--space-4) 0',
          }}
        />

        <div className="settings-label">{t('settings.device')}</div>
        {device.loading && !device.data ? <LoadingState rows={2} /> : null}
        {device.error ? <ErrorState error={device.error} onRetry={device.reload} /> : null}
        {deviceError ? (
          <div className="banner banner-error" role="alert">
            {errorMessage(deviceError)}
          </div>
        ) : null}
        {!device.loading && !device.error && device.data === null ? (
          <p className="muted">{t('settings.deviceUnbound')}</p>
        ) : null}
        {device.data ? (
          <>
            <div className="kv">
              <span className="kv-key">{t('settings.deviceDisplayName')}</span>
              <span className="kv-value">{device.data.displayName}</span>
              <span className="kv-key">{t('settings.deviceStatus')}</span>
              <span className="kv-value">{t(DEVICE_STATUS_KEYS[device.data.status])}</span>
              <span className="kv-key">{t('settings.deviceBoundAt')}</span>
              <span className="kv-value">{formatDateTime(device.data.boundAt)}</span>
              {device.data.unbindRequestedAt ? (
                <>
                  <span className="kv-key">{t('settings.deviceUnbindRequestedAt')}</span>
                  <span className="kv-value">
                    {formatDateTime(device.data.unbindRequestedAt)}
                  </span>
                </>
              ) : null}
            </div>
            <div className="form-actions">
              {device.data.status === 'active' ? (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => void handleRequestUnbind()}
                  disabled={readOnly || deviceBusy}
                >
                  {t('settings.requestUnbind')}
                </button>
              ) : null}
              {device.data.status === 'pending_unbind' ? (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => void handleCancelUnbind()}
                  disabled={readOnly || deviceBusy}
                >
                  {t('settings.cancelUnbind')}
                </button>
              ) : null}
              {device.data.status === 'pending_unbind' ? (
                <span className="inline-note">{t('settings.unbindPendingHint')}</span>
              ) : null}
            </div>
          </>
        ) : null}
        </Card>
      </div>

      <div className="grid grid-2">
        <Card title={t('settings.modules')} subtitle={t('settings.modulesHint')}>
          {modules.loading && !modules.data ? <LoadingState rows={3} /> : null}
          {modules.error && !modules.data ? (
            <ErrorState error={modules.error} onRetry={modules.reload} />
          ) : null}
          {toggleError ? (
            <div className="banner banner-error" role="alert">
              {errorMessage(toggleError)}
            </div>
          ) : null}
          {modules.data ? (
            <div>
              {modules.data.items.map((setting) => (
                <div className="settings-row" key={setting.module}>
                  <div>
                    <div className="settings-label">{moduleLabel(setting.module)}</div>
                    <div className="settings-hint">
                      {setting.enabled ? t('common.yes') : t('common.no')}
                    </div>
                  </div>
                  <button
                    type="button"
                    role="switch"
                    aria-checked={setting.enabled}
                    aria-label={moduleLabel(setting.module)}
                    className={`switch ${setting.enabled ? 'is-on' : ''}`}
                    disabled={readOnly || busyModule === setting.module}
                    onClick={() => void toggle(setting.module, !setting.enabled)}
                  >
                    <span className="switch-thumb" />
                  </button>
                </div>
              ))}
            </div>
          ) : null}
        </Card>

        <Card title={t('settings.host')}>
          {hostInfo ? (
            <div className="kv">
              <span className="kv-key">{t('settings.hostKind')}</span>
              <span className="kv-value">{t(hostKindKey)}</span>
              <span className="kv-key">{t('settings.hostVersion')}</span>
              <span className="kv-value">{hostInfo.hostVersion}</span>
              <span className="kv-key">{t('settings.apiVersion')}</span>
              <span className="kv-value">{hostInfo.apiVersion}</span>
              <span className="kv-key">{t('settings.bridgeVersion')}</span>
              <span className="kv-value">{hostInfo.bridgeVersion}</span>
              <span className="kv-key">{t('settings.platform')}</span>
              <span className="kv-value">{hostInfo.platform}</span>
              <span className="kv-key">{t('settings.locale')}</span>
              <span className="kv-value">{hostInfo.locale}</span>
              <span className="kv-key">{t('settings.timezone')}</span>
              <span className="kv-value">{hostInfo.timezone}</span>
              <span className="kv-key">{t('settings.basePath')}</span>
              <span className="kv-value">{hostInfo.basePath || '—'}</span>
            </div>
          ) : (
            <p className="muted">{t('settings.hostNotInjected')}</p>
          )}
        </Card>

        <Card
          title={t('settings.sync')}
          action={
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => void retrySync()}
              disabled={readOnly || !syncState}
            >
              {t('settings.retrySync')}
            </button>
          }
        >
          {syncState ? (
            <div className="kv">
              <span className="kv-key">{t('settings.syncState')}</span>
              <span className="kv-value">{syncLabel(syncState.state)}</span>
              <span className="kv-key">{t('settings.pendingCount')}</span>
              <span className="kv-value">{syncState.pendingCount}</span>
              <span className="kv-key">{t('settings.pullSeq')}</span>
              <span className="kv-value">{syncState.pullSeq}</span>
              <span className="kv-key">{t('settings.epoch')}</span>
              <span className="kv-value">{syncState.epoch}</span>
              <span className="kv-key">{t('settings.lastSyncedAt')}</span>
              <span className="kv-value">{formatDateTime(syncState.lastSyncedAt)}</span>
            </div>
          ) : (
            <p className="muted">{t('common.loading')}</p>
          )}
        </Card>

        <Card title={t('settings.dev')}>
          <div className="kv">
            <span className="kv-key">{t('settings.apiMode')}</span>
            <span className="kv-value">{API_MODE}</span>
            <span className="kv-key">{t('settings.mockScenario')}</span>
            <span className="kv-value">{API_MODE === 'mock' ? scenario : '—'}</span>
            <span className="kv-key">{t('settings.contract')}</span>
            <span className="kv-value">{t('settings.contractValue')}</span>
            <span className="kv-key">{t('settings.readOnly')}</span>
            <span className="kv-value">{readOnly ? t('common.yes') : t('common.no')}</span>
          </div>
        </Card>
      </div>
    </div>
  );
}
