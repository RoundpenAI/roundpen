# 接入浏览器服务

浏览器是可选能力。Roundpen 的控制面 `roundpend` 通过 Chrome DevTools Protocol（CDP）直接连接浏览器。可在自己的 Docker 环境部署 Browserless，也可使用远程浏览器服务。默认 Compose 不包含浏览器，未配置时仍可使用 Docker Agent 和工作区。

## 接入远程服务

向服务商获取**浏览器级 CDP WebSocket 端点**，确认它支持创建独立浏览器上下文。在项目的本地 `.env` 中设置以下变量，把示例域名和路径换成供应商提供的地址。

```dotenv
ROUNDPEN_CDP_PROVIDER=remote
ROUNDPEN_CDP_ENDPOINT=wss://browser.example.com/
```

如服务使用 `token` 鉴权，通过部署环境或本地 `.env` 单独设置 `ROUNDPEN_CDP_TOKEN`。控制面会将它作为查询参数 `token` 发送。不要把凭证写入仓库、截图或访问日志。跨主机连接请使用 `wss://`。

| `ROUNDPEN_CDP_PROVIDER` | 行为 |
|---|---|
| `auto`（默认） | 设置端点后使用 `remote`，留空时显示未配置，不会自动打开本机浏览器 |
| `remote`、`cloud` | 连接指定的 `ws://` 或 `wss://` 端点，可指向自托管 Browserless |
| `host` | 清空端点并显式选择 `host` 启动本机 Chrome，仅用于本地开发调试 |

使用远程服务时，可以直接填写 WebSocket 端点。若已有浏览器提供 HTTP(S) 发现接口，控制面也可通过其 `/json/version` 获取调试地址。

使用 Compose 时运行 `docker compose up -d` 应用配置。已有部署请在管理设置中核对实际生效的提供方、端点和令牌，数据库中保存的设置会优先于环境变量。

## 自托管 Docker Browserless

将 [compose.browser.yaml](../../compose.browser.yaml) 与默认 [compose.yaml](../../compose.yaml) 合并使用。单独的浏览器网络只连接控制面和 Browserless，浏览器端口不发布到宿主机。两个服务使用同一份令牌。

在本地 `.env` 中为 `ROUNDPEN_CDP_TOKEN` 设置独立的随机值，可用 `openssl rand -hex 32` 生成。之后在仓库根目录执行以下命令，后续管理该部署时也要带上两个文件。

```bash
docker compose -f compose.yaml -f compose.browser.yaml config --quiet
docker compose -f compose.yaml -f compose.browser.yaml up -d --build
docker compose -f compose.yaml -f compose.browser.yaml ps
```

示例允许单次浏览器连接持续十分钟。请按审批和人工操作耗时调整 `TIMEOUT`（毫秒）。生产部署请固定验证过的镜像版本，参考 [Browserless 自托管说明](https://docs.browserless.io/enterprise/open-source)。Browserless 有独立的许可条款，商业部署或向客户提供服务前请核对[官方许可](https://github.com/browserless/browserless#-licensing)。

## 已有部署升级

- 将 Agent 后端设为 `ROUNDPEN_BACKEND=docker`，确认 `ROUNDPEN_AGENT_IMAGE` 使用 OCI 镜像。停用原服务前，先通过原环境备份仍需保留的浏览器数据和工作区。
- 已初始化的实例请在**设置 → 浏览器**里填写地址和令牌。使用上面的组合部署时，地址为 `ws://browserless:3000/`，令牌与服务的 `TOKEN` 一致。保存后立即生效，变更服务配置会关闭现有浏览器连接。
- 原来的 `docker` 浏览器提供方会按 `auto` 处理。旧磁盘文件、实例、模板和环境映射会保留，控制面不会启动它们，也不会迁移浏览器的登录状态。旧 Agent 如占用现有名称，请先备份数据并通过原版本解除绑定。
- 环境列表中的 `browser` 只返回配置状态和提供方。旧版启动和桌面连接接口已移除。使用 `GET /v1/browser` 查询状态，或通过 `/v1/browser/mcp` 调用浏览器工具。默认 REST 和 MCP 会话按账号隔离，助手浏览器按对话隔离。

## 验证与接管

1. 为助手开启浏览器能力，确保网络策略允许目标网站。请助手打开允许的页面并截图，按提示确认操作。
2. 在聊天的浏览器面板查看截图。需要手动操作时选择接管，点击或输入后交还助手。相关接口见 [ACP 会话 API](acp-agent-ui.md#api)。
3. 新对话使用独立的浏览器上下文。服务超时、断线或重启后，页面、登录状态和页面引用都可能丢失。聊天记录和工作区恢复不保证浏览器状态恢复。

## 网络权限

- `none` 禁止浏览器工具。使用 `all` 时，浏览器可访问其部署环境允许的网络。
- `dev_sites` 只允许平台开发站列表及助手白名单中的 HTTP(S) 主机，禁止助手直接执行任意 JavaScript。控制面检查主页面、重定向和子资源，在受限页面停用缓存并绕过 Service Worker。人工接管时限制继续生效。服务不支持受限上下文时调用会失败。
- 域名规则无法覆盖浏览器的全部网络流量，也不验证每个域名解析后的目标 IP。专用 Docker 网络仍允许出站访问。请在部署环境额外限制内网、元数据服务等敏感目标的访问。修改策略不会主动断开所有后台连接，需要立即撤销时请在服务端终止浏览器会话。

本机安装 Chromium 或设置 `CHROME_PATH` 后，可运行 `go test -race -count=1 -run TestRestrictedChromeRequests ./internal/browser` 验证受限页面的跳转、子资源及会话隔离。
