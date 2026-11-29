# Web 阶段契约问题与环境约定

> 依据：`docs/contracts/D-7-客户端路由与桥契约.md`、`openapi/openapi.yaml`（当前 OpenAPI v1.3，含 CR-003 / CR-004）。
> 约束：不改 PRD、AC、契约；以下问题只登记，待契约方裁定后再调整实现。

## 一、环境约定

| 编号 | 事项 | 约定 |
|---|---|---|
| WEB-E1 | 8080 端口 | 运行的是第三方 OpenTodo v1.4.2，不是本项目服务。禁止适配、禁止重置。 |
| WEB-E2 | 8081 端口 | 本项目 API 服务地址，按需启动；OpenAPI `servers` 为 `/api`，因此实际地址是 `http://127.0.0.1:8081/api`。 |
| WEB-E3 | API 基址配置 | `VITE_API_BASE_URL`（默认 `/api`）与 `API_PROXY_TARGET`（默认 `http://127.0.0.1:8081`）均可配置；8081 未启动时用 `VITE_API_MODE=mock` 验交互。 |
| WEB-E4 | 426 处理 | 启动期 `GET /bootstrap` 返回 426 → 渲染“版本不受支持”独立屏；业务请求 426 → 只读 banner，不强制跳独立路由（D-7 无对应路由）。 |

## 二、契约问题登记

| 编号 | 位置 | 问题 | 当前实现 | 是否阻塞 |
|---|---|---|---|---|
| WEB-C1 | D-7 §1.1；D-3 §三；D-4 §临时 id | 临时 id 格式已由 CR-003 固定为 `tmp_` + 小写 UUIDv4 | 深链层按该前缀拒绝临时 id | 否（已定稿） |
| WEB-C2 | D-7 §1.3 与 §1.1 路由表 | 登录 `/login`、初始化 `/setup` 路由已由 CR-003 写入 D-7 | 路由常量集中在 `router/paths.ts`，回跳用 `?returnTo=` + sessionStorage | 否（已定稿） |
| WEB-C3 | OpenAPI `SessionResponse` / D-7 §2.2 | 令牌持久化位置已由 CR-003 固定为 `localStorage` 键 `todo.session.v1` | `api/session.ts` 按该键读写 | 否（已定稿） |
| WEB-C4 | D-7 §2.4 / §2.5 / §1.4 | `sync.getQueue.items`、`notice.kind`、`messageKey` 已由 CR-003 固化为闭集 | 队列透传；kind 按 info/warning/error；messageKey 以 `i18n/messages.ts` 为准 | 否（已定稿） |
| WEB-C5 | OpenAPI `BudgetView.status` / CR-004 说明 | 需求口径提到“active / ending / not_started”，契约枚举为 `not_started / active / ended` | 按契约枚举 `ended` 实现，文案“已结束” | 否；如需改为 `ending` 请走契约变更 |
| WEB-C6 | OpenAPI v1.3 `Task.recurrenceAnchorDay` | 该字段为只读；`TaskUpdate` 不接收该字段 | Web 表单不提交，仅在详情中展示 | 否 |
| WEB-C7 | OpenAPI v1.3 会话写入 `Idempotency-Key` 可选 | Web 端所有写请求仍统一携带幂等键 | `api/endpoints.ts` 写操作使用 `newIdempotencyKey()` | 否 |
| WEB-C8 | `/today` 聚合分区 | 分区错误体是契约 `Error`（非 `ApiError` 实例） | `utils/errorText.ts` 兼容从 `code` 映射文案，各分区独立展示与重试 | 否 |
| WEB-C9 | D-7 §1.1 路由表 | 路由表只有 today/tasks/capture/finance/health/settings，未列备份与 MCP 管理页 | 临时新增 `/backup`、`/mcp`，与登录路由一样待 CR 定稿后对齐 | 否；建议补入 D-7 路由表 |
| WEB-C10 | 8081 运行版本 | 2026-11-29 05:39 起 FR-11、05:53 起 FR-10 路由均已可用 | 备份页与 MCP 凭据页均已完成真实联调 | 否 |

## 三、真实联调结果（8081，2026-11-29）

| 项 | 结果 | 证据 |
|---|---|---|
| 真实登录 / 会话 | 通过 | `POST /auth/login` 200 返回 token；`GET /auth/session` 200（timezone Asia/Shanghai） |
| 401 错误体 | 通过 | 无效 Bearer 请求 `GET /tasks` 返回 401 `{"code":"UNAUTHORIZED","message":"authentication required"}` |
| 401 前端跳转 / returnTo | 未验证 | 浏览器自动化环境不可用（Browser guest not ready），仅完成源码与 mock 验证 |
| 任务游标分页 | 通过 | `GET /tasks?scope=all&limit=20` 返回 20 条 + `nextCursor`，第二页 5 条 |
| 409 冲突体 | 通过 | 旧 version PATCH 返回 409，含 `serverRecord / clientRecord / conflictFields` |
| 409 冲突面板 UI | 未验证 | 同上，浏览器环境不可用 |
| 今日三块 status | 通过 | `/today` 返回 tasks/finance/health 均 `ok`；PATCH `/modules/{m}` 停用后对应分区变 `disabled`，已恢复 |
| 财务 aggregate 回填 | 通过 | 初始余额 100000 + 支出 1234 → aggregate 余额 98766；预算 50000 → active，spent 1234，remaining 48766 |
| 健康日期筛选 | 通过 | `?date=2026-11-29` 与 `2026-11-28` 各返回 1 条饮食；训练 30 / 20 分钟，互不串日 |
| 模块停用 | 通过 | 停用 finance/health 后 `/today` 对应分区为 `disabled`，已恢复启用 |
| FR-10 MCP 凭据接口 | 通过 | 创建返回一次性明文（43 字符）；列表项仅 id/name/modules/actions/createdAt/revokedAt，无 token；测试凭据读写 tasks 200，撤销后同 token 401 `credential_revoked`；结束活跃凭据 0 |
| FR-10 凭据页 UI | 未验证 | 浏览器自动化不可用（Browser guest is not ready）；一次性明文展示、二次撤销未实机走查 |
| FR-11 备份/导出接口 | 通过（非破坏性） | 列表 200、手动备份 Job 成功、下载 zip（PK，14847B）、导出 JSON（17KB，含 data/exportFormatVersion/exportedAt/schemaVersion）、备份目录 PUT 与还原均成功 |
| FR-11 恢复类 | 未执行 | 按红线不在共用 app.db 上做服务端恢复/上传恢复，待 R2 隔离实例 |
| FR-11 备份页 UI | 未验证 | 浏览器自动化不可用（Browser guest is not ready） |
| `/capture/parse` | 通过 | 真实请求 200，返回 `module/fields/missing/ambiguous/moduleEnabled`；任务字段结构符合 1.3 |
| `/capture/commit` | 未验证 | 写入型接口，本轮未执行；歧义项目由确认表单显式选择 projectId/workspaceId |
| 任务删除/推迟/重复规则编辑 | 未验证 | 已接入 DELETE 与仅写 dueDate 的 PATCH；UI 项待浏览器恢复后验收 |

联调期间写入的测试数据（便于后续清理）：25 条 `联调分页-*` 任务、1 条 `联调冲突-基线`、1 条 `联调-记账-001`、初始余额 100000 分、预算 50000 分（2026-11）、2 条 `联调早餐*`、2 条跑步记录。

