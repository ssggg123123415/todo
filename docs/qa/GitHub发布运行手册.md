# GitHub 发布运行手册（对应 G4）

| 项目 | 内容 |
|---|---|
| 依据 | `AC矩阵.md` v1.0 第二十节 G4；PRD v1.4 |
| 适用范围 | **仅 GitHub 发布**：tag、release、产物、README 复现、升级与回滚演练 |
| 明确不含 | 服务器部署、域名、HTTPS、容器编排；Docker Compose 仅为可选本地运行方式，不纳入门禁 |
| 执行角色 | QA/发布 Agent 执行并记录；构建失败退回对应开发角色 |
| 当前状态 | **已执行**：v1.0.6 于 2026-12-16 发布（tag `v1.0.6`，commit `38d6194`）；PW-04 干净机器首验未执行 |

## 一、版本与命名规则

**版本号**：`MAJOR.MINOR.PATCH`，与契约/API 大版本对齐。客户端与服务端大版本不一致时客户端只允许离线查看缓存（AC-FR01-15），因此三端同一 release 必须同版本。

| 对象 | 规则 | 示例 |
|---|---|---|
| Git tag | 附注标签 `v<MAJOR>.<MINOR>.<PATCH>`；预发布加 `-rc.N`；只打一次，禁止移动或重打 | `v1.0.2`、`v1.0.2-rc.1` |
| Release 标题 | `v1.0.2 — 2026-11-29` | 与 tag 完全一致 |
| 产物文件名 | `<组件>_<版本>_<平台>.<扩展名>`，版本不带 `v` | `todo-api_1.0.2_windows_amd64.zip` |
| 校验文件 | `SHA256SUMS`（不带扩展名），覆盖全部上传产物 | 每行 `hash  文件名` |

**必需产物（每次 release 全量上传）**

| 组件 | 文件 | 内容 | 构建方式 |
|---|---|---|---|
| 服务端（Windows） | `todo-api_1.0.2_windows_amd64.zip` | `todo-api.exe` + `db/` + `openapi/` + `启动说明.txt`（模板：`docs/qa/templates/启动说明.txt`） | `go build -trimpath -ldflags "-X main.Version=<版本>" -o todo-api.exe .`（`services/api`） |
| 服务端（Linux） | `todo-api_1.0.2_linux_amd64.tar.gz` | `todo-api` + `db/` + `openapi/`（**不放**独立说明文件，启动说明见下文「Linux 包启动说明」） | `GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-X main.Version=<版本>" -o todo-api .`（`services/api`） |
| Web | `todo-web_1.0.2.zip` | `index.html` + `assets/`（平铺在 zip 根，不含 `dist/` 层） | `npm run build`（`apps/web`，即 `tsc --noEmit && vite build`）；是否先跑 `npm ci` 见下文「Web 构建口径」 |
| Windows 客户端 | `todo-windows_1.0.2_win-x64.zip`（首版只发 zip 便携包，不做安装器） | `todo-windows.exe` + `README.txt` + `SHA256SUMS`，三者平铺在 zip 根目录 | 先跑 `build-embedded-web.ps1`，再 `go build -trimpath -ldflags "-H windowsgui -s -w -X todo/windows/internal/version.Version=<版本>"`，最后打包 |
| 校验 | `SHA256SUMS` | 上述全部 | `Get-FileHash` / `sha256sum` |

**说明与已知缺口**

- 服务端二进制通过构建参数 `-X main.Version=<版本>` 注入版本，与客户端同号；启动日志与 `GET /api/healthz` 均回显该版本，排障时以 `healthz` 回显为准。
- 首版 Windows 交付形态为 **zip 便携包，不做安装器**（已裁定）。G4 中的“安装包”按便携包口径执行，release 说明需写明“解压即用，无安装/卸载程序”。
- Windows 包内必须平铺 `todo-windows.exe`、`README.txt`、`SHA256SUMS`；`README.txt` 至少写明连接地址、首次初始化、WebView2 依赖与退出方式。
- Web zip 采用**平铺布局**：`index.html` 与 `assets/` 直接位于 zip 根，不含构建目录 `dist/` 这一层；与客户端内嵌结构一致，解压即部署。

**产物落位（v1.0.6 起统一）**

