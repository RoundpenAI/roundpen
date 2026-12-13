# 在本机或 NAS 上部署 Roundpen

使用单台主机、Docker Engine（Linux 容器）和 Docker Compose v2。控制面从 Docker socket 管理同一守护进程上的 Agent，建议使用专用主机，并限制控制面端口的访问范围。Compose 会构建前端、Go 程序和配套的 Agent 镜像，宿主机无需安装 Node 或 Go。浏览器功能可选，默认不启动浏览器服务。

## 首次启动

在仓库根目录执行以下命令。已有 `.env` 时请核对配置，保留原有密钥和卷名。

```bash
test -f .env || cp .env.compose.example .env
# 编辑 .env，设置只含 URL 安全字符的随机 POSTGRES_PASSWORD 以及下面的模型、地址选项
docker compose config --quiet
docker compose up -d --build
docker compose ps -a
docker compose logs roundpend
```

`postgres` 提供 PostgreSQL 16 与 pgvector，默认仅在 Compose 网络内开放。`code-agent` 检查镜像中的 Git、C 编译器、ripgrep 和 socat，成功时退出码为 0。`roundpend` 在检查通过后启动，提供 API 和内嵌控制台。

默认访问 <http://127.0.0.1:9527>。首次启动的日志包含管理员 `admin` 的临时密码和 API 密钥，请保存密钥、修改密码并限制日志访问权限。登录后配置兼容 OpenAI Chat Completions 的上游、密钥与默认模型，再请系统助手在工作区运行 `git --version`。确认审批后，应能看到工具执行结果。随附镜像使用内置系统助手，Claude ACP 和自定义 stdio 提供方默认关闭。

| 配置 | 用途 |
|---|---|
| `ROUNDPEN_PORT` | 宿主机发布端口，默认 9527。 |
| `ROUNDPEN_PREVIEW_PUBLIC_URL` | 用户浏览器能访问的地址。远程部署时设置为对外域名或服务器地址。 |
| `ROUNDPEN_LLMGW_PUBLIC_URL` | Agent 能访问的控制面地址。默认使用 `http://host.docker.internal:<发布端口>`，Linux Docker 通过 host-gateway 解析。 |
| `ROUNDPEN_LLMGW_OPENAI_BASE_URL`、`ROUNDPEN_LLMGW_OPENAI_API_KEY`、`ROUNDPEN_LLMGW_DEFAULT_MODEL` | 可在首次启动时一起配置。已有部署请核对管理员设置中的持久化配置。 |
| `ROUNDPEN_GIT_PRIVATE_HOSTS` | 允许控制面凭证代理访问的可信内网 HTTPS Git 主机，逗号分隔，可附端口。用户还需要配置 Git 凭证并在助手的网络策略中允许目标主机。 |
| `ROUNDPEN_CDP_PROVIDER`、`ROUNDPEN_CDP_ENDPOINT`、`ROUNDPEN_CDP_TOKEN` | 默认 `auto`，仅设置端点后连接远程服务。见[接入 Docker Browserless 或远程 CDP](../../docs/architecture/browser.md)。 |
| `ROUNDPEN_AGENT_IMAGE` | 默认使用本项目构建的 `<项目名>-code-agent:local`。私有仓库镜像须提供相同工具，尤其是受限外联使用的 socat。配套镜像的启动检查只覆盖本地构建产物。 |

## 升级与卷

1. 暂停写入，同时备份 `<项目名>_roundpen-pgdata` 和 `<项目名>_roundpen-data`，保存原有 Compose 项目名。旧版曾将 Agent 的绑定路径解析到宿主机 `/data`，升级前应检查原 Agent 的 `/workspace` 挂载来源并单独备份实际项目文件。
2. 保持原有项目名和数据库密码。控制面继续在 `/data` 使用同名数据卷，并通过 Docker 查询卷的宿主机挂载点，仅把相应工作区子目录绑定给 Agent。旧版宿主机 `/data` 的文件不会自动合并。目录归属不明时按[账户工作区迁移说明](../../docs/architecture/account-workspaces.md)核实后恢复。
3. 升级前核对 `.env`，使用 `ROUNDPEN_BACKEND=docker`。若 `ROUNDPEN_AGENT_IMAGE` 或 `ROUNDPEN_DEFAULT_IMAGE` 指向本地磁盘文件或旧版 `0.1.0` 镜像，移除覆盖项或换成含 socat 的 OCI 镜像。检查持久化的预览与回连地址，执行 `docker compose up -d --build`，再重建已有 Agent 并检查项目文件。
4. 如需浏览器能力，请[重新配置 CDP 连接](../../docs/architecture/browser.md)，核对管理员设置中保存的端点和令牌。原有浏览器的页面和登录状态不会迁移。

常规停机使用 `docker compose down`，保留数据卷。

## 开发与验收

- 本地开发可运行 `make setup && make dev`。脚本会构建本地 `roundpen-code-agent:local`。独立运行原生二进制前可用 `make code-agent-image` 构建此镜像。受限网络需要控制面与 Docker 引擎可共享 Unix 套接字，桌面系统推荐使用 Compose。
- 在安装了 Go 及本地 Docker Compose 的主机上运行 `make test-e2e`。它使用临时项目、独立数据库、模拟模型和 HTTPS Git 服务，检查首次登录、工具审批、受控克隆与编译、禁网策略及重建后文件持久性。测试不读取项目 `.env`，无需真实模型密钥。结束时仅回收测试项目资源。
