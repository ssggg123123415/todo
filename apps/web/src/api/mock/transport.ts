import { ApiError } from '../errors';
import { apiEvents } from '../events';
import type { ApiRequest, ApiTransport } from '../http';
import { sessionStore } from '../session';
import type {
  Backup,
  BackupConfig,
  BudgetView,
  CompleteTaskResponse,
  Credential,
  FinanceAggregate,
  Job,
  LedgerEntry,
  MealRecord,
  ModuleName,
  ModuleSetting,
  Task,
  TaskScope,
  TaskStatus,
  TodayFinanceSection,
  TodayHealthSection,
  TodayResponse,
  TodayTaskSection,
  WeightRecord,
  WorkoutRecord,
} from '../types';
import { isSameLocalDate, todayDateString } from '../../utils/date';
import { createMockDb, type MockDb } from './fixtures';

export type MockScenario = 'normal' | 'empty' | 'error' | 'slow' | 'disabled' | 'version' | 'partial';

let TIMEZONE = 'Asia/Shanghai';
const MODULE_NAMES: ModuleName[] = ['tasks', 'finance', 'health'];
const PRIORITIES: Task['priority'][] = ['none', 'low', 'medium', 'high'];
const MOCK_OWNER_KEY = 'todo.mock.owner';
const PUBLIC_PATHS = new Set(['/bootstrap', '/setup', '/auth/login']);

function hasMockOwner(): boolean {
  try {
    return window.localStorage.getItem(MOCK_OWNER_KEY) === '1';
  } catch {
    return false;
  }
}

function markMockOwner(): void {
  try {
    window.localStorage.setItem(MOCK_OWNER_KEY, '1');
  } catch {
    // 隐私模式下仅本次会话有效
  }
}

function newMockToken(): string {
  return `mock-session-${Date.now().toString(36)}`;
}

export function readMockScenario(): MockScenario {
  if (typeof window === 'undefined') return 'normal';
  const value = new URLSearchParams(window.location.search).get('mock');
  switch (value) {
    case 'empty':
    case 'error':
    case 'slow':
    case 'disabled':
    case 'version':
    case 'partial':
      return value;
    default:
      return 'normal';
  }
}

function sleep(milliseconds: number): Promise<void> {
  return new Promise((resolve) => {
    window.setTimeout(resolve, milliseconds);
  });
}

function readQuery(request: ApiRequest, key: string): string | undefined {
  const value = request.query?.[key];
  return value === undefined || value === null ? undefined : String(value);
}

function readBody(request: ApiRequest): Record<string, unknown> {
  return typeof request.body === 'object' && request.body !== null
    ? (request.body as Record<string, unknown>)
    : {};
}

const PRIORITY_RANK: Record<Task['priority'], number> = {
  none: 0,
  low: 1,
  medium: 2,
  high: 3,
};

function sortTasks(tasks: Task[]): Task[] {
  return [...tasks].sort((a, b) => {
    const aDue = a.dueDate ?? '9999-12-31';
    const bDue = b.dueDate ?? '9999-12-31';
    if (aDue !== bDue) return aDue < bDue ? -1 : 1;
    const byPriority = PRIORITY_RANK[b.priority] - PRIORITY_RANK[a.priority];
    if (byPriority !== 0) return byPriority;
    return a.createdAt.localeCompare(b.createdAt);
  });
}

function filterByScope(db: MockDb, scope: TaskScope, projectId?: string): Task[] {
  const today = todayDateString();
  const live = db.tasks.filter((task) => !task.deletedAt);
  switch (scope) {
    case 'today':
      return live.filter((task) => task.dueDate === today);
    case 'due':
      return live.filter((task) => task.dueDate != null && task.dueDate <= today);
    case 'overdue':
      return live.filter((task) => task.dueDate != null && task.dueDate < today);
    case 'inbox':
      return live.filter((task) => !task.projectId);
    case 'project':
      return projectId ? live.filter((task) => task.projectId === projectId) : [];
    case 'completed':
      return live.filter((task) => task.status === 'completed');
    case 'all':
      return live;
  }
}

function computeAggregate(db: MockDb): FinanceAggregate {
  const initialBalance = db.financeConfig.initialBalanceCents;
  const live = db.ledger.filter((entry) => !entry.deletedAt);
  const income = live
    .filter((entry) => entry.type === 'income')
    .reduce((sum, entry) => sum + entry.amountCents, 0);
  const expense = live
    .filter((entry) => entry.type === 'expense')
    .reduce((sum, entry) => sum + entry.amountCents, 0);
  const balanceCents = initialBalance === null ? null : initialBalance + income - expense;

  let budget: BudgetView | null = null;
  if (db.budget) {
    const { amountCents, startDate, endDate } = db.budget;
    const today = todayDateString();
    const status = today < startDate ? 'not_started' : today > endDate ? 'ended' : 'active';
    if (status === 'active') {
      const spentCents = live
        .filter((entry) => {
          if (entry.type !== 'expense') return false;
          const day = entry.occurredAt.slice(0, 10);
          return day >= startDate && day <= endDate;
        })
        .reduce((sum, entry) => sum + entry.amountCents, 0);
      budget = {
        status,
        amountCents,
        spentCents,
        remainingCents: amountCents - spentCents,
      };
    } else {
      budget = { status, amountCents, spentCents: null, remainingCents: null };
    }
  }

  return {
    balanceCents,
    needsSetup: initialBalance === null,
    budget,
  };
}