- 四个产物、`SHA256SUMS` 与各产物 `BUILD-INFO` 统一落位仓库根 `release\<版本>\`（如 `release\v1.0.6\`）；`release/` 已在 `.gitignore` 中，不进仓库，随 release 单独上传。
- `apps/windows/dist/`、`apps/web/dist/`、`apps/windows/internal/webapp/dist/` 只作构建暂存，不作为发布落位；发布前拷入 `release\<版本>\`，哈希一律对 `release\<版本>\` 内文件复算。

**BUILD-INFO 落位**

- 每产物一份 `BUILD-INFO-<产物基名>.txt`（如 `BUILD-INFO-todo-api_linux.txt`），放在 `release\<版本>\` 内、与被记录产物**同级包外**，**不得放进 zip / tar.gz**。
- 内容至少含：`version`、`commit`、`artifact`、`artifact_bytes`、`artifact_sha256`、`built_at_utc`、`built_at_local`、`binary`、`binary_bytes`、`binary_sha256`、`build_command`、`contents`。
- 与「Windows 客户端包内仅 `todo-windows.exe` / `README.txt` / `SHA256SUMS`」的共存方式：包内 `SHA256SUMS` 只覆盖包内文件（解压后可自证文件未损坏），包外 `BUILD-INFO` 记录**产物级**（zip / tar.gz）哈希与构建来源（自证产物出自哪次构建）。两者层级不同、互不替代；不得因增加 BUILD-INFO 让客户端包多出第四个文件。

**Web 构建口径（沿用已有 `node_modules` 还是严格 `npm ci`）**

- 构建命令：在 `apps/web` 执行 `npm run build`，实际为 `tsc --noEmit && vite build`；`apps/windows/scripts/build-embedded-web.ps1` 同样只跑 `npm run build`，不重装依赖。
- 可沿用已有 `node_modules`、只跑 `npm run build` 的条件（三条同时满足）：

  1. `package.json` 与 `package-lock.json` 自上次 `npm ci` 后均未改动；
  2. 现有 `node_modules` 是上次 `npm ci` 的完整安装结果，期间没有手工 `npm install` / `uninstall` 增删包；
  3. 产物可核对：把 `apps/web/dist` 的文件清单与哈希写入 `BUILD-INFO-todo-web.txt`，客户端内嵌产物须与 Web 包同哈希。

- 必须严格 `npm ci` 的场景：

  1. 干净机器 / CI / 首次构建（无 `node_modules`）；
  2. `package.json` 或 `package-lock.json` 有任何变更；
  3. 上一轮构建出现依赖相关报错，或需要证明依赖树由 lock 唯一决定；
  4. 需要对外声明「依赖树可复现」时；v1.0.6 未走这条路线（其 `BUILD-INFO-todo-web.txt` 只记 `npm run build`），可核对性依赖该文件记录的三份产物哈希。

- `npm ci` 会先删除 `node_modules` 再按 lock 重装，需要能访问 npm registry；离线环境只能走「沿用 `node_modules`」路径，并在 `build_command` 中如实记录只跑了 `npm run build`。

**Linux 包启动说明**

- 口径（二选一中的「写进 Linux 包说明」）：Linux 包 `todo-api_<版本>_linux_amd64.tar.gz` **不放** `启动说明.txt`，包内只有 `todo-api` + `db/` + `openapi/`；环境变量与启动方式写进 **Release 说明的「Linux 包启动说明」段**。Windows 包继续内附 `启动说明.txt`，两端口径并列，不互相替代。
- 该段必写内容（可直接照录，注意 tar 包无顶层目录，需先建目录再解压）：

```bash
mkdir -p todo-api && tar -xzf todo-api_1.0.6_linux_amd64.tar.gz -C todo-api
cd todo-api
chmod +x todo-api
export TODO_MIGRATIONS_DIR=db
export TODO_OPENAPI_PATH=openapi/openapi.yaml
export TODO_DB_PATH=data/todo.db
./todo-api
```

- 默认监听 `127.0.0.1:8080`；`TODO_LISTEN_ADDR` 可改，`127.0.0.1:18091` 仅作隔离示例、不作默认值。
- 出现 `database ready` 与 `listening` 即启动成功；`curl http://127.0.0.1:8080/api/healthz` 返回 200，且 `version` 为包版本。
- 其余可选变量同 Windows 版：`TODO_RATE_LIMIT_PER_MINUTE`（默认 300）、`TODO_MAX_BODY_BYTES`（默认 1048576）。
- 执行记录：v1.0.6 发布时该段缺失，已于 2026-12-16 用 `gh release edit v1.0.6 --notes-file` 将该段追加进 Release 说明（原有「新增 / 修复 / 已知问题」三节与产物校验行保留），tag 与五个资产未改动。

