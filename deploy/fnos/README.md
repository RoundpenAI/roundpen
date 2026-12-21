# Roundpen on 飞牛 fnOS

应用中心展示名是 **AI助手 · 盯盘与办公**（`display_name`）；包名 / 数据目录仍是 `roundpen`，升级路径不变。

把 Roundpen 打成 fnOS 应用（`.fpk`）：宿主机跑 `roundpend`，包里带 [pg0](https://github.com/vectorize-io/pg0) 起本地 Postgres（含 pgvector）。Agent / Browser 用宿主 Docker（挂 `/var/run/docker.sock`）。安装与启动时会在后台预拉 `ROUNDPEN_BROWSER_IMAGE` / `ROUNDPEN_AGENT_IMAGE`（默认 browserless/chrome 与 code-agent），避免装完立刻 `browser_navigate` 时才开始下多 GB 镜像；进度见 `var/warm-images.log`。

## 安装

- 应用中心 → 手动安装 → 选 `.fpk`
- 或：`appcenter-cli install-fpk roundpen-<version>-fnos-x86.fpk`

桌面入口走飞牛统一网关（SSO）：飞牛用户映射为 `fnos-<uid>`，飞牛管理员映射为 Roundpen 管理员；应用内不提供「修改密码」（跟飞牛账号走）。

控制台直连（`:9527` / API）账号为 **admin**；首次启动（或从旧版固定密码升级）会生成随机密码，只写入 `var/data/bootstrap-admin-credentials.txt`（0600），不会出现在应用商店说明或登录页。桌面入口仍用飞牛账号 SSO。飞牛包默认只在本机回环和局域网地址上监听 9527，不监听公网 IPv4 / 公网 IPv6。局域网直连仍可用 `http://NAS局域网地址:9527`。

### 模型

**Roundpen 免费体验** 由同一设备的所有用户终身共享 100 轮，不按天重置。每向助手发送一条消息计 1 轮，同轮调用工具不额外计次。OpenCode 免费使用独立额度。在 **系统管理 → 模型服务** 接入 OpenAI 或 Anthropic 兼容服务，可供用户在 **个人设置 → 模型与工具偏好** 选择。详见 [FREE 安装身份](../../docs/free-llm-token.md)。

### 工作区和开发环境

默认工作区保存在应用私有数据目录。绑定飞牛个人文件夹的账号沿用所选目录。请为工具链缓存预留足够空间，备份时优先保留源文件和配置。

| 子目录 | 内容 |
| --- | --- |
| `workspace/` | 代码、产物 |
| `home/` | 助手 home，含 `.roundpen/skills` 和 `.roundpen/dev` 工具缓存 |

在 Run 中点击 **Git** 选择仓库，然后打开 **开发环境** 准备工具。飞牛默认 `ROUNDPEN_DEV_MIRROR=cn`，可在 `var/roundpend.env` 改成 `official` 或 `offline` 并重启应用。详见[开发环境和下载源](../../docs/development-environments.md)。

### 数据目录（`var/`）

| 路径 | 内容 |
| --- | --- |
| `var/data` | `ROUNDPEN_DATA_ROOT`：密钥、沙箱、工作区 |
| `var/roundpend.env` | 运行环境（含 `DATABASE_URL`） |
| `var/roundpend.log` / `var/roundpend.pid` | 日志与 pid |
| `var/.pg0` | pg0 数据（默认 `127.0.0.1:15432`） |
| `var/pg0-install.log` | pg0 安装日志 |

卸载不删这些；清干净需手删 `var/`，必要时再 `pg0 stop/destroy --name roundpen`。

已有 Postgres 时，把 `var/roundpend.env` 里的 `DATABASE_URL` 改成外置库（需 `pgcrypto` / `vector`）并重启即可；非 localhost 的 DSN 不会再起本地 pg0。

### 常见配置

- **预览链接打不开**：在 `var/roundpend.env` 把 `ROUNDPEN_PREVIEW_PUBLIC_URL` 改成 NAS 地址后重启，默认是 `http://127.0.0.1:9527`。
- **Agent 镜像拉不动**：默认 `ghcr.io/roundpenai/code-agent:0.1.0`，在 `var/roundpend.env` 中设置 `ROUNDPEN_AGENT_IMAGE` 并重启，新容器使用该镜像。
- **Browser 镜像拉不动**：默认 `ghcr.io/browserless/chrome:v2.56.7`，可在 `var/roundpend.env` 设 `ROUNDPEN_BROWSER_IMAGE`（例如内网镜像或 offline `docker load` 后的本地 tag）。离线包太大，`.fpk` 不内嵌 OCI 层。
- **国内访问 ghcr.io 失败/很慢**：Docker 的 `registry-mirrors` **不会**加速 ghcr。Roundpen 会按序试 `ghcr.1ms.run` → `ghcr.nju.edu.cn` → DaoCloud；若官方能通但很慢，约 15s 后会与第一个镜像源并行竞速。可用 `ROUNDPEN_IMAGE_MIRRORS` / `ROUNDPEN_IMAGE_MIRROR_RACE_DELAY` 调整（`none` / `0` 分别关闭内置源与竞速）。
- **Docker 权限**：包用户 `roundpen` 加入 `docker` 组（`config/privilege` → `join-groups`）；组名不同就按设备改。
- **运行身份**：`run-as=package`（非 root）。生命周期脚本与 `roundpend` 都以 `roundpen` 运行，满足应用商店「禁止 root 权限应用」要求。

### 升级与 `secret.key` 权限

若从早期 **Docker 版 / root 生命周期 fpk** 升上来，以前可能把 `var/data/secret.key` 写成 `root:root` 且 `0600`。包用户读不了，升级/启动会失败并提示手修。在 NAS 上执行：

```bash
sudo chown -R roundpen:roundpen /vol1/@appdata/roundpen
sudo chmod 0600 /vol1/@appdata/roundpen/data/secret.key
```

（路径以实际 `TRIM_PKGVAR` 为准。）

## 构建 `.fpk`

需要飞牛 `fnpack` 1.2.3、本机 `go` 与 `npm`：

```bash
curl -fsSLo /usr/local/bin/fnpack https://static2.fnnas.com/fnpack/fnpack-1.2.3-linux-amd64
echo "54b97fa7b70968c4d05c79840f5daeff508957d0bb2062fdb0376d00d9615c93  /usr/local/bin/fnpack" | sha256sum -c -
chmod +x /usr/local/bin/fnpack

make fpk                     # x86 + arm64
PLATFORM=x86 make fpk        # 只打一种架构
PLATFORM=arm make fpk
```

产物：`dist/fnos/roundpen-<version>-fnos-<platform>.fpk`（附 `.sha256`）。构建机从 GitHub Releases 拉 pin 过的 pg0，缓存在 `~/.cache/roundpen/pg0/`；安装时无需再次下载 pg0。打 `v*` tag 时 [.github/workflows/fnos-fpk.yml](../../.github/workflows/fnos-fpk.yml) 也会出两种架构。

可用 `NPM_REGISTRY` / `GOPROXY` / `PG0_VERSION` / `PG0_CACHE` 覆盖源与缓存。

### 打包注意

- 统一网关：`app/ui/config` 的 `gatewayPrefix: "/app/roundpen"` + `gatewaySocket: "app.sock"`；`manifest.os_min_version=1.1.3100`（统一网关最低系统版本）；`manifest.service_port`（默认 9527）留给本机/局域网直连，网关项里的 `protocol`/`port` 会被忽略。
- 直连端口：`ROUNDPEN_HTTP_ADDR=local:9527`，只绑定回环、RFC1918 局域网和 Docker 网桥地址。
- 通配预览域：设 `ROUNDPEN_PREVIEW_DOMAIN`（如 `rp.mk`），反代保留 Host、带 `X-Forwarded-Proto`，网段写进 `ROUNDPEN_TRUSTED_PROXIES`。
- 图标：改 `web/public/favicon.svg` 后跑 `node deploy/fnos/scripts/gen-icons.mjs`。
