import type { HostTransport } from '../host/bridge';

/**
 * T1 回归：桌面壳层把「离线」也标成只读（host.readOnlyChanged reason=offline），
 * 但离线正是本地入队桥的工作场景。只对离线只读放行，其它只读原因照旧禁用。
 */
export function isOfflineReadOnly(
  hostKind: HostTransport['kind'],
  readOnly: boolean,
  readOnlyReason: string,
): boolean {
  // 浏览器模式没有本地队列，凭据/版本类只读一律继续禁用。
  return hostKind !== 'browser' && readOnly && readOnlyReason === 'offline';
}

export interface CaptureCommitGate {
  hostKind: HostTransport['kind'];
  readOnly: boolean;
  readOnlyReason: string;
  committing: boolean;
  moduleEnabled: boolean;
  projectRequired: boolean;
  projectId: string;
}

/** 采集页「确认写入」的禁用判定：未绑定/版本只读、模块停用、校验失败、提交中保持禁用。 */
export function captureCommitDisabled(gate: CaptureCommitGate): boolean {
  if (gate.committing) return true;
  if (!gate.moduleEnabled) return true;
  if (gate.projectRequired && !gate.projectId) return true;
  if (!gate.readOnly) return false;
  return !isOfflineReadOnly(gate.hostKind, gate.readOnly, gate.readOnlyReason);
}