**历史实测（2026-11-29，1.0.2）— 仅作追溯，不得作为当前产物引用**

| 项 | 值 |
|---|---|
| 包路径 | `apps/windows/dist/todo-windows_1.0.2_win-x64.zip`（当次未按 `release\<版本>\` 归档） |
| zip 大小 | 5,025,659 B |
| zip SHA256 | `c9d9bf30d12ab618c35cd54a486ad801b0db78605106aa2432ad90d72774987a` |
| exe SHA256 | `089a8f155b1fd2b18b6568d873101b077eaa9af1443831aea2acf00f04b6fa91` |
| exe 大小 | 11,975,168 B |
| 构建时间 | 2026-11-29 17:55:21 +08:00（UTC 09:55:16） |
| 内嵌 Web 产物 | `index-CGc8uekY.js` |
| 包内清单 | `todo-windows.exe`、`README.txt`、`SHA256SUMS`（平铺） |
| 旧 1.0.1 及更早 | 产物与哈希一律作废，不得在任何 release 说明、README 或验收记录中引用 |

以上 1.0.2 哈希由当次实际文件复算：zip 用 `Get-FileHash`，exe 从包内解出后复算，与同级 `BUILD-INFO.txt`（`apps/windows/dist/`，包外）记录一致；内嵌产物 `index-CGc8uekY.js` 已在 exe 内确认存在。

**1.0.6 实测（2026-12-16，当前生效）**

| 项 | 值 |
|---|---|
| 落位 | `release\v1.0.6\`：四个产物 + `SHA256SUMS` + 四份 `BUILD-INFO-todo-*.txt` |
| Windows 客户端 | `todo-windows_1.0.6_win-x64.zip`　5,038,580 B　`e8e8d4a2a7a3a981e5b8a792def1afe81c297aad9affcbe07ecef5959ebfdb4c` |
| 服务端 Windows | `todo-api_1.0.6_windows_amd64.zip`　9,393,236 B　`18b26625a187456a452bcc980f82c05a58fa4010ca55d149d830d628d2511dab` |
| 服务端 Linux | `todo-api_1.0.6_linux_amd64.tar.gz`　9,162,147 B　`bcb8d84b1f6b1e2613a4a767698c8f2201cb8caeb6b1133e5d80d6fecb6ed292` |
| Web | `todo-web_1.0.6.zip`　111,300 B　`77c39e0b5c3992cda05858f8af713ec07a1092122c7b28a5899478555bff4101` |
| 构建来源 | 四份 BUILD-INFO 均记 `version=1.0.6`、`commit=38d6194f5e4ae9a4f03db58c6232cd338a72798d` |
| 构建时间 | 客户端 2026-12-12 18:27:59 +08:00；服务端与 Web 2026-12-16 16:26:08 +08:00 |
| 客户端包内清单 | `todo-windows.exe`、`README.txt`、`SHA256SUMS`（平铺三件） |
| 服务端 Windows 包内清单 | `todo-api.exe`、`db/`、`openapi/`、`启动说明.txt`（无包内 SHA256SUMS） |
| 服务端 Linux 包内清单 | `todo-api`、`db/`、`openapi/`（无说明文件，见「Linux 包启动说明」） |
| 内嵌 Web 产物 | `index.html`、`assets/index-CmaMPl2u.css`、`assets/index-DVBT0uFW.js` |

以上 1.0.6 大小与哈希于 2026-12-16 对 `release\v1.0.6\` 下实际文件复算，与 `SHA256SUMS` 及四份 `BUILD-INFO` 逐项一致。

## 二、Release 说明必写内容

1. 版本号、发布日期、对应 tag。
2. 变更摘要：按模块列新增/修复/已知问题。
3. 兼容性：三端同版本；API 大版本号；客户端与服务端大版本不一致时的行为（拒绝在线连接、允许离线查看缓存）。
4. 数据安全边界：**本机回环使用 HTTP，不做 HTTPS**；非本机访问不在本版支持范围。
5. 升级与回滚摘要：升级前必须备份；回滚以升级前备份或升级前数据目录副本为准，**不承诺旧程序读取新版本数据目录**。
6. 产物清单与 `SHA256SUMS` 链接；Web zip 为平铺布局（`index.html` 与 `assets/` 在 zip 根，无 `dist/` 层）。
7. 支持矩阵：Windows 10/11 x64（需 WebView2 Runtime）；Chrome/Edge 最近两个稳定版本；服务端 Windows x64、Linux x86_64。
8. 已知限制：①登录连续失败 5 次的锁定状态仅存于进程内存，**服务端重启后立即清零**；②首版**会话不设有效期**，在所有者主动退出、本机重置密码或设备解绑前持续有效。两条均按 AC-FR01-05、AC-FR01-06 原文执行，不追加会话有效期与锁定持久化的断言。
9. Linux 包启动说明：解压、`chmod +x`、四个路径变量与启动命令（照录第一节「Linux 包启动说明」原文）。Linux 包内不放 `启动说明.txt`，该段是 Linux 端唯一的启动说明载体，缺该段视为 release 说明不完整。

## 三、README 必须写到什么程度

README 需让一台**没有源码、没有 Node/Go** 的机器完成启动与主流程。缺任一项即 R4 不通过：

| 章节 | 必须包含 |
|---|---|
| 项目与范围 | 单用户、本地优先；明确不含服务器部署、域名、HTTPS、容器编排 |
| 支持矩阵 | 操作系统、浏览器、WebView2 要求、服务端平台 |
| 下载 | 指向 releases 页面，列出四个产物及用途 |
| 快速启动（服务端） | 解压后在解压目录执行的完整命令，含 `TODO_LISTEN_ADDR`、`TODO_DB_PATH`、`TODO_MIGRATIONS_DIR`、`TODO_OPENAPI_PATH` 四个变量的含义与示例值；默认值说明 |
| 快速启动（客户端） | 安装/解压、首次连接填写的地址与密码、托盘出现、如何退出 |
| 快速启动（Web） | 静态目录如何本地打开（给出一种可行方式），以及 `X-Api-Version: 1` 由前端自动携带，不需要用户手工设置；若 dev server 只监听 IPv6 回环，统一写 `http://localhost:5173`，或注明启动时加 `--host`，不要写死 `127.0.0.1:5173` |
| 首次使用 | 初始化 → 创建任务 → 在今日看到 → 记录一笔收支 → 设置预算 → 记录健康数据 |
| 数据位置 | 数据库文件、备份目录默认位置；如何修改备份路径；如何手工复制数据目录 |
| 备份与恢复 | 页面入口、恢复的覆盖语义、JSON 导出只读不可导入 |
| 升级 | 停服、备份、替换程序、启动、核对数据 |
| 回滚 | 停服、用升级前数据目录或备份恢复、启动旧版本、核对数据 |
| 故障排查 | 端口占用、迁移目录找不到、OpenAPI 文件缺失、备份目录不可写、WebView2 未安装 |
| 版本兼容 | 三端同版本；大版本不一致的表现 |

