# 契约差异登记（Windows 客户端）

- 依据：D-4 v1.3、D-7 v1.3（CR-005，2026-11-28）、PRD v1.4、AC、`openapi/openapi.yaml`。
- 原则：契约冻结，本文件**只登记**实现差异与客户端扩展，不修改 PRD / AC / 契约；确认后由契约方发版，客户端再跟随调整。
- 范围：仅 `apps/windows`。

## 一、契约已对齐项

| 契约项 | 状态 | 实现 |
|---|---|---|
| CR-002：settings.*、app.ready、连接测试闭集错误码 | 已对齐 | 按 D-7 v1.1/1.3 返回 SettingsSnapshot、`{ready:true}` 幂等、ConnectionTestResult 与 9 个错误码 |
| CR-005：`sync.retry` | 已对齐 | 仅重置 `failed`，不触碰 `conflict`；存在 `submitting` 时返回 `{accepted:false, reason:"running"}` |
| CR-005：`syncState.counts` | 已对齐 | 固定 `{pending, submitting, failed, conflict, total}`；`pendingCount = pending + conflict` |
| CR-005：`syncState.state` 优先级 | 已对齐 | `syncing → conflict → failed → pending → offline → synced`；offline 由同步引擎最近一次同步结果驱动，连接测试不再推断 |
| CR-005：`sync.getQueue` | 已对齐 | 返回 `id/clientOperationId/entityType/entityId/op/state/attemptCount/lastError/createdAt`，并附 `batchId/tempId/conflictFields/nextRetryAt/errorMessage` |
| CR-005：捕获小窗 | 已对齐 | 620×460 固定尺寸、工具窗口、单实例复用并聚焦、`?compact=1` |
| CR-005：D-4 §九 本地表 | 已对齐 | `op/attempt_count/result_json`、state `pending/submitting/conflict/failed`；旧库自动迁移（含 `syncing → submitting`） |
| D-7 §2.8 文案表 | 已对齐 | 壳层文案集中到 `internal/messages`，注入 `__TODO_MESSAGES__`，缺失用英文兜底 |

## 二、仍为客户端扩展（仅登记）

### CAP-GAP-01 快速捕获桥命令

D-7 未定义捕获类命令；当前扩展 `capture.parse/commit/getDraft/saveDraft/clearDraft/close/openMain`。返回值结构对齐 `ParserOutput` 与 D-7 §2.11，附加 `complete/source/pendingConfirmation/unresolved/note`。

- 解析已接服务端：`POST /auth/login` 取会话令牌后调用 `POST /capture/parse`（服务地址按部署约定包含 `/api` 基址），响应按契约 `module/fields/missing/ambiguous/moduleEnabled` 映射。
- 仅在**网络不可达**或无连接配置时回落本地简化解析，并返回 `source:"local"`、`pendingConfirmation:true`；登录失败、API 版本不兼容、限流等不回退，直接返回闭集错误码。
- 提交仍只写本地 `sync_queue`，不调用 `/api/capture/commit`；`projectName` 因本地 payload 无 projectId，服务端解析出项目名后仍标记为待确认（`unresolved:"projectName"`），不猜测入队。

### CAP-GAP-02 提醒桥命令与本地表

FR-05 提醒调度为本地能力，契约未定义对应桥命令与本地表：

- `reminders.getState` 返回 `{available, missedCount, nextDueAt, lastError}`（设置页展示用）。
- 本地新增 `reminder_tasks`、`reminder_fired` 两表；不属于 D-4 三个同步表，也不进入 `/sync`。
- 通知通过托盘气泡（`Shell_NotifyIcon`）呈现；专注助手/通知总开关的抑制状态无法可靠查询，`available` 仅表示托盘通知组件可用。
- 任务页已完成/删除已接通：同一事务更新 `local_tasks` 与 `reminder_tasks` 状态，提醒引擎下一轮不再提醒；同步驱动的任务缓存更新仍随 `/sync` 落地。

### CAP-GAP-05 任务页桥命令

D-7 未定义本地任务列表/状态命令；为让本地捕获的任务可完成、删除（并撤销提醒），扩展：

