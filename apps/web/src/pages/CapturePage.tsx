import { useEffect, useRef, useState, type FormEvent } from 'react';
import { api, type CaptureCommitResponse } from '../api/endpoints';
import type { CaptureCommitRequest, CaptureParseResult, TaskPriority } from '../api/types';
import { Card, PageHeader } from '../components/Card';
import { useHost } from '../host/HostProvider';
import { t } from '../i18n/messages';
import { Link } from '../router/RouterProvider';
import { tasksPath } from '../router/paths';
import { errorInfo, fieldError } from '../utils/errorText';
import { priorityLabel } from '../utils/labels';
import { useAsync } from '../utils/useAsync';

const PRIORITIES: TaskPriority[] = ['none', 'low', 'medium', 'high'];
const FINANCE_TYPES = ['expense', 'income'] as const;
const HEALTH_KINDS = ['meal', 'workout', 'weight'] as const;
/** Web 草稿按 M-52：sessionStorage，本标签页刷新保留，关闭标签即丢弃。 */
const DRAFT_KEY = 'todo.capture.draft.v1';

function readDraft(): string {
  try {
    return window.sessionStorage.getItem(DRAFT_KEY) ?? '';
  } catch {
    return '';
  }
}

type FieldMap = Record<string, unknown>;

function readField(fields: FieldMap, key: string): string {
  const value = fields[key];
  if (value === null || value === undefined) return '';
  return String(value);
}

