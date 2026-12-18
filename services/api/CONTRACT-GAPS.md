# 服务端契约缺口与实现口径登记

> 登记日期：2026-11-29｜契约版本：v1.5（CR-008 已实施）
> 约束：契约冻结后不擅自修改 PRD、AC、D-1～D-7 与 OpenAPI；以下问题只登记并按最小偏差实现。
> 本阶段范围：初始化默认数据、快速捕获、设备绑定与解绑、同步拉取/推送、今日聚合、财务、健康、模块开关、DEF-001 修复、CR-007（任务完成/恢复同步、单例 create、捕获项目消歧）、FR-11 备份恢复导出、FR-10 MCP 凭据与鉴权、CR-008（密码 7–128 与本机重置密码）。

## 一、已关闭的缺口

| 编号 | 原问题 | 裁定与实现状态 |
|---|---|---|
| G-01 | 400 无合法错误码 | CR-001 新增 `BAD_REQUEST`；字段校验仍为 422，实现已合规 |
| G-02 | `ACCOUNT_LOCKED` 423/429 冲突 | 统一 423；实现保持 423，锁定 15 分钟 |
| G-03 | `/bootstrap` 三态字段 | D-3 §十四固化四字段；实现返回 `state/timezone/device/serverTime` |
| G-04 | 限流计数维度 | 单全局令牌桶 300 次/分钟；`/healthz`、`/openapi.yaml`、`/docs` 豁免 |
| G-05 | 405 未统一错误体 | 新增 `METHOD_NOT_ALLOWED`；路由层统一 405 JSON 并带 `Allow` |
| G-06 | 每月重复锚点日无存储字段 | CR-004 新增 `task.recurrence_anchor_day`（重复必填、非重复为空）；已写入、读取与回显，改规则不换 `seriesId` 且保留锚点 |
| G-07 | 重复任务是否必须带到期日期 | CR-004 裁定必须带；`recurrenceRule != none` 且 `dueDate` 为空返回 422，字段 `dueDate` |
| G-08 | 对 active 任务 reopen 的响应 | CR-004 裁定幂等成功；返回 200 与当前任务，不升 `version`、不写 `change_seq` |
| G-09 | 会话写入的 Idempotency-Key 必填性 | CR-004 裁定会话可选、MCP 必填；会话侧已实现可选去重与重放，MCP 必填校验已随 FR-10 接入（缺头返回 422 `field=Idempotency-Key`） |
| G-10 | 跨工作区同名项目无法通过 `/capture/commit` 提交 | CR-007 裁定并已实现：`CaptureTaskFields` 增加可选 `projectId`/`workspaceId`，按 `projectId` → `workspaceId+projectName` → 全局唯一 `projectName` 解析；项目不存在/已删/工作区不匹配返回 422 `projectId`，名称多匹配仍返回 422 `projectName` |
| G-11 | 批量推送中预算单例的 create 语义 | CR-007 裁定并已实现：`budget`/`financeConfig`/`healthGoal` 固定 `entityId=owner`，`moduleSetting` 固定模块名；create 不要求 `tempId`、不产生 `idMappings`；已存在再 create 返回 `conflict`；单例不允许 delete，按 `rejected` 返回 |

## 二、本阶段实现口径（非契约冲突）