- `tasks.list` 返回 `{items:[{taskId,title,dueDate,dueTime,priority,projectName,status,updatedAt}], total}`，仅来自本地 `local_tasks`，不含已删除。
- `tasks.setStatus` 入参 `{taskId,status}`，`status ∈ active|completed|deleted`；完成后可恢复，删除不可见。
- 删除已接同步队列：`create` 仍为 `pending` 时撤销该 create 并只做本地删除；已同步（有正式 id 与 version）时入队 `delete` 并携带 `baseVersion`；从未同步的本地任务只做本地删除。详见 CAP-GAP-07。
- 完成/恢复仍只改本地 `local_tasks` 与 `reminder_tasks`：`syncTaskPayload` 不含 `status/completedAt`，无法经 `/sync/push` 表达，见 CAP-GAP-07。

### CAP-GAP-03 队列扩展字段

D-7 §2.9 未列出 `batchId/tempId/conflictFields/nextRetryAt/errorMessage`，设置页队列表需要展示这些本地字段，作为附加字段返回，不改变契约字段语义。`response_status` 属于 `local_idempotency`（D-4 §九），不在 `sync_queue` 与 QueuePage 中。

### CAP-GAP-04 offline 判定

`offline` 现由同步引擎驱动：网络错误、超时、5xx 置离线；下一次同步成功清除。`settings.testConnection`、`modules.*` 与 `capture.parse` 的请求结果不再写入离线状态。未配置服务地址或未保存密码时引擎为 `idle`（非离线）。

### CAP-GAP-06 模块开关桥命令

D-7 未定义模块开关类命令；服务端已提供 `GET /modules` 与 `PATCH /modules/{module}`（Bearer + `X-Api-Version:1`，PATCH 支持可选 `Idempotency-Key`），客户端扩展：

- `modules.list` 返回 `{available, reason?, message?, items:[{module,enabled,updatedAt}]}`；模块固定按 `tasks/finance/health` 三条返回。未配置连接、离线或服务不可达时 `available:false` 并带 `reason/message`，设置页据此置灰开关并展示原因；`enabled` 为 `null` 表示尚无服务端状态。
- `modules.setEnabled` 入参 `{module,enabled}`，返回 `{applied, reason?, message?, pendingCount?, hasDraft?, items}`；`items` 始终为客户端已知的服务端状态，用于失败时以响应为准刷新开关，不做本地乐观更新。
- 停用前客户端检查本地 `sync_queue` 与捕获草稿，非空时返回 `{applied:false, blocked:true, reason:"LOCAL_DATA_PENDING"}`（服务端无此信息，属客户端职责）。
- 用户明确选择放弃本地未同步内容时，前端可再次调用并携带可选 `force:true`（CAP-GAP-06 扩展），跳过队列/草稿阻断；队列行不删除，按 AC-FR09-07 保留并等待重新启用后重试。
- 模块状态同时写入本地 `local_modules`（见 CAP-GAP-10）；离线时 `modules.list` 返回 `available:false, reason:"offline"`，`items` 来自最近一次同步的本地投影，供设置页置灰并展示原因。
- 服务端 409（如 `RESTORE_IN_PROGRESS`）、422、401、429、426 以 `reason=code` + `message` 返回；`bridge` 层仍按闭集错误码透传 `MODULE_DISABLED`，前端统一显示“模块已停用”。
- 模块停用后前端隐藏对应导航入口；直接访问被停用模块路由时展示“模块已停用”占位，不渲染业务页。

### CAP-GAP-07 同步引擎实现差异

`/sync/pull`、`/sync/push` 按 D-4 v1.3 接入 `internal/syncengine`；以下为实现层差异或契约未覆盖部分：

