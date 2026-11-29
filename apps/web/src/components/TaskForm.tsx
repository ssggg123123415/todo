import { useState, type FormEvent } from 'react';
import type { Project, Task, TaskPriority, Workspace } from '../api/types';
import { Card } from './Card';
import { t } from '../i18n/messages';
import { errorInfo } from '../utils/errorText';
import { priorityLabel, recurrenceLabel } from '../utils/labels';

export interface TaskFormValues {
  title: string;
  projectId: string | null;
  dueDate: string | null;
  dueTime: string | null;
  priority: TaskPriority;
  notes: string | null;
  recurrenceRule: Task['recurrenceRule'];
  recurrenceUntil: string | null;
}

const PRIORITIES: TaskPriority[] = ['none', 'low', 'medium', 'high'];
const RECURRENCE_RULES: Task['recurrenceRule'][] = ['none', 'daily', 'weekly', 'monthly'];

interface TaskFormProps {
  mode: 'create' | 'edit';
  task?: Task;
  projects: Project[];
  workspaces: Workspace[];
  submitting: boolean;
  readOnly: boolean;
  error: unknown;
  onSubmit: (values: TaskFormValues) => void;
  onCancel: () => void;
}

export function TaskForm({
  mode,
  task,
  projects,
  workspaces,
  submitting,
  readOnly,
  error,
  onSubmit,
  onCancel,
}: TaskFormProps) {
  const [title, setTitle] = useState(task?.title ?? '');
  const [projectId, setProjectId] = useState(task?.projectId ?? '');
  const [dueDate, setDueDate] = useState(task?.dueDate ?? '');
  const [dueTime, setDueTime] = useState(task?.dueTime ?? '');
  const [priority, setPriority] = useState<TaskPriority>(task?.priority ?? 'none');
  const [notes, setNotes] = useState(task?.notes ?? '');
  const [recurrenceRule, setRecurrenceRule] = useState<Task['recurrenceRule']>(
    task?.recurrenceRule ?? 'none',
  );
  const [recurrenceUntil, setRecurrenceUntil] = useState(task?.recurrenceUntil ?? '');
  const [localError, setLocalError] = useState<string | null>(null);
  const serverError = error ? errorInfo(error) : null;

  function serverFieldError(field: string): string | null {
    return serverError && serverError.field === field ? serverError.message : null;
  }

  const workspaceNames = new Map(workspaces.map((workspace) => [workspace.id, workspace.name]));

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = title.trim();
    if (!trimmed) {
      setLocalError(t('tasks.form.titleRequired'));
      return;
    }
    if (recurrenceRule !== 'none' && !dueDate) {
      setLocalError(t('tasks.form.recurrenceNeedsDue'));
      return;
    }
    if (recurrenceUntil && dueDate && recurrenceUntil < dueDate) {
      setLocalError(t('tasks.form.untilBeforeDue'));
      return;
    }

    setLocalError(null);
    onSubmit({
      title: trimmed,
      projectId: projectId || null,
      dueDate: dueDate || null,
      dueTime: dueTime || null,
      priority,
      notes: notes.trim() ? notes.trim() : null,
      recurrenceRule,
      recurrenceUntil: recurrenceRule === 'none' ? null : recurrenceUntil || null,
    });
  }

  return (
    <Card
      title={mode === 'create' ? t('tasks.form.createTitle') : t('tasks.form.editTitle')}
      subtitle={mode === 'edit' && task ? `v${task.version}` : undefined}
    >
      <form className="form" onSubmit={submit}>
        <div className="form-grid">
          <div className="field form-span-2">
            <label className="field-label" htmlFor="task-title">
              {t('tasks.form.title')}
            </label>
            <input
              id="task-title"
              className="input"
              value={title}
              maxLength={200}
              placeholder={t('tasks.form.titlePlaceholder')}
              onChange={(event) => setTitle(event.target.value)}
              disabled={submitting}
              autoFocus
              required
            />
            {serverFieldError('title') ? (
              <p className="field-error" role="alert">
                {serverFieldError('title')}
              </p>
            ) : null}
          </div>

          <div className="field">
            <label className="field-label" htmlFor="task-project">
              {t('tasks.form.project')}
            </label>
            <select
              id="task-project"
              className="select"
              value={projectId}
              onChange={(event) => setProjectId(event.target.value)}
              disabled={submitting}
            >
              <option value="">{t('tasks.form.inbox')}</option>
              {projects.map((project) => (
                <option key={project.id} value={project.id}>
                  {workspaceNames.get(project.workspaceId)
                    ? `${workspaceNames.get(project.workspaceId)} / ${project.name}`
                    : project.name}
                </option>
              ))}
            </select>
            {serverFieldError('projectId') ? (
              <p className="field-error" role="alert">
                {serverFieldError('projectId')}
              </p>
            ) : null}
          </div>

          <div className="field">
            <label className="field-label" htmlFor="task-priority">
              {t('tasks.form.priority')}
            </label>
            <select
              id="task-priority"
              className="select"
              value={priority}
              onChange={(event) => setPriority(event.target.value as TaskPriority)}
              disabled={submitting}
            >
              {PRIORITIES.map((item) => (
                <option key={item} value={item}>
                  {priorityLabel(item)}
                </option>
              ))}
            </select>
            {serverFieldError('priority') ? (
              <p className="field-error" role="alert">
                {serverFieldError('priority')}
              </p>
            ) : null}
          </div>

          <div className="field">
            <label className="field-label" htmlFor="task-due-date">
              {t('tasks.form.dueDate')}
            </label>
            <input
              id="task-due-date"
              className="input"
              type="date"
              value={dueDate}
              onChange={(event) => setDueDate(event.target.value)}
              disabled={submitting}
            />
            {serverFieldError('dueDate') ? (
              <p className="field-error" role="alert">
                {serverFieldError('dueDate')}
              </p>
            ) : null}
          </div>

          <div className="field">
            <label className="field-label" htmlFor="task-due-time">
              {t('tasks.form.dueTime')}
            </label>
            <input
              id="task-due-time"
              className="input"
              type="time"
              value={dueTime}
              onChange={(event) => setDueTime(event.target.value)}
              disabled={submitting}
            />
            {serverFieldError('dueTime') ? (
              <p className="field-error" role="alert">
                {serverFieldError('dueTime')}
              </p>
            ) : null}
          </div>

          <div className="field">
            <label className="field-label" htmlFor="task-recurrence">
              {t('tasks.form.recurrence')}
            </label>
            <select
              id="task-recurrence"
              className="select"
              value={recurrenceRule}
              onChange={(event) =>
                setRecurrenceRule(event.target.value as Task['recurrenceRule'])
              }
              disabled={submitting}
            >
              {RECURRENCE_RULES.map((rule) => (
                <option key={rule} value={rule}>
                  {recurrenceLabel(rule)}
                </option>
              ))}
            </select>
            {serverFieldError('recurrenceRule') ? (
              <p className="field-error" role="alert">
                {serverFieldError('recurrenceRule')}
              </p>
            ) : null}
          </div>

          {recurrenceRule !== 'none' ? (
            <div className="field">
              <label className="field-label" htmlFor="task-recurrence-until">
                {t('tasks.form.recurrenceUntil')}
              </label>
              <input
                id="task-recurrence-until"
                className="input"
                type="date"
                value={recurrenceUntil}
                min={dueDate || undefined}
                onChange={(event) => setRecurrenceUntil(event.target.value)}
                disabled={submitting}
              />
              {serverFieldError('recurrenceUntil') ? (
                <p className="field-error" role="alert">
                  {serverFieldError('recurrenceUntil')}
                </p>
              ) : null}
            </div>
          ) : null}
        </div>

        <div className="field">
          <label className="field-label" htmlFor="task-notes">
            {t('tasks.form.notes')}
          </label>
          <textarea
            id="task-notes"
            className="textarea"
            value={notes}
            maxLength={10000}
            onChange={(event) => setNotes(event.target.value)}
            disabled={submitting}
          />
          {serverFieldError('notes') ? (
            <p className="field-error" role="alert">
              {serverFieldError('notes')}
            </p>
          ) : null}
        </div>

        {localError ? (
          <div className="banner banner-error" role="alert">
            {localError}
          </div>
        ) : null}
        {serverError && !serverError.field ? (
          <div className="banner banner-error" role="alert">
            {serverError.message}
          </div>
        ) : null}

        <div className="form-actions">
          <button
            type="submit"
            className="btn btn-primary"
            disabled={submitting || readOnly}
          >
            {submitting ? t('tasks.form.saving') : t('tasks.form.save')}
          </button>
          <button type="button" className="btn btn-ghost" onClick={onCancel} disabled={submitting}>
            {t('tasks.form.cancel')}
          </button>
        </div>
      </form>
    </Card>
  );
}
