# 个人事务中枢

单用户、本地优先的个人事务管理系统：任务、收支、健康记录的统一入口，支持 Windows 桌面客户端、Web 端与 MCP 接入。

当前处于**阶段 2：仓库基线**。本仓库已完成目录骨架、分支与忽略规则，尚未包含业务实现代码。产品与契约文档见下方索引。

## 技术栈

| 层 | 选型 |
|---|---|
| 服务端 | Go，单二进制交付；SQLite 持久化；提供 `/healthz` |
| Web 端 | React + TypeScript + Vite |
| Windows 客户端 | Go + WebView2 壳层，复用 Web 静态前端 |
| 接口契约 | OpenAPI 3.1 |
| 数据 | SQLite（含迁移脚本），本地备份与 JSON 导出 |

支持矩阵：Windows 10/11 x64（需 WebView2 Runtime）；Chrome / Edge 最近两个稳定版本；服务端覆盖 Windows x64 与 Linux x86_64。本机回环访问使用 HTTP，非本机访问必须走 HTTPS。

## 目录约定

```
.
├── services/       服务端服务
│   └── api/        Go HTTP API 服务（含 SQLite 访问与业务逻辑）
├── apps/           可交付应用
│   ├── web/        React + TypeScript + Vite Web 前端
│   └── windows/    Go + WebView2 Windows 客户端壳层
├── packages/       跨端共享代码（协议类型、生成产物、通用组件）
├── db/             SQLite 迁移脚本（0001_init.up.sql / 0001_init.down.sql）
├── docs/           产品与工程文档
│   ├── contracts/  D-1～D-7 契约文档
│   ├── qa/         验收标准（AC 矩阵）
│   └── review/     评审记录与缺口清单
├── openapi/        OpenAPI 3.1 契约（openapi.yaml）
├── PRD.md          产品需求文档
└── 2026-11-27-研发SOP.md  研发流程说明
```

约定：

- 服务端代码只放在 `services/`，不直接落根目录。
- Web 与 Windows 客户端共享同一份契约与类型，共享内容放 `packages/`，禁止各自复制。
- 数据库变更一律以 `db/` 下的成对 `up` / `down` 迁移脚本提交，禁止手改线上库结构。
- 契约以 `openapi/openapi.yaml` 为唯一事实来源；代码与文档出现分歧时以契约为准并回溯修订。

## 分支约定

| 分支 | 用途 |
|---|---|
| `main` | 可发布基线，只接受来自 `develop` 的合并 |
| `develop` | 日常集成分支，功能与修复先合入此处 |

## 本地环境要求

- Go 1.25 及以上
- Node.js 24 及以上（npm 随附）
- Windows 客户端构建另需 WebView2 Runtime 与 CGO 工具链（具体命令随实现补充）

## 文档索引

| 文档 | 位置 |
|---|---|
| 产品需求文档 v1.3 | [PRD.md](PRD.md) |
| 研发 SOP | [2026-11-27-研发SOP.md](2026-11-27-研发SOP.md) |
| 接口契约 | [openapi/openapi.yaml](openapi/openapi.yaml) |
| 实体图 / 接口约定 / 同步 / 权限 / 时序 / 客户端桥 | [docs/contracts/](docs/contracts/) |
| 验收标准矩阵 | [docs/qa/AC矩阵.md](docs/qa/AC矩阵.md) |
| 评审记录 | [docs/review/](docs/review/) |

## 启动方式

待各子项目落地后补充。当前仓库仅含基线与文档。