- **设备会话令牌持久化**：`/sync/*` 仅接受设备会话，而重新登录产生的新会话无法再次绑定已占用设备。客户端在首次绑定成功后用 DPAPI 将令牌保存到本地 `device_session.bin`（与访问密码分离），重启复用；401 时删除令牌并尝试重新登录绑定，若返回 `DEVICE_ALREADY_BOUND` 则提示在 Web 端解绑后重连。设备密钥 `device.key` 本地生成并复用。
- **后台认证暂停持久化**：服务端登录失败计数与手动登录、连接测试、后台会话恢复共用，后台若拿到 `invalid_password` / `account_locked` 仍按固定退避反复 `Login`，会迅速触发 5 次/15 分钟锁定。客户端把最近一次后台暂停写入数据目录 `auth-pause.json`，只含 `serverUrl`（规范化服务地址）、`credentialVersion`（保存凭据时轮换的随机标识）、`code`（`invalid_password` / `account_locked`）、`message`（提示文案）、`source`（触发入口）、`since` / `until`（起始与解除时间）；不含密码、令牌或可用于离线枚举密码的摘要。凭据更新或用户明确「手动重试」即解除，账号锁定期间保持原解除时间。**文件访问权限取决于所在目录的 ACL**：Go 的 `0600`/`0700` 权限位在 NTFS 上不生成 ACL，文件只继承数据目录的权限，实现不宣称「仅当前用户可读」。
- **任务完成/恢复已入队（CR-007）**：服务端 `syncTaskPayload` 已支持 `status/completedAt`。客户端“完成/恢复”按全量 `update` 入队，payload 带 `title/projectId/dueDate/dueTime/priority/notes/recurrenceRule/recurrenceUntil/seriesId/status/completedAt`；本地投影同步补 `project_id/notes/recurrence_*/series_id/completed_at`，避免全量替换丢字段。完成时客户端**不**再入队“下一次”的 `create`，下一实例由服务端生成并经 `pull` 下发。
- create 仍待提交时完成/恢复：复用临时 id、`baseVersion=1`，与 create 同批提交，由 `idMappings` 回填后生效；若 create 正在提交，则等待回填后按正式 id 处理。
- 真实联调已通过（2026-11-29，服务端含 FR-11）：重复任务完成后服务端生成下一实例并经 `pull` 落到本地（次日 due，version=1）；客户端未入队“下一次” create。冲突后保留本地重定基重提成功（v4→v5）。联调设备已解绑，设备槽为空。
- **墓碑与本地待同步相遇**：D-4 §四对 `410 GONE` 要求“本地标记已删除并移出队列”。按产品要求，删除变更与本地 `pending/submitting/conflict` 操作相遇时**保留队列行**，将其置为 `failed`、`error_code=GONE`、`error_message=记录已删除`，由用户显式放弃；不静默丢弃。推送返回 `rejected + GONE` 时仍按契约移出队列。
- **推送结果处理**：`applied/duplicate` 出队并回填临时 id；`conflict` 置 `conflict`；`rejected` 置 `failed`（`MODULE_DISABLED` 文案为“模块已停用”）；`skipped` 放回 `pending`。首个非成功结果后本周期停止继续推送。
- **拆批**：单批 ≤100，仅在依赖边界切分；`create` 与其后引用同一 `tmp_` id 的操作保持同批，避免服务端跨批解析失败。
- **临时 id 格式**：修正 `capture.NewTempID` 为 `tmp_` + 带连字符 UUIDv4，与服务端 D-4 §三 正则一致（此前为去连字符格式，会被 422）。
- **`sync.retry`**：同步引擎接入后仍只重置本地 `failed` 行并唤醒引擎，不直接发起网络请求；`conflict` 不重置。

### CAP-GAP-08 冲突处理与 CR-007 捕获消歧

- `sync.resolveConflict` 已接成正式桥命令，参数 `{entityType,entityId,keep}`，`keep ∈ local|server`：
  - `local`：保留本地队列行内容，用本地投影的最新 `version` 重定基（`base_version`）并置回 `pending`，随后唤醒同步引擎重推。
  - `server`：直接移除该冲突行，放弃本地操作；服务端版本已由拉取落到本地投影。
  - 客户端目前只有 `task` 的本地投影，其他实体返回 `{accepted:false,reason:"unsupported_entity"}`；找不到冲突行返回 `{accepted:false,reason:"conflict_not_found"}`。
  - 依赖该冲突操作的后续队列行不做批量重定基，需用户逐项处理（D-4 要求的级联确认尚未做 UI）。
