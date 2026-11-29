import type { components, operations } from './schema';

type Schemas = components['schemas'];

export type ApiErrorBody = Schemas['Error'];
export type ConflictErrorBody = Schemas['ConflictError'];
export type Bootstrap = Schemas['Bootstrap'];
export type SetupRequest = Schemas['SetupRequest'];
export type SessionResponse = Schemas['SessionResponse'];
export type Device = Schemas['Device'];
export type Workspace = Schemas['Workspace'];
export type Project = Schemas['Project'];
export type Task = Schemas['Task'];
export type TaskCreate = Schemas['TaskCreate'];
export type TaskUpdate = Schemas['TaskUpdate'];
export type TodayResponse = Schemas['TodayResponse'];
export type TodayTaskSection = TodayResponse['tasks'];
export type TodayFinanceSection = TodayResponse['finance'];
export type TodayHealthSection = TodayResponse['health'];
export type LedgerEntry = Schemas['LedgerEntry'];
export type LedgerCreate = Schemas['LedgerCreate'];
export type LedgerWriteResponse = Schemas['LedgerWriteResponse'];
export type FinanceAggregate = Schemas['FinanceAggregate'];
export type FinanceConfig = Schemas['FinanceConfig'];
export type FinanceConfigResponse = Schemas['FinanceConfigResponse'];
export type Budget = Schemas['Budget'];
export type BudgetUpsert = Schemas['BudgetUpsert'];
export type BudgetWriteResponse = Schemas['BudgetWriteResponse'];
export type BudgetView = Schemas['BudgetView'];
export type HealthGoal = Schemas['HealthGoal'];
export type MealRecord = Schemas['MealRecord'];
export type WorkoutRecord = Schemas['WorkoutRecord'];
export type WeightRecord = Schemas['WeightRecord'];
export type ModuleSetting = Schemas['ModuleSetting'];
export type ModuleName = ModuleSetting['module'];
export type Credential = Schemas['Credential'];
export type CredentialModule = Credential['modules'][number];
export type CredentialAction = Credential['actions'][number];
export type Backup = Schemas['Backup'];
export type BackupKind = Backup['kind'];
export type Job = Schemas['Job'];
export type JobKind = Job['kind'];
export type JobState = Job['state'];
export type BackupConfig = Schemas['BackupConfig'];
export type CaptureParseResult = Schemas['CaptureParseResult'];
export type CaptureCommitRequest = Schemas['CaptureCommitRequest'];
export type CaptureTaskFields = Schemas['CaptureTaskFields'];
export type CaptureFinanceFields = Schemas['CaptureFinanceFields'];
export type CaptureHealthFields = Schemas['CaptureHealthFields'];
export type TaskPriority = Task['priority'];
export type TaskSource = Task['source'];
export type TaskStatus = Task['status'];

export type TaskScope = NonNullable<
  NonNullable<operations['listTasks']['parameters']['query']>['scope']
>;

export interface ListResponse<T> {
  items: T[];
  nextCursor?: string | null;
}

export type TaskListResponse = ListResponse<Task>;
export type LedgerListResponse = ListResponse<LedgerEntry>;
export type MealListResponse = ListResponse<MealRecord>;
export type WorkoutListResponse = ListResponse<WorkoutRecord>;
export type WeightListResponse = ListResponse<WeightRecord>;

export interface CompleteTaskResponse {
  task: Task;
  nextTask?: Task | null;
  alreadyCompleted: boolean;
}

export interface SessionInfo {
  owner: { timezone: string };
  device: Device | null;
}
