# Git 个人令牌

在设置页的 **Git 个人令牌** 中为每个 Git 主机保存一条个人访问令牌（PAT）。请只给令牌必要的仓库和权限。助手可以读取令牌授权范围内、网络策略允许的仓库。只需克隆和拉取时，建议使用只读令牌。

| 字段 | 说明 |
|------|------|
| Provider | `gitea`、`github`、`gitlab` 或 `generic` |
| Host | 如 `github.com` 或 `git.example.org:8443`，上游须支持 HTTPS |
| Username | Gitea 建议填账号名。GitHub 默认 `x-access-token`，GitLab 默认 `oauth2`，其他默认 `git` |
| Token | PAT，读取设置时会脱敏。更改主机时必须重新输入 |

管理接口为 `GET/PUT /v1/me/git-credentials` 和 `DELETE /v1/me/git-credentials/{id}`。

## 使用范围

在账号的 Agent 工作区里，按常规方式执行 `git clone https://github.com/owner/repo.git` 或 `git clone git@github.com:owner/repo.git`。Git 会将匹配的 HTTPS、`git@host:` 和 `ssh://git@host/` 地址转给控制面，由控制面通过 HTTPS 访问目标 Git 服务器。Git 保存的 origin 仍为原始地址。

- 助手和普通命令执行只获准调用 `git-upload-pack`，可 clone、fetch 和 pull。要 push，请打开本人 Agent 的交互终端，并确认 PAT 具有相应写权限。
- 助手网络策略为 `none` 时不签发授权。`dev_sites` 通过隔离环境中的 HTTP 代理访问 `roundpen-git.invalid`，并按 Git 上游真实主机检查允许列表。`all` 仍受只读限制。
- 控制面给单次命令或终端会话签发随机授权，最长有效 10 分钟。命令结束、终端断开或控制面重启后即失效。终端授权过期后可重新连接。删除令牌从下一次 Git HTTP 请求起生效。
- 工作区内执行的程序可以使用当前命令的临时授权。请勿分享环境变量、调试日志或 HTTP 请求头。平台不会把 PAT 写入工作区、镜像、Git 配置或命令环境，也不会把它交给 `gh`、`tea`、`glab` 等工具。
- 代理只支持 Git Smart HTTP。不支持 SSH 密钥、重定向、Git LFS 或其他 API 调用。

## 部署和升级

控制面使用 PostgreSQL 中该账号保存的 PAT 访问上游。请限制数据库及备份访问权限。容器必须能通过 `ROUNDPEN_LLMGW_PUBLIC_URL` 访问签发授权的同一个控制面实例的 `/_git/` 路由。远程 Docker 部署请使用 HTTPS。反向代理需转发 Git 请求和 `X-Roundpen-Git` 请求头，并避免记录该头。

默认仅可连接公网地址。内网 Git 服务需由管理员在控制面设置 `ROUNDPEN_GIT_PRIVATE_HOSTS`，例如 `git.example.org,code.example.org:8443`。列表按主机名和 HTTPS 端口精确匹配，未填端口时使用 443。上游证书必须受控制面信任。网络受限的助手还需要相应主机的网络权限。

升级前请先停止旧版本实例。控制面首次升级启动时按数据库中的旧账号工作区记录，一次性清除保留路径 `.roundpen/git/credentials`、`.roundpen/git/config`、`.roundpen/git/env` 和 `.roundpen/env`。清理失败时启动会中止，请检查报错目录的权限和符号链接。历史备份、脱离数据库管理的目录、旧虚拟机磁盘和此前导出的副本需另行检查。请撤销或轮换旧版本曾写入工作区的令牌及 API 密钥。