- **CR-007 捕获消歧**：`capture.parse` / `capture.commit` 在 D-7 参数基础上增加可选 `projectId`、`workspaceId`（非契约字段扩展）。解析结果保留 `fields.projectId`、`fields.workspaceId`；只有项目名时调用 `GET /projects?workspaceId=` 做唯一匹配，命中才写入 `sync_queue` 的 `projectId`，否则继续保留为草稿/歧义。
- 设置页冲突卡片提供「保留本地 / 保留服务端」两个入口；捕获预览的项目歧义按工作区选项渲染为可点击选项。
- **任务完成/恢复**仍等待服务端 CR-007 的 `syncTaskPayload` 补 `status/completedAt`，客户端未伪造 update。

### CAP-GAP-09 内嵌前端来源与壳层边界

- `internal/webapp/dist` **不再手写页面**，只存放 `apps/web` 的构建产物（`index.html` + `assets/index-*.js/css`）。
- 构建脚本：`apps/windows/scripts/build-embedded-web.ps1`；也可在 `apps/windows/internal/webapp` 执行 `go generate ./...`。脚本执行 `npm run build`（`vite base: './'`，适配任意 basePath）后复制产物并清理过期文件。
- 壳层只保留能力层：WebView2 注入 shim（`__TODO_BASE_PATH__`/`__TODO_HOST_INFO__`/`__TODO_HOST__`）、托盘、热键、提醒、本地队列与同步引擎；业务页面全部来自 `apps/web`。
- 新增同源 `/api/*` 反代：把 Web UI 的 REST/SSE 请求转发到设置里的服务端地址，避免跨域与放宽 CSP（`connect-src 'self'`）。服务地址未配置时返回 503，上游不可达返回 502。
- 已知差异：捕获小窗现在直接渲染 `apps/web` 的 CapturePage（完整布局），旧手写紧凑解析预览随整改删除。

### CAP-GAP-10 本地模块状态表与停用提醒抑制

描述（AC-FR09-04/07/16 的客户端数据基础）：

- 新增本地表 `local_modules(module TEXT PRIMARY KEY, enabled INTEGER, updated_at TEXT)`，保存最近一次同步/拉取的模块开关；**不属于 D-4 三个同步表，也不进入 `/sync` 推送**。旧库随本地库启动时的幂等建表自动补齐，无额外列迁移。
- `/sync/pull` 的 `moduleSetting` 变更写入该表；`op=delete` 或 `enabled=null` 时清除对应行。客户端重启时用该表恢复离线状态，`modules.list` 离线返回其投影。
- 该表属“不参与记录级冲突的单行原子更新”（AC-FR06-11），只读投影，不产生 `sync_queue` 操作，不纳入备份/导出。
- 提醒去重表 `reminder_fired.kind` 增加 `skipped`：任务模块停用期间到期的提醒静默记为 `skipped`，不弹窗；重新启用后不补弹，后续到期按正常规则恢复（AC-FR09-16）。旧库通过表重建迁移补齐该枚举。

### CAP-GAP-11 同步失败原因码文案映射

D-7 §2.3 只定义 `lastError = {code, message, at}` 的结构，未给出 `code` 的闭集与对应文案；D-4 §五“错误到状态映射”列出的服务端码（`MODULE_DISABLED`、`VERSION_CONFLICT`、`GONE`、`RESTORE_IN_PROGRESS`、`BACKUP_IN_PROGRESS`、`RATE_LIMITED`、`VERSION_UNSUPPORTED` 等）为客户端实际收到的值。客户端处理（**仅登记，不改冻结契约**）：

- Web 设置页按码映射到文案键（`MODULE_DISABLED` 复用 D-7 §2.9 既有 `module_disabled` 语义的“模块已停用”），未知码回落壳层 `lastError.message`，再回落通用文案；不把原始码直接展示给用户。
- 失败项数取 `syncState.counts.failed` 单独展示；`pendingCount` 口径不变，仍为 `pending + conflict`，`failed` 不计入待同步数。
- 重试成功（`sync.retry` 后推送成功）时 `counts.failed` 与 `lastError` 由壳层同步清除，设置页随 `sync.stateChanged` 自动刷新，无需重启。

