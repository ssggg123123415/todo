import { isApiError } from '../api/errors';
import type { Task } from '../api/types';

export interface TaskConflict {
  conflictFields: string[];
  serverRecord: Task | null;
  clientRecord: Task | null;
}

function asTask(value: unknown): Task | null {
  if (typeof value !== 'object' || value === null) return null;
  const record = value as Record<string, unknown>;
  if (typeof record.id !== 'string' || typeof record.title !== 'string') return null;
  if (typeof record.version !== 'number') return null;
  return value as Task;
}

/**
 * 按 409 ConflictError 提取冲突体：
 * 兼容 body 与 details 两种承载位置，字段缺失时只展示通用提示。
 */
export function readTaskConflict(error: unknown): TaskConflict | null {
  if (!isApiError(error) || error.code !== 'VERSION_CONFLICT') return null;

  const candidates = [error.body, error.details];
  let source: Record<string, unknown> | null = null;
  for (const candidate of candidates) {
    if (typeof candidate !== 'object' || candidate === null) continue;
    const record = candidate as Record<string, unknown>;
    if (record.serverRecord !== undefined || record.conflictFields !== undefined) {
      source = record;
      break;
    }
  }

  if (!source) {
    return { conflictFields: [], serverRecord: null, clientRecord: null };
  }

  const fields = Array.isArray(source.conflictFields)
    ? source.conflictFields.filter((field): field is string => typeof field === 'string')
    : [];

  return {
    conflictFields: fields,
    serverRecord: asTask(source.serverRecord),
    clientRecord: asTask(source.clientRecord),
  };
}