## 四、干净机器复现本地启动（G4 必做）

**机器要求**：Windows 10/11 x64 虚拟机，未安装 Node、Go、Docker，无历史客户端残留与浏览器缓存；仅安装 WebView2 Runtime。

| 步骤 | 操作 | 通过判据 |
|---|---|---|
| 1 | 从 releases 下载四个产物与 `SHA256SUMS` | 全部可下载；校验和逐项一致 |
| 2 | 解压服务端到新目录（如 `D:\todo-api`） | 目录含可执行文件、`db/`、`openapi/` |
| 3 | 在该目录按 README 命令启动，端口用程序默认 8080（若与常驻实例冲突，改用隔离端口 18091） | 控制台输出 `database ready` 与 `listening`，无报错 |
| 4 | 浏览器访问 `http://127.0.0.1:8080/api/healthz` | 200 |
| 5 | 解压并启动 Windows 客户端，填写地址与密码 | 连接成功，托盘出现 |
| 6 | 初始化，创建一条任务 | 今日页出现该任务；刷新后仍在 |
| 7 | 记录一笔支出并设置预算 | 余额与预算剩余按规则变化 |
| 8 | 记录一条健康数据 | 今日健康区显示实际值 |
| 9 | 执行一次立即备份 | 备份列表出现文件名、大小、时间 |
| 10 | 关闭客户端与服务端，重新启动，再打开 | 数据仍在，无需重新初始化 |
| 11 | 全程不使用源码目录、不执行 `npm`/`go` 命令 | 若必须装开发工具才能启动，判不通过 |

失败判定：任一步需要开发工具、需要手工改数据库、产物缺失或校验和不符、主流程任一步无法完成。

## 五、升级与回滚演练

**约定**：升级只替换程序与迁移脚本，不移动数据目录；回滚以升级前数据副本或备份为准，不承诺旧程序读取新版本数据目录。

### 5.1 升级前（旧版本 vN）