### CAP-GAP-12 未初始化错误码与认证暂停（GAP-06）

服务端 `POST /auth/login` 在 owner 不存在（未初始化）时返回 `401`，响应码与真实密码错误相同。首启流程“先保存连接、后在初始化页完成 `/api/setup`”会先触发后台登录，旧实现按 `invalid_password` 登记暂停，初始化成功后不自动解除，界面长期显示“访问密码错误”。D-7 §2.14 只列出 `invalid_password` / `account_locked` 两个暂停码，未定义“未初始化”这一情形。客户端处理（**仅登记，不改冻结契约**）：

- **错误码区分**：收到登录 `401` 后追加一次 `GET /bootstrap`（无凭据、不计入服务端失败次数）；`state=uninitialized` 时把错误归一为连接测试既有错误码 `server_uninitialized`，否则维持 `invalid_password`。`settings.testConnection`、`modules.*`、`capture.*` 与同步引擎 `sync.login` / `sync.refresh` 共用该判定。
- **不登记暂停**：`server_uninitialized` 不属于 §2.14 的暂停错误码，不写入 `auth-pause.json`，也不产生 `authError`。真实密码错误（`bootstrap` 为 `unverified` / `verified`）仍按 §2.14 暂停，判定条件未放宽。
- **关于 `state=unverified`**：该状态表示“已初始化但当前请求无有效会话”，真实密码错误同样会得到它，不能作为“未初始化”判据；客户端只用 `state=uninitialized` 判定，避免把真实密码错误一并放过。
- **新增自动解除点**（§2.14 解除入口 ①–⑤ 之外的两条实现层补充，均只作用于 `invalid_password`，`account_locked` 不受影响）：
  1. 暂停期间每个同步周期先 `GET /bootstrap` 复核，仍为 `uninitialized` 即解除——服务端没有 owner 时密码错误无法成立。该请求不带凭据，不产生 `/auth/login`。
  2. Web UI 经壳层同源反代成功完成 `POST /api/setup`（`201`）后立即解除并唤醒同步；`/setup` 只在无 owner 时成功，因此此刻存在的 `invalid_password` 暂停同样不成立。
- 普通同步唤醒（周期、`app.ready`、页面刷新）本身仍不解除暂停，与 §2.14 “不解除暂停”一致。
- 上述两点解除入口与暂停期间新增的 `/bootstrap` 复核未被 §2.14 列明，属待追认的口径差异；如需并入契约，应由契约方发变更单，客户端再跟随。

### CAP-GAP-13 捕获提交的显式字段与提交幂等（GAP-01）

D-7 §2.4 的 `capture.commit` 只定义入参 `{text}`，无法表达用户在确认表单里改过的标题/日期/时间/优先级/项目；壳层每次调用都生成新的 `clientOperationId`，超时重试或多击会产生第二条队列行。客户端处理（**仅登记，不改冻结契约**）：

- 同一命令上增加可选 `clientOperationId` 与可选 `fields`（`title/dueDate/dueTime/priority/projectId/workspaceId/projectName`），性质与 CAP-GAP-08 的 `projectId/workspaceId` 相同，属非契约扩展；缺省路径（不传 `fields`）行为完全不变，仍按原文重新解析。
- 提供 `fields` 时不再重解析文本，也不发起网络请求，由客户端直接校验后构造 `TaskCreate`（`status=active`）：标题非空且 ≤200 码点，`priority ∈ none/low/medium/high`，`dueDate` 为 `YYYY-MM-DD`，`dueTime` 为 `HH:MM`；校验失败返回 `invalid_capture`，不写队列。只有项目名、没有 `projectId` 时按 D-7 §2.11 保留草稿，不做离线猜测。
- 提供 `clientOperationId` 时用作队列行 `client_operation_id`；命中既有行则不新增，返回既有 `operation` 摘要 + 当前 `pendingCount`，并附 `duplicate:true`（非契约字段）。未提供时维持原生成逻辑。
- 离线本地解析读取 `local_modules` 最近投影设置 `moduleEnabled`（未知按启用处理）；模块停用时 `complete=false`，`capture.commit` 只保留草稿，避免写入注定 `failed` 的队列行。
- 不修改 `docs/contracts/D-4`、`docs/contracts/D-7`、`openapi/openapi.yaml`；待契约方发版后再对齐或收回。