export function CapturePage({ compact = false }: { compact?: boolean }) {
  const { readOnly, showNotice } = useHost();
  const catalogs = useAsync(async () => {
    const [workspaces, projects] = await Promise.all([api.listWorkspaces(), api.listProjects()]);
    return { workspaces: workspaces.items, projects: projects.items };
  }, []);

  const [text, setText] = useState(readDraft);
  const restoredRef = useRef(false);
  const [parsing, setParsing] = useState(false);
  const [parseResult, setParseResult] = useState<CaptureParseResult | null>(null);
  const [fields, setFields] = useState<FieldMap>({});
  const [projectId, setProjectId] = useState('');
  const [projectRequired, setProjectRequired] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [parseError, setParseError] = useState<unknown>(null);
  const [commitError, setCommitError] = useState<unknown>(null);
  const [committing, setCommitting] = useState(false);
  const [committed, setCommitted] = useState<CaptureCommitResponse | null>(null);

  useEffect(() => {
    try {
      if (text) window.sessionStorage.setItem(DRAFT_KEY, text);
      else window.sessionStorage.removeItem(DRAFT_KEY);
    } catch {
      // 隐私模式或配额不足时草稿仅保留在内存。
    }
  }, [text]);

  useEffect(() => {
    if (restoredRef.current) return;
    restoredRef.current = true;
    if (readDraft()) showNotice('capture.draftRestored', 'info');
  }, [showNotice]);

  function setField(key: string, value: unknown) {
    setFields((previous) => ({ ...previous, [key]: value }));
    setFormError(null);
    setCommitError(null);
  }

  async function handleParse(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const trimmed = text.trim();
    if (!trimmed) {
      setFormError(t('capture.titleRequired'));
      return;
    }
    setParsing(true);
    setParseError(null);
    setCommitError(null);
    setCommitted(null);
    setFormError(null);
    try {
      const result = await api.parseCapture(trimmed);
      const nextFields = { ...((result.fields ?? {}) as FieldMap) };
      setParseResult(result);
      setFields(nextFields);

      // 项目消歧：只有唯一同名项目才预选；跨工作区同名必须由用户显式选择。
      if (result.module === 'tasks') {
        const projectName =
          typeof nextFields.projectName === 'string' ? nextFields.projectName : '';
        const ambiguousProject = result.ambiguous.some((item) => item.field === 'projectName');
        const candidates = (catalogs.data?.projects ?? []).filter(
          (project) => project.name === projectName,
        );
        if (ambiguousProject) {
          setProjectRequired(true);
          setProjectId('');
        } else if (typeof nextFields.projectId === 'string' && nextFields.projectId) {
          setProjectRequired(false);
          setProjectId(nextFields.projectId);
        } else if (candidates.length === 1) {
          setProjectRequired(false);
          setProjectId(candidates[0].id);
          setFields((previous) => ({
            ...previous,
            projectId: candidates[0].id,
            workspaceId: candidates[0].workspaceId,
            projectName: candidates[0].name,
          }));
        } else {
          setProjectRequired(candidates.length > 1);
          setProjectId('');
        }
      } else {
        setProjectRequired(false);
        setProjectId('');
      }
    } catch (error) {
      setParseError(error);
      setParseResult(null);
    } finally {
      setParsing(false);
    }
  }

  async function handleCommit() {
    if (!parseResult || parseResult.module === null) return;
    if (parseResult.module === 'tasks' && !readField(fields, 'title').trim()) {
      setFormError(t('capture.titleRequired'));
      return;
    }
    if (parseResult.module === 'tasks' && projectRequired && !projectId) {
      setFormError(t('capture.projectRequired'));
      return;
    }

    const payloadFields: FieldMap = { ...fields };
    for (const key of ['amountCents', 'durationMinutes', 'weightX10']) {
      const raw = payloadFields[key];
      if (raw === '' || raw === null || raw === undefined) {
        payloadFields[key] = null;
      } else {
        const parsed = Number(raw);
        payloadFields[key] = Number.isFinite(parsed) ? parsed : null;
      }
    }
    if (parseResult.module === 'tasks' && projectId) {
      const project = catalogs.data?.projects.find((item) => item.id === projectId);
      payloadFields.projectId = projectId;
      if (project) {
        payloadFields.workspaceId = project.workspaceId;
        payloadFields.projectName = project.name;
      }
    }

    setCommitting(true);
    setCommitError(null);
    setFormError(null);
    try {
      const response = await api.commitCapture({
        module: parseResult.module,
        fields: payloadFields as unknown as CaptureCommitRequest['fields'],
      });
      setCommitted(response);
      showNotice('capture.commitSuccess', 'info');
      setText('');
      setParseResult(null);
      setFields({});
      setProjectId('');
      setProjectRequired(false);
    } catch (error) {
      setCommitError(error);
    } finally {
      setCommitting(false);
    }
  }

  const isTask = parseResult?.module === 'tasks';
  const commitInfo = commitError ? errorInfo(commitError) : null;
  const projectOptions = catalogs.data?.projects ?? [];
  const TASK_RENDERED = new Set(['title', 'dueDate', 'dueTime', 'priority', 'projectName']);
  const FINANCE_RENDERED = new Set(['type', 'amountCents', 'content', 'category', 'occurredAt']);
  const HEALTH_RENDERED = new Set([
    'kind',
    'mealType',
    'content',
    'durationMinutes',
    'weightX10',
    'recordedAt',
  ]);

  function textInput(key: string, label: string, type = 'text') {
    return (
      <div className="field" key={key}>
        <label className="field-label" htmlFor={`capture-field-${key}`}>
          {label}
        </label>
        <input
          id={`capture-field-${key}`}
          className="input"
          type={type}
          value={readField(fields, key)}
          onChange={(event) => setField(key, event.target.value || null)}
          disabled={committing}
          aria-invalid={Boolean(fieldError(commitError, key))}
        />
        {fieldError(commitError, key) ? (
          <p className="field-error" role="alert">
            {fieldError(commitError, key)}
          </p>
        ) : null}
      </div>
    );
  }

  function selectInput(
    key: string,
    label: string,
    options: Array<{ value: string; label: string }>,
  ) {
    return (
      <div className="field" key={key}>
        <label className="field-label" htmlFor={`capture-field-${key}`}>
          {label}
        </label>
        <select
          id={`capture-field-${key}`}
          className="select"
          value={readField(fields, key)}
          onChange={(event) => setField(key, event.target.value || null)}
          disabled={committing}
          aria-invalid={Boolean(fieldError(commitError, key))}
        >
          <option value="">—</option>
          {options.map((option) => (
            <option key={option.value} value={option.value}>
              {option.label}
            </option>
          ))}
        </select>
        {fieldError(commitError, key) ? (
          <p className="field-error" role="alert">
            {fieldError(commitError, key)}
          </p>
        ) : null}
      </div>
    );
  }

  return (
    <div className={compact ? 'compact-page' : 'page'}>
      {compact ? (
        <h1 className="compact-title">{t('capture.title')}</h1>
      ) : (
        <PageHeader title={t('capture.title')} subtitle={t('capture.subtitle')} />
      )}

      <Card>
        <form className="form" onSubmit={(event) => void handleParse(event)}>
          <div className="field">
            <label className="field-label" htmlFor="capture-text">
              {t('capture.inputLabel')}
            </label>
            <textarea
              id="capture-text"
              className="textarea"
              value={text}
              maxLength={2000}
              placeholder={t('capture.placeholderLong')}
              onChange={(event) => {
                setText(event.target.value);
                setFormError(null);
              }}
              disabled={parsing}
            />
            {!compact ? (
              <span className="settings-hint">{t('capture.draftHint')}</span>
            ) : null}
          </div>
          {parseError ? (
            <div className="banner banner-error" role="alert">
              {errorInfo(parseError).message}
            </div>
          ) : null}
          {formError && !parseResult ? (
            <div className="banner banner-error" role="alert">
              {formError}
            </div>
          ) : null}
          <div className="form-actions">
            <button type="submit" className="btn btn-primary" disabled={parsing || !text.trim()}>
              {parsing ? t('capture.parsing') : t('capture.parse')}
            </button>
            {!compact ? (
              <span className="inline-note">
                {parseResult ? t('capture.confirmHint') : t('capture.contractNote')}
              </span>
            ) : null}
          </div>
        </form>
      </Card>

      {committed ? (
        <Card title={t('capture.commitSuccess')}>
          <div className="kv">
            <span className="kv-key">entityType</span>
            <span className="kv-value">{committed.entityType}</span>
            <span className="kv-key">entityId</span>
            <span className="kv-value">{committed.entityId}</span>
          </div>
          <div className="form-actions">
            {!compact ? (
              <Link className="btn btn-ghost btn-sm" to={tasksPath({ scope: 'all' })}>
                {t('capture.viewTasks')}
              </Link>
            ) : null}
          </div>
        </Card>
      ) : null}

      {parseResult ? (
        <Card title={t('capture.confirmTitle')} subtitle={t('capture.confirmHint')}>
          <div className="kv" style={{ marginBottom: 'var(--space-3)' }}>
            <span className="kv-key">{t('capture.result')}</span>
            <span className="kv-value">
              {parseResult.module === 'tasks'
                ? t('capture.module.tasks')
                : parseResult.module === 'finance'
                  ? t('capture.module.finance')
                  : parseResult.module === 'health'
                    ? t('capture.module.health')
                    : t('capture.module.unknown')}
            </span>
          </div>

          {parseResult.moduleEnabled === false ? (
            <div className="banner banner-warning" role="alert">
              {t('capture.moduleDisabled')}
            </div>
          ) : null}

          {parseResult.missing.length > 0 ? (
            <p className="settings-hint">
              {t('capture.missing')}：{parseResult.missing.join('、')}
            </p>
          ) : null}

          {parseResult.ambiguous.length > 0 ? (
            <p className="settings-hint">
              {t('capture.ambiguous')}：
              {parseResult.ambiguous.map((item) => item.field).join('、')}
            </p>
          ) : null}

          {parseResult.module === null ? (
            <div className="banner banner-warning" role="alert">
              {t('capture.unknownHint')}
            </div>
          ) : (
            <div className="form-grid">
              {isTask ? (
                <>
                  {textInput('title', t('capture.field.title'))}
                  {textInput('dueDate', t('capture.field.dueDate'), 'date')}
                  {textInput('dueTime', t('capture.field.dueTime'), 'time')}
                  {selectInput(
                    'priority',
                    t('capture.field.priority'),
                    PRIORITIES.map((item) => ({ value: item, label: priorityLabel(item) })),
                  )}
                  <div className="field form-span-2">
                    <label className="field-label" htmlFor="capture-project">
                      {t('capture.field.project')}
                    </label>
                    <select
                      id="capture-project"
                      className="select"
                      value={projectId}
                      onChange={(event) => {
                        setProjectId(event.target.value);
                        setProjectRequired(false);
                        setFormError(null);
                      }}
                      disabled={committing || projectOptions.length === 0}
                      aria-invalid={Boolean(formError && projectRequired && !projectId)}
                    >
                      <option value="">{t('capture.projectInbox')}</option>
                      {(catalogs.data?.workspaces ?? []).map((workspace) => (
                        <optgroup key={workspace.id} label={workspace.name}>
                          {projectOptions
                            .filter((project) => project.workspaceId === workspace.id)
                            .map((project) => (
                              <option key={project.id} value={project.id}>
                                {project.name}
                              </option>
                            ))}
                        </optgroup>
                      ))}
                    </select>
                    <span className="settings-hint">{t('capture.projectHint')}</span>
                  </div>
                  {parseResult.ambiguous
                    .filter((item) => !TASK_RENDERED.has(item.field))
                    .map((item) =>
                      selectInput(
                        item.field,
                        item.field,
                        item.options.map((option) => ({
                          value: option.value,
                          label: option.label,
                        })),
                      ),
                    )}
                </>
              ) : null}

              {parseResult.module === 'finance' ? (
                <>
                  {selectInput(
                    'type',
                    t('capture.field.type'),
                    FINANCE_TYPES.map((item) => ({
                      value: item,
                      label: item === 'expense' ? '支出' : '收入',
                    })),
                  )}
                  {textInput('amountCents', t('capture.field.amountCents'), 'number')}
                  {textInput('content', t('capture.field.content'))}
                  {textInput('category', t('capture.field.category'))}
                  {textInput('occurredAt', t('capture.field.occurredAt'))}
                  {parseResult.ambiguous
                    .filter((item) => !FINANCE_RENDERED.has(item.field))
                    .map((item) =>
                      selectInput(
                        item.field,
                        item.field,
                        item.options.map((option) => ({
                          value: option.value,
                          label: option.label,
                        })),
                      ),
                    )}
                </>
              ) : null}

              {parseResult.module === 'health' ? (
                <>
                  {selectInput(
                    'kind',
                    t('capture.field.kind'),
                    HEALTH_KINDS.map((item) => ({
                      value: item,
                      label: item === 'meal' ? '饮食' : item === 'workout' ? '训练' : '体重',
                    })),
                  )}
                  {textInput('mealType', t('capture.field.mealType'))}
                  {textInput('content', t('capture.field.content'))}
                  {textInput('durationMinutes', t('capture.field.durationMinutes'), 'number')}
                  {textInput('weightX10', t('capture.field.weightX10'), 'number')}
                  {textInput('recordedAt', t('capture.field.recordedAt'))}
                  {parseResult.ambiguous
                    .filter((item) => !HEALTH_RENDERED.has(item.field))
                    .map((item) =>
                      selectInput(
                        item.field,
                        item.field,
                        item.options.map((option) => ({
                          value: option.value,
                          label: option.label,
                        })),
                      ),
                    )}
                </>
              ) : null}
            </div>
          )}

          {formError && parseResult ? (
            <div className="banner banner-error" role="alert">
              {formError}
            </div>
          ) : null}
          {commitInfo && !commitInfo.field ? (
            <div className="banner banner-error" role="alert">
              {commitInfo.message}
            </div>
          ) : null}

          {parseResult.module !== null ? (
            <div className="form-actions">
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => void handleCommit()}
                disabled={
                  readOnly ||
                  committing ||
                  parseResult.moduleEnabled === false ||
                  (projectRequired && !projectId)
                }
              >
                {committing ? t('capture.committing') : t('capture.commit')}
              </button>
              <button
                type="button"
                className="btn btn-ghost"
                onClick={() => {
                  setParseResult(null);
                  setCommitted(null);
                  setFields({});
                  setProjectId('');
                  setProjectRequired(false);
                  setFormError(null);
                  setCommitError(null);
                }}
              >
                {t('capture.reparse')}
              </button>
            </div>
          ) : null}
        </Card>
      ) : null}
    </div>
  );
}