function latestWeight(db: MockDb): { weightX10: number; recordedAt: string } | null {
  const live = db.weights
    .filter((weight) => !weight.deletedAt)
    .sort((a, b) => b.recordedAt.localeCompare(a.recordedAt));
  const latest = live[0];
  return latest ? { weightX10: latest.weightX10, recordedAt: latest.recordedAt } : null;
}

function healthCounts(db: MockDb): { mealCount: number; workoutMinutes: number } {
  const mealCount = db.meals.filter(
    (meal) => !meal.deletedAt && isSameLocalDate(meal.recordedAt),
  ).length;
  const workoutMinutes = db.workouts
    .filter((workout) => !workout.deletedAt && isSameLocalDate(workout.recordedAt))
    .reduce((sum, workout) => sum + workout.durationMinutes, 0);
  return { mealCount, workoutMinutes };
}

function isModuleEnabled(db: MockDb, module: ModuleName, scenario: MockScenario): boolean {
  if (scenario === 'disabled' && (module === 'finance' || module === 'health')) {
    return false;
  }
  return db.modules[module];
}

function assertModuleEnabled(db: MockDb, module: ModuleName, scenario: MockScenario): void {
  if (!isModuleEnabled(db, module, scenario)) {
    throw new ApiError(409, 'MODULE_DISABLED', '模块已停用');
  }
}

function buildToday(db: MockDb, scenario: MockScenario): TodayResponse {
  const today = todayDateString();
  const dueTasks = sortTasks(filterByScope(db, 'due')).filter((task) => task.status === 'active');
  const aggregate = computeAggregate(db);
  const counts = healthCounts(db);

  const tasksSection: TodayTaskSection =
    scenario === 'empty'
      ? { status: 'ok', items: [], total: 0 }
      : { status: 'ok', items: dueTasks.slice(0, 5), total: dueTasks.length };

  const financeSection: TodayFinanceSection =
    scenario === 'partial'
      ? {
          status: 'unavailable',
          error: { code: 'INTERNAL_ERROR', message: '财务聚合暂不可用（?mock=partial）' },
        }
      : isModuleEnabled(db, 'finance', scenario)
        ? {
            status: 'ok',
            balanceCents: aggregate.balanceCents,
            needsSetup: aggregate.needsSetup,
            budget: aggregate.budget,
            error: null,
          }
        : { status: 'disabled' };

  const healthSection: TodayHealthSection =
    scenario === 'partial'
      ? { status: 'disabled' }
      : isModuleEnabled(db, 'health', scenario)
        ? {
            status: 'ok',
            mealCountTarget: db.healthGoal.mealCountTarget,
            mealCountActual: scenario === 'empty' ? 0 : counts.mealCount,
            workoutMinutesTarget: db.healthGoal.workoutMinutesTarget,
            workoutMinutesActual: scenario === 'empty' ? 0 : counts.workoutMinutes,
            latestWeight: scenario === 'empty' ? null : latestWeight(db),
            error: null,
          }
        : { status: 'disabled' };

  return {
    date: today,
    timezone: TIMEZONE,
    tasks: tasksSection,
    finance: financeSection,
    health: healthSection,
  };
}

function moduleSetting(module: ModuleName, enabled: boolean): ModuleSetting {
  return { module, enabled, updatedAt: new Date().toISOString() };
}

function matchTaskId(path: string): string | null {
  const match = /^\/tasks\/([^/]+)$/.exec(path);
  return match ? decodeURIComponent(match[1]) : null;
}

function hasOwn(source: Record<string, unknown>, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(source, key);
}

function conflictError(task: Task, clientVersion: number): ApiError {
  const message = '任务已在其他端更新，请刷新后重试';
  const clientRecord = { ...task, version: clientVersion };
  return new ApiError(409, 'VERSION_CONFLICT', message, {
    details: {
      serverRecord: task,
      clientRecord,
      conflictFields: ['version'],
    },
    body: {
      code: 'VERSION_CONFLICT',
      message,
      serverRecord: task,
      clientRecord,
      conflictFields: ['version'],
    },
  });
}