> 编号说明：本卡原定登记为 CAP-GAP-12，该编号已被「未初始化错误码与认证暂停（GAP-06）」占用，故本条按顺序登记为 CAP-GAP-13。

### CAP-GAP-14 确认解绑桥命令与已解绑态（GAP-04）

D-7 未定义设备确认解绑的桥命令，设置页无法自行给出 `localQueueEmpty` / `draftEmpty` 的可信断言；服务端 `POST /device/unbind-confirmations`（openapi `confirmUnbind`）要求旧客户端断言本地队列与草稿。客户端处理（**仅登记，不改冻结契约**）：

- 新增桥命令 `device.confirmUnbind`（无参数），返回 `{confirmed:true}`（本地解绑态保存失败时另带 `warning`）；本地或服务端判定有积压时返回 `{confirmed:false, blocked:true, reason:"LOCAL_DATA_PENDING", pendingCount, counts, hasDraft}`，其中 `counts` 固定为 `{pending, submitting, failed, conflict, total}`，`pendingCount` 为本地排队总行数；其余失败返回 `{confirmed:false, reason, message}`（`reason` 取连接层错误码，409 待确认请求缺失时为 `UNBIND_NOT_PENDING`）。
- 断言只由壳层读取 `sync_queue` 与 `settings.json` 的 `captureDraft` 得出，页面不得传布尔值；阻塞口径与 D-7 §2.12.1 `modules.setEnabled` 一致：不发起网络请求、不删除队列行或草稿。
- 确认解绑前先暂停同步周期与 401 自动重登/重绑，成功后删除本地设备令牌并持久化 `settings.json` 的 `deviceUnbound=true`，重启后引擎仍不自动登录/绑定。原因是 GAP-03 同键重绑返回 201，若不暂停，解绑吊销会话后的 401 刷新会把设备立即重新绑回去。失败（409/401/网络错误）恢复原同步行为。
- 解绑态未在 D-7 中定义：`sync.getState` 增加可选字段 `deviceUnbound`（布尔），仅用于设置页展示「已解绑」，不改变六态语义与 `pendingCount` 口径。
- 不新增“明确放弃积压后解绑”能力：服务端无对应接口，客户端不做伪断言、不先删本地数据再解绑。
- D-5 权限矩阵写 `POST /device/unbind-confirmations`「仅旧设备会话可调用」，而服务端当前只校验已认证会话、不校验是否为该设备会话。本轮只登记该不一致，不修改 D-5 / OpenAPI / 服务端行为，待契约方裁定。
- 服务端只接收客户端断言、无法反向校验本地积压：隔离实例实测 `{localQueueEmpty:true, draftEmpty:true}` 返回 204，任一为 false 返回 409 `LOCAL_DATA_PENDING`。派工卡 B2 步骤 5「两布尔均为 true 仍返回 409」与当前服务端实现不符，客户端本地阻断才是积压的唯一实际防线（本轮不修改服务端）。

## 三、实现说明（非缺口）

- `settings.testConnection` 不写入设置；`setAutostart/setHotkey` 失败以结果对象返回，不抛 RPC 异常。
- `sync.retry` 只重置本地 failed 行并唤醒同步引擎，不直接发起网络请求。
- 在线解析覆盖任务/财务/健康，但只有任务会入本地队列；财务/健康仅预览。离线本地解析仍只支持任务，`#项目名` 保留草稿。
- 提醒去重键为 `(taskId, dueAt, occurrence)`，弹窗成功显示后持久化；启动/休眠恢复时过去 7 天未提醒的活跃任务合并为一条“错过的任务”。
- 已调用服务端 `/auth/login`、`/capture/parse`、`/modules` 与 `/sync/*`；同步引擎仅在配置了服务地址且存在访问密码时启动，拉取与推送串行执行。
