import type {
  Budget,
  FinanceConfig,
  HealthGoal,
  LedgerEntry,
  MealRecord,
  ModuleName,
  Project,
  Task,
  WeightRecord,
  WorkoutRecord,
  Workspace,
} from '../../api/types';
import { currentMonthRange, shiftDate, todayDateString } from '../../utils/date';

export interface MockDb {
  tasks: Task[];
  workspaces: Workspace[];
  projects: Project[];
  ledger: LedgerEntry[];
  financeConfig: FinanceConfig;
  budget: Budget | null;
  healthGoal: HealthGoal;
  meals: MealRecord[];
  workouts: WorkoutRecord[];
  weights: WeightRecord[];
  modules: Record<ModuleName, boolean>;
}

const now = new Date();
const today = todayDateString();

function isoAt(daysAgo: number, hour: number, minute = 0): string {
  const date = new Date(now);
  date.setDate(date.getDate() - daysAgo);
  date.setHours(hour, minute, 0, 0);
  return date.toISOString();
}

function makeTask(overrides: Partial<Task> & Pick<Task, 'id' | 'title'>): Task {
  return {
    projectId: null,
    seriesId: null,
    occurrenceDate: null,
    dueDate: null,
    dueTime: null,
    priority: 'none',
    notes: null,
    status: 'active',
    completedAt: null,
    recurrenceRule: 'none',
    recurrenceUntil: null,
    version: 1,
    deletedAt: null,
    source: 'web',
    createdSource: 'web',
    credentialName: null,
    createdAt: isoAt(7, 9),
    updatedAt: isoAt(0, 8),
    ...overrides,
  };
}

function makeLedger(
  overrides: Partial<LedgerEntry> &
    Pick<LedgerEntry, 'id' | 'type' | 'amountCents' | 'content' | 'occurredAt'>,
): LedgerEntry {
  return {
    category: null,
    note: null,
    version: 1,
    deletedAt: null,
    source: 'web',
    createdSource: 'web',
    credentialName: null,
    createdAt: overrides.occurredAt,
    updatedAt: overrides.occurredAt,
    ...overrides,
  };
}

function makeMeal(
  overrides: Partial<MealRecord> & Pick<MealRecord, 'id' | 'mealType' | 'content' | 'recordedAt'>,
): MealRecord {
  return {
    note: null,
    version: 1,
    deletedAt: null,
    source: 'web',
    createdSource: 'web',
    credentialName: null,
    createdAt: overrides.recordedAt,
    updatedAt: overrides.recordedAt,
    ...overrides,
  };
}

function makeWorkout(
  overrides: Partial<WorkoutRecord> &
    Pick<WorkoutRecord, 'id' | 'workoutType' | 'durationMinutes' | 'recordedAt'>,
): WorkoutRecord {
  return {
    note: null,
    version: 1,
    deletedAt: null,
    source: 'web',
    createdSource: 'web',
    credentialName: null,
    createdAt: overrides.recordedAt,
    updatedAt: overrides.recordedAt,
    ...overrides,
  };
}

function makeWeight(
  overrides: Partial<WeightRecord> & Pick<WeightRecord, 'id' | 'weightX10' | 'recordedAt'>,
): WeightRecord {
  return {
    version: 1,
    deletedAt: null,
    source: 'web',
    createdSource: 'web',
    credentialName: null,
    createdAt: overrides.recordedAt,
    updatedAt: overrides.recordedAt,
    ...overrides,
  };
}

/** 便于验证预算三态：?budget=not_started / ?budget=ended 切换 mock 预算区间。 */
function mockBudgetRange(): { start: string; end: string } {
  if (typeof window !== 'undefined') {
    const mode = new URLSearchParams(window.location.search).get('budget');
    if (mode === 'not_started') {
      return currentMonthRange(new Date(now.getFullYear(), now.getMonth() + 1, 15));
    }
    if (mode === 'ended') {
      return currentMonthRange(new Date(now.getFullYear(), now.getMonth() - 1, 15));
    }
  }
  return currentMonthRange(now);
}