| 项 | 实现口径 | 说明 |
|---|---|---|
| `/today` 三块状态 | 各块独立返回 `ok` / `disabled` / `unavailable` | 模块停用仅返回 `{"status":"disabled"}`，不带数据；查询失败返回 `unavailable` 并附 `error`，不影响其他块 |
| `/today` 任务块分页 | `items` + `total`，固定上限 20 条，逾期在前 | 契约 `TodayResponse.tasks` 未定义 `limit` 参数，故无 `limit` 字段；`total` 为不符合分页的全量计数 |
| 预算模型 | 单行覆盖，无历史区间 | 已存在预算时必须携带匹配的 `baseVersion`；缺失或不匹配返回 409，`conflictFields=["baseVersion"]` |
| 预算三态 | `not_started` / `active` / `ended` | 仅 `active` 返回 `spentCents` 与 `remainingCents`；已支出按所有者时区闭区间归属 |
| 财务写响应 | 收支、初始余额、预算的写响应均带 `aggregate` | `aggregate` 含 `balanceCents`、`needsSetup`、`budget`；余额为 `初始余额 + 收入 - 支出` 派生值 |
| 健康日期过滤 | 三类记录列表支持 `date=YYYY-MM-DD` | 按所有者时区换算为左闭右开 UTC 区间；`/today` 的健康实际值同口径 |
| 健康最新体重 | 不受 `date` 限制 | 取全部未删除体重记录中时间最新的一条 |
| 模块停用联动 | 业务端点返回 409 `MODULE_DISABLED` | 停用 finance → `/ledger`、`/finance/*` 409；停用 tasks → `/tasks`、`/workspaces`、`/projects` 409；停用 health → `/health/*` 409；`/modules`、`/today`、`/auth/*` 不受影响 |
| 监听端口自检 | 启动前探测监听地址，被占用即退出 | Windows 下不同地址族可同时占用同一端口，直接 `Listen` 会静默接入别的进程；现返回 `listen on <addr>: address already in use by another process` 并以非零码退出 |
| 初始化默认数据 | `/setup` 同一事务内创建 owner、会话与默认“个人”工作区 | 收件箱是 `project_id` 为空的虚拟视图，不建实体项目、不占工作区行；并发或重复初始化仍只成功一次 |
| 快速捕获解析 | `/capture/parse` 在线由服务端解析；模块由固定前缀判定，无前缀按任务 | 任务支持前置`今天/明天/后天/周X/YYYY-MM-DD/M月D日`与`HH:MM`、`!优先级`、`#项目名`（引号支持空格）；财务首 token 为金额、支持`分类:`；健康按`饮食/训练/体重`解析。缺必填写入 `missing`，多优先级/多项目/跨工作区同名项目/多分类/多餐次写入 `ambiguous`。任务字段固定输出 `projectId`、`workspaceId`（无法确定时为 `null`），供确认表单回填 |
| 快速捕获提交 | `/capture/commit` 按 `module` 判停用，停用返回 409 `MODULE_DISABLED` | 复用各域校验与存储；任务项目按 `projectId` → `workspaceId+projectName` → 全局唯一 `projectName` 解析：`projectId` 不存在/已删/所属工作区已删/与 `workspaceId` 不匹配返回 422 `projectId`；仅 `workspaceId` 无 `projectName` 返回 422 `projectId`；按名称多匹配返回 422 `projectName`；三者全空落收件箱。线上提交来源记为 `web`；写端点支持 `Idempotency-Key` 去重 |
| 未知 `/api/*` 路径 | 统一返回 404 JSON `NOT_FOUND` | 兜底 handler 覆盖未匹配路径与尚未实现端点，不再出现 ServeMux 纯文本 404（DEF-001） |
| 设备绑定 | 单唯一激活槽；绑定会话写入 `session.device_id` | 槽位被**另一把**设备密钥占用（active 或 pending_unbind）时返回 409 `DEVICE_ALREADY_BOUND`，第二台不顶替；占用者与请求为**同一** `device_key_hash` 时按同一设备重绑处理：复用原绑定行（不新建）、只刷新 `displayName` 并把当前会话关联过去，绑定状态/`boundAt`/解绑流程不变，返回 201（GAP-03，令牌或会话失效后可自动恢复同步）；槽位空闲时优先复用同键的已解绑历史行（GAP-02）；`/device` 返回当前占槽设备或 `null`；`/bootstrap`、`/auth/session` 的 `device` 同步 |
| 设备解绑 | `POST /device/unbind-requests` 202 → `DELETE .../current` 取消 → `POST /device/unbind-confirmations` 完成 | 断言 `localQueueEmpty`/`draftEmpty` 为假时 409 `LOCAL_DATA_PENDING` 且保持待确认；完成时释放激活槽、记录原因 `user`、吊销该设备全部会话（旧令牌立即 401） |
| 强制解绑 | 本机运维命令 `todo-admin unbind-device --force [--yes]`，不开放 HTTP | 输出 JSON `{ok,action,sessionsRevoked,at}`；无绑定视为成功；非交互缺 `--yes` 退出码 1，未初始化退出码 2，存储错误退出码 3；完成时记录原因 `admin_force` 并吊销该设备会话 |
| 本机重置密码 | 本机运维命令 `todo-admin reset-password [--password-stdin]`，不开放 HTTP、不接受命令行密码参数 | TTY 读两次新密码（不一致退出码 1 `PASSWORD_MISMATCH`）或从 stdin 读一次；长度与初始化/登录共用 `auth.ValidatePasswordLength`（7–128，超出退出码 1 `VALIDATION_ERROR`）；事务内更新密码并吊销全部会话（`revoke_reason='password_reset'`）与全部未撤销 MCP 凭据，同事务把当前激活设备绑定以 `unbound` 收尾并释放唯一激活槽（`release_reason='admin_force'`，复用冻结 schema 既有枚举），原设备用同一 `deviceKey` 重新绑定会复用原绑定行，槽位被占用时第二台设备仍返回 409；不删除业务数据，失败即回滚；输出 `{ok,action:"reset-password",sessionsRevoked,at}`；未初始化退出码 2，数据库不可用退出码 3 |
| 同步鉴权 | `/sync/pull`、`/sync/push` 仅设备会话可用 | Web 会话返回 403 `FORBIDDEN`，`details.reason=device_session_required` |
| 增量拉取 | 按 `changeSeq` 升序、同序号按类型与 id 稳定排序；墓碑 `op=delete` 且 `entity=null`；`nextSeq` 为本页最大序号，无变更时原样返回 | 单例实体：`budget`/`financeConfig`/`healthGoal` 的 `entityId` 为 `owner`，`moduleSetting` 为模块名；配置类无 version，`version` 返回 `null` |
| 批量推送预校验 | 整批先做结构、字段、模块状态以外的前置校验；任一失败整批 422、0 applied | 前向临时 id 引用（`projectId`/`workspaceId`/`entityId` 指向同批未出现的 `tmp_`）返回 422；create 的 `entityId` 必须等于 `tempId` |
| 批量推送执行 | 顺序执行；`create` 支持 `tmp_` + UUIDv4 临时 id，成功后经 `idMappings` 回传；失败条目之后的条目为 `skipped` | 版本冲突按条目返回 `conflict`（`serverRecord`/`clientRecord`/`conflictFields`），HTTP 200；单条直连写仍 409；模块停用按条目 `rejected`（`MODULE_DISABLED`） |
| 同步幂等 | 按 `clientOperationId` 去重，只有 `applied` 写幂等记录，重放返回 `duplicate` | `rejected`/`conflict` 不写记录，修正后同一 id 可再次提交；整批重放不推进 `serverSeq` |
| 同步纪元 | `syncEpoch` 来自 `sync_counter.epoch`，恢复成功时 +1 | 未实现恢复前恒为 0 |
| 任务同步完成/恢复 | `TaskSyncPayload` 增加 `status`、`completedAt`；create 必须 `active` 且 `completedAt` 为空；update 允许切完成/恢复 | 完成与 `PATCH /tasks/{id}/complete` 同语义：`version+1`、写 `changeSeq`、按重复规则生成下一实例（月末锚点钳制，如 2027-01-31 → 2027-02-28）；恢复仅置空 `completedAt`，不删除已生成实例、不新增实例；`completedAt` 晚于服务端 5 分钟以上返回 422；同状态重复提交不再生成 |
| 生成实例的下发 | 完成时生成的下一实例不写入 `idMappings` | 同步结果只回被操作实体；下一实例作为普通 `op=upsert`、`version=1` 记录由 `/sync/pull` 增量下发 |
| 单例 create | `budget`/`financeConfig`/`healthGoal` 固定 `entityId=owner`，`moduleSetting` 固定模块名；均不要求 `tempId`、不产生 `idMappings` | 已存在再 create 返回 `conflict`：`code=VERSION_CONFLICT`、`conflictFields=["entityId"]`、`serverRecord` 为当前单例；`budget` update 仍必带 `baseVersion`；`moduleSetting` 每次 create 均为 `conflict`（行恒存在） |
| 单例 delete | 单例实体 delete 一律 `rejected` | 错误体 `VALIDATION_ERROR`、`field=action`；按失败传播规则，该条之后为 `skipped` |
| 备份文件格式 | zip 内含 `todo.db` 与 `manifest.json`；manifest 含 `backupFormatVersion=1`、`schemaVersion`、`tables`、`excludedKeys`、`checksum{sha256}`、`createdAt`；校验和覆盖数据库文件字节 | `Backup` 回显 `container=zip`；恢复前依次校验容器、manifest、格式版本、schema 版本、校验和，任一失败返回 409 `RESTORE_REJECTED`，`details.reason` 取 `format_version`/`schema_version`/`checksum`/`manifest_missing` |
| 备份生成 | 使用 SQLite 在线备份 API 生成一致快照，不复制文件字节；快照内清空密码、会话、MCP 凭据、设备绑定与备份/任务/幂等记录 | 备份不含凭据，因此快照中 `source/created_source='mcp'` 的业务行改写为 `web` 并清空 `credential_id`/`credential_name_snapshot`，避免恢复时外键失败；JSON 导出与备份收录同一组业务表 |
| 恢复执行 | 202 前同步 `TryLock` 排他锁（push 整批持共享锁），拿不到立即 409；锁内校验文件并生成 `pre_restore` 快照，再建 running 任务返回 202 | 后台单事务内用 ATTACH 覆盖 11 张业务表；成功后同事务 `syncEpoch+1` 并把 `sync_counter.value` 抬到恢复数据的最大 `change_seq`；失败用 `pre_restore` 快照整体回滚，任务置 `restore_failed`（`RESTORE_FAILED`） |
| 恢复期写入拦截 | 恢复标记置位后，除 `/api/auth/*`、`/api/device/*` 与 GET/HEAD 外的 `/api/*` 一律 409 `RESTORE_IN_PROGRESS`；`GET /export` 同样拒绝 | 备份/恢复/改目录按端点返回 `RESTORE_IN_PROGRESS` 或 `BACKUP_IN_PROGRESS`；业务读取与登录、设备操作放行 |
| 备份与恢复互斥 | 备份运行中恢复或改目录返回 409 `BACKUP_IN_PROGRESS`；恢复运行中备份返回 `RESTORE_IN_PROGRESS` | 备份进行中重复 `POST /backups` 返回 `BACKUP_IN_PROGRESS`，不生成第二份 |
| 启动回滚 | 启动时读取 `job(kind=restore,state=running)` 恢复标记，用其 `resultBackupId` 对应的 `pre_restore` 快照回滚并置 `restore_failed` | 回滚不增加 `syncEpoch`；快照缺失时仍置失败并记录日志 |
| JSON 导出 | `GET /export?format=json` 同步返回 `application/json` 附件，含 `exportFormatVersion`、`schemaVersion`、`exportedAt` 与 11 张业务表 | 不建 export 任务行；不支持导入；缺 `format` 返回 422 `format` |
| 备份目录 | 默认 `<数据库目录>/backups`；启动时创建并做可写自检，不可写则拒绝启动；`PUT /backups/config` 校验可写后更新并记录 `previousDirectory` | 查找备份文件依次尝试当前目录与 `previousDirectory`；多次改目录后更早的备份需人工放回，接口不记录完整历史目录 |
| MCP 凭据管理 | `GET/POST /mcp/credentials`、`DELETE /mcp/credentials/{id}` 仅所有者会话可用 | 创建时令牌明文仅响应一次，库存 SHA-256 摘要；列表只回 `id/name/modules/actions/createdAt/revokedAt`；撤销为软删并保留记录，重复撤销幂等 204，未知 id 404 |
| 凭据规则 | 未撤销上限 20，超出 409 `CREDENTIAL_LIMIT_REACHED`；名称 1–50 字且在未撤销范围内不区分大小写唯一，冲突 422 `name`；模块/动作至少各一项、去重并按枚举校验 | 撤销后名称可复用；不自动过期 |
| MCP 鉴权 | 业务端点按 Bearer 令牌类型区分：先查会话，再查 `mcp_credential.token_hash`；TTL=0，每请求查库 | 未知令牌 401；已撤销凭据返回 401 `UNAUTHORIZED` 且 `details.reason=credential_revoked`；单凭据 60 次/分钟，超限 429 `RATE_LIMITED` |
| MCP 权限矩阵 | 按 D-5 的 31 个操作（读取 15、新增 7、修改 9）以 `method + 路由模板` 静态映射判定 | 模块不在 scope → 403 `FORBIDDEN`、`details.reason=module_scope`；动作不足 → `reason=action`；未映射端点（今日、设置、备份、设备、凭据、同步、capture、删除）对 MCP 一律 403；模块停用仍由业务层返回 409 `MODULE_DISABLED` |
| MCP 写入幂等 | MCP 的非读取操作缺 `Idempotency-Key` 返回 422 `field=Idempotency-Key` | 会话写入仍可选；同一键重放返回首次响应 |
| MCP 写入来源 | MCP 写入的业务行 `source/created_source='mcp'` 并写 `credential_id` 与 `credential_name_snapshot` | 会话/同步改写 MCP 行时显式清空凭据列并置 `source='web'`/`windows_*`，满足 `CHECK ((source='mcp')=(credential_id IS NOT NULL))`；MCP 完成的重复任务生成的下一实例沿用同一凭据快照 |
| 版本回显 | `main.Version` 支持 `-ldflags -X main.Version=...` 注入，缺省 `dev` | 启动日志输出 `version`；`GET /healthz` 返回 `{"status":"ok","version":"..."}` |

