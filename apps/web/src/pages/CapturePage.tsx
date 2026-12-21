import { useEffect, useRef, useState, type FormEvent } from 'react';
import { api, type CaptureCommitResponse } from '../api/endpoints';
import type { CaptureCommitRequest, CaptureParseResult, TaskPriority } from '../api/types';
import { Card, PageHeader } from '../components/Card';
import { useHost } from '../host/HostProvider';
import type {
  CaptureCommitFields,
  CaptureCommitParams,
  CaptureCommitResult,
} from '../host/bridge';
import { t } from '../i18n/messages';
import { Link } from '../router/RouterProvider';
import { tasksPath } from '../router/paths';
import { captureCommitDisabled } from '../utils/captureCommit';
import { errorInfo, fieldError } from '../utils/errorText';
import { priorityLabel } from '../utils/labels';
import { useAsync } from '../utils/useAsync';

const PRIORITIES: TaskPriority[] = ['none', 'low', 'medium', 'high'];
const FINANCE_TYPES = ['expense', 'income'] as const;
const HEALTH_KINDS = ['meal', 'workout', 'weight'] as const;
/**
 * 草稿分宿主处理（D-7 §2.11）：
 * - 浏览器模式沿用 M-52 的 sessionStorage，本标签页刷新保留、关闭标签即丢弃；
 * - 桌面模式改走壳层 capture.getDraft/saveDraft/clearDraft，跨重启保留。
 */
const DRAFT_KEY = 'todo.capture.draft.v1';
const DRAFT_SAVE_DELAY_MS = 400;

/** 桌面桥的解析结果比 REST 多出 source/complete/note 等本地判定字段。 */
interface CapturePreviewState {
  raw: string;
  module: 'tasks' | 'finance' | 'health' | null;
  fields: FieldMap;
  missing: string[];
  ambiguous: Array<{ field: string; options: Array<{ value: string; label: string }> }>;
  moduleEnabled: boolean;
  complete?: boolean;
  source?: string;
  pendingConfirmation?: boolean;
  unresolved?: string[];
  note?: string;
}

interface Feedback {
  kind: 'info' | 'warning';
  text: string;
}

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

function normalizeModule(value: unknown): CaptureParseResult['module'] {
  return value === 'tasks' || value === 'finance' || value === 'health' ? value : null;
}

function toPreviewState(preview: {
  raw: string;
  module: unknown;
  fields: unknown;
  missing: string[];
  ambiguous: Array<{ field: string; options: Array<{ value: string; label: string }> }>;
  moduleEnabled: boolean;
  complete?: boolean;
  source?: string;
  pendingConfirmation?: boolean;
  unresolved?: string[];
  note?: string;
}): CapturePreviewState {
  return {
    raw: preview.raw,
    module: normalizeModule(preview.module),
    fields: (preview.fields ?? {}) as FieldMap,
    missing: preview.missing ?? [],
    ambiguous: preview.ambiguous ?? [],
    moduleEnabled: preview.moduleEnabled !== false,
    complete: preview.complete,
    source: preview.source,
    pendingConfirmation: preview.pendingConfirmation,
    unresolved: preview.unresolved,
    note: preview.note,
  };
}

/** R7：桥错误只有 code/message，code 形态的文案不透出，改为可读兜底。 */
function bridgeErrorText(error: unknown): string {
  const message = error instanceof Error ? error.message.trim() : '';
  if (message && !/^[a-z][a-z0-9_]*$/.test(message)) return message;
  return t('capture.queueError');
}

/** R6：一次确认提交一个 worker 侧操作 id；重试复用，文本/字段变更后重新生成。 */
function newOperationId(): string {
  try {
    if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
      return crypto.randomUUID();
    }
  } catch {
    // 非安全上下文时退回时间戳随机串。
  }
  return `op_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 10)}`;
}

/** R4：只回传确认表单里的任务字段，避免壳层用原文重解析覆盖用户编辑。 */
function buildBridgeFields(payloadFields: FieldMap): CaptureCommitFields {
  const optional = (key: string) => {
    const value = payloadFields[key];
    return typeof value === 'string' && value.trim() ? value.trim() : null;
  };
  return {
    title: readField(payloadFields, 'title').trim(),
    dueDate: optional('dueDate'),
    dueTime: optional('dueTime'),
    priority: optional('priority'),
    projectId: optional('projectId'),
    workspaceId: optional('workspaceId'),
    projectName: optional('projectName'),
  };
}

