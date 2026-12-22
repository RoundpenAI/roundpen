# Roundpen

[English](README.md) · [飞牛安装](deploy/fnos/README.md) · [Docker Compose](deploy/compose/README.md) · [下载发行包](https://github.com/RoundpenAI/roundpen/releases)

Roundpen 是运行在 NAS 或自有服务器上的 AI 工作台。你可以在浏览器里把一个 Git 仓库交给助手，说明目标，等它改完再检查文件差异、执行的命令和测试结果。需要定期做的事，可以交给常驻任务。

> 例如，选中一个 Go 后端和 Node.js 前端共存的仓库，只为 `web/` 准备环境，然后发起任务
>
> “修复登录页在手机上横向溢出的问题。只改前端，补一条窄屏回归测试，告诉我怎样复现和验证。”

## 第一次使用

### 飞牛 fnOS

从[发行页](https://github.com/RoundpenAI/roundpen/releases)下载适合设备的 `fnos-x86.fpk` 或 `fnos-arm.fpk`，在应用中心手动安装 **AI助手 · 盯盘与办公**。从飞牛桌面打开即可使用当前账号，飞牛管理员可以管理全局服务。代码执行和托管浏览器需要 Docker，首次拉取镜像可能需要几分钟。

通过 `http://NAS局域网地址:9527` 直连时，使用独立的 `admin` 账号。飞牛包默认不在公网地址上监听 9527。首次生成的密码保存在应用数据目录 `var/data/bootstrap-admin-credentials.txt`。详见[飞牛部署与升级](deploy/fnos/README.md)。

### Docker Compose

需要 Docker 和 Compose。在全新检出的仓库根目录运行以下命令。如果已有 `.env`，请保留现有配置，确认已设置 `POSTGRES_PASSWORD`。

```bash
cp .env.compose.example .env
echo "POSTGRES_PASSWORD=$(openssl rand -hex 24)" >> .env
docker compose up -d --build
docker compose exec roundpend cat /data/bootstrap-admin-credentials.txt
```

等待服务启动后，打开 [http://127.0.0.1:9527](http://127.0.0.1:9527)，使用 `admin` 和凭据文件中的初始密码登录。Compose 会构建并嵌入控制台，同时启动 PostgreSQL。控制服务通过宿主机 Docker 套接字创建开发和浏览器容器，请只向可信用户开放管理权限。

## 继续原来的任务

在普通助手的会话里打开历史 Run，输入补充要求，点击 **继续 Run #2**（编号随任务变化）。你会在同一页看到原来的问答和新回复。要另开任务，返回 Runs 并选择 **开始 Run**。Git 交付和 OpenCode 会单独记录新的 Run。

看到 **待审批** 时，点它查看具体操作，再选择 **允许一次** 或 **拒绝**。文字回复「继续」不会批准命令。已经取消的审批无法补批，可以在原 Run 里请助手继续，需要权限时会收到新请求。

点列表或详情中的 **审批已取消**、**提问已取消** 或 **部分命令失败**，可以直接查看对应的执行记录。普通助手的输入框留空时，点 **继续执行** 就能在原 Run 里发送“继续”。如果一轮有多处异常，状态显示最后一处，其他记录仍可展开查看。

## 从选仓库到检查改动

1. **选助手。** 创建或选择已开启代码能力的助手，在 Run 输入框写下目标和验收条件。
2. **选仓库。** 点击 **Git**，搜索工作区已有仓库，或从已连接的 GitHub、GitLab、Gitea 选择远程仓库。已有副本可以直接复用。首次连接可从列表进入 **个人设置 → 连接应用**，返回后保留草稿。
3. **准备工具。** 打开 **开发环境** 查看各目录的版本要求、依据文件和可用空间。勾选需要的目录，点击 **准备所选环境**。精简镜像首次使用会提示下载检测工具。读代码、做评审时可跳过。
4. **运行和复核。** 点击 **开始 Run**。结束后查看回答、命令结果和 Git 差异。差异包含本次产生且未被忽略的新文件，运行时请避免并发修改同一仓库。确认后可在本地分支提交并准备 PR 文案，推送与发布由你决定。

### 选择 OpenCode 免费或订阅

**无需密钥**。进入 **系统管理 → 模型服务 → 添加模型服务 → OpenCode 免费**，点击 **设为我的对话默认**。普通用户也可以在 **设置 → 模型与工具偏好 → 我的对话默认设置** 中选择免费模型、个人 Go 订阅或恢复默认助手。重新打开对话即可看到当前选择。免费模型通过 [OpenCode 官方客户端](https://opencode.ai/docs/console/api/inference/) 运行，额度用尽时停止，不切换到付费服务。该偏好只影响本账号的网页对话。

### 将 OpenCode 设为系统模型服务

管理员进入 **系统管理 → 模型服务 → 添加模型服务**，选择 **OpenCode**（按量计费）或 **OpenCode Go**（订阅），填写工作区 API Key，选择模型并保存。点击 **设为默认** 后，跟随系统设置的普通助手和系统助手会使用该服务。用户单独选择的服务优先。

使用同一服务的请求共享工作区用量。Go 开启 [Use balance](https://opencode.ai/docs/console/go/#usage-beyond-limits) 时，超额会消耗余额。系统服务与个人对话默认设置分开管理。

### 用 OpenCode 对话和执行任务

在网络权限为「开发站点」或更高的助手输入框选择 **OpenCode**。首次启动可能需要几分钟。任务、读取的文件和工具结果会发送给 OpenCode 及模型提供方，请勿提交敏感信息。关闭 Shell 的助手使用空的临时目录。启用 Shell 后可以用 **Git** 指定项目工作区。OpenCode 不执行终端命令。

- **OpenCode 免费** 无需密钥。Roundpen 从 CLI 的模型目录校验价格和可用性，免费模型不可用时停止。
- **OpenCode Go** 使用 [OpenCode Console](https://opencode.ai/console) 的个人 API Key。验证后，选择模型并查看 5 小时、周、月用量。密钥按用户加密保存，点击「断开」可删除。运行前额度已用尽时会停止。若要避免运行中超额扣款，请在 OpenCode 关闭 [Use balance](https://opencode.ai/docs/console/go/#usage-beyond-limits)。

临时选择仅使用一次，随后恢复个人对话默认设置。勾选 **连续对话** 后，当前页面会保留选择，每次最多带上同一会话、仓库和 OpenCode 选项下最近 12 轮连续问答（合计不超过 32 KiB）。普通助手历史、工具原始输出和思考过程不参与回放。重新运行仍使用原执行方式和 Go 模型，单独执行原请求。

- **浏览器与 NAS** 支持打开网页、读取页面、点击和输入，以及列出授权目录、查找和读取文本、创建文件夹、复制、移动和重命名。每次操作和工作区编辑都需你确认，助手原有的浏览器、网站和目录授权仍然生效。没有开放删除、执行网页脚本或批量文件操作。
- **定时任务与后台 Agent** 在 OpenCode 面板里分别选择执行方式并保存，默认沿用平台助手。设置适用于本账号后续执行的任务，包括已有计划。选择 Go 时先在上方选好模型。额度不足、模型不可用或断开 Go 绑定后，已选择该模型的任务会报错，可手动切回默认助手。
- **定时任务** 可以读取授权文件，浏览模式仅允许导航和读取指定站点，支持保存进度、请求确认和提交结果。**项目后台 Agent** 需要 Shell 权限，实现与测试角色可直接编辑项目目录，审查角色只读。需要执行终端命令的工作请保留默认助手。

### 按需准备开发环境

| 工具 | 常用判断依据 |
| --- | --- |
| Python | `.python-version`、`pyproject.toml`、`uv.lock`、`requirements.txt` |
| Node.js 及 npm、pnpm、Yarn | `.nvmrc`、`.node-version`、`package.json`、锁文件 |
| Go | `go.work`、`go.mod` 中的 `go` 和 `toolchain` |
| Rust | `rust-toolchain.toml`、`rust-toolchain`、`Cargo.toml`、`Cargo.lock` |

没有声明文件的 Git 项目可以手选语言。检查阶段只读取项目声明、探测已有工具。准备阶段安装工具链，并将 Python 虚拟环境放在仓库外。依赖安装命令会单独列出，项目脚本留给后续任务按授权执行。新建的开发容器按用户持久缓存，旧容器若只有临时缓存，界面会提示。

飞牛默认优先国内镜像，其他安装方式默认使用官方源。管理员可设置 `ROUNDPEN_DEV_MIRROR` 为 `cn`、`official` 或 `offline` 并重启服务。禁止联网时仅复用已有工具。容器镜像拉取由 `ROUNDPEN_IMAGE_MIRRORS` 单独控制。详见[镜像来源和适用范围](docs/development-environments.md)。

## 在项目中继续工作

带 Git 仓库的 Run 成功记录初始版本后，会按账号和本地仓库目录归入项目。同一个远端仓库的不同副本分别保留。在项目中选择「继续工作」，助手会沿用该目录和项目会话。项目页会使用已配置的模型整理最近五次已结束的 Run，模型不可用时展示最近结果。

普通 Run 可以保持独立，也可以从详情页关联已有项目或新建项目。解除关联会保留原始对话和改动。合并项目只汇总记录，目录和会话仍然独立，可以随时拆分。

## 日常使用与管理

从侧边栏进入[专业技能商店](docs/skill-store.md)，可免费查看样例和试做。活动策划包可直接使用，股票研究和投标自查支持按设备买断。未配置支付服务时不收款。

| 想做的事 | 入口 |
| --- | --- |
| 回看一次失败的运行，继续修复 | Runs 历史、任务详情和重试 |
| 把工作区文件加入任务 | 文件 → 加入会话草稿 |
| 每周汇总项目进度、跟进待办 | 助手的常驻任务、事项和项目 |
| 连接代码平台、办公应用或 MCP 服务 | 个人设置 → 连接应用 |
| 选择自己常用的模型和工具 | 个人设置 → 模型与工具偏好 |
| 配置 OpenAI 或 Anthropic 兼容服务、搜索、浏览器和代理 | 系统管理 → 对应服务 |

**Roundpen 免费体验** 由同一设备的所有用户终身共享 100 轮，不按天重置。每向助手发送一条消息计 1 轮，同轮调用工具不额外计次。OpenCode 免费使用独立额度。也可以在 **系统管理 → 模型服务** 接入自己的服务。工作区和运行记录由部署实例保存。使用外部模型、搜索、连接应用或下载源时，相关请求会发往对应服务。请按任务需要授予文件、终端和网络权限。

## 参与开发

```bash
make setup
make dev-check
make dev
```

开发控制台位于 [http://127.0.0.1:19000](http://127.0.0.1:19000)，API 监听 `19001`。使用 `make test` 运行 Go 测试，`make build` 构建包含 Web 控制台的 `roundpend`。

[配置示例](.env.example) · [代码结构](docs/architecture/project-layout.md) · [工作区](docs/workspace-layout.md) · [浏览器](docs/architecture/browser-env.md) · [权限与隔离](docs/security.md) · [登录](docs/auth.md) · [连接器](docs/connectors.md) · [技能](docs/skills.md)

按 [Apache License 2.0](LICENSE) 发布。