## 三、CR-007 关闭项与仍需关注的口径

### 3.1 已关闭

| 编号 | 裁定与实现 |
|---|---|
| G-11 | CR-007 明确单例 create 例外：`entityId` 固定（`owner` 或模块名），免 `tempId`；已存在再 create 返回 `conflict`；单例禁止 delete。实现见第二节「单例 create / 单例 delete」。 |
| G-10 | CR-007 为 `CaptureTaskFields` 增加可选 `projectId`/`workspaceId`，确认表单可直接回填已选项目或工作区重新提交；解析与错误字段见第二节「快速捕获提交」。 |

### 3.2 仍需关注

| 项 | 内容 |
|---|---|
| 单例重复 create 的错误码 | 契约未单列该场景；实现取 `code=VERSION_CONFLICT`、`conflictFields=["entityId"]`，并把当前单例放入 `serverRecord`。若后续统一为专门错误码，需走变更单。 |
| 单例 `serverRecord` 形状 | `financeConfig`/`healthGoal`/`moduleSetting` 无 `version` 概念，冲突体中的 `version` 为 `null`；客户端不应据此发起版本化 update，而应改用 `action=update`。 |
| 仅按名称的多匹配 | 不携带 `projectId`/`workspaceId` 且 `projectName` 命中多个项目时，仍返回 422 `projectName`（保留可确认语义）；客户端确认后应带 `projectId` 或 `workspaceId+projectName` 重提。 |

## 四、尚未实现的范围（后续阶段）

1. **恢复失败注入**：D-3 §5.2 的测试构建开关（`--inject-restore-failure` / `TODO_TEST_RESTORE_FAIL_AT`）尚未接入；中途失败回滚与启动中断回滚已实现，但缺少可控的失败注入入口。
2. **登录锁定与会话过期**：锁定计数仅在进程内存；会话表无过期字段，当前只按 `revoked_at` 失效。