/** R7：草稿态的壳层原因映射为可读文案。 */
function draftReason(response: CaptureCommitResult, source?: string): string {
  if (response.queued) return '';
  if (response.error) return response.error;
  const note = response.preview?.note ?? '';
  if (note === 'capture.module_disabled') return t('capture.moduleDisabled');
  if (note === 'capture.local.draft_only' || note === 'capture.local.project_unresolved') {
    return t('capture.draftOnly');
  }
  return source === 'local' ? t('capture.localDraftSaved') : t('capture.draftOnly');
}

export function CapturePage({ compact = false }: { compact?: boolean }) {
  const { readOnly, readOnlyReason, showNotice, hostKind, callHost } = useHost();
  const isDesktop = hostKind !== 'browser';
  const catalogs = useAsync(async () => {
    const [workspaces, projects] = await Promise.all([api.listWorkspaces(), api.listProjects()]);
    return { workspaces: workspaces.items, projects: projects.items };
  }, []);

  const [text, setText] = useState<string>(() => (isDesktop ? '' : readDraft()));
  const [draftReady, setDraftReady] = useState(!isDesktop);
  const [parsing, setParsing] = useState(false);
  const [parseResult, setParseResult] = useState<CapturePreviewState | null>(null);
  const [fields, setFields] = useState<FieldMap>({});
  const [projectId, setProjectId] = useState('');
  const [projectRequired, setProjectRequired] = useState(false);
  const [formError, setFormError] = useState<string | null>(null);
  const [parseError, setParseError] = useState<unknown>(null);
  const [commitError, setCommitError] = useState<unknown>(null);
  const [committing, setCommitting] = useState(false);
  const [committed, setCommitted] = useState<CaptureCommitResponse | null>(null);
  const [feedback, setFeedback] = useState<Feedback | null>(null);
  const operationIdRef = useRef<string | null>(null);

  // 桌面模式：草稿以壳层 settings.json 的 captureDraft 为唯一来源，挂载时回填。
  useEffect(() => {
    if (!isDesktop) {
      if (readDraft()) showNotice('capture.draftRestored', 'info');
      return;
    }
    let cancelled = false;
    void callHost('capture.getDraft')
      .then((draft) => {
        if (cancelled) return;
        if (draft.text) {
          setText(draft.text);
          showNotice('capture.draftRestored', 'info');
        }
      })
      .catch(() => {
        // 桥不可用时保持空输入，不阻塞捕获。
      })
      .finally(() => {
        if (!cancelled) setDraftReady(true);
      });
    return () => {
      cancelled = true;
    };
  }, [isDesktop, callHost, showNotice]);

  // 浏览器模式：沿用 M-52 的 sessionStorage 行为，不删既有体验。
  useEffect(() => {
    if (isDesktop) return;
    try {
      if (text) window.sessionStorage.setItem(DRAFT_KEY, text);
      else window.sessionStorage.removeItem(DRAFT_KEY);
    } catch {
      // 隐私模式或配额不足时草稿仅保留在内存。
    }
  }, [text, isDesktop]);

  // 桌面模式：文本变更去抖后写入壳层草稿，跨重启保留（R5）。
  useEffect(() => {
    if (!isDesktop || !draftReady) return;
    const timer = window.setTimeout(() => {
      void callHost('capture.saveDraft', { text }).catch(() => {
        // 草稿落盘失败不阻塞编辑。
      });
    }, DRAFT_SAVE_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [text, isDesktop, draftReady, callHost]);

  function resetOperationId() {
    operationIdRef.current = null;
  }

  function resetForm() {
    setText('');
    setParseResult(null);
    setFields({});
    setProjectId('');
    setProjectRequired(false);
    setFormError(null);
    setCommitError(null);
    setParseError(null);
    resetOperationId();
  }

  function setField(key: string, value: unknown) {
    resetOperationId();
    setFields((previous) => ({ ...previous, [key]: value }));
    setFormError(null);
    setCommitError(null);
    setFeedback(null);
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
    setFeedback(null);
    setFormError(null);
    resetOperationId();
    try {
      // R1：桌面模式改走壳层 capture.parse，断网时由壳层回落本地解析。
      const result: CapturePreviewState = isDesktop
        ? toPreviewState(await callHost('capture.parse', { text: trimmed }))
        : await api.parseCapture(trimmed);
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
    setFeedback(null);
    const module = parseResult.module;
    try {
      // R3：桌面模式下任务一律经壳层入队；离线（source=local）财务/健康只保留草稿。
      if (isDesktop && (module === 'tasks' || parseResult.source === 'local')) {
        await commitViaBridge(module, payloadFields);
      } else {
        const response = await api.commitCapture({
          module,
          fields: payloadFields as unknown as CaptureCommitRequest['fields'],
        });
        setCommitted(response);
        showNotice('capture.commitSuccess', 'info');
        resetForm();
      }
    } catch (error) {
      // R7：桥错误只带 code/message，页面映射为可读文案，不展示原始码。
      setCommitError(isDesktop ? new Error(bridgeErrorText(error)) : error);
    } finally {
      setCommitting(false);
    }
  }

  /** 桌面模式提交：R4 回传确认后的字段，R6 复用 clientOperationId，R8 小窗收尾。 */
  async function commitViaBridge(
    module: 'tasks' | 'finance' | 'health',
    payloadFields: FieldMap,
  ) {
    let operationId = operationIdRef.current;
    if (!operationId) {
      operationId = newOperationId();
      operationIdRef.current = operationId;
    }
    const params: CaptureCommitParams = {
      text: text.trim(),
      clientOperationId: operationId,
    };
    if (module === 'tasks') {
      params.fields = buildBridgeFields(payloadFields);
      if (projectId) params.projectId = projectId;
    }
    const response = await callHost('capture.commit', { ...params });

    if (response.queued) {
      operationIdRef.current = null;
      setCommitted({
        entityType: response.operation.entityType,
        entityId: response.operation.entityId,
        entity: {},
      });
      setFeedback({
        kind: 'info',
        text: `${t('capture.queued')}，${t('sync.pending')} ${response.pendingCount} 项`,
      });
      void callHost('capture.clearDraft').catch(() => {
        // 清草稿失败不影响入队结果，下次保存会覆盖。
      });
      resetForm();
      if (compact) {
        void callHost('capture.close').catch(() => {
          // 关闭失败保持窗口，用户可手动关闭。
        });
      }
      return;
    }

    // 草稿态：本次提交作废操作 id，保留窗口与草稿（T4）。
    operationIdRef.current = null;
    setFeedback({
      kind: 'warning',
      text: `${t('capture.draftSaved')}：${draftReason(response, parseResult?.source)}`,
    });
  }

  const isTask = parseResult?.module === 'tasks';
  const commitInfo = commitError ? errorInfo(commitError) : null;
  // T1：离线只读不阻断本地入队桥，其余只读（版本不兼容、恢复中、解绑等）保持禁用。
  const commitDisabled = captureCommitDisabled({
    hostKind,
    readOnly,
    readOnlyReason,
    committing,
    moduleEnabled: parseResult?.moduleEnabled !== false,
    projectRequired,
    projectId,
  });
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
                setFeedback(null);
                // 文本再修改后本次提交的操作 id 作废（R6）。
                resetOperationId();
              }}
              disabled={parsing}
            />
            {!compact ? (
              <span className="settings-hint">
                {isDesktop ? t('capture.draftHintDesktop') : t('capture.draftHint')}
              </span>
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

      {feedback ? (
        <div
          className={`banner banner-${feedback.kind === 'warning' ? 'warning' : 'info'}`}
          role="status"
        >
          {feedback.text}
        </div>
      ) : null}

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

          {parseResult.source === 'local' ? (
            <div className="banner banner-info" role="status">
              {t('capture.localPreview')}
            </div>
          ) : null}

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
                        setFeedback(null);
                        resetOperationId();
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
                disabled={commitDisabled}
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
                  setFeedback(null);
                  resetOperationId();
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