| 步骤 | 操作 | 记录 |
|---|---|---|
| 1 | 停服务端，确认无进程占用数据文件 | 进程已退出 |
| 2 | 整目录复制数据目录（如 `data/`）到 `backup-preupgrade\data-vN` | 记录目录大小与文件数 |
| 3 | 在页面执行“立即备份”，下载备份文件并另存 | 记录文件名、大小、SHA256 |
| 4 | 记录业务基线：任务数、收支条数、当前余额、预算金额、健康记录数 | 填入演练记录表 |
| 5 | 启动 vN，走一条读 + 一条写，确认基线可用 | 读写正常 |

### 5.2 升级（vN → vN+1）

| 步骤 | 操作 | 通过判据 |
|---|---|---|
| 1 | 用新产物替换程序文件与 `db/`、`openapi/`，保留数据目录 | 文件版本与 tag 一致 |
| 2 | 启动新版本 | 日志显示迁移完成、`listening`，无报错 |
| 3 | 核对第 4 步全部基线 | 任务、收支、余额、预算、健康记录数量与金额完全一致 |
| 4 | 走一条读 + 一条写 | 正常；今日与财务摘要正确 |
| 5 | 再执行一次备份 | 成功，且备份列表同时含升级前与升级后文件 |

### 5.3 回滚（vN+1 → vN）

| 步骤 | 操作 | 通过判据 |
|---|---|---|
| 1 | 停新版本 | 进程退出，无写入 |
| 2 | 将当前数据目录整体移走（如 `data-new`），把 `backup-preupgrade\data-vN` 复制回原位 | 数据目录时间戳与文件数符合升级前记录 |
| 3 | 放回 vN 程序与对应 `db/`、`openapi/` | 版本与 vN tag 一致 |
| 4 | 启动 vN | `listening`，无迁移报错、无“版本过新”报错 |
| 5 | 核对基线 | 数量、金额与升级前完全一致 |
| 6 | 走一条读 + 一条写；打开备份列表 | 正常；升级前备份仍可见 |
| 7 | 对比升级前数据目录与回滚后目录的文件清单 | 关键表文件存在，无缺失 |

失败判定：回滚后数据缺失或金额不符、旧版本无法启动、必须手工改库才能恢复、需要旧程序读取新目录才能工作（说明回滚策略失效）。

### 5.4 演练记录表

| 项 | 记录 |
|---|---|
| 升级前版本 / 升级后版本 | |
| 数据目录副本路径与大小 | |
| 升级前备份文件名 / SHA256 | |
| 升级前基线（任务/收支/余额/预算/健康） | |
| 升级后核对结果 | |
| 回滚后核对结果 | |
| 结论（通过/失败） | |
| 执行人 / 日期 | |

## 六、发布检查单（按顺序勾选）

1. 三端版本号一致；变更摘要以 GitHub Release 说明为唯一来源（仓库无 CHANGELOG，口径见下），release 说明与 tag、commit、四份 `BUILD-INFO` 记录一致。
2. 全量测试通过：P0 缺陷为 0，P1 有处置结论。
3. 四个产物齐备，`SHA256SUMS` 覆盖全部文件；Windows 包内三件平铺。
4. tag 为附注标签，指向发布提交，未被移动。
5. Release 说明含兼容性、数据安全边界（HTTP 回环）、升级回滚摘要。
6. README 满足第三节全部条目。
7. 干净机器复现第四节 11 步全通过。
8. 升级与回滚演练按第五节完成并填表。
9. 范围声明写明不含服务器部署、域名、HTTPS、容器编排。
10. 上述证据截图与记录归档到 `docs/qa/releases/<tag>/`。

**CHANGELOG 口径（2026-12-16 定）**

- 仓库根目录没有 `CHANGELOG.md`，v1.0.6 发布时也未新增；变更摘要的唯一来源是 GitHub Release 说明（内容按第二节必写）。
- 因此第 1 条不再要求「CHANGELOG 与 release 说明一致」：无该文件可比，写进检查单会变成永远无法勾选的空项。改为校验「release 说明完整」且「与 tag / commit / 四份 `BUILD-INFO` 记录一致」。
- 若后续确需仓库内变更日志，应单独立项、先建 `CHANGELOG.md` 并指定维护责任人，再回填检查单，不与现有条目混用。

## 七、回滚边界声明（写入 release 说明）

- 升级前必须完成备份；未备份的升级不在支持范围。
- 回滚以升级前数据目录副本或备份为准；旧程序不保证能读取新版本写过的数据目录。
- 本机回环使用 HTTP；不提供 HTTPS、域名与公网访问配置。