export function createMockDb(): MockDb {
  const { start, end } = mockBudgetRange();
  return {
    tasks: [
      makeTask({
        id: 'task_1001',
        title: '交下周项目计划',
        projectId: 'project_2001',
        dueDate: today,
        dueTime: '18:00',
        priority: 'high',
        notes: '先对齐里程碑，再补资源估算。',
        source: 'windows_detail',
        createdSource: 'windows_detail',
        createdAt: isoAt(5, 10),
      }),
      makeTask({
        id: 'task_1002',
        title: '回复客户邮件',
        dueDate: today,
        dueTime: '11:30',
        priority: 'medium',
        createdAt: isoAt(2, 9),
      }),
      makeTask({
        id: 'task_1003',
        title: '整理上周会议纪要',
        projectId: 'project_2001',
        dueDate: shiftDate(today, -1),
        priority: 'high',
        source: 'windows_capture',
        createdSource: 'windows_capture',
        createdAt: isoAt(6, 15),
      }),
      makeTask({
        id: 'task_1004',
        title: '买牛奶和面包',
        priority: 'low',
        source: 'windows_capture',
        createdSource: 'windows_capture',
        createdAt: isoAt(1, 20),
      }),
      makeTask({
        id: 'task_1005',
        title: '预约年度体检',
        dueDate: shiftDate(today, 1),
        priority: 'none',
        createdAt: isoAt(3, 11),
      }),
      makeTask({
        id: 'task_1006',
        title: '完成第三季度复盘',
        status: 'completed',
        completedAt: isoAt(1, 16),
        version: 2,
        createdAt: isoAt(12, 9),
        updatedAt: isoAt(1, 16),
      }),
    ],
    workspaces: [
      {
        id: 'workspace_3001',
        name: '工作',
        version: 1,
        deletedAt: null,
        createdAt: isoAt(60, 9),
        updatedAt: isoAt(60, 9),
      },
      {
        id: 'workspace_3002',
        name: '生活',
        version: 1,
        deletedAt: null,
        createdAt: isoAt(60, 9),
        updatedAt: isoAt(60, 9),
      },
    ],
    projects: [
      {
        id: 'project_2001',
        workspaceId: 'workspace_3001',
        name: '年度规划',
        version: 1,
        deletedAt: null,
        createdAt: isoAt(40, 9),
        updatedAt: isoAt(40, 9),
      },
      {
        id: 'project_2002',
        workspaceId: 'workspace_3002',
        name: '家庭事务',
        version: 1,
        deletedAt: null,
        createdAt: isoAt(30, 9),
        updatedAt: isoAt(30, 9),
      },
    ],
    ledger: [
      makeLedger({
        id: 'ledger_4001',
        type: 'expense',
        amountCents: 3850,
        content: '午餐 · 牛肉面',
        category: '餐饮',
        occurredAt: isoAt(0, 12, 20),
      }),
      makeLedger({
        id: 'ledger_4002',
        type: 'expense',
        amountCents: 1200,
        content: '咖啡',
        category: '餐饮',
        occurredAt: isoAt(0, 9, 40),
      }),
      makeLedger({
        id: 'ledger_4003',
        type: 'expense',
        amountCents: 26800,
        content: '超市采购',
        category: '日用',
        occurredAt: isoAt(2, 18, 10),
      }),
      makeLedger({
        id: 'ledger_4004',
        type: 'income',
        amountCents: 1200000,
        content: '工资',
        category: '收入',
        occurredAt: isoAt(10, 10),
        source: 'mcp',
        createdSource: 'mcp',
        credentialName: 'fin-bot',
      }),
    ],
    financeConfig: { initialBalanceCents: 500000 },
    budget: {
      amountCents: 300000,
      startDate: start,
      endDate: end,
      version: 1,
    },
    healthGoal: { mealCountTarget: 3, workoutMinutesTarget: 45 },
    meals: [
      makeMeal({
        id: 'meal_5001',
        mealType: 'breakfast',
        content: '燕麦牛奶 + 鸡蛋',
        recordedAt: isoAt(0, 8, 10),
      }),
      makeMeal({
        id: 'meal_5002',
        mealType: 'lunch',
        content: '牛肉面',
        recordedAt: isoAt(0, 12, 20),
      }),
      makeMeal({
        id: 'meal_5003',
        mealType: 'dinner',
        content: '清蒸鱼 + 时蔬',
        recordedAt: isoAt(1, 19, 10),
      }),
    ],
    workouts: [
      makeWorkout({
        id: 'workout_6001',
        workoutType: '慢跑',
        durationMinutes: 30,
        recordedAt: isoAt(0, 7, 20),
      }),
      makeWorkout({
        id: 'workout_6002',
        workoutType: '力量训练',
        durationMinutes: 40,
        recordedAt: isoAt(2, 20, 0),
      }),
    ],
    weights: [
      makeWeight({ id: 'weight_7001', weightX10: 684, recordedAt: isoAt(0, 7, 5) }),
      makeWeight({ id: 'weight_7002', weightX10: 689, recordedAt: isoAt(3, 7, 10) }),
    ],
    modules: { tasks: true, finance: true, health: true },
  };
}