export function createMockTransport(): ApiTransport {
  const db = createMockDb();
  let nextTaskId = 9000;
  let nextLedgerId = 9000;
  let nextCredentialId = 1;
  let nextBackupId = 1;
  let nextJobId = 1;
  const credentials: Credential[] = [];
  const backups: Backup[] = [];
  const jobs: Job[] = [];
  let backupDirectory = 'mock 数据目录/backups';

  const finishJob = (job: Job): void => {
    job.state = 'succeeded';
    job.progress = 100;
    job.finishedAt = new Date().toISOString();
    if (job.kind === 'backup') {
      const backup: Backup = {
        id: `backup_mock_${nextBackupId++}`,
        fileName: `todo-backup-${Date.now()}.zip`,
        kind: 'manual',
        sizeBytes: 10240,
        container: 'zip',
        backupFormatVersion: 1,
        schemaVersion: 1,
        createdAt: new Date().toISOString(),
      };
      backups.unshift(backup);
      job.resultBackupId = backup.id;
    }
  };

  const startJob = (kind: Job['kind'], backupId: string | null): Job => {
    const job: Job = {
      id: `job_mock_${nextJobId++}`,
      kind,
      state: 'running',
      progress: 10,
      backupId,
      resultBackupId: null,
      createdAt: new Date().toISOString(),
      finishedAt: null,
      error: null,
    };
    jobs.unshift(job);
    window.setTimeout(() => finishJob(job), 1200);
    return { ...job };
  };

  return {
    kind: 'mock',
    async request<T>(request: ApiRequest): Promise<T> {
      const scenario = readMockScenario();
      const { path, method } = request;
      await sleep(scenario === 'slow' ? 1200 : 180);

      if (scenario === 'version') {
        throw new ApiError(426, 'VERSION_UNSUPPORTED', '客户端版本不受支持');
      }

      if (scenario === 'error') {
        throw new ApiError(503, 'INTERNAL_ERROR', '模拟服务故障（?mock=error）');
      }

      if (method === 'GET' && path === '/bootstrap') {
        const owner = hasMockOwner();
        const verified = owner && Boolean(sessionStore.get());
        return {
          state: owner ? (verified ? 'verified' : 'unverified') : 'uninitialized',
          timezone: verified ? TIMEZONE : null,
          device: null,
          serverTime: new Date().toISOString(),
        } as T;
      }

      if (method === 'POST' && path === '/setup') {
        if (hasMockOwner()) {
          throw new ApiError(409, 'ALREADY_INITIALIZED', '系统已完成初始化');
        }
        const body = readBody(request);
        const password = typeof body.password === 'string' ? body.password : '';
        const confirmPassword =
          typeof body.confirmPassword === 'string' ? body.confirmPassword : '';
        const timezone = typeof body.timezone === 'string' ? body.timezone.trim() : '';
        if (password.length < 12 || password.length > 128) {
          throw new ApiError(422, 'VALIDATION_ERROR', '密码长度需在 12–128 位之间', {
            field: 'password',
          });
        }
        if (password !== confirmPassword) {
          throw new ApiError(422, 'VALIDATION_ERROR', '两次输入的密码不一致', {
            field: 'confirmPassword',
          });
        }
        if (!timezone) {
          throw new ApiError(422, 'VALIDATION_ERROR', '时区不能为空', { field: 'timezone' });
        }
        markMockOwner();
        const token = newMockToken();
        sessionStore.set(token);
        return {
          token,
          createdAt: new Date().toISOString(),
          owner: { timezone },
        } as T;
      }

      if (method === 'POST' && path === '/auth/login') {
        if (!hasMockOwner()) {
          throw new ApiError(401, 'UNAUTHORIZED', '系统尚未初始化');
        }
        const body = readBody(request);
        const password = typeof body.password === 'string' ? body.password : '';
        if (password.length < 12 || password.length > 128) {
          throw new ApiError(422, 'VALIDATION_ERROR', '密码长度需在 12–128 位之间', {
            field: 'password',
          });
        }
        const token = newMockToken();
        sessionStore.set(token);
        return {
          token,
          createdAt: new Date().toISOString(),
          owner: { timezone: TIMEZONE },
        } as T;
      }

      if (!PUBLIC_PATHS.has(path) && !sessionStore.get()) {
        apiEvents.emit({ type: 'unauthorized', path });
        throw new ApiError(401, 'UNAUTHORIZED', '未登录或会话已失效');
      }

      if (method === 'POST' && path === '/auth/logout') {
        sessionStore.clear();
        return undefined as T;
      }

      if (method === 'GET' && path === '/auth/session') {
        return { owner: { timezone: TIMEZONE }, device: null } as T;
      }

      if (method === 'GET' && path === '/today') {
        return buildToday(db, scenario) as T;
      }

      if (path === '/tasks' && method === 'GET') {
        const scope = (readQuery(request, 'scope') as TaskScope | undefined) ?? 'today';
        const requestedStatus = readQuery(request, 'status') as TaskStatus | undefined;
        const effectiveStatus = scope === 'completed' ? 'completed' : requestedStatus ?? 'active';
        const base = filterByScope(db, scope, readQuery(request, 'projectId'));
        const filtered = sortTasks(base.filter((task) => task.status === effectiveStatus));
        const limit = Math.min(Math.max(Number(readQuery(request, 'limit') ?? 20), 1), 100);
        return {
          items: scenario === 'empty' ? [] : filtered.slice(0, limit),
          nextCursor: null,
        } as T;
      }

      if (path === '/tasks' && method === 'POST') {
        const body = readBody(request);
        const title = typeof body.title === 'string' ? body.title.trim() : '';
        if (!title || title.length > 200) {
          throw new ApiError(422, 'VALIDATION_ERROR', '标题长度需在 1–200 字之间', {
            field: 'title',
          });
        }
        const priority =
          typeof body.priority === 'string' &&
          PRIORITIES.includes(body.priority as Task['priority'])
            ? (body.priority as Task['priority'])
            : 'none';
        const dueDate = typeof body.dueDate === 'string' ? body.dueDate : null;
        const dueTime = typeof body.dueTime === 'string' ? body.dueTime : null;
        const recurrenceRule =
          typeof body.recurrenceRule === 'string' &&
          ['none', 'daily', 'weekly', 'monthly'].includes(body.recurrenceRule)
            ? (body.recurrenceRule as Task['recurrenceRule'])
            : 'none';
        const recurrenceUntil =
          typeof body.recurrenceUntil === 'string' ? body.recurrenceUntil : null;
        if (recurrenceRule !== 'none' && !dueDate) {
          throw new ApiError(422, 'VALIDATION_ERROR', 'recurrenceRule 非 none 时 dueDate 必填', {
            field: 'dueDate',
          });
        }
        if (recurrenceUntil && dueDate && recurrenceUntil < dueDate) {
          throw new ApiError(422, 'VALIDATION_ERROR', 'recurrenceUntil 不能早于 dueDate', {
            field: 'recurrenceUntil',
          });
        }
        const nowIso = new Date().toISOString();
        nextTaskId += 1;
        const taskId = `task_${nextTaskId}`;
        const task: Task = {
          id: taskId,
          title,
          projectId: typeof body.projectId === 'string' ? body.projectId : null,
          seriesId: recurrenceRule !== 'none' ? `series_${taskId}` : null,
          occurrenceDate: null,
          dueDate,
          dueTime,
          priority,
          notes: typeof body.notes === 'string' ? body.notes : null,
          status: 'active',
          completedAt: null,
          recurrenceRule,
          recurrenceUntil,
          recurrenceAnchorDay:
            recurrenceRule !== 'none' && dueDate ? Number(dueDate.slice(8, 10)) : null,
          version: 1,
          deletedAt: null,
          source: 'web',
          createdSource: 'web',
          credentialName: null,
          createdAt: nowIso,
          updatedAt: nowIso,
        };
        db.tasks.unshift(task);
        return task as T;
      }

      const completeMatch = /^\/tasks\/([^/]+)\/complete$/.exec(path);
      if (completeMatch && method === 'POST') {
        const taskId = decodeURIComponent(completeMatch[1]);
        const task = db.tasks.find((item) => item.id === taskId && !item.deletedAt);
        if (!task) {
          throw new ApiError(404, 'NOT_FOUND', '任务不存在');
        }
        if (task.status === 'completed') {
          const replay: CompleteTaskResponse = { task, nextTask: null, alreadyCompleted: true };
          return replay as T;
        }
        const body = readBody(request);
        const version = Number(body.version);
        if (!Number.isInteger(version) || version !== task.version) {
          throw conflictError(task, Number.isFinite(version) ? version : 0);
        }
        const nowIso = new Date().toISOString();
        task.status = 'completed';
        task.completedAt = nowIso;
        task.updatedAt = nowIso;
        task.version += 1;
        const result: CompleteTaskResponse = { task, nextTask: null, alreadyCompleted: false };
        return result as T;
      }

      const reopenMatch = /^\/tasks\/([^/]+)\/reopen$/.exec(path);
      if (reopenMatch && method === 'POST') {
        const taskId = decodeURIComponent(reopenMatch[1]);
        const task = db.tasks.find((item) => item.id === taskId && !item.deletedAt);
        if (!task) {
          throw new ApiError(404, 'NOT_FOUND', '任务不存在');
        }
        const version = Number(readBody(request).version);
        if (!Number.isInteger(version) || version !== task.version) {
          throw conflictError(task, Number.isFinite(version) ? version : 0);
        }
        if (task.status === 'completed') {
          task.status = 'active';
          task.completedAt = null;
          task.updatedAt = new Date().toISOString();
          task.version += 1;
        }
        return task as T;
      }

      const patchMatch = /^\/tasks\/([^/]+)$/.exec(path);
      if (patchMatch && method === 'PATCH') {
        const taskId = decodeURIComponent(patchMatch[1]);
        const task = db.tasks.find((item) => item.id === taskId);
        if (!task) {
          throw new ApiError(404, 'NOT_FOUND', '任务不存在');
        }
        if (task.deletedAt) {
          throw new ApiError(410, 'GONE', '任务已删除');
        }

        const body = readBody(request);
        const version = Number(body.version);
        if (!Number.isInteger(version) || version !== task.version) {
          throw conflictError(task, Number.isFinite(version) ? version : 0);
        }
        const previousDueDate = task.dueDate;

        if (hasOwn(body, 'title')) {
          const title = typeof body.title === 'string' ? body.title.trim() : '';
          if (!title || title.length > 200) {
            throw new ApiError(422, 'VALIDATION_ERROR', '标题长度需在 1–200 字之间', {
              field: 'title',
            });
          }
          task.title = title;
        }
        if (hasOwn(body, 'projectId')) {
          task.projectId = typeof body.projectId === 'string' ? body.projectId : null;
        }
        if (hasOwn(body, 'dueDate')) {
          task.dueDate = typeof body.dueDate === 'string' ? body.dueDate : null;
        }
        if (hasOwn(body, 'dueTime')) {
          task.dueTime = typeof body.dueTime === 'string' ? body.dueTime : null;
        }
        if (hasOwn(body, 'priority')) {
          if (
            typeof body.priority !== 'string' ||
            !PRIORITIES.includes(body.priority as Task['priority'])
          ) {
            throw new ApiError(422, 'VALIDATION_ERROR', '未知优先级', { field: 'priority' });
          }
          task.priority = body.priority as Task['priority'];
        }
        if (hasOwn(body, 'notes')) {
          if (typeof body.notes === 'string' && body.notes.length > 10000) {
            throw new ApiError(422, 'VALIDATION_ERROR', '备注过长', { field: 'notes' });
          }
          task.notes = typeof body.notes === 'string' ? body.notes : null;
        }
        if (hasOwn(body, 'recurrenceRule')) {
          if (
            typeof body.recurrenceRule !== 'string' ||
            !['none', 'daily', 'weekly', 'monthly'].includes(body.recurrenceRule)
          ) {
            throw new ApiError(422, 'VALIDATION_ERROR', '未知重复规则', {
              field: 'recurrenceRule',
            });
          }
          task.recurrenceRule = body.recurrenceRule as Task['recurrenceRule'];
        }
        if (hasOwn(body, 'recurrenceUntil')) {
          task.recurrenceUntil =
            typeof body.recurrenceUntil === 'string' ? body.recurrenceUntil : null;
        }
        if (task.recurrenceRule !== 'none' && !task.dueDate) {
          throw new ApiError(422, 'VALIDATION_ERROR', 'recurrenceRule 非 none 时 dueDate 必填', {
            field: 'dueDate',
          });
        }
        if (task.recurrenceUntil && task.dueDate && task.recurrenceUntil < task.dueDate) {
          throw new ApiError(422, 'VALIDATION_ERROR', 'recurrenceUntil 不能早于 dueDate', {
            field: 'recurrenceUntil',
          });
        }
        // recurrenceAnchorDay 在契约中为只读字段，用 Object.assign 绕过 readonly 赋值限制。
        if (task.recurrenceRule === 'none') {
          Object.assign(task, { recurrenceAnchorDay: null });
        } else if (task.dueDate) {
          const previousDay = previousDueDate ? previousDueDate.slice(8, 10) : null;
          const nextDay = task.dueDate.slice(8, 10);
          if (previousDay !== nextDay) {
            Object.assign(task, { recurrenceAnchorDay: Number(nextDay) });
          }
        }

        task.updatedAt = new Date().toISOString();
        task.version += 1;
        return task as T;
      }

      const taskIdFromPath = matchTaskId(path);
      if (taskIdFromPath && method === 'GET') {
        const task = db.tasks.find((item) => item.id === taskIdFromPath);
        if (!task) {
          throw new ApiError(404, 'NOT_FOUND', '任务不存在');
        }
        if (task.deletedAt) {
          throw new ApiError(410, 'GONE', '任务已删除');
        }
        return task as T;
      }

      if (method === 'GET' && path === '/workspaces') {
        return { items: db.workspaces.filter((item) => !item.deletedAt) } as T;
      }

      if (method === 'GET' && path === '/projects') {
        const workspaceId = readQuery(request, 'workspaceId');
        const items = db.projects.filter(
          (item) => !item.deletedAt && (!workspaceId || item.workspaceId === workspaceId),
        );
        return { items } as T;
      }

      if (method === 'GET' && path === '/finance/summary') {
        assertModuleEnabled(db, 'finance', scenario);
        return computeAggregate(db) as T;
      }

      if (method === 'GET' && path === '/finance/config') {
        assertModuleEnabled(db, 'finance', scenario);
        return db.financeConfig as T;
      }

      if (method === 'GET' && path === '/finance/budget') {
        assertModuleEnabled(db, 'finance', scenario);
        return db.budget as T;
      }

      if (method === 'GET' && path === '/ledger') {
        assertModuleEnabled(db, 'finance', scenario);
        const limit = Math.min(Math.max(Number(readQuery(request, 'limit') ?? 20), 1), 100);
        const items: LedgerEntry[] = scenario === 'empty'
          ? []
          : db.ledger
              .filter((entry) => !entry.deletedAt)
              .sort((a, b) => b.occurredAt.localeCompare(a.occurredAt))
              .slice(0, limit);
        return { items, nextCursor: null } as T;
      }

      if (method === 'POST' && path === '/ledger') {
        assertModuleEnabled(db, 'finance', scenario);
        const body = readBody(request);
        const type = body.type === 'income' ? 'income' : body.type === 'expense' ? 'expense' : null;
        const amountCents = Number(body.amountCents);
        const content = typeof body.content === 'string' ? body.content.trim() : '';
        if (!type) {
          throw new ApiError(422, 'VALIDATION_ERROR', 'type 必须为 income 或 expense', {
            field: 'type',
          });
        }
        if (!Number.isInteger(amountCents) || amountCents < 1 || amountCents > 99999999999) {
          throw new ApiError(422, 'VALIDATION_ERROR', '金额需为 1 到 99999999999 之间的整数（分）', {
            field: 'amountCents',
          });
        }
        if (!content || content.length > 200) {
          throw new ApiError(422, 'VALIDATION_ERROR', '内容长度需在 1–200 字之间', {
            field: 'content',
          });
        }
        const occurredAt =
          typeof body.occurredAt === 'string' && !Number.isNaN(Date.parse(body.occurredAt))
            ? body.occurredAt
            : new Date().toISOString();
        const now = new Date().toISOString();
        const entry: LedgerEntry = {
          id: `ledger_${++nextLedgerId}`,
          type,
          amountCents,
          content,
          category: typeof body.category === 'string' ? body.category : null,
          occurredAt,
          note: typeof body.note === 'string' ? body.note : null,
          version: 1,
          deletedAt: null,
          source: 'web',
          createdSource: 'web',
          credentialName: null,
          createdAt: now,
          updatedAt: now,
        };
        db.ledger.push(entry);
        return { ...entry, aggregate: computeAggregate(db) } as T;
      }

      if (method === 'PUT' && path === '/finance/config') {
        assertModuleEnabled(db, 'finance', scenario);
        const body = readBody(request);
        const value = body.initialBalanceCents;
        if (value !== null && (!Number.isInteger(value) || Math.abs(value as number) > 99999999999)) {
          throw new ApiError(422, 'VALIDATION_ERROR', '初始余额需为整数（分）或 null', {
            field: 'initialBalanceCents',
          });
        }
        db.financeConfig.initialBalanceCents = value as number | null;
        return { ...db.financeConfig, aggregate: computeAggregate(db) } as T;
      }

      if (method === 'PUT' && path === '/finance/budget') {
        assertModuleEnabled(db, 'finance', scenario);
        const body = readBody(request);
        const amountCents = Number(body.amountCents);
        const startDate = typeof body.startDate === 'string' ? body.startDate : '';
        const endDate = typeof body.endDate === 'string' ? body.endDate : '';
        if (!Number.isInteger(amountCents) || amountCents < 1) {
          throw new ApiError(422, 'VALIDATION_ERROR', '预算金额需为正整数（分）', {
            field: 'amountCents',
          });
        }
        if (!startDate || !endDate || startDate > endDate) {
          throw new ApiError(422, 'VALIDATION_ERROR', '预算区间不合法', { field: 'startDate' });
        }
        if (db.budget && body.baseVersion !== db.budget.version) {
          throw new ApiError(409, 'VERSION_CONFLICT', '预算已在其他端更新，请刷新后重试', {
            details: {
              serverRecord: db.budget,
              clientRecord: { ...body, version: body.baseVersion },
              conflictFields: ['version'],
            },
            body: {
              code: 'VERSION_CONFLICT',
              message: '预算已在其他端更新，请刷新后重试',
              serverRecord: db.budget,
              clientRecord: { ...body, version: body.baseVersion },
              conflictFields: ['version'],
            },
          });
        }
        db.budget = {
          amountCents,
          startDate,
          endDate,
          version: (db.budget?.version ?? 0) + 1,
        };
        return { ...db.budget, aggregate: computeAggregate(db) } as T;
      }

      if (method === 'GET' && path === '/health/goal') {
        assertModuleEnabled(db, 'health', scenario);
        return db.healthGoal as T;
      }

      if (method === 'GET' && path === '/health/meals') {
        assertModuleEnabled(db, 'health', scenario);
        const limit = Math.min(Math.max(Number(readQuery(request, 'limit') ?? 20), 1), 100);
        const date = readQuery(request, 'date');
        const items: MealRecord[] = scenario === 'empty'
          ? []
          : db.meals
              .filter(
                (meal) =>
                  !meal.deletedAt && (!date || isSameLocalDate(meal.recordedAt, date)),
              )
              .sort((a, b) => b.recordedAt.localeCompare(a.recordedAt))
              .slice(0, limit);
        return { items, nextCursor: null } as T;
      }

      if (method === 'GET' && path === '/health/workouts') {
        assertModuleEnabled(db, 'health', scenario);
        const limit = Math.min(Math.max(Number(readQuery(request, 'limit') ?? 20), 1), 100);
        const date = readQuery(request, 'date');
        const items: WorkoutRecord[] = scenario === 'empty'
          ? []
          : db.workouts
              .filter(
                (workout) =>
                  !workout.deletedAt && (!date || isSameLocalDate(workout.recordedAt, date)),
              )
              .sort((a, b) => b.recordedAt.localeCompare(a.recordedAt))
              .slice(0, limit);
        return { items, nextCursor: null } as T;
      }

      if (method === 'GET' && path === '/health/weights') {
        assertModuleEnabled(db, 'health', scenario);
        const limit = Math.min(Math.max(Number(readQuery(request, 'limit') ?? 20), 1), 100);
        const items: WeightRecord[] = scenario === 'empty'
          ? []
          : db.weights
              .filter((weight) => !weight.deletedAt)
              .sort((a, b) => b.recordedAt.localeCompare(a.recordedAt))
              .slice(0, limit);
        return { items, nextCursor: null } as T;
      }

      if (method === 'GET' && path === '/modules') {
        const items = MODULE_NAMES.map((module) =>
          moduleSetting(module, isModuleEnabled(db, module, scenario)),
        );
        return { items } as T;
      }

      const moduleMatch = /^\/modules\/([^/]+)$/.exec(path);
      if (moduleMatch && method === 'PATCH') {
        const module = decodeURIComponent(moduleMatch[1]) as ModuleName;
        if (!MODULE_NAMES.includes(module)) {
          throw new ApiError(422, 'VALIDATION_ERROR', '未知模块', { field: 'module' });
        }
        const body = readBody(request);
        if (typeof body.enabled !== 'boolean') {
          throw new ApiError(422, 'VALIDATION_ERROR', 'enabled 必须为布尔值', { field: 'enabled' });
        }
        db.modules[module] = body.enabled;
        return moduleSetting(module, body.enabled) as T;
      }

      if (method === 'GET' && path === '/auth/session') {
        return { owner: { timezone: TIMEZONE }, device: null } as T;
      }

      // FR-01 所有者时区与设备解绑
      if (method === 'PATCH' && path === '/owner') {
        const body = readBody(request);
        const timezone = typeof body.timezone === 'string' ? body.timezone.trim() : '';
        if (!timezone || body.confirm !== true) {
          throw new ApiError(422, 'VALIDATION_ERROR', '时区修改需要 confirm=true', {
            field: 'timezone',
          });
        }
        try {
          new Intl.DateTimeFormat('en-US', { timeZone: timezone });
        } catch {
          throw new ApiError(422, 'VALIDATION_ERROR', '无效的 IANA 时区', { field: 'timezone' });
        }
        TIMEZONE = timezone;
        return { timezone } as T;
      }

      if (method === 'GET' && path === '/device') {
        return null as T;
      }

      if (method === 'POST' && path === '/device/unbind-requests') {
        throw new ApiError(409, 'DEVICE_NOT_BOUND', '未绑定 Windows 设备');
      }

      if (method === 'DELETE' && path === '/device/unbind-requests/current') {
        throw new ApiError(409, 'UNBIND_NOT_PENDING', '当前没有待确认的解绑请求');
      }

      // FR-10 MCP 凭据
      if (method === 'GET' && path === '/mcp/credentials') {
        return { items: credentials.map((item) => ({ ...item })) } as T;
      }

      if (method === 'POST' && path === '/mcp/credentials') {
        const body = readBody(request);
        const name = typeof body.name === 'string' ? body.name.trim() : '';
        const modules = Array.isArray(body.modules)
          ? (body.modules.filter((item) => MODULE_NAMES.includes(item as ModuleName)) as ModuleName[])
          : [];
        const actions = Array.isArray(body.actions)
          ? (body.actions.filter((item) =>
              ['read', 'create', 'update'].includes(item as string),
            ) as Credential['actions'])
          : [];
        if (name.length < 1 || name.length > 50) {
          throw new ApiError(422, 'VALIDATION_ERROR', '名称需为 1–50 字', { field: 'name' });
        }
        if (modules.length === 0) {
          throw new ApiError(422, 'VALIDATION_ERROR', '至少选择一个模块', { field: 'modules' });
        }
        if (actions.length === 0) {
          throw new ApiError(422, 'VALIDATION_ERROR', '至少选择一个动作', { field: 'actions' });
        }
        if (credentials.filter((item) => !item.revokedAt).length >= 20) {
          throw new ApiError(409, 'CREDENTIAL_LIMIT_REACHED', '未撤销凭据已达 20 个');
        }
        if (credentials.some((item) => !item.revokedAt && item.name === name)) {
          throw new ApiError(422, 'VALIDATION_ERROR', '名称已存在', { field: 'name' });
        }
        const credential: Credential = {
          id: `cred_mock_${nextCredentialId++}`,
          name,
          modules,
          actions,
          createdAt: new Date().toISOString(),
          revokedAt: null,
        };
        credentials.unshift(credential);
        return { credential: { ...credential }, token: `mcp_mock_token_${Date.now()}` } as T;
      }

      const credentialMatch = /^\/mcp\/credentials\/([^/]+)$/.exec(path);
      if (credentialMatch && method === 'DELETE') {
        const credential = credentials.find(
          (item) => item.id === decodeURIComponent(credentialMatch[1]),
        );
        if (!credential) throw new ApiError(404, 'NOT_FOUND', '凭据不存在');
        if (!credential.revokedAt) credential.revokedAt = new Date().toISOString();
        return undefined as T;
      }

      // FR-11 备份 / 恢复 / 导出
      if (method === 'GET' && path === '/backups/config') {
        const config: BackupConfig = {
          directory: backupDirectory,
          writable: true,
          previousDirectory: null,
        };
        return config as T;
      }

      if (method === 'PUT' && path === '/backups/config') {
        const body = readBody(request);
        const directory = typeof body.directory === 'string' ? body.directory.trim() : '';
        if (!directory) {
          throw new ApiError(422, 'VALIDATION_ERROR', '目录不能为空', { field: 'directory' });
        }
        const previousDirectory = backupDirectory;
        backupDirectory = directory;
        return { directory, writable: true, previousDirectory } as T;
      }

      if (method === 'GET' && path === '/backups') {
        return {
          items: backups.map((item) => ({ ...item })),
          directoryInfo: backupDirectory,
        } as T;
      }

      if (method === 'POST' && path === '/backups') {
        return startJob('backup', null) as T;
      }

      if (method === 'POST' && path === '/backups/upload-restore') {
        return startJob('restore', null) as T;
      }

      const downloadMatch = /^\/backups\/([^/]+)\/download$/.exec(path);
      if (downloadMatch && method === 'GET') {
        const backup = backups.find((item) => item.id === decodeURIComponent(downloadMatch[1]));
        if (!backup) throw new ApiError(404, 'NOT_FOUND', '备份不存在');
        return new Blob(['mock backup'], { type: 'application/octet-stream' }) as T;
      }

      const restoreMatch = /^\/backups\/([^/]+)\/restore$/.exec(path);
      if (restoreMatch && method === 'POST') {
        const backup = backups.find((item) => item.id === decodeURIComponent(restoreMatch[1]));
        if (!backup) throw new ApiError(404, 'NOT_FOUND', '备份不存在');
        return startJob('restore', backup.id) as T;
      }

      if (method === 'GET' && path === '/jobs') {
        const kind = readQuery(request, 'kind');
        const state = readQuery(request, 'state');
        const limit = Math.min(Math.max(Number(readQuery(request, 'limit') ?? 20), 1), 50);
        const items = jobs
          .filter((job) => (!kind || job.kind === kind) && (!state || job.state === state))
          .slice(0, limit)
          .map((job) => ({ ...job }));
        return { items } as T;
      }

      const jobMatch = /^\/jobs\/([^/]+)$/.exec(path);
      if (jobMatch && method === 'GET') {
        const job = jobs.find((item) => item.id === decodeURIComponent(jobMatch[1]));
        if (!job) throw new ApiError(404, 'NOT_FOUND', '任务不存在');
        return { ...job } as T;
      }

      if (method === 'GET' && path === '/export') {
        return new Blob([JSON.stringify({ exportedAt: new Date().toISOString(), tasks: [] })], {
          type: 'application/json',
        }) as T;
      }

      const deleteTaskMatch = /^\/tasks\/([^/]+)$/.exec(path);
      if (deleteTaskMatch && method === 'DELETE') {
        const task = db.tasks.find(
          (item) => item.id === decodeURIComponent(deleteTaskMatch[1]) && !item.deletedAt,
        );
        if (!task) throw new ApiError(404, 'NOT_FOUND', '任务不存在');
        const version = Number(readQuery(request, 'version'));
        if (version !== task.version) throw conflictError(task, version);
        task.deletedAt = new Date().toISOString();
        task.updatedAt = task.deletedAt;
        task.version += 1;
        return undefined as T;
      }

      if (method === 'POST' && path === '/capture/parse') {
        const text = readBody(request).text;
        const raw = typeof text === 'string' ? text : '';
        return {
          raw,
          module: 'tasks',
          fields: {
            title: raw,
            projectId: null,
            projectName: null,
            dueDate: null,
            dueTime: null,
            priority: null,
            recurrenceRule: null,
            recurrenceUntil: null,
            notes: null,
          },
          missing: [],
          ambiguous: [],
          moduleEnabled: true,
        } as unknown as T;
      }

      if (method === 'POST' && path === '/capture/commit') {
        const body = readBody(request);
        const fields =
          typeof body.fields === 'object' && body.fields !== null
            ? (body.fields as Record<string, unknown>)
            : {};
        if (body.module === 'tasks') {
          const task = await this.request<Task>({
            method: 'POST',
            path: '/tasks',
            body: {
              title: fields.title,
              projectId: fields.projectId,
              dueDate: fields.dueDate,
              dueTime: fields.dueTime,
              priority: fields.priority,
              notes: fields.notes,
              recurrenceRule: fields.recurrenceRule ?? 'none',
              recurrenceUntil: fields.recurrenceUntil,
            },
          });
          return {
            entityType: 'task',
            entityId: task.id,
            entity: task,
          } as T;
        }
        return {
          entityType: String(body.module ?? 'unknown'),
          entityId: `entity_mock_${Date.now()}`,
          entity: fields,
        } as T;
      }

      throw new ApiError(404, 'NOT_FOUND', `mock 未实现：${method} ${path}`);
    },
  };
}
