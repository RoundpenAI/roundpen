# Roundpen 项目结构

单 Go module，按控制面、环境抽象、后端和存储分层。Docker 负责执行 Agent 命令，浏览器能力由控制面独立接入[浏览器服务](browser.md)。

## 目录树

```
roundpen/
├── cmd/roundpend/             # 控制面守护进程（嵌入 UI）
├── web/                       # 控制台 SPA（助手 / 会话 / 设置）
├── images/code-agent/         # 默认 Agent OCI 镜像
├── internal/
│   ├── api/
│   │   ├── platform/          # /v1/sandboxes + /v1/templates（内部生命周期）
│   │   ├── envapi/            # /v1/me/environments（固定槽位）
│   │   ├── httpapi/           # exec / files / terminal
│   │   ├── agentapi/          # Agent sessions + browser CDP UI
│   │   └── auth/
│   ├── authz/                 # 请求 Actor（属主 / admin）
│   ├── httpx/                 # 可信代理、ClientIP / Scheme
│   ├── userenv/               # 用户与 Agent 槽位映射
│   ├── template/              # Agent 镜像配方
│   ├── sandbox/               # 环境生命周期 Manager（按属主隔离）
│   ├── backend/docker/        # Agent OCI
│   ├── browser/               # CDP Hub，按对话管理浏览器上下文
│   ├── acp/                   # ACP / sysagent
│   ├── audit/                 # 最小 slog 审计
│   └── …
├── migrations/
└── docs/architecture/
    ├── browser.md
    └── …
```

## 包边界

| 包 | 职责 |
|----|------|
| `api/platform` | 内部沙箱/模板 HTTP（非对外多开 SDK）；模板写操作需 admin |
| `api/envapi` | 管理账号的 Agent 环境 |
| `authz` / `httpx` | 属主上下文；可信代理下的 IP / HTTPS 判定 |
| `userenv` | PG `user_environments` |
| `template` | Agent 镜像配方与构建产物 |
| `backend/docker` | Agent 容器的生命周期、命令执行和端口连接 |
| `browser` | 连接 CDP 服务、按对话管理页面、提供截图与输入 |

## 装配

`roundpend` 加载配置、初始化可信代理、执行数据库迁移并写入内置模板。Sandbox Manager 使用 Docker 后端。浏览器 Hub 独立读取 CDP 配置，未配置时不影响 Agent 和工作区。
