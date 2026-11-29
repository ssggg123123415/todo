import type { Task } from '../api/types';
import { t } from '../i18n/messages';
import { formatDate, formatDateTime } from '../utils/format';
import { conflictFieldLabel, priorityLabel } from '../utils/labels';
import type { TaskConflict } from '../utils/taskConflict';

export function TaskConflictPanel({
  conflict,
  onDismiss,
  onRefresh,
  onUseServer,
}: {
  conflict: TaskConflict;
  onDismiss: () => void;
  onRefresh: () => void;
  onUseServer: (task: Task) => void;
}) {
  const server = conflict.serverRecord;

  return (
    <div className="conflict-panel" role="alert">
      <div className="conflict-title">{t('tasks.conflict.title')}</div>
      <p className="conflict-desc">{t('tasks.conflict.desc')}</p>

      {conflict.conflictFields.length > 0 ? (
        <div className="conflict-fields">
          <span className="stat-label">{t('tasks.conflict.fields')}</span>
          {conflict.conflictFields.map((field) => (
            <span className="badge badge-medium" key={field}>
              {conflictFieldLabel(field)}
            </span>
          ))}
        </div>
      ) : null}

      {server ? (
        <div className="conflict-record">
          <div className="stat-label">{t('tasks.conflict.serverRecord')}</div>
          <div className="kv">
            <span className="kv-key">{t('tasks.form.title')}</span>
            <span className="kv-value">{server.title}</span>
            <span className="kv-key">{t('tasks.conflict.field.version')}</span>
            <span className="kv-value">v{server.version}</span>
            <span className="kv-key">{t('tasks.form.dueDate')}</span>
            <span className="kv-value">
              {server.dueDate ? formatDate(server.dueDate) : t('tasks.noDue')}
            </span>
            <span className="kv-key">{t('tasks.form.priority')}</span>
            <span className="kv-value">{priorityLabel(server.priority)}</span>
            <span className="kv-key">{t('tasks.updated')}</span>
            <span className="kv-value">{formatDateTime(server.updatedAt)}</span>
          </div>
        </div>
      ) : null}

      <div className="form-actions">
        {server ? (
          <button type="button" className="btn btn-primary btn-sm" onClick={() => onUseServer(server)}>
            {t('tasks.conflict.useServer')}
          </button>
        ) : null}
        <button type="button" className="btn btn-sm" onClick={onRefresh}>
          {t('tasks.conflict.refresh')}
        </button>
        <button type="button" className="btn btn-ghost btn-sm" onClick={onDismiss}>
          {t('tasks.conflict.dismiss')}
        </button>
      </div>
    </div>
  );
}
