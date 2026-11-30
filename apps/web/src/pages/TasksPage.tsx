import { useCallback, useEffect, useRef, useState } from 'react';
import { api } from '../api/endpoints';
import { isApiError, isModuleDisabledError } from '../api/errors';
import type {
  Project,
  Task,
  TaskScope,
  TaskStatus,
  TaskUpdate,
  Workspace,
} from '../api/types';
import { Card, PageHeader } from '../components/Card';
import { EmptyState, ErrorState, LoadingState, ModuleDisabledState } from '../components/states';
import { TaskConflictPanel } from '../components/TaskConflictPanel';
import { TaskForm, type TaskFormValues } from '../components/TaskForm';
import { useHost } from '../host/HostProvider';
import { t, type MessageKey } from '../i18n/messages';
import { Link, useRouter } from '../router/RouterProvider';
import { tasksPath } from '../router/paths';
import { errorMessage } from '../utils/errorText';
import { formatDate, formatDateTime } from '../utils/format';
import { todayDateString } from '../utils/date';
import { priorityLabel, recurrenceLabel, sourceLabel, taskStatusLabel } from '../utils/labels';
import { readTaskConflict, type TaskConflict } from '../utils/taskConflict';
import { useAsync } from '../utils/useAsync';

const SCOPES: Array<{ value: TaskScope; labelKey: MessageKey }> = [
  { value: 'due', labelKey: 'tasks.scope.due' },
  { value: 'today', labelKey: 'tasks.scope.today' },
  { value: 'overdue', labelKey: 'tasks.scope.overdue' },
  { value: 'inbox', labelKey: 'tasks.scope.inbox' },
  { value: 'completed', labelKey: 'tasks.scope.completed' },
  { value: 'all', labelKey: 'tasks.scope.all' },
];

const STATUS_OPTIONS: Array<{ value: TaskStatus; labelKey: MessageKey }> = [
  { value: 'active', labelKey: 'tasks.status.active' },
  { value: 'completed', labelKey: 'tasks.status.completed' },
];

/** 空态提示按当前视图说明过滤条件，避免把视图过滤误判为数据丢失（PW-03）。 */
const EMPTY_HINTS: Partial<Record<TaskScope, MessageKey>> = {
  due: 'tasks.empty.filter.due',
  today: 'tasks.empty.filter.today',
  overdue: 'tasks.empty.filter.overdue',
  inbox: 'tasks.empty.filter.inbox',
  completed: 'tasks.empty.filter.completed',
  all: 'tasks.empty.filter.all',
};

function readScope(value: string | null): TaskScope {
  return value && SCOPES.some((scope) => scope.value === value) ? (value as TaskScope) : 'due';
}

interface TaskListState {
  items: Task[];
  nextCursor: string | null;
  loading: boolean;
  loadingMore: boolean;
  error: unknown;
}

function mergeById(current: Task[], incoming: Task[]): Task[] {
  const seen = new Set(current.map((task) => task.id));
  return [...current, ...incoming.filter((task) => !seen.has(task.id))];
}

function useTaskList(scope: TaskScope, status: TaskStatus) {
  const [state, setState] = useState<TaskListState>({
    items: [],
    nextCursor: null,
    loading: true,
    loadingMore: false,
    error: null,
  });
  const [tick, setTick] = useState(0);
  const requestRef = useRef(0);

  useEffect(() => {
    const requestId = ++requestRef.current;
    setState({ items: [], nextCursor: null, loading: true, loadingMore: false, error: null });
    api
      .listTasks({ scope, status, limit: 20 })
      .then((page) => {
        if (requestRef.current !== requestId) return;
        setState({
          items: page.items,
          nextCursor: page.nextCursor ?? null,
          loading: false,
          loadingMore: false,
          error: null,
        });
      })
      .catch((error: unknown) => {
        if (requestRef.current !== requestId) return;
        setState({ items: [], nextCursor: null, loading: false, loadingMore: false, error });
      });
  }, [scope, status, tick]);

  const reload = useCallback(() => setTick((value) => value + 1), []);

  const loadMore = useCallback(async () => {
    if (!state.nextCursor || state.loading || state.loadingMore) return;
    const requestId = requestRef.current;
    setState((previous) => ({ ...previous, loadingMore: true }));
    try {
      const page = await api.listTasks({
        scope,
        status,
        limit: 20,
        cursor: state.nextCursor,
      });
      if (requestRef.current !== requestId) return;
      setState((previous) => ({
        items: mergeById(previous.items, page.items),
        nextCursor: page.nextCursor ?? null,
        loading: false,
        loadingMore: false,
        error: null,
      }));
    } catch (error) {
      if (requestRef.current !== requestId) return;
      setState((previous) => ({ ...previous, loadingMore: false, error }));
    }
  }, [state.nextCursor, state.loading, state.loadingMore, scope, status]);

  return { ...state, reload, loadMore };
}

