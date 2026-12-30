# Tapit 架构

Tapit 在手机和桌面 Agent 之间同步已有会话。电脑是配对授权和会话操作的入口，宿主保存原始会话，中继只转发数据。

```text
Phone  ──→  tapit-server  ←──  tapit daemon  ──┬── Codex App Server
  └────── paired LAN connection ────↑          │
                                              ├── Claude Code Mod
                                              └── Antigravity Link
```

箭头表示发起连接的一方。手机和电脑之间的会话数据可以双向传输。

## 中继与电脑后台服务

初次配对和跨网连接时，手机和电脑分别主动连接同一个中继。远程部署使用 WSS，本机使用数字回环地址。Android 在 USB 测试时用端口转发访问电脑上的中继。会话数据始终通过配对两端建立的 TLS 连接传输。

- [中继](../internal/server/)在内存中匹配两端。进程重启后客户端依靠原配对重连。每个通道必须落在同一实例。可选的[电脑公钥准入](relay-admission.md)由服务器检查，[手机配对](pairing.md)由电脑核验一次性邀请。
- [局域网直连](pairing.md#局域网直连)沿用同一组设备公钥、协议和撤销检查。手机仅在建立连接时选择路径，电脑同时保留中继入口。已提交的写操作不会切到另一条连接重发。
- [Daemon](../internal/daemon/)逐台维护设备连接，负责授权校验、[协议协商](../protocol/README.md)和请求派发。`daemon.listen` 是本机健康检查地址。`daemon.relay` 是新设备的默认出站地址。
- macOS 登录服务 `dev.tapit.daemon` 管理手机连接及 Agent 适配器。`dev.tapit.codex` 只登记 `CODEX_CLI_PATH`，让用户从 Dock 打开原应用时能共享 Codex 服务。Desktop 启动并管理应用自带的 App Server。退出 Desktop 会让手机上的 Codex 离线，其他 Agent 和 Daemon 可继续运行。
- [推送网关](push-gateway.md)可在中继进程中单独启用。[桌面通知](push-delivery.md)只传事件类型与随机路由标识。推送平台还需要收件设备令牌。

## 接入层

[Agent 适配器](../internal/agents/)负责发现、安装、卸载和打开连接。运行时提供会话目录、历史、增量读取和可选操作。手机按连接和当前会话实际提供的能力显示入口。

| 接入点 | 宿主接口 | 使用前提 |
| --- | --- | --- |
| [Codex](../internal/agents/codex/appserver/README.md) | 本机共享 App Server | 托管接入需保持 Desktop 运行，外部 `--socket` 由用户自行维护 |
| [Claude Code](../internal/agents/cc/mod/README.md) | Desktop Mod 和原生工具回调 | 已核实的本地项目与可用会话 |
| [Antigravity](../internal/agents/agy/plugin/README.md) | Link、桌面索引与原生钩子 | 桌面应用运行并加载插件 |

[手机 App](../mobile/app/README.md)通过[原生模块](../mobile/app/modules/tapit-core/)调用[Go 通信层](../mobile/app/native/)。设备页从当前连接的快照读取[剩余额度](installation.md#查看剩余额度)。引导消息携带指定轮次，上传引用由电脑端在提交前核对。回复文件经适配器复核，再按需读取。详见[会话内容和附件](reply-content.md)。

[请求路由](../internal/daemon/agent.go)统一检查目标、已协商能力和设备授权。[只读查询](../internal/daemon/agent_views.go)、[会话管理](../internal/daemon/agent_sessions.go)、[消息与命令](../internal/daemon/agent_commands.go)和[能力快照](../internal/daemon/agent_snapshot.go)分别处理。

## 配置及存储

配置文件和 SQLite 保存在电脑上。目录优先级为 `--home`、`TAPIT_HOME`、`~/.tapit`。SQLite 相对路径以配置文件所在目录为基准。以下是默认配置。

```yaml
storage:
  driver: sqlite
  sqlite:
    path: tapit.db
daemon:
  listen: 127.0.0.1:7789
  relay: 127.0.0.1:7788
```

- [Repository 接口](../internal/storage/repository/repository.go)对业务层隐藏 SQL 方言。`WithinTx` 回调只使用传入的仓储，在一次事务内写入设备和连接。回调报错时回滚。
- [SQLite 迁移](../internal/storage/sqlite/migrations/00001_initial.sql)由 Goose 嵌入二进制。文件库使用 WAL、外键及忙等待。数据库带应用标识，拒绝迁移已有其他表的无标识数据库。新配置和数据库在 Unix 上以 0600 创建。
- 本地库保存设备、配对通道、指令去重记录和可选的[推送订阅及临时路由](../internal/storage/sqlite/migrations/00002_push.sql)。每台手机使用配对时确定的中继地址。配置中的默认值仅影响新邀请。
- 会话正文、事件和原生审批由对应宿主管理。手机点击通知后通过原来的加密连接拉取当前状态。
- [PostgreSQL](../internal/storage/postgres/database.go) 预留 `driver: postgres` 和 `storage.postgres.dsn`。选择后返回 `ErrDriverUnavailable`，不会解析 DSN、联网或回退。

## 审批恢复

1. 重连时先核对 Agent 当前实例和真实调用是否仍在等待。单独一行 `pending` 不足以恢复按钮。
2. 原等待入口仍然存活时，继续处理原请求。原实例已退出时，将对应待办标记为失效。
3. 确认上轮结束且没有执行才开放继续。如果结果未知，等待用户检查原会话，避免自动重试。
4. 新一轮的实际操作需要新审批。接入层重新核对会话、实例、轮次、调用和请求 ID。收到决定后还需等待宿主确认执行结果。

[命令记录表](../internal/storage/sqlite/migrations/00001_initial.sql)按设备 ID 和请求 ID 防止重复投递。先记录再投递，故障后有可能只留下请求记录。结果未知时应重新同步，不能直接重复执行。
