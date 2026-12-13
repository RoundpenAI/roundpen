# QEMU Browser 固定环境

Browser 槽位是一台独立 QEMU VM（与 Cloud Agent 不同机）。

## 运行时

| 路径 | 说明 |
|------|------|
| 磁盘 | Template `browser-desktop` → `artifact_ref`（默认 `images/browser-qemu/out/browser.qcow2`） |
| 引导 | 同目录 `vmlinuz` + `initrd.img` + `boot.json`；QEMU `-kernel`/`-initrd`（不是 GRUB/BIOS 盘） |
| 后端 | `internal/backend/qemu`；经 `internal/backend/multi` 按 `slot=browser` 路由 |
| CDP | Chrome `127.0.0.1:9333` → guest socat `:9222` ← user-mode `hostfwd` → Hub Dial |
| 桌面 | QEMU `-vga virtio` + `-vnc unix:{data_root}/qemu/{id}/vnc.sock` → `GET /v1/me/environments/browser/desktop` → WS 代理 |

**不要**在 Guest 内安装 noVNC / websockify / x11vnc。

Guest 启动链：内核 → systemd `graphical.target` → LightDM 自动登录 `roundpen` → XFCE → Chrome CDP。

## 构建默认镜像

```bash
make browser-image
# 或 ./images/browser-qemu/build.sh
```

需要 Docker。打包 qcow2 优先用宿主机 `virt-make-fs` / `guestfish`，否则走 privileged Docker loop+mkfs。

配方：Ubuntu 24.04 + systemd + virtio 内核 + XFCE + LightDM + Chrome（CDP `0.0.0.0:9222`）。详见 `images/browser-qemu/README.md`。

未构建镜像时 `EnsureBrowser` 会报明确错误（缺盘 / 占位盘 / 缺 kernel sidecar），而不会拉起一台黑屏 VM。

## 配置

| 变量 | 含义 |
|------|------|
| `ROUNDPEN_QEMU_ENABLED` | 默认 `true`；找不到 qemu 二进制时自动降级告警 |
| `ROUNDPEN_QEMU_BIN` | 默认 `qemu-system-x86_64` |
| `ROUNDPEN_BROWSER_IMAGE` | 默认 qcow2 路径（种子模板 artifact） |
| `ROUNDPEN_DEFAULT_BROWSER_TEMPLATE` | 默认 `browser-desktop` |
| `ROUNDPEN_CDP_PROVIDER` | `auto` 时优先 Dial Browser env（不再默认 host Chrome） |

宿主机还需要 `qemu-img`。有 `/dev/kvm` 时用 KVM，否则 TCG（桌面会很慢）。

## API

- `GET /v1/me/environments` — 槽位状态
- `POST /v1/me/environments/browser/ensure` — 启动/恢复 Browser VM
- `GET /v1/me/environments/browser/desktop` — 签发桌面 WebSocket URL
- `GET /v1/me/environments/browser/desktop/ws?token=` — RFB↔WS 代理

## 系统助手的浏览器网络权限

系统助手每次调用浏览器工具时都要有浏览器能力，网络级别为 `none` 时拒绝调用。`all` 使用常规浏览器页。`dev_sites` 仅允许平台开发站列表及助手白名单中的 HTTP(S) 主机，并禁止助手直接执行任意 JavaScript。

受限工具使用独立的 Chrome 浏览器上下文，助手、聊天会话或白名单切换时，在下一次获准调用时销毁旧的受限页。此时需重新导航，登录状态和页面引用也会重置。人工接管当前受限页时，原有网络限制继续生效。CDP 代理使用建立连接时的认证身份拨入对应的 Browser 槽位。

浏览器在操作前后检查当前主页面，使用 CDP Fetch 检查目标页的请求、重定向和子资源，停用缓存并绕过 Service Worker。上下文代理规则还覆盖弹窗等其他目标的网络请求。若提供方无法创建受限上下文，调用会失败。

这套规则按域名控制助手工具可访问的网页，不覆盖虚拟机内的所有网络流量，也不验证 DNS 解析后每个目标 IP。修改策略不会主动断开已建立的后台连接。需要立即撤销时，请停止 Browser 环境。隔离内网、元数据服务或其他敏感目标时，还应在部署环境实施独立的网络出口限制。

本机安装 Chromium 或设置 `CHROME_PATH` 后，可执行 `go test -race -count=1 -run TestRestrictedChromeRequests ./internal/browser` 验证跳转、页面资源及会话隔离。

## 二期

Agent 槽位已固定为 Docker，不再走 QEMU；旧的 Agent-on-QEMU 方案见 `docs/architecture/qemu-agent.md`（历史 / 已降级）。qemu Backend 保持通用：qcow2 + kernel sidecar，供 Browser / Desktop / Mobile 槽位使用。
