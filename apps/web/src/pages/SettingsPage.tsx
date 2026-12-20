import { useEffect, useState } from 'react';
import { API_MODE } from '../api/client';
import { api } from '../api/endpoints';
import type { Device, ModuleName } from '../api/types';
import { readMockScenario } from '../api/mock/transport';
import { useAuth } from '../auth/AuthProvider';
import { Card, PageHeader } from '../components/Card';
import { ErrorState, LoadingState } from '../components/states';
import type {
  ConnectionErrorCode,
  ConnectionTestResult,
  DeviceConfirmUnbindResult,
  ModuleListResult,
  SettingsSnapshot,
} from '../host/bridge';
import { useHost } from '../host/HostProvider';
import { t, type MessageKey } from '../i18n/messages';
import { useRouter } from '../router/RouterProvider';
import { errorMessage } from '../utils/errorText';
import { formatDateTime } from '../utils/format';
import { moduleLabel, syncErrorLabel, syncPauseReasonLabel, syncStatusLabel } from '../utils/labels';
import { resolveSyncStatus } from '../utils/syncStatus';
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

/** D-7 §2.7 错误码闭集逐条对应文案，不得归并为一句「连接失败」。 */
const CONNECTION_ERROR_KEYS: Record<ConnectionErrorCode, MessageKey> = {
  invalid_url: 'settings.connection.error.invalid_url',
  insecure_url: 'settings.connection.error.insecure_url',
  unreachable: 'settings.connection.error.unreachable',
  version_unsupported: 'settings.connection.error.version_unsupported',
  server_uninitialized: 'settings.connection.error.server_uninitialized',
  invalid_password: 'settings.connection.error.invalid_password',
  account_locked: 'settings.connection.error.account_locked',
  rate_limited: 'settings.connection.error.rate_limited',
  unexpected: 'settings.connection.error.unexpected',
};

