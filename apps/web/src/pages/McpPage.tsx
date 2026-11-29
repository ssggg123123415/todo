import { useEffect, useState, type FormEvent } from 'react';
import { api } from '../api/endpoints';
import type {
  Credential,
  CredentialAction,
  CredentialModule,
  ModuleSetting,
} from '../api/types';
import { Card, PageHeader } from '../components/Card';
import { EmptyState, ErrorState, LoadingState } from '../components/states';
import { useHost } from '../host/HostProvider';
import { t } from '../i18n/messages';
import { errorInfo, fieldError } from '../utils/errorText';
import { formatDateTime } from '../utils/format';
import { credentialActionLabel, credentialModuleLabel } from '../utils/labels';
import { useAsync } from '../utils/useAsync';

const MODULES: CredentialModule[] = ['tasks', 'finance', 'health'];
const ACTIONS: CredentialAction[] = ['read', 'create', 'update'];

export function McpPage() {
  const { readOnly, showNotice } = useHost();
  const { data, loading, error, reload } = useAsync(async () => {
    const [credentials, modules] = await Promise.all([api.listCredentials(), api.listModules()]);
    return { credentials, modules };
  }, []);

  const [items, setItems] = useState<Credential[]>([]);
  const [modules, setModules] = useState<ModuleSetting[]>([]);
  const [name, setName] = useState('');
  const [selectedModules, setSelectedModules] = useState<CredentialModule[]>([]);
  const [selectedActions, setSelectedActions] = useState<CredentialAction[]>(['read']);
  const [submitting, setSubmitting] = useState(false);
  const [revokingId, setRevokingId] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const [issuedToken, setIssuedToken] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!data) return;
    setItems(data.credentials.items);
    setModules(data.modules.items);
  }, [data]);

  const enabledModules = new Set(
    modules.filter((setting) => setting.enabled).map((setting) => setting.module),
  );
  const actionInfo = actionError ? errorInfo(actionError) : null;

  function toggleModule(module: CredentialModule) {
    setSelectedModules((previous) =>
      previous.includes(module)
        ? previous.filter((item) => item !== module)
        : [...previous, module],
    );
  }

  function toggleAction(action: CredentialAction) {
    setSelectedActions((previous) =>
      previous.includes(action)
        ? previous.filter((item) => item !== action)
        : [...previous, action],
    );
  }

  async function handleCreate(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed) {
      setFormError(t('mcp.nameRequired'));
      return;
    }
    if (trimmed.length > 50) {
      setFormError(t('mcp.nameRequired'));
      return;
    }
    if (selectedModules.length === 0) {
      setFormError(t('mcp.modulesRequired'));
      return;
    }
    if (selectedActions.length === 0) {
      setFormError(t('mcp.actionsRequired'));
      return;
    }
    setFormError(null);
    setActionError(null);
    setSubmitting(true);
    try {
      const response = await api.createCredential({
        name: trimmed,
        modules: selectedModules,
        actions: selectedActions,
      });
      setIssuedToken(response.token);
      setCopied(false);
      setName('');
      setSelectedModules([]);
      setSelectedActions(['read']);
      reload();
    } catch (createError) {
      setActionError(createError);
    } finally {
      setSubmitting(false);
    }
  }

  async function handleRevoke(credential: Credential) {
    if (!window.confirm(t('mcp.revokeConfirm'))) return;
    setRevokingId(credential.id);
    setActionError(null);
    try {
      await api.revokeCredential(credential.id);
      showNotice('mcp.revokeSuccess', 'info');
      reload();
    } catch (revokeError) {
      setActionError(revokeError);
    } finally {
      setRevokingId(null);
    }
  }

  async function copyToken() {
    if (!issuedToken) return;
    try {
      await navigator.clipboard.writeText(issuedToken);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  return (
    <div className="page">
      <PageHeader title={t('mcp.title')} subtitle={t('mcp.subtitle')} />

      {loading && !data ? <LoadingState rows={6} /> : null}
      {error && !data ? <ErrorState error={error} onRetry={reload} /> : null}

      {issuedToken ? (
        <Card title={t('mcp.tokenTitle')}>
          <div className="banner banner-warning" role="alert">
            {t('mcp.tokenWarning')}
          </div>
          <div className="token-box">
            <code>{issuedToken}</code>
          </div>
          <div className="form-actions">
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => void copyToken()}>
              {copied ? t('mcp.tokenCopied') : t('mcp.tokenCopy')}
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => setIssuedToken(null)}
            >
              {t('mcp.tokenClose')}
            </button>
          </div>
        </Card>
      ) : null}

      {actionInfo && !actionInfo.field ? (
        <div className="banner banner-error" role="alert">
          {actionInfo.message}
        </div>
      ) : null}

      {data ? (
        <div className="grid grid-2">
          <Card title={t('mcp.create')} subtitle={t('mcp.createHint')}>
            <form className="form" onSubmit={handleCreate}>
              <div className="field">
                <label className="field-label" htmlFor="mcp-name">
                  {t('mcp.name')}
                </label>
                <input
                  id="mcp-name"
                  className="input"
                  value={name}
                  maxLength={50}
                  placeholder={t('mcp.namePlaceholder')}
                  onChange={(event) => setName(event.target.value)}
                  disabled={submitting}
                  aria-invalid={Boolean(fieldError(actionError, 'name'))}
                />
                {fieldError(actionError, 'name') ? (
                  <p className="field-error" role="alert">
                    {fieldError(actionError, 'name')}
                  </p>
                ) : null}
              </div>

              <div className="field">
                <div className="field-label">{t('mcp.modules')}</div>
                <div className="check-group">
                  {MODULES.map((module) => {
                    const enabled = enabledModules.has(module);
                    return (
                      <label key={module} className={`check ${enabled ? '' : 'is-disabled'}`}>
                        <input
                          type="checkbox"
                          checked={selectedModules.includes(module)}
                          disabled={!enabled || submitting}
                          onChange={() => toggleModule(module)}
                        />
                        <span>{credentialModuleLabel(module)}</span>
                        {!enabled ? <span className="muted">（{t('mcp.moduleDisabled')}）</span> : null}
                      </label>
                    );
                  })}
                </div>
                {fieldError(actionError, 'modules') ? (
                  <p className="field-error" role="alert">
                    {fieldError(actionError, 'modules')}
                  </p>
                ) : null}
              </div>

              <div className="field">
                <div className="field-label">{t('mcp.actions')}</div>
                <div className="check-group">
                  {ACTIONS.map((action) => (
                    <label key={action} className="check">
                      <input
                        type="checkbox"
                        checked={selectedActions.includes(action)}
                        disabled={submitting}
                        onChange={() => toggleAction(action)}
                      />
                      <span>{credentialActionLabel(action)}</span>
                    </label>
                  ))}
                </div>
                {fieldError(actionError, 'actions') ? (
                  <p className="field-error" role="alert">
                    {fieldError(actionError, 'actions')}
                  </p>
                ) : null}
              </div>

              {formError ? (
                <div className="banner banner-error" role="alert">
                  {formError}
                </div>
              ) : null}

              <div className="form-actions">
                <button type="submit" className="btn btn-primary" disabled={submitting || readOnly}>
                  {submitting ? t('mcp.submitting') : t('mcp.submit')}
                </button>
              </div>
            </form>
          </Card>

          <Card title={t('mcp.list')} subtitle={`${items.length} ${t('common.all')}`}>
            {items.length === 0 ? (
              <EmptyState title={t('mcp.empty')} description={t('mcp.emptyHint')} />
            ) : (
              <ul className="list">
                {items.map((credential) => (
                  <li className="list-row" key={credential.id}>
                    <div className="list-main">
                      <div className="list-title">
                        {credential.name}
                        <span
                          className={`badge ${
                            credential.revokedAt ? 'badge-disabled' : 'badge-active'
                          }`}
                          style={{ marginLeft: 'var(--space-2)' }}
                        >
                          {credential.revokedAt ? t('mcp.status.revoked') : t('mcp.status.active')}
                        </span>
                      </div>
                      <div className="list-meta">
                        <span>
                          {t('mcp.col.modules')}：
                          {credential.modules.map(credentialModuleLabel).join('、')}
                        </span>
                        <span>
                          {t('mcp.col.actions')}：
                          {credential.actions.map(credentialActionLabel).join('、')}
                        </span>
                        <span>{formatDateTime(credential.createdAt)}</span>
                        {credential.revokedAt ? (
                          <span>
                            {t('mcp.revokedAt')} {formatDateTime(credential.revokedAt)}
                          </span>
                        ) : null}
                      </div>
                    </div>
                    {!credential.revokedAt ? (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() => void handleRevoke(credential)}
                        disabled={readOnly || revokingId === credential.id}
                      >
                        {t('mcp.revoke')}
                      </button>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}
          </Card>
        </div>
      ) : null}
    </div>
  );
}
