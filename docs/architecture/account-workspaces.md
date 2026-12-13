# 账户工作区与环境实例

用户的 Agent 槽位由 PostgreSQL 中 `user_environments(user_id, slot)` 唯一标识。每次新建容器使用独立的实例 UUID，删除实例后旧主键仍然保留。工作区由 `users.workspace_id` 标识，位于数据根目录下的 `sandboxes/<workspace_id>/workspace/`。同一账户的多个 Agent 会话共享文件，互相不信任的项目应使用不同账户。

- 每个 roundpend 进程按用户和槽位串行执行首次创建、恢复和映射更新。单机模式请只运行一个 roundpend 进程。
- 插入记录失败时只回滚本次自动分配的临时目录。删除、重试、替换实例都保留账户数据。
- 删除账户会把尚存的实例转给仅管理员可见的归档属主，保留磁盘数据。同名新账户获得新的工作区。管理员应另行停止旧实例并按需备份、回收数据。
- 本地文件 API 通过 `os.Root` 在工作区目录内读写。工作区内可使用指向本目录树的相对软链接。数据根目录下的账户目录、工作区和 home 必须是真实目录。请勿在工作区挂载敏感目录或设备，文件路径校验无法隔离挂载点。

## 升级与恢复

升级前停止写入，同时备份数据库和工作区卷。首次迁移按沙箱记录中的属主和工作区 ID 继承旧目录，包括软删除的历史记录。只有当前账户创建后生成的记录可作为继承依据。没有匹配记录的账户获得新 UUID，旧目录原样保留。后续启动沿用已有绑定。若只有早期版本的 `workspaces/<workspace_id>` 目录，本地文件系统继续使用该路径。

若升级前已注销账户，迁移会把没有对应账户或属于旧注册记录的活动 Agent 实例归档，阻止同名用户自动接管。如果同一工作区的记录跨越注销和重新注册两次身份，迁移会停止并要求核实归属。

以下查询可在升级前盘点旧目录与账户的对应关系。遇到一个目录有多个历史属主，或一个账户有多个候选目录，迁移会停止，等待管理员核实。

```sql
SELECT workspace_id, owner, min(created_at), count(*)
FROM sandboxes
WHERE workspace_id ~ '^user-[a-z0-9-]{1,40}$' AND workspace_id <> id
GROUP BY workspace_id, owner
ORDER BY workspace_id, owner;
```

对有争议的旧目录，先保留离线备份，核实归属后分离数据并修正历史记录，再恢复服务。若磁盘上只有文件而缺失历史记录，先查询 `users.workspace_id` 确定新路径，停机后将确认归属的项目文件复制到新工作区。不要复制旧版的 `.roundpen/git` 和 `.roundpen/env` 凭证文件。不要按清洗后的用户名自动合并目录，大小写、标点和截断可能导致同名。

升级验收可在专用测试库配置 `ROUNDPEN_TEST_DATABASE_URL`，然后运行以下命令。

```sh
go test -p 1 -count=1 -run 'TestAccountWorkspace|TestPersistentWorkspace|TestEnsure' ./internal/storage ./internal/sandbox ./internal/userenv
```
