# Roundpen

**轻量级、可私有化部署的 Agent 固定环境基础设施。**

Roundpen（驯马圈）为 AI Agent 提供隔离的执行环境、持久工作区、记忆与策略控制，并可在 NAS 与 Linux 服务器上自托管。控制面使用 Go 实现，提供原生 REST API 与 Web 控制台。

> 安全隔离的「驯马圈」，加上记忆与工具的「草料」、策略与审计的「缰绳」——在本地或私有环境里驯服 Agent。

## 特性

- **轻量自托管**：单二进制控制面，面向 NAS、笔记本与单机服务器
- **Agent 环境**：每个账号拥有独立的 Docker 工作区，可在多个对话间共享文件
- **浏览器工具**：可选接入自托管的 Docker Browserless 或远程 CDP 服务，在聊天中查看截图、接管操作
- **可定制镜像**：从源码构建 `code-agent` 或使用自备 OCI 镜像
- **统一存储**：短期与长期记忆均使用 PostgreSQL（含 `pgvector`）
- **用户体系**：用户名/邮箱+密码（Cookie session）与每用户 API Key（入库为哈希）；沙箱/记忆按属主隔离
- **开源核心**：Apache 2.0；企业能力走 Open Core

## 产品模型

| 能力 | 运行方式 | 形态 |
|------|------|------|
| Cloud Agent | Docker | 内置系统助手和 `code-agent` OCI 工具镜像 |
| Browser（可选） | Docker Browserless 或远程浏览器服务 | 控制面通过 CDP 连接，浏览器上下文按对话隔离 |

## 架构（摘要）

```
User → roundpend ┬→ Docker Agent → /workspace
                 └→ CDP → Browserless / 远程浏览器（可选）
```

| 层级 | 说明 |
|------|------|
| 控制面 | 属主授权、助手策略检查、协助单审批、审计、记忆、LLM 网关及 Git 代理 |
| 执行环境 | Sandbox Manager 管理 Docker Agent 与用户槽位映射（`user_environments`） |
| 浏览器 | 控制面按对话连接 CDP 服务，执行助手的网络与审批策略 |
| 镜像 | `internal/template` 管理 Agent 镜像配方，`images/code-agent/` 提供官方 OCI 镜像 |

详见[仓库布局](docs/architecture/project-layout.md)、[浏览器接入](docs/architecture/browser.md)和 [Agent 安全](docs/security.md)。

## 核心能力

1. **固定环境**：`EnsureAgent` 和 `/v1/me/environments` 管理账号的 Docker Agent
2. **记忆与文件**：PostgreSQL + `/workspace` 挂载；长期记忆绑定登录身份
3. **LLM 网关**：Anthropic / OpenAI 透传；内部 Virtual Key；请求流水进 PG（默认不记 body）
4. **Web 控制台**：助手优先（`/a`），管理员可配置浏览器服务和 Agent 镜像
5. **ACP Agent 网关**：助手绑定会话 UI，浏览器操作可由用户接管
6. **最小审计**：创建 / 删除 / exec / settings 写 slog

内置系统助手使用支持工具调用的 OpenAI 兼容接口，以当前账号的权限工作。独立账号、Claude Code 及自定义 stdio 执行器暂未开放。修改文件、运行 Bash 和操作浏览器默认需要确认。协助单会显示具体参数，断开后回到原对话即可继续处理。关闭 Shell 会同时禁止 Bash、Grep 和 Glob。

每条助手命令都在独立容器中运行，共用本账号的 `/workspace`。同一账号的助手可以读到彼此写入的文件。仅需单次任务的文件也应自行清理。交互式终端使用长期运行的 Agent 实例。详见[工作区升级说明](docs/architecture/account-workspaces.md)、[执行和联网边界](docs/security.md)及 [Git 令牌配置](docs/git-credentials.md)。

## 快速开始

推荐使用 Docker Compose。只使用 Agent 和工作区时无需配置浏览器服务。

### 部署方式

| 模式 | 适用场景 |
|------|----------|
| **Docker Compose（推荐）** | NAS / 小团队一键私有化 |
| `./roundpend` 单二进制 | 本地开发、已有 PG |
| Kubernetes（规划中） | 企业集群 |

### 一键私有化（最终用户）

控制台已嵌入二进制，宿主机**不必安装 Node / Go**：

```bash
test -f .env || cp .env.compose.example .env
# 在 .env 设置 PostgreSQL 密码、OpenAI 兼容服务的地址、API Key 和模型
docker compose up -d --build
# 浏览器打开 http://127.0.0.1:9527
# 首次启动：docker compose logs roundpend | head   # admin 密码与 API Key 各打印一次
```

Compose 默认不启动浏览器服务。可使用 [compose.browser.yaml](compose.browser.yaml) 部署 Docker Browserless，或接入远程 CDP 服务。请先[配置浏览器连接](docs/architecture/browser.md)，再为助手开启浏览器能力。

**升级旧系统前请停止旧实例，并一并备份 PostgreSQL 和工作区卷。** 迁移发现有争议的目录会停止，管理员可按[工作区说明](docs/architecture/account-workspaces.md)核实。请轮换旧版本可能写入磁盘的访问令牌，并核查历史备份。升级后应更新旧模板和环境变量中固定的 `0.1.0` 镜像，再重建 Agent 实例。

### 安装 Agent 镜像

Compose 会构建与当前源码配套的镜像。单二进制部署可运行 `make code-agent-image` 构建 `roundpen-code-agent:local`，也可以把 `ROUNDPEN_AGENT_IMAGE` 指向预装的私有镜像。自备镜像需包含 Git、ripgrep 和项目的编译工具。常用开发站模式还需要 `socat` 和本机 Linux Docker 的 Unix 套接字挂载能力。

在装有 Docker Compose 的 Linux 主机上，运行 `make test-e2e` 可在独立测试项目中验证登录、工具审批、受控 Git 拉取、编译、禁网和重建后的文件恢复。测试会自动清理测试项目的容器与卷。

详见 [deploy/compose/README.md](deploy/compose/README.md)。

### 本地开发（贡献者）

```bash
make setup          # 首次：.env、go mod、npm
make dev            # pg0 → roundpend :19001 + UI :19000
# 浏览器打开 http://127.0.0.1:19000/
```

环境变量示例见 [.env.example](.env.example)。

## 技术选型

| 维度 | 选择 |
|------|------|
| 语言 | Go（跨平台单二进制） |
| API | 原生 REST（`/v1/...`） |
| Agent 后端 | Docker（官方 `code-agent` OCI 镜像） |
| 浏览器 | Chrome DevTools Protocol（CDP），可接入 Docker Browserless 或远程服务 |
| 记忆 | PostgreSQL + `pgvector` |
| 文件 | 本地目录或 SSH 远端（`WorkspaceFS`） |

## 路线图

- **近期**：完善 Docker Agent 和远程浏览器服务接入
- **中期**：镜像可视化定制加深；Agent 容器工作区增强
- **远期**：Mobile 槽位、集群扩展与企业能力

## 二进制与模块

- CLI：`roundpen`
- 守护进程：`roundpend`
- Go module：`github.com/RoundpenAI/roundpen`

## License

Apache License 2.0. 详见 [LICENSE](LICENSE)。
