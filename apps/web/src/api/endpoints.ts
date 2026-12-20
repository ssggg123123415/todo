import { getApiClient } from './client';
import { newIdempotencyKey } from './http';
import type {
  Backup,
  BackupConfig,
  Bootstrap,
  Budget,
  BudgetUpsert,
  BudgetWriteResponse,
  CaptureCommitRequest,
  CaptureParseResult,
  CompleteTaskResponse,
  Credential,
  CredentialAction,
  CredentialModule,
  Device,
  FinanceAggregate,
  FinanceConfig,
  FinanceConfigResponse,
  HealthGoal,
  Job,
  JobKind,
  JobState,
  LedgerCreate,
  LedgerListResponse,
  LedgerWriteResponse,
  MealListResponse,
  ModuleName,
  ModuleSetting,
  Project,
  SessionInfo,
  SessionResponse,
  SetupRequest,
  Task,
  TaskCreate,
  TaskListResponse,
  TaskScope,
  TaskStatus,
  TaskUpdate,
  TodayResponse,
  WeightListResponse,
  WorkoutListResponse,
  Workspace,
} from './types';

export interface ListTasksParams {
  scope?: TaskScope;
  status?: TaskStatus;
  projectId?: string;
  limit?: number;
  cursor?: string;
}

export interface CaptureCommitResponse {
  entityType: string;
  entityId: string;
  entity: Record<string, unknown>;
}

/**
 * 按 openapi/openapi.yaml 的 operationId 手写 typed client。
 * 类型全部来自生成产物 schema.ts；字段变更由 `npm run gen:api` 同步。
 */