type Editing = { mode: 'create' } | { mode: 'edit'; task: Task };

export function TasksPage() {
  const { route, navigate } = useRouter();
  const { readOnly, showNotice } = useHost();
  const scope = readScope(route.query.get('scope'));
  const status: TaskStatus =
    scope === 'completed'
      ? 'completed'
      : route.query.get('status') === 'completed'
        ? 'completed'
        : 'active';
  const taskId = route.query.get('taskId');

  const list = useTaskList(scope, status);
  const catalogs = useAsync(async () => {
    const [workspaces, projects] = await Promise.all([api.listWorkspaces(), api.listProjects()]);
    return { workspaces: workspaces.items, projects: projects.items };
  }, []);
  const detail = useAsync<Task | null>(
    () => (taskId ? api.getTask(taskId) : Promise.resolve(null)),
    [taskId],
  );

  const [editing, setEditing] = useState<Editing | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [formError, setFormError] = useState<unknown>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [conflict, setConflict] = useState<TaskConflict | null>(null);
  const [deferOpen, setDeferOpen] = useState(false);
  const [deferDate, setDeferDate] = useState('');
  const [deferError, setDeferError] = useState<string | null>(null);

  const detailUnavailable =
    isApiError(detail.error) &&
    (detail.error.code === 'NOT_FOUND' || detail.error.code === 'GONE');

  useEffect(() => {
    if (!taskId || !isApiError(detail.error)) return;
    if (detail.error.code === 'NOT_FOUND' || detail.error.code === 'GONE') {
      showNotice(
        detail.error.code === 'GONE' ? 'notice.task_gone' : 'notice.task_not_found',
        'warning',
      );
      // M-41：深链任务不存在/已删除时给一次性提示并回退今日页。
      navigate('/today', { replace: true });
    }
  }, [taskId, detail.error, navigate, scope, status, showNotice]);

  useEffect(() => {
    setDeferOpen(false);
    setDeferError(null);
  }, [taskId]);

  function startCreate() {
    setEditing({ mode: 'create' });
    setFormError(null);
    setConflict(null);
    setActionError(null);
  }

  function startEdit(task: Task) {
    setEditing({ mode: 'edit', task });
    setFormError(null);
    setConflict(null);
    setActionError(null);
  }

  function cancelEdit() {
    if (submitting) return;
    setEditing(null);
    setFormError(null);
  }

  async function submitForm(values: TaskFormValues) {
    if (!editing) return;
    setSubmitting(true);
    setFormError(null);
    setActionError(null);
    try {
      if (editing.mode === 'create') {
        await api.createTask({
          title: values.title,
          projectId: values.projectId,
          dueDate: values.dueDate,
          dueTime: values.dueTime,
          priority: values.priority,
          notes: values.notes,
          recurrenceRule: values.recurrenceRule,
          recurrenceUntil: values.recurrenceUntil,
        });
      } else {
        const update: TaskUpdate = {
          version: editing.task.version,
          title: values.title,
          projectId: values.projectId,
          dueDate: values.dueDate,
          dueTime: values.dueTime,
          priority: values.priority,
          notes: values.notes,
          recurrenceRule: values.recurrenceRule,
          recurrenceUntil: values.recurrenceUntil,
        };
        await api.updateTask(editing.task.id, update);
      }
      setEditing(null);
      list.reload();
      if (taskId) detail.reload();
    } catch (error) {
      const found = readTaskConflict(error);
      if (found) {
        setConflict(found);
      } else {
        setFormError(error);
      }
    } finally {
      setSubmitting(false);
    }
  }

  async function toggleTask(task: Task) {
    setBusyId(task.id);
    setActionError(null);
    setConflict(null);
    try {
      if (task.status === 'completed') {
        await api.reopenTask(task.id, task.version);
      } else {
        await api.completeTask(task.id, task.version);
      }
      list.reload();
      if (taskId === task.id) detail.reload();
    } catch (error) {
      const found = readTaskConflict(error);
      if (found) {
        setConflict(found);
      } else {
        setActionError(error);
      }
    } finally {
      setBusyId(null);
    }
  }

  function refreshAfterConflict() {
    setConflict(null);
    setActionError(null);
    list.reload();
    if (taskId) detail.reload();
  }

  function openDefer(task: Task) {
    setDeferOpen(true);
    setDeferDate(task.dueDate ?? todayDateString());
    setDeferError(null);
    setActionError(null);
    setConflict(null);
  }

  async function submitDefer(task: Task) {
    if (!deferDate) {
      setDeferError(t('tasks.defer.required'));
      return;
    }
    setBusyId(task.id);
    setActionError(null);
    setConflict(null);
    try {
      // 推迟只写 dueDate，服务端保持 recurrenceAnchorDay 与 seriesId 不变。
      await api.updateTask(task.id, { version: task.version, dueDate: deferDate });
      setDeferOpen(false);
      showNotice('tasks.postponed', 'info');
      list.reload();
      if (taskId === task.id) detail.reload();
    } catch (error) {
      const found = readTaskConflict(error);
      if (found) {
        setConflict(found);
      } else {
        setActionError(error);
      }
    } finally {
      setBusyId(null);
    }
  }

  async function removeTask(task: Task) {
    if (!window.confirm(t('tasks.deleteConfirm'))) return;
    setBusyId(task.id);
    setActionError(null);
    setConflict(null);
    try {
      await api.deleteTask(task.id, task.version);
      showNotice('tasks.deleted', 'info');
      setDeferOpen(false);
      list.reload();
      navigate(tasksPath({ scope, status }), { replace: true });
    } catch (error) {
      const found = readTaskConflict(error);
      if (found) {
        setConflict(found);
      } else {
        setActionError(error);
      }
    } finally {
      setBusyId(null);
    }
  }

  function useServerRecord(task: Task) {
    setConflict(null);
    setFormError(null);
    setEditing({ mode: 'edit', task });
  }

  function projectName(projectId: string | null): string {
    if (!projectId) return t('tasks.form.inbox');
    const project = catalogs.data?.projects.find((item) => item.id === projectId);
    if (!project) return projectId;
    const workspace = catalogs.data?.workspaces.find((item) => item.id === project.workspaceId);
    return workspace ? `${workspace.name} / ${project.name}` : project.name;
  }

  const projects: Project[] = catalogs.data?.projects ?? [];
  const workspaces: Workspace[] = catalogs.data?.workspaces ?? [];
  const emptyHintKey: MessageKey =
    status === 'completed' && scope !== 'completed'
      ? 'tasks.empty.filter.statusCompleted'
      : (EMPTY_HINTS[scope] ?? 'tasks.emptyHint');

  return (
    <div className="page">
      <PageHeader
        title={t('tasks.title')}
        subtitle={t('tasks.subtitle')}
        actions={
          <button
            type="button"
            className="btn btn-primary"
            onClick={startCreate}
            disabled={readOnly}
          >
            {t('tasks.new')}
          </button>
        }
      />

      <div className="toolbar">
        <div className="tabs" role="navigation" aria-label={t('tasks.title')}>
          {SCOPES.map((tab) => (
            <Link
              key={tab.value}
              to={tasksPath({ scope: tab.value })}
              className="tab"
              current={scope === tab.value}
            >
              {t(tab.labelKey)}
            </Link>
          ))}
        </div>

        {scope !== 'completed' ? (
          <div className="tabs" role="navigation" aria-label={t('tasks.status.active')}>
            {STATUS_OPTIONS.map((option) => (
              <Link
                key={option.value}
                to={tasksPath({ scope, status: option.value })}
                className="tab"
                current={status === option.value}
              >
                {t(option.labelKey)}
              </Link>
            ))}
          </div>
        ) : null}
      </div>

      {editing ? (
        <TaskForm
          key={editing.mode === 'edit' ? `${editing.task.id}-${editing.task.version}` : 'create'}
          mode={editing.mode}
          task={editing.mode === 'edit' ? editing.task : undefined}
          projects={projects}
          workspaces={workspaces}
          submitting={submitting}
          readOnly={readOnly}
          error={formError}
          onSubmit={(values) => void submitForm(values)}
          onCancel={cancelEdit}
        />
      ) : null}

      {conflict ? (
        <TaskConflictPanel
          conflict={conflict}
          onDismiss={() => setConflict(null)}
          onRefresh={refreshAfterConflict}
          onUseServer={useServerRecord}
        />
      ) : null}

      {actionError ? (
        <div className="banner banner-error" role="alert">
          {errorMessage(actionError)}
        </div>
      ) : null}

      {taskId ? (
        <Card
          title={t('tasks.detail')}
          action={
            <div className="form-actions">
              {detail.data ? (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => startEdit(detail.data as Task)}
                  disabled={readOnly}
                >
                  {t('tasks.actions.edit')}
                </button>
              ) : null}
              <Link className="btn btn-ghost btn-sm" to={tasksPath({ scope, status })}>
                {t('common.back')}
              </Link>
            </div>
          }
        >
          {detail.loading ? <LoadingState rows={2} /> : null}
          {detail.error && !detailUnavailable ? (
            <ErrorState error={detail.error} onRetry={detail.reload} />
          ) : null}
          {detail.data ? (
            <>
              <div className="task-detail-title">
                <span className={`list-title ${detail.data.status === 'completed' ? 'is-completed' : ''}`}>
                  {detail.data.title}
                </span>
                <span
                  className={`badge ${
                    detail.data.status === 'completed' ? 'badge-ok' : 'badge-disabled'
                  }`}
                >
                  {taskStatusLabel(detail.data.status)}
                </span>
              </div>

              <div className="detail-grid" style={{ marginTop: 'var(--space-4)' }}>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.due')}</div>
                  <div className="detail-value">
                    {detail.data.dueDate
                      ? `${formatDate(detail.data.dueDate)}${
                          detail.data.dueTime ? ` ${detail.data.dueTime}` : ''
                        }`
                      : t('tasks.noDue')}
                  </div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.form.priority')}</div>
                  <div className="detail-value">{priorityLabel(detail.data.priority)}</div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.form.project')}</div>
                  <div className="detail-value">
                    {projectName(detail.data.projectId ?? null)}
                  </div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.version')}</div>
                  <div className="detail-value">v{detail.data.version}</div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.detail.recurrence')}</div>
                  <div className="detail-value">{recurrenceLabel(detail.data.recurrenceRule)}</div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.detail.anchorDay')}</div>
                  <div className="detail-value">{detail.data.recurrenceAnchorDay ?? '—'}</div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.detail.until')}</div>
                  <div className="detail-value">
                    {detail.data.recurrenceUntil
                      ? formatDate(detail.data.recurrenceUntil)
                      : t('common.none')}
                  </div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.detail.series')}</div>
                  <div className="detail-value">{detail.data.seriesId ?? '—'}</div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.source')}</div>
                  <div className="detail-value">{sourceLabel(detail.data.source)}</div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.created')}</div>
                  <div className="detail-value">{formatDateTime(detail.data.createdAt)}</div>
                </div>
                <div className="detail-item">
                  <div className="detail-label">{t('tasks.updated')}</div>
                  <div className="detail-value">{formatDateTime(detail.data.updatedAt)}</div>
                </div>
                <div className="detail-item" style={{ gridColumn: '1 / -1' }}>
                  <div className="detail-label">{t('tasks.notes')}</div>
                  <div className="detail-value">{detail.data.notes || t('common.none')}</div>
                </div>
              </div>

              <div className="form-actions" style={{ marginTop: 'var(--space-4)' }}>
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={readOnly || busyId === detail.data.id}
                  onClick={() => void toggleTask(detail.data as Task)}
                >
                  {detail.data.status === 'completed'
                    ? t('tasks.actions.reopen')
                    : t('tasks.complete')}
                </button>
                {detail.data.status === 'active' ? (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={readOnly || busyId === detail.data.id}
                    onClick={() => openDefer(detail.data as Task)}
                  >
                    {t('tasks.actions.postpone')}
                  </button>
                ) : null}
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  disabled={readOnly || busyId === detail.data.id}
                  onClick={() => void removeTask(detail.data as Task)}
                >
                  {t('tasks.actions.delete')}
                </button>
              </div>

              {deferOpen && detail.data.status === 'active' ? (
                <div className="defer-box">
                  <div className="field-label">{t('tasks.defer.title')}</div>
                  <div className="form-actions">
                    <input
                      type="date"
                      className="input"
                      style={{ maxWidth: 200 }}
                      value={deferDate}
                      aria-label={t('tasks.defer.date')}
                      onChange={(event) => {
                        setDeferDate(event.target.value);
                        setDeferError(null);
                      }}
                    />
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busyId === detail.data.id}
                      onClick={() => void submitDefer(detail.data as Task)}
                    >
                      {t('tasks.defer.save')}
                    </button>
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      disabled={busyId === detail.data.id}
                      onClick={() => setDeferOpen(false)}
                    >
                      {t('tasks.defer.cancel')}
                    </button>
                  </div>
                  {deferError ? (
                    <p className="field-error" role="alert">
                      {deferError}
                    </p>
                  ) : (
                    <span className="settings-hint">{t('tasks.defer.hint')}</span>
                  )}
                </div>
              ) : null}
            </>
          ) : null}
        </Card>
      ) : null}

      <Card
        title={t('tasks.title')}
        subtitle={list.items.length > 0 ? `${list.items.length} 项` : undefined}
      >
        {list.loading ? <LoadingState rows={4} /> : null}

        {list.error && !list.loading ? (
          isModuleDisabledError(list.error) ? (
            <ModuleDisabledState module="tasks" />
          ) : (
            <ErrorState error={list.error} onRetry={list.reload} />
          )
        ) : null}

        {!list.loading && !list.error && list.items.length === 0 ? (
          <EmptyState
            title={t('tasks.empty')}
            description={t(emptyHintKey)}
            action={
              <button type="button" className="btn btn-primary btn-sm" onClick={startCreate}>
                {t('tasks.new')}
              </button>
            }
          />
        ) : null}

        {list.items.length > 0 ? (
          <ul className="list">
            {list.items.map((task) => (
              <li className="list-row" key={task.id}>
                <button
                  type="button"
                  className={`task-check ${task.status === 'completed' ? 'is-done' : ''}`}
                  aria-label={`${
                    task.status === 'completed' ? t('tasks.actions.reopen') : t('tasks.complete')
                  }：${task.title}`}
                  disabled={readOnly || busyId === task.id}
                  onClick={() => void toggleTask(task)}
                >
                  {task.status === 'completed' ? '✓' : ''}
                </button>
                <div className="list-main">
                  <Link
                    className={`list-title ${task.status === 'completed' ? 'is-completed' : ''}`}
                    to={tasksPath({ scope, status, taskId: task.id })}
                  >
                    {task.title}
                  </Link>
                  <div className="list-meta">
                    <span>{task.dueDate ? formatDate(task.dueDate) : t('tasks.noDue')}</span>
                    {task.priority !== 'none' ? (
                      <span className={`badge badge-${task.priority}`}>
                        {priorityLabel(task.priority)}
                      </span>
                    ) : null}
                    {task.recurrenceRule !== 'none' ? (
                      <span className="badge badge-source">
                        {recurrenceLabel(task.recurrenceRule)}
                      </span>
                    ) : null}
                    {task.source !== 'web' ? (
                      <span className="badge badge-source">{sourceLabel(task.source)}</span>
                    ) : null}
                  </div>
                </div>
                <div className="list-side">
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={readOnly}
                    onClick={() => startEdit(task)}
                  >
                    {t('tasks.actions.edit')}
                  </button>
                  <span
                    className={`badge ${
                      task.status === 'completed' ? 'badge-ok' : 'badge-disabled'
                    }`}
                  >
                    {taskStatusLabel(task.status)}
                  </span>
                </div>
              </li>
            ))}
          </ul>
        ) : null}

        {list.nextCursor ? (
          <div className="form-actions" style={{ marginTop: 'var(--space-4)' }}>
            <button
              type="button"
              className="btn btn-sm"
              disabled={list.loadingMore}
              onClick={() => void list.loadMore()}
            >
              {list.loadingMore ? t('common.loading') : t('tasks.actions.loadMore')}
            </button>
          </div>
        ) : null}
      </Card>
    </div>
  );
}
