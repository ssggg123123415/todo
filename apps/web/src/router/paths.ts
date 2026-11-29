export const ROUTE_PATHS = {
  today: '/today',
  tasks: '/tasks',
  capture: '/capture',
  finance: '/finance',
  health: '/health',
  backup: '/backup',
  mcp: '/mcp',
  settings: '/settings',
} as const;

/** CR-003 定稿前临时启用的认证路由，定稿后按契约对齐。 */
export const AUTH_ROUTE_PATHS = {
  login: '/login',
  setup: '/setup',
} as const;

export type RouteName = keyof typeof ROUTE_PATHS;
export type AuthRouteName = keyof typeof AUTH_ROUTE_PATHS;
export type AppRouteName = RouteName | AuthRouteName | 'unknown';

export interface AppRoute {
  name: AppRouteName;
  path: string;
  query: URLSearchParams;
}

export function isPageRouteName(name: AppRouteName): name is RouteName {
  return (Object.keys(ROUTE_PATHS) as string[]).includes(name);
}

export function parseRoute(pathWithQuery: string): AppRoute {
  const [rawPath = '', rawQuery = ''] = pathWithQuery.split('?');
  let path = rawPath || '/';
  if (path.length > 1) path = path.replace(/\/+$/, '');

  const pageName = (Object.keys(ROUTE_PATHS) as RouteName[]).find(
    (key) => ROUTE_PATHS[key] === path,
  );
  const authName = (Object.keys(AUTH_ROUTE_PATHS) as AuthRouteName[]).find(
    (key) => AUTH_ROUTE_PATHS[key] === path,
  );

  return {
    name: pageName ?? authName ?? 'unknown',
    path,
    query: new URLSearchParams(rawQuery),
  };
}

export function tasksPath(
  params: { scope?: string; taskId?: string; status?: string } = {},
): string {
  const search = new URLSearchParams();
  if (params.scope) search.set('scope', params.scope);
  if (params.status) search.set('status', params.status);
  if (params.taskId) search.set('taskId', params.taskId);
  const query = search.toString();
  return query ? `/tasks?${query}` : '/tasks';
}