export const api = {
  getBootstrap(): Promise<Bootstrap> {
    return getApiClient().request<Bootstrap>({ method: 'GET', path: '/bootstrap' });
  },

  setupOwner(payload: SetupRequest): Promise<SessionResponse> {
    return getApiClient().request<SessionResponse>({
      method: 'POST',
      path: '/setup',
      body: payload,
    });
  },

  login(password: string): Promise<SessionResponse> {
    return getApiClient().request<SessionResponse>({
      method: 'POST',
      path: '/auth/login',
      body: { password },
    });
  },

  logout(): Promise<void> {
    return getApiClient().request<void>({ method: 'POST', path: '/auth/logout' });
  },

  getToday(date?: string): Promise<TodayResponse> {
    return getApiClient().request<TodayResponse>({
      method: 'GET',
      path: '/today',
      query: { date },
    });
  },

  listTasks(params: ListTasksParams = {}): Promise<TaskListResponse> {
    return getApiClient().request<TaskListResponse>({
      method: 'GET',
      path: '/tasks',
      query: {
        scope: params.scope,
        status: params.status,
        projectId: params.projectId,
        limit: params.limit,
        cursor: params.cursor,
      },
    });
  },

  getTask(taskId: string): Promise<Task> {
    return getApiClient().request<Task>({
      method: 'GET',
      path: `/tasks/${encodeURIComponent(taskId)}`,
    });
  },

  updateTask(taskId: string, payload: TaskUpdate): Promise<Task> {
    return getApiClient().request<Task>({
      method: 'PATCH',
      path: `/tasks/${encodeURIComponent(taskId)}`,
      body: payload,
      idempotencyKey: newIdempotencyKey(),
    });
  },

  completeTask(taskId: string, version: number): Promise<CompleteTaskResponse> {
    return getApiClient().request<CompleteTaskResponse>({
      method: 'POST',
      path: `/tasks/${encodeURIComponent(taskId)}/complete`,
      body: { version },
      idempotencyKey: newIdempotencyKey(),
    });
  },

  reopenTask(taskId: string, version: number): Promise<Task> {
    return getApiClient().request<Task>({
      method: 'POST',
      path: `/tasks/${encodeURIComponent(taskId)}/reopen`,
      body: { version },
      idempotencyKey: newIdempotencyKey(),
    });
  },

  deleteTask(taskId: string, version: number): Promise<void> {
    return getApiClient().request<void>({
      method: 'DELETE',
      path: `/tasks/${encodeURIComponent(taskId)}`,
      query: { version },
    });
  },

  parseCapture(text: string): Promise<CaptureParseResult> {
    return getApiClient().request<CaptureParseResult>({
      method: 'POST',
      path: '/capture/parse',
      body: { text },
    });
  },

  commitCapture(payload: CaptureCommitRequest): Promise<CaptureCommitResponse> {
    return getApiClient().request<CaptureCommitResponse>({
      method: 'POST',
      path: '/capture/commit',
      body: payload,
      idempotencyKey: newIdempotencyKey(),
    });
  },

  createTask(payload: TaskCreate): Promise<Task> {
    return getApiClient().request<Task>({
      method: 'POST',
      path: '/tasks',
      body: payload,
      idempotencyKey: newIdempotencyKey(),
    });
  },

  listWorkspaces(): Promise<{ items: Workspace[] }> {
    return getApiClient().request<{ items: Workspace[] }>({ method: 'GET', path: '/workspaces' });
  },

  listProjects(workspaceId?: string): Promise<{ items: Project[] }> {
    return getApiClient().request<{ items: Project[] }>({
      method: 'GET',
      path: '/projects',
      query: { workspaceId },
    });
  },

  getFinanceSummary(): Promise<FinanceAggregate> {
    return getApiClient().request<FinanceAggregate>({ method: 'GET', path: '/finance/summary' });
  },

  getFinanceConfig(): Promise<FinanceConfig> {
    return getApiClient().request<FinanceConfig>({ method: 'GET', path: '/finance/config' });
  },

  putFinanceConfig(initialBalanceCents: number | null): Promise<FinanceConfigResponse> {
    return getApiClient().request<FinanceConfigResponse>({
      method: 'PUT',
      path: '/finance/config',
      body: { initialBalanceCents },
      idempotencyKey: newIdempotencyKey(),
    });
  },

  getBudget(): Promise<Budget | null> {
    return getApiClient().request<Budget | null>({ method: 'GET', path: '/finance/budget' });
  },

  putBudget(payload: BudgetUpsert): Promise<BudgetWriteResponse> {
    return getApiClient().request<BudgetWriteResponse>({
      method: 'PUT',
      path: '/finance/budget',
      body: payload,
      idempotencyKey: newIdempotencyKey(),
    });
  },

  createLedgerEntry(payload: LedgerCreate): Promise<LedgerWriteResponse> {
    return getApiClient().request<LedgerWriteResponse>({
      method: 'POST',
      path: '/ledger',
      body: payload,
      idempotencyKey: newIdempotencyKey(),
    });
  },

  listLedger(params: { from?: string; to?: string; type?: 'income' | 'expense'; limit?: number } = {}): Promise<LedgerListResponse> {
    return getApiClient().request<LedgerListResponse>({
      method: 'GET',
      path: '/ledger',
      query: {
        from: params.from,
        to: params.to,
        type: params.type,
        limit: params.limit,
      },
    });
  },

  getHealthGoal(): Promise<HealthGoal> {
    return getApiClient().request<HealthGoal>({ method: 'GET', path: '/health/goal' });
  },

  listMeals(params: { date?: string; limit?: number } = {}): Promise<MealListResponse> {
    return getApiClient().request<MealListResponse>({
      method: 'GET',
      path: '/health/meals',
      query: { date: params.date, limit: params.limit },
    });
  },

  listWorkouts(params: { date?: string; limit?: number } = {}): Promise<WorkoutListResponse> {
    return getApiClient().request<WorkoutListResponse>({
      method: 'GET',
      path: '/health/workouts',
      query: { date: params.date, limit: params.limit },
    });
  },

  listWeights(params: { limit?: number } = {}): Promise<WeightListResponse> {
    return getApiClient().request<WeightListResponse>({
      method: 'GET',
      path: '/health/weights',
      query: { limit: params.limit },
    });
  },

  listModules(): Promise<{ items: ModuleSetting[] }> {
    return getApiClient().request<{ items: ModuleSetting[] }>({ method: 'GET', path: '/modules' });
  },

  updateModule(module: ModuleName, enabled: boolean): Promise<ModuleSetting> {
    return getApiClient().request<ModuleSetting>({
      method: 'PATCH',
      path: `/modules/${encodeURIComponent(module)}`,
      body: { enabled },
      idempotencyKey: newIdempotencyKey(),
    });
  },

  getSession(): Promise<SessionInfo> {
    return getApiClient().request<SessionInfo>({ method: 'GET', path: '/auth/session' });
  },

  updateOwnerTimezone(timezone: string): Promise<{ timezone: string }> {
    return getApiClient().request<{ timezone: string }>({
      method: 'PATCH',
      path: '/owner',
      body: { timezone, confirm: true },
      idempotencyKey: newIdempotencyKey(),
    });
  },

  getDevice(): Promise<Device | null> {
    return getApiClient().request<Device | null>({ method: 'GET', path: '/device' });
  },

  requestUnbind(): Promise<Device> {
    return getApiClient().request<Device>({
      method: 'POST',
      path: '/device/unbind-requests',
      idempotencyKey: newIdempotencyKey(),
    });
  },

  cancelUnbind(): Promise<void> {
    return getApiClient().request<void>({
      method: 'DELETE',
      path: '/device/unbind-requests/current',
    });
  },

  /**
   * GAP-04：确认解绑。正式入口走壳层 `device.confirmUnbind`（本地队列/草稿由壳层断言），
   * 这里仅供 mock/调试；页面不得在浏览器模式传 localQueueEmpty:true 硬闯。
   */
  confirmUnbind(localQueueEmpty: boolean, draftEmpty: boolean): Promise<void> {
    return getApiClient().request<void>({
      method: 'POST',
      path: '/device/unbind-confirmations',
      body: { localQueueEmpty, draftEmpty },
      idempotencyKey: newIdempotencyKey(),
    });
  },

  // FR-10 MCP 凭据
  listCredentials(): Promise<{ items: Credential[] }> {
    return getApiClient().request<{ items: Credential[] }>({
      method: 'GET',
      path: '/mcp/credentials',
    });
  },

  createCredential(payload: {
    name: string;
    modules: CredentialModule[];
    actions: CredentialAction[];
  }): Promise<{ credential: Credential; token: string }> {
    return getApiClient().request<{ credential: Credential; token: string }>({
      method: 'POST',
      path: '/mcp/credentials',
      body: payload,
      idempotencyKey: newIdempotencyKey(),
    });
  },

  revokeCredential(credentialId: string): Promise<void> {
    return getApiClient().request<void>({
      method: 'DELETE',
      path: `/mcp/credentials/${encodeURIComponent(credentialId)}`,
    });
  },

  // FR-11 备份 / 恢复 / 导出
  listBackups(): Promise<{ items: Backup[]; directoryInfo: string }> {
    return getApiClient().request<{ items: Backup[]; directoryInfo: string }>({
      method: 'GET',
      path: '/backups',
    });
  },

  createBackup(): Promise<Job> {
    return getApiClient().request<Job>({
      method: 'POST',
      path: '/backups',
      idempotencyKey: newIdempotencyKey(),
    });
  },

  downloadBackup(backupId: string): Promise<Blob> {
    return getApiClient().request<Blob>({
      method: 'GET',
      path: `/backups/${encodeURIComponent(backupId)}/download`,
      responseType: 'blob',
    });
  },

  restoreBackup(backupId: string): Promise<Job> {
    return getApiClient().request<Job>({
      method: 'POST',
      path: `/backups/${encodeURIComponent(backupId)}/restore`,
      body: { confirm: true },
      idempotencyKey: newIdempotencyKey(),
    });
  },

  uploadRestore(file: File): Promise<Job> {
    const form = new FormData();
    form.append('file', file);
    form.append('confirm', 'true');
    return getApiClient().request<Job>({
      method: 'POST',
      path: '/backups/upload-restore',
      rawBody: form,
      idempotencyKey: newIdempotencyKey(),
    });
  },

  getJob(jobId: string): Promise<Job> {
    return getApiClient().request<Job>({
      method: 'GET',
      path: `/jobs/${encodeURIComponent(jobId)}`,
    });
  },

  listJobs(params: { kind?: JobKind; state?: JobState; limit?: number } = {}): Promise<{
    items: Job[];
  }> {
    return getApiClient().request<{ items: Job[] }>({
      method: 'GET',
      path: '/jobs',
      query: { kind: params.kind, state: params.state, limit: params.limit },
    });
  },

  getBackupConfig(): Promise<BackupConfig> {
    return getApiClient().request<BackupConfig>({
      method: 'GET',
      path: '/backups/config',
    });
  },

  putBackupConfig(directory: string): Promise<BackupConfig> {
    return getApiClient().request<BackupConfig>({
      method: 'PUT',
      path: '/backups/config',
      body: { directory },
      idempotencyKey: newIdempotencyKey(),
    });
  },

  exportJson(): Promise<Blob> {
    return getApiClient().request<Blob>({
      method: 'GET',
      path: '/export',
      query: { format: 'json' },
      responseType: 'blob',
    });
  },
};
