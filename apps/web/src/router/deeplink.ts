import { ROUTE_PATHS } from './paths';

export type DeeplinkResult =
  | { ok: true; path: string }
  | { ok: false; reason: 'unknown' | 'missing_param' | 'invalid_param' };

const SIMPLE_DEEPLINKS: Record<string, string> = {
  today: ROUTE_PATHS.today,
  tasks: ROUTE_PATHS.tasks,
  capture: ROUTE_PATHS.capture,
  finance: ROUTE_PATHS.finance,
  health: ROUTE_PATHS.health,
  settings: ROUTE_PATHS.settings,
};

/**
 * D-7 §1.1：todo://x → /x，todo://task/{id} → /tasks?taskId={id}。
 * 未知深链、缺参数、非法 id 一律返回失败，由调用方回 /today 并投递 deeplink_invalid。
 */
export function parseDeeplink(rawUrl: string): DeeplinkResult {
  let url: URL;
  try {
    url = new URL(rawUrl);
  } catch {
    return { ok: false, reason: 'unknown' };
  }
  if (url.protocol !== 'todo:') return { ok: false, reason: 'unknown' };

  const host = url.hostname.toLowerCase();
  if (host === 'task') {
    const id = decodeURIComponent(url.pathname.replace(/^\/+/, '')).trim();
    if (!id) return { ok: false, reason: 'missing_param' };
    if (isTemporaryId(id)) return { ok: false, reason: 'invalid_param' };
    return { ok: true, path: `${ROUTE_PATHS.tasks}?taskId=${encodeURIComponent(id)}` };
  }

  const path = SIMPLE_DEEPLINKS[host];
  if (!path) return { ok: false, reason: 'unknown' };
  return { ok: true, path };
}

/**
 * D-7 只接受正式 id，但契约未定义临时 id 的格式。
 * 这里按常见前缀做保守拒绝，已在 apps/web/CONTRACT-NOTES.md 登记该缺口。
 */
function isTemporaryId(id: string): boolean {
  return /^(tmp|temp|local)[-_]/i.test(id);
}