export function SettingsPage() {
  const { hostInfo, hostKind, syncState, readOnly, retrySync, showNotice, callHost } = useHost();
  const isDesktop = hostKind !== 'browser';
  const auth = useAuth();
  const { logout } = auth;
  const { navigate } = useRouter();
  const modules = useAsync<ModuleListResult>(() => {
    if (!isDesktop) {
      return api.listModules().then((result) => ({ available: true, items: result.items }));
    }
    return callHost('modules.list');
  }, [isDesktop, callHost]);
  const device = useAsync(() => api.getDevice(), []);
  const [busyModule, setBusyModule] = useState<ModuleName | null>(null);
  const [toggleError, setToggleError] = useState<unknown>(null);
  const [timezone, setTimezone] = useState('');
  const [timezoneBusy, setTimezoneBusy] = useState(false);
  const [timezoneError, setTimezoneError] = useState<string | null>(null);
  const [deviceBusy, setDeviceBusy] = useState(false);
  const [deviceError, setDeviceError] = useState<unknown>(null);
  const [deviceActionError, setDeviceActionError] = useState<string | null>(null);
  const [deviceNotice, setDeviceNotice] = useState<string | null>(null);
  const [confirmBlocked, setConfirmBlocked] = useState<DeviceConfirmUnbindResult | null>(null);
  const [connection, setConnection] = useState<SettingsSnapshot | null>(null);
  const [connectionLoading, setConnectionLoading] = useState(false);
  const [connectionLoadError, setConnectionLoadError] = useState<string | null>(null);
  const [serverUrl, setServerUrl] = useState('');
  const [password, setPassword] = useState('');
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<ConnectionTestResult | null>(null);
  const [testError, setTestError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const [saveSuccess, setSaveSuccess] = useState(false);
  const [retryAfter, setRetryAfter] = useState(0);
  const scenario = readMockScenario();

  useEffect(() => {
    const current = auth.session?.owner.timezone ?? hostInfo?.timezone ?? '';
    if (current) setTimezone((previous) => previous || current);
  }, [auth.session, hostInfo]);

  // N3：浏览器模式无壳层，连接区块不出现，也不调用 settings.*。
  useEffect(() => {
    if (!isDesktop) return;
    let cancelled = false;
    setConnectionLoading(true);
    setConnectionLoadError(null);
    callHost('settings.get')
      .then((snapshot) => {
        if (cancelled) return;
        setConnection(snapshot);
        setServerUrl(snapshot.serverUrl ?? '');
      })
      .catch(() => {
        if (!cancelled) setConnectionLoadError(t('settings.connection.loadError'));
      })
      .finally(() => {
        if (!cancelled) setConnectionLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [isDesktop, callHost]);

  // account_locked / rate_limited 的 retryAfterSeconds 倒计时；期间禁止再次测试。
  useEffect(() => {
    if (retryAfter <= 0) return;
    const timer = window.setTimeout(() => setRetryAfter((value) => Math.max(0, value - 1)), 1000);
    return () => window.clearTimeout(timer);
  }, [retryAfter]);

  // 同步卡片锁定倒计时的时钟；只在存在可重试时间时走秒。
  const [clock, setClock] = useState(() => Date.now());
  useEffect(() => {
    if (!syncState?.authError?.retryAt) return;
    setClock(Date.now());
    const timer = window.setInterval(() => setClock(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [syncState?.authError?.retryAt]);

  async function handleTestConnection() {
    const url = serverUrl.trim();
    if (!url) {
      setTestResult(null);
      setTestError(t('settings.connection.error.invalid_url'));
      return;
    }
    setTesting(true);
    setTestError(null);
    setTestResult(null);
    setSaveSuccess(false);
    try {
      const result = await callHost(
        'settings.testConnection',
        password ? { serverUrl: url, password } : { serverUrl: url },
      );
      setTestResult(result);
      if (!result.ok && (result.code === 'account_locked' || result.code === 'rate_limited')) {
        setRetryAfter(result.retryAfterSeconds ?? 0);
      }
    } catch (error) {
      setTestError(errorMessage(error));
    } finally {
      setTesting(false);
    }
  }

  async function handleSaveConnection() {
    const url = serverUrl.trim();
    if (!url) {
      setSaveError(t('settings.connection.error.invalid_url'));
      return;
    }
    setSaving(true);
    setSaveError(null);
    setSaveSuccess(false);
    try {
      await callHost(
        'settings.saveConnection',
        password ? { serverUrl: url, password } : { serverUrl: url },
      );
      const snapshot = await callHost('settings.get');
      setConnection(snapshot);
      setServerUrl(snapshot.serverUrl || url);
      setPassword('');
      setSaveSuccess(true);
      // 页面会因 auth.refresh 短暂卸载，用全局提示保证保存反馈不丢失。
      showNotice('settings.connection.saved', 'info');
      // 保存后重新引导，让页面按新连接进入初始化/登录/已验证状态。
      void auth.refresh();
    } catch (error) {
      setSaveError(errorMessage(error));
    } finally {
      setSaving(false);
    }
  }

  function scrollToConnection() {
    document.getElementById('connection')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  async function toggle(module: ModuleName, enabled: boolean) {
    setBusyModule(module);
    setToggleError(null);
    try {
      if (isDesktop) {
        // AC-FR09-05：停用前由壳层检查本机队列与草稿；用户确认放弃后才强制停用。
        let result = await callHost('modules.setEnabled', { module, enabled });
        if (!enabled && !result.applied && result.blocked) {
          const confirmed = window.confirm(
            t('settings.modules.pendingConfirm').replace(
              '{message}',
              result.message ?? t('settings.modules.pendingConfirmFallback'),
            ),
          );
          if (!confirmed) return;
          result = await callHost('modules.setEnabled', { module, enabled, force: true });
        }
        if (!result.applied) {
          setToggleError(result.message ?? result.reason ?? t('settings.modules.toggleFailed'));
          return;
        }
      } else {
        await api.updateModule(module, enabled);
      }
      modules.reload();
      // 通知 AppShell 立即按新状态过滤导航（无需重启）。
      window.dispatchEvent(new Event('todo:modules-changed'));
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
    setDeviceActionError(null);
    setDeviceNotice(null);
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
    setDeviceActionError(null);
    setConfirmBlocked(null);
    try {
      await api.cancelUnbind();
      device.reload();
    } catch (error) {
      setDeviceError(error);
    } finally {
      setDeviceBusy(false);
    }
  }

  // GAP-04：确认解绑。本地队列/草稿断言只由壳层给出，页面不传任何布尔值。
  async function handleConfirmUnbind() {
    if (!isDesktop) return;
    if (!window.confirm(t('settings.confirmUnbindConfirm'))) return;
    setDeviceBusy(true);
    setDeviceError(null);
    setDeviceActionError(null);
    setDeviceNotice(null);
    setConfirmBlocked(null);
    try {
      const result = await callHost('device.confirmUnbind');
      if (result.confirmed) {
        setDeviceNotice(result.warning ?? t('settings.unbindSucceeded'));
        device.reload();
        return;
      }
      if (result.blocked || result.reason === 'LOCAL_DATA_PENDING') {
        setConfirmBlocked(result);
        return;
      }
      if (result.reason === 'UNBIND_NOT_PENDING') {
        setDeviceNotice(t('settings.unbindStale'));
        device.reload();
        return;
      }
      setDeviceActionError(result.message ?? t('settings.unbindFailed'));
    } catch (error) {
      // 网络错误保留入口，可直接重试。
      setDeviceActionError(errorMessage(error));
    } finally {
      setDeviceBusy(false);
    }
  }

  // 重新绑定本机：重新保存连接会清除壳层解绑态并恢复自动同步。
  async function handleRebindDevice() {
    const url = (connection?.serverUrl ?? serverUrl).trim();
    if (!url) {
      scrollToConnection();
      return;
    }
    setDeviceBusy(true);
    setDeviceError(null);
    setDeviceActionError(null);
    setConfirmBlocked(null);
    try {
      await callHost(
        'settings.saveConnection',
        password ? { serverUrl: url, password } : { serverUrl: url },
      );
      setPassword('');
      setDeviceNotice(t('settings.rebindRequested'));
      device.reload();
    } catch (error) {
      setDeviceActionError(errorMessage(error));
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

  // 未连接服务端时只保留连接表单，避免其余卡片全部报错。
  const showServerPanels = !isDesktop || Boolean(connection?.serverUrl);
  const addressInvalid =
    testResult !== null &&
    !testResult.ok &&
    (testResult.code === 'invalid_url' || testResult.code === 'insecure_url');
  const connectionBusy = testing || saving;
  // version_unsupported 不提供重试；修改输入后清空结果即可再次测试。
  const testBlocked =
    testResult !== null && !testResult.ok && testResult.code === 'version_unsupported';
  // D-7 §2.3：failed 不计入 pendingCount，需单独展示失败项数与可读原因。
  const failedCount = syncState?.counts?.failed ?? 0;
  const syncErrorText = syncState?.lastError ? syncErrorLabel(syncState.lastError) : null;
  // 后台认证暂停：凭据错误与账号锁定分开提示，锁定时给出可重试时间。
  const syncDisplay = resolveSyncStatus(syncState, clock);
  const authError = syncState?.authError ?? null;
  const authErrorText = syncPauseReasonLabel(syncDisplay);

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

      {isDesktop && connection && !connection.serverUrl ? (
        <div
          className="banner banner-warning"
          role="status"
          style={{ marginBottom: 'var(--space-4)' }}
        >
          <span>{t('settings.connection.notConnected')}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={scrollToConnection}>
            {t('settings.connection.notConnectedAction')}
          </button>
        </div>
      ) : null}

      {isDesktop ? (
        <div id="connection" style={{ marginBottom: 'var(--space-4)' }}>
          <Card title={t('settings.connection.title')} subtitle={t('settings.connection.hint')}>
            {connectionLoading && !connection ? <LoadingState rows={2} /> : null}
            {connectionLoadError ? (
              <div className="banner banner-error" role="alert">
                {connectionLoadError}
              </div>
            ) : null}

            <div style={{ display: 'grid', gap: 'var(--space-3)' }}>
              <div>
                <label className="field-label" htmlFor="connection-server-url">
                  {t('settings.connection.serverUrl')}
                </label>
                <input
                  id="connection-server-url"
                  className="input"
                  type="url"
                  inputMode="url"
                  autoComplete="off"
                  spellCheck={false}
                  value={serverUrl}
                  placeholder={t('settings.connection.serverUrlPlaceholder')}
                  aria-invalid={addressInvalid || undefined}
                  disabled={connectionBusy}
                  onChange={(event) => {
                    setServerUrl(event.target.value);
                    setTestResult(null);
                    setTestError(null);
                    setSaveError(null);
                    setSaveSuccess(false);
                  }}
                />
              </div>
              <div>
                <label className="field-label" htmlFor="connection-password">
                  {t('settings.connection.password')}
                </label>
                <input
                  id="connection-password"
                  className="input"
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  placeholder={
                    connection?.hasPassword
                      ? t('settings.connection.passwordSaved')
                      : t('settings.connection.passwordPlaceholder')
                  }
                  disabled={connectionBusy}
                  onChange={(event) => {
                    setPassword(event.target.value);
                    setSaveError(null);
                    setSaveSuccess(false);
                  }}
                />
                <p className="inline-note">{t('settings.connection.passwordHint')}</p>
              </div>
            </div>

            <div className="form-actions" style={{ marginTop: 'var(--space-3)' }}>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => void handleTestConnection()}
                disabled={connectionBusy || retryAfter > 0 || testBlocked || !serverUrl.trim()}
              >
                {testing ? t('settings.connection.testing') : t('settings.connection.test')}
              </button>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => void handleSaveConnection()}
                disabled={connectionBusy || !serverUrl.trim()}
              >
                {saving ? t('settings.connection.saving') : t('settings.connection.save')}
              </button>
              {retryAfter > 0 ? (
                <span className="inline-note">
                  {t('settings.connection.retryAfter').replace('{seconds}', String(retryAfter))}
                </span>
              ) : null}
            </div>

            {testError ? (
              <div
                className="banner banner-error"
                role="alert"
                style={{ marginTop: 'var(--space-3)' }}
              >
                {testError}
              </div>
            ) : null}

            {testResult && !testResult.ok ? (
              <div
                className="banner banner-error"
                role="alert"
                style={{ marginTop: 'var(--space-3)' }}
              >
                <div>
                  <div>{t(CONNECTION_ERROR_KEYS[testResult.code])}</div>
                  {testResult.code === 'account_locked' || testResult.code === 'rate_limited' ? (
                    testResult.retryAfterSeconds ? (
                      <div className="inline-note">
                        {t('settings.connection.retryAfter').replace(
                          '{seconds}',
                          String(testResult.retryAfterSeconds),
                        )}
                      </div>
                    ) : null
                  ) : null}
                  <div className="inline-note">{testResult.code}</div>
                </div>
              </div>
            ) : null}

            {testResult?.ok ? (
              <div
                className="banner banner-info"
                role="status"
                style={{ marginTop: 'var(--space-3)' }}
              >
                <div style={{ width: '100%' }}>
                  <div>{t('settings.connection.testOk')}</div>
                  <div className="kv" style={{ marginTop: 'var(--space-2)' }}>
                    <span className="kv-key">{t('settings.connection.latency')}</span>
                    <span className="kv-value">
                      {testResult.latencyMs} {t('settings.connection.milliseconds')}
                    </span>
                    <span className="kv-key">{t('settings.connection.apiCompatible')}</span>
                    <span className="kv-value">
                      {testResult.apiCompatible ? t('common.yes') : t('common.no')}
                    </span>
                    <span className="kv-key">{t('settings.connection.state')}</span>
                    <span className="kv-value">{testResult.state || '—'}</span>
                    <span className="kv-key">{t('settings.connection.timezone')}</span>
                    <span className="kv-value">{testResult.timezone || '—'}</span>
                    <span className="kv-key">{t('settings.connection.serverTime')}</span>
                    <span className="kv-value">{testResult.serverTime || '—'}</span>
                    <span className="kv-key">{t('settings.connection.authenticated')}</span>
                    <span className="kv-value">
                      {testResult.authenticated
                        ? t('settings.connection.authenticatedYes')
                        : t('settings.connection.authenticatedNo')}
                    </span>
                  </div>
                </div>
              </div>
            ) : null}

            {saveError ? (
              <div
                className="banner banner-error"
                role="alert"
                style={{ marginTop: 'var(--space-3)' }}
              >
                {saveError}
              </div>
            ) : null}
            {saveSuccess ? (
              <div
                className="banner banner-info"
                role="status"
                style={{ marginTop: 'var(--space-3)' }}
              >
                {t('settings.connection.saved')}
              </div>
            ) : null}
          </Card>
        </div>
      ) : null}

      {showServerPanels ? (
        <>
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
          <>
            <p className="muted">{t('settings.deviceUnbound')}</p>
            {isDesktop ? (
              <div className="form-actions" style={{ marginTop: 'var(--space-2)' }}>
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  onClick={() => void handleRebindDevice()}
                  disabled={readOnly || deviceBusy}
                >
                  {t('settings.rebindDevice')}
                </button>
                <span className="inline-note">{t('settings.rebindHint')}</span>
              </div>
            ) : null}
          </>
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
                <>
                  {isDesktop ? (
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      onClick={() => void handleConfirmUnbind()}
                      disabled={readOnly || deviceBusy}
                    >
                      {deviceBusy
                        ? t('settings.confirmUnbindBusy')
                        : t('settings.confirmUnbind')}
                    </button>
                  ) : (
                    <span className="inline-note">{t('settings.confirmUnbindDesktopOnly')}</span>
                  )}
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    onClick={() => void handleCancelUnbind()}
                    disabled={readOnly || deviceBusy}
                  >
                    {t('settings.cancelUnbind')}
                  </button>
                </>
              ) : null}
              {device.data.status === 'pending_unbind' ? (
                <span className="inline-note">{t('settings.unbindPendingHint')}</span>
              ) : null}
            </div>
          </>
        ) : null}

        {confirmBlocked ? (
          <div className="banner banner-warning" role="status" style={{ marginTop: 'var(--space-3)' }}>
            <div>
              <div>{t('settings.unbindBlockedTitle')}</div>
              <div className="inline-note">
                {[
                  t('settings.unbindBlockedPending').replace(
                    '{count}',
                    String(
                      (confirmBlocked.counts?.pending ?? 0) + (confirmBlocked.counts?.conflict ?? 0),
                    ),
                  ),
                  (confirmBlocked.counts?.failed ?? 0) > 0
                    ? t('settings.unbindBlockedFailed').replace(
                        '{count}',
                        String(confirmBlocked.counts?.failed ?? 0),
                      )
                    : '',
                  confirmBlocked.hasDraft ? t('settings.unbindBlockedDraft') : '',
                ]
                  .filter(Boolean)
                  .join(' · ')}
              </div>
              <div className="form-actions" style={{ marginTop: 'var(--space-2)' }}>
                <button type="button" className="btn btn-ghost btn-sm" onClick={() => void retrySync()}>
                  {t('settings.unbindBlockedSyncNow')}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => navigate('/capture')}
                >
                  {t('settings.unbindBlockedOpenDraft')}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => void handleCancelUnbind()}
                  disabled={readOnly || deviceBusy}
                >
                  {t('settings.unbindBlockedCancel')}
                </button>
              </div>
            </div>
          </div>
        ) : null}

        {deviceNotice ? (
          <div className="banner banner-info" role="status" style={{ marginTop: 'var(--space-3)' }}>
            {deviceNotice}
          </div>
        ) : null}

        {deviceActionError ? (
          <div className="banner banner-error" role="alert" style={{ marginTop: 'var(--space-3)' }}>
            {deviceActionError}
          </div>
        ) : null}
        </Card>
      </div>

      <div className="grid grid-2">
        <Card title={t('settings.modules')} subtitle={t('settings.modulesHint')}>
          {modules.loading && !modules.data ? <LoadingState rows={3} /> : null}
          {modules.error && !modules.data ? (
            <ErrorState error={modules.error} onRetry={modules.reload} />
          ) : null}
          {modules.data && !modules.data.available ? (
            <p className="inline-note" role="status" style={{ marginBottom: 'var(--space-2)' }}>
              {modules.data.message ?? t('settings.modules.unavailable')}
            </p>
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
                    <div className="settings-label">{moduleLabel(setting.module as ModuleName)}</div>
                    <div className="settings-hint">
                      {setting.enabled ? t('common.yes') : t('common.no')}
                    </div>
                  </div>
                  <button
                    type="button"
                    role="switch"
                    aria-checked={setting.enabled === true}
                    aria-label={moduleLabel(setting.module as ModuleName)}
                    className={`switch ${setting.enabled ? 'is-on' : ''}`}
                    disabled={
                      readOnly ||
                      !modules.data?.available ||
                      busyModule === setting.module
                    }
                    onClick={() => void toggle(setting.module as ModuleName, !setting.enabled)}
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
              disabled={readOnly || !syncState || syncDisplay.retryDisabled}
            >
              {t('settings.retrySync')}
            </button>
          }
        >
          {syncState ? (
            <>
              <div className="kv">
                <span className="kv-key">
                  {syncDisplay.paused ? t('settings.syncStatePaused') : t('settings.syncState')}
                </span>
                <span className="kv-value">
                  {syncState.deviceUnbound
                    ? t('settings.syncStateUnbound')
                    : syncStatusLabel(syncDisplay)}
                </span>
                <span className="kv-key">{t('settings.pendingCount')}</span>
                <span className="kv-value">{syncState.pendingCount}</span>
                <span className="kv-key">{t('settings.pullSeq')}</span>
                <span className="kv-value">{syncState.pullSeq}</span>
                <span className="kv-key">{t('settings.epoch')}</span>
                <span className="kv-value">{syncState.epoch}</span>
                <span className="kv-key">{t('settings.lastSyncedAt')}</span>
                <span className="kv-value">{formatDateTime(syncState.lastSyncedAt)}</span>
              </div>
              {syncState.deviceUnbound ? (
                <div className="banner banner-info" role="status" style={{ marginTop: 'var(--space-3)' }}>
                  {t('settings.syncUnboundHint')}
                </div>
              ) : null}
              {authErrorText ? (
                <div
                  className="banner banner-error"
                  role="alert"
                  style={{ marginTop: 'var(--space-3)' }}
                >
                  <div>{authErrorText}</div>
                  {syncDisplay.remainingSeconds > 0 ? (
                    <div className="inline-note">
                      {t('settings.connection.retryAfter').replace(
                        '{seconds}',
                        String(syncDisplay.remainingSeconds),
                      )}
                    </div>
                  ) : null}
                  {authError?.code === 'account_locked' && authError.message ? (
                    <div className="inline-note">{authError.message}</div>
                  ) : null}
                  {syncDisplay.reason === 'invalid_password' && isDesktop ? (
                    <div className="form-actions" style={{ marginTop: 'var(--space-2)' }}>
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={scrollToConnection}
                      >
                        {t('settings.sync.authInvalidPasswordAction')}
                      </button>
                    </div>
                  ) : null}
                </div>
              ) : null}
              {failedCount > 0 || syncErrorText ? (
                <div
                  className="banner banner-warning"
                  role="status"
                  style={{ marginTop: 'var(--space-3)' }}
                >
                  {failedCount > 0
                    ? t('settings.failedSummary').replace('{count}', String(failedCount))
                    : ''}
                  {syncErrorText ? `${failedCount > 0 ? '：' : ''}${syncErrorText}` : ''}
                </div>
              ) : null}
            </>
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
        </>
      ) : null}
    </div>
  );
}
