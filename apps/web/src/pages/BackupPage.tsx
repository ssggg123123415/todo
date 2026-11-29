import { useEffect, useRef, useState } from 'react';
import { api } from '../api/endpoints';
import type { Backup, BackupConfig, Job } from '../api/types';
import { Card, PageHeader } from '../components/Card';
import { EmptyState, ErrorState, LoadingState } from '../components/states';
import { useHost } from '../host/HostProvider';
import { t } from '../i18n/messages';
import { errorMessage } from '../utils/errorText';
import { todayDateString } from '../utils/date';
import { formatDateTime } from '../utils/format';
import { backupKindLabel, jobKindLabel, jobStateLabel } from '../utils/labels';
import { useAsync } from '../utils/useAsync';

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

function saveBlob(blob: Blob, fileName: string): void {
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = fileName;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  URL.revokeObjectURL(url);
}

export function BackupPage() {
  const { readOnly, showNotice } = useHost();
  const { data, loading, error, reload } = useAsync(async () => {
    const [backups, config, jobs] = await Promise.all([
      api.listBackups(),
      api.getBackupConfig(),
      api.listJobs({ limit: 20 }),
    ]);
    return { backups, config, jobs };
  }, []);

  const [backups, setBackups] = useState<Backup[]>([]);
  const [config, setConfig] = useState<BackupConfig | null>(null);
  const [jobs, setJobs] = useState<Job[]>([]);
  const [directory, setDirectory] = useState('');
  const [activeJob, setActiveJob] = useState<Job | null>(null);
  const [busy, setBusy] = useState<'backup' | 'export' | 'config' | 'upload' | null>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const [file, setFile] = useState<File | null>(null);
  const [downloadingId, setDownloadingId] = useState<string | null>(null);
  const recoveredRef = useRef(false);

  useEffect(() => {
    if (!data) return;
    setBackups(data.backups.items);
    setConfig(data.config);
    setJobs(data.jobs.items);
    setDirectory(data.config.directory);
    if (!recoveredRef.current) {
      const running = data.jobs.items.find((job) => job.state === 'running');
      if (running) {
        recoveredRef.current = true;
        setActiveJob(running);
        showNotice('backup.job.recovered', 'info');
      }
    }
  }, [data, showNotice]);

  // 轮询当前任务；刷新后由 /jobs 找回的运行中任务也走同一路径。
  useEffect(() => {
    if (!activeJob || activeJob.state !== 'running') return;
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      try {
        const next = await api.getJob(activeJob.id);
        if (cancelled) return;
        setActiveJob(next);
        setJobs((previous) => [next, ...previous.filter((job) => job.id !== next.id)]);
        if (next.state !== 'running') {
          if (next.state === 'succeeded') {
            showNotice(
              next.kind === 'restore' ? 'backup.restoreSuccess' : 'backup.backupSuccess',
              'info',
            );
          }
          reload();
        }
      } catch (jobError) {
        if (!cancelled) setActionError(jobError);
      }
    }, 1000);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [activeJob, reload, showNotice]);

  async function handleBackup() {
    setBusy('backup');
    setActionError(null);
    try {
      const job = await api.createBackup();
      setActiveJob(job);
      setJobs((previous) => [job, ...previous]);
    } catch (backupError) {
      setActionError(backupError);
    } finally {
      setBusy(null);
    }
  }

  async function handleExport() {
    setBusy('export');
    setActionError(null);
    try {
      const blob = await api.exportJson();
      saveBlob(blob, `todo-export-${todayDateString()}.json`);
      showNotice('backup.exportSuccess', 'info');
    } catch (exportError) {
      setActionError(exportError);
    } finally {
      setBusy(null);
    }
  }

  async function handleDownload(backup: Backup) {
    setDownloadingId(backup.id);
    setActionError(null);
    try {
      const blob = await api.downloadBackup(backup.id);
      saveBlob(blob, backup.fileName);
      showNotice('backup.downloadSuccess', 'info');
    } catch (downloadError) {
      setActionError(downloadError);
    } finally {
      setDownloadingId(null);
    }
  }

  async function startRestore(request: () => Promise<Job>) {
    setActionError(null);
    try {
      const job = await request();
      setActiveJob(job);
      setJobs((previous) => [job, ...previous]);
    } catch (restoreError) {
      setActionError(restoreError);
    }
  }

  function handleRestore(backup: Backup) {
    if (!window.confirm(t('backup.restoreConfirm'))) return;
    void startRestore(() => api.restoreBackup(backup.id));
  }

  async function handleUploadRestore() {
    if (!file) {
      setActionError(new Error(t('backup.fileRequired')));
      return;
    }
    if (!window.confirm(t('backup.restoreConfirm'))) return;
    setBusy('upload');
    await startRestore(() => api.uploadRestore(file));
    setBusy(null);
  }

  async function handleSaveConfig() {
    setBusy('config');
    setActionError(null);
    try {
      const next = await api.putBackupConfig(directory.trim());
      setConfig(next);
      setDirectory(next.directory);
      showNotice('backup.configSaved', 'info');
    } catch (configError) {
      setActionError(configError);
    } finally {
      setBusy(null);
    }
  }

  return (
    <div className="page">
      <PageHeader
        title={t('backup.title')}
        subtitle={t('backup.subtitle')}
        actions={
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => reload()}>
            {t('backup.refresh')}
          </button>
        }
      />

      {loading && !data ? <LoadingState rows={8} /> : null}
      {error && !data ? <ErrorState error={error} onRetry={reload} /> : null}

      {actionError ? (
        <div className="banner banner-error" role="alert">
          {errorMessage(actionError)}
        </div>
      ) : null}

      {data ? (
        <>
          <div className="grid grid-2">
            <Card title={t('backup.config')} subtitle={t('backup.configHint')}>
              {config ? (
                <div className="kv">
                  <span className="kv-key">{t('backup.config')}</span>
                  <span className="kv-value">{config.directory}</span>
                  <span className="kv-key">{t('backup.configWritable')}</span>
                  <span className="kv-value">
                    {config.writable ? t('common.yes') : t('backup.configNotWritable')}
                  </span>
                  {config.previousDirectory ? (
                    <>
                      <span className="kv-key">{t('backup.configPrevious')}</span>
                      <span className="kv-value">{config.previousDirectory}</span>
                    </>
                  ) : null}
                </div>
              ) : null}
              {!readOnly ? (
                <div className="form" style={{ marginTop: 'var(--space-3)' }}>
                  <div className="field">
                    <input
                      className="input"
                      value={directory}
                      onChange={(event) => setDirectory(event.target.value)}
                      aria-label={t('backup.config')}
                      disabled={busy === 'config'}
                    />
                  </div>
                  <div className="form-actions">
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() => void handleSaveConfig()}
                      disabled={busy === 'config' || !directory.trim()}
                    >
                      {busy === 'config' ? t('backup.configSaving') : t('backup.configSave')}
                    </button>
                  </div>
                </div>
              ) : null}
            </Card>

            <Card title={t('backup.actions')}>
              <div className="form-actions" style={{ flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={() => void handleBackup()}
                  disabled={readOnly || busy !== null || activeJob?.state === 'running'}
                >
                  {busy === 'backup' || activeJob?.state === 'running'
                    ? t('backup.backupRunning')
                    : t('backup.backupNow')}
                </button>
                <button
                  type="button"
                  className="btn btn-ghost"
                  onClick={() => void handleExport()}
                  disabled={readOnly || busy !== null}
                >
                  {busy === 'export' ? t('backup.exporting') : t('backup.exportJson')}
                </button>
              </div>

              <div className="field" style={{ marginTop: 'var(--space-4)' }}>
                <label className="field-label" htmlFor="backup-upload">
                  {t('backup.upload')}
                </label>
                <input
                  id="backup-upload"
                  className="input"
                  type="file"
                  accept=".zip,application/zip"
                  onChange={(event) => setFile(event.target.files?.[0] ?? null)}
                  disabled={readOnly || busy === 'upload'}
                />
                <div className="stat-hint">{t('backup.uploadHint')}</div>
              </div>
              <div className="form-actions">
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => void handleUploadRestore()}
                  disabled={readOnly || busy === 'upload' || !file}
                >
                  {busy === 'upload' ? t('backup.uploading') : t('backup.uploadRestore')}
                </button>
              </div>
            </Card>
          </div>

          <Card title={t('backup.job.title')}>
            {activeJob ? (
              <div className="kv">
                <span className="kv-key">{t('backup.job.current')}</span>
                <span className="kv-value">
                  {jobKindLabel(activeJob.kind)} · {jobStateLabel(activeJob.state)}
                  {activeJob.progress !== undefined ? ` · ${activeJob.progress}%` : ''}
                </span>
                {activeJob.error ? (
                  <>
                    <span className="kv-key">{t('backup.actionError')}</span>
                    <span className="kv-value">{errorMessage(activeJob.error)}</span>
                  </>
                ) : null}
              </div>
            ) : null}
            {jobs.length === 0 ? (
              <p className="muted">{t('backup.job.none')}</p>
            ) : (
              <ul className="list">
                {jobs.map((job) => (
                  <li className="list-row" key={job.id}>
                    <div className="list-main">
                      <div className="list-title">
                        {jobKindLabel(job.kind)} · {jobStateLabel(job.state)}
                      </div>
                      <div className="list-meta">
                        <span>{formatDateTime(job.createdAt)}</span>
                        {job.progress !== undefined && job.state === 'running' ? (
                          <span>
                            {t('backup.job.progress')} {job.progress}%
                          </span>
                        ) : null}
                        {job.error ? <span>{errorMessage(job.error)}</span> : null}
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </Card>

          <Card title={t('backup.list')} subtitle={`${backups.length} ${t('common.all')}`}>
            {backups.length === 0 ? (
              <EmptyState title={t('backup.empty')} description={t('backup.emptyHint')} />
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>{t('backup.col.file')}</th>
                      <th>{t('backup.col.kind')}</th>
                      <th>{t('backup.col.size')}</th>
                      <th>{t('backup.col.created')}</th>
                      <th>{t('backup.col.schema')}</th>
                      <th>{t('backup.col.actions')}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {backups.map((backup) => (
                      <tr key={backup.id}>
                        <td>{backup.fileName}</td>
                        <td>{backupKindLabel(backup.kind)}</td>
                        <td>{formatBytes(backup.sizeBytes)}</td>
                        <td>{formatDateTime(backup.createdAt)}</td>
                        <td>{backup.schemaVersion}</td>
                        <td>
                          <button
                            type="button"
                            className="btn btn-ghost btn-sm"
                            onClick={() => void handleDownload(backup)}
                            disabled={downloadingId === backup.id}
                          >
                            {downloadingId === backup.id
                              ? t('backup.downloading')
                              : t('backup.download')}
                          </button>
                          <button
                            type="button"
                            className="btn btn-ghost btn-sm"
                            onClick={() => handleRestore(backup)}
                            disabled={readOnly || activeJob?.state === 'running'}
                          >
                            {t('backup.restore')}
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card>
        </>
      ) : null}
    </div>
  );
}
