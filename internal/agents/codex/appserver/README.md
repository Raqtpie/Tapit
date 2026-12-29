# Codex 共享 App Server

[官方 App Server 协议](https://learn.chatgpt.com/docs/app-server) · [实测版本的协议定义](https://github.com/openai/codex/tree/rust-v0.180.0-alpha.5/codex-rs/app-server-protocol/src/protocol/v2)

Tapit 与桌面应用通过同一个本机 App Server 操作会话，使用 Unix 套接字上的 WebSocket。Tapit 不读取 Codex 登录文件、浏览器、钥匙串或进程参数。桌面已通过私有管道启动时，需要先正常退出再打开，无法直接把该进程改接到新服务。

## macOS 使用方法

使用支持 cgo 的 macOS 版 `tapit`，本仓库可执行 `make build` 构建。没有指定目录时，默认接入 Codex Desktop 已有和随后新增的本地项目。已配对设备能查看历史、继续会话，Agent 可使用已有工具权限。若只希望授权个别项目，请在首次接入时使用下方带 `--project` 的命令。

```sh
tapit connect codex
```

- 首次接入前正常退出原应用。如果应用已经打开，在确认没有待处理工作后也可一次运行 `tapit connect codex --reopen`。该选项允许请求正常退出并重开。Tapit 无法判断私有服务里是否有未完成任务，默认保留该实例。
- 限定项目范围时，将下面的命令作为首次接入命令。项目与选项相同可重复执行。改变范围时先断开。`--native-create` 允许在明确匹配的已有项目中新建会话。
- 默认资料目录为 `~/.tapit`。也可始终指定相同的绝对 `--home`。首次自动初始化 Tapit 配置与存储。若对应的前台 Daemon 尚未启动，会自动安装独立的[设备登录服务](../../../../docs/architecture.md#中继与电脑后台服务)。手机仍需[配置中继与配对](../../../../docs/pairing.md)。已配对设备无需因正常重启再次配对。

```sh
tapit connect codex \
  --project "$HOME/personal/project-a" \
  --project "$HOME/personal/project-b" \
  --native-create
```

成功后可关闭终端。日常直接点原 Dock 图标。`tapit status` 中的 `ready` 表示服务已发布，桌面可能还在加载项目。退出应用后共享服务和设备连接仍常驻，手机此时仍能操作已授权会话。

## 版本维护

`tapit upgrade` 和 `tapit plugins upgrade codex` 替换托管副本后，会在当前图形登录会话中安排一次交接。发起升级的对话也要先结束。等待时 `tapit plugins list` 显示 `restart-pending`，重复升级同一构建可复用等待中的任务。无需保持终端打开。参见[升级说明](../../../../docs/installation.md)。

- 交接任务每隔 4 秒核对共享服务的全部已加载会话，包括手机授权范围外的会话。连续两次确认同一组会话都空闲、没有活动标记或后台终端，且支持队列查询的版本没有待发消息，才尝试交接。查询不含对话正文。一次性任务不会注册为新的登录项。
- 交接前再次核对登录、安装、构建、进程归属和实时套接字连接。桌面有近期键鼠操作时继续等。仅请求已确认连到该服务的原应用正常退出。退出后再次检查，如果有新工作则先恢复原连接，继续等待。拒绝退出时停止交接，不会强制退出。
- 只通知本机托管 Worker 正常结束，它负责停止自己的子进程。旧进程均退出后启动新副本，核对新进程、版本、构建和服务响应。原先开着的桌面会使用保存的共享地址和启动变量重开，核对实际连接后才记为 `completed`。桌面原本关闭时保持关闭。原窗口与标签页由桌面应用自行恢复。
- `codex-dock/upgrade.json` 是本机交接记录，仅包含本次任务、版本、构建、注册标识、进程、时间和结果等元数据。不记录会话 ID、正文或启动变量。

部分桌面版本会额外启动名为 `codex` 的辅助进程。Tapit 在报告共享状态时会核对这些进程的来源，并确认主窗口或其界面进程与托管的 App Server 通过同一 Unix 套接字通信。遇到来源不明的进程或无法核实连接时，仍保留 `private` 状态。此检查不读取命令行、环境变量或通信内容。`ready` 代表共享服务可用，升级还会单独检查活跃会话、待审批请求和后台终端。

## 代理和时区

首次接入时可重复使用 `--env KEY=VALUE`。未提供时不增加这些变量。请按需选择下列项目，示例端口需要替换为本机实际值。如果 Codex 已经打开，先保存工作并正常退出，或在任务完成后加 `--reopen`。

```sh
tapit connect codex \
  --env HTTP_PROXY=http://127.0.0.1:7890 \
  --env HTTPS_PROXY=http://127.0.0.1:7890 \
  --env ALL_PROXY=socks5://127.0.0.1:7891 \
  --env NO_PROXY=localhost,127.0.0.1,::1 \
  --env TZ=Asia/Shanghai
```

- 仅支持上面五个大写变量。每个键只写一次。代理接受 `http`、`https`、`socks5`、`socks5h` 地址，不接受账号、密码、路径、查询参数或片段。`NO_PROXY` 接受逗号分隔的主机、IP、CIDR 或 `*`。`TZ` 使用 UTC 或有效的 IANA 时区名。不会读取 shell 别名、展开变量或执行命令。请勿在命令行输入凭证。
- 仅保存到当前用户私有的 `codex-dock/plan.json`，权限 `0600`，值按明文保存。每次启动工作进程时重新检查。`--env` 设置仅传给 Tapit 启动的共享 App Server 和原版桌面，子进程可能继承。不会设置系统代理或将这些变量发布到图形登录环境。独立从 Dock 启动的窗口按 macOS 原有环境运行，仍连接带有这些设置的共享 App Server。若窗口也依赖额外参数，可保留原有启动别名。
- 同一项目和授权参数下，重连可省略全部 `--env`，也可按任意顺序传入相同设置。修改或移除变量需要先 `tapit disconnect codex`，再带上希望保留的项目、权限和变量重新接入。断开会删除启动计划。重新接入后手机可能需要从列表重选会话。
- 仅 macOS 托管的 Codex 支持此选项。`--socket`、`--all`、AGY 和 CC 不支持。当前没有 `--proxy` 或 `--arg`。这些设置作用于共享 App Server。内置浏览器或应用更新可能走自己的网络配置。

## 运行方式和回退

- 测试对象是 `/Applications/ChatGPT.app` 中捆绑的 Codex CLI。Tapit 保存本次 CLI 副本和计划到 `$TAPIT_HOME/codex-dock/`，注册当前用户的 `~/Library/LaunchAgents/dev.tapit.codex.plist`。macOS 可能提示新增后台项目。[Apple 的用户级后台任务说明](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html)介绍了登录时的加载方式。升级保留原有注册、项目、授权和启动变量。
- 工作进程启动 `app-server --listen unix://…`。Tapit 主动打开原应用时，使用进程局部环境把共享地址和用户选定的启动变量传给新实例。[Apple 启动环境说明](https://developer.apple.com/documentation/appkit/nsworkspace/openconfiguration/environment)
- **原 Dock 图标的兼容边界**　应用完全退出后，点击原图标会由系统发起另一次启动。为保留退出再打开与登录恢复，[macOS 宿主层](../host_darwin.go)在握手成功后仍用 `launchctl setenv` 发布一个 `CODEX_APP_SERVER_WS_URL`。该用户随后启动的其他 GUI 进程也可能继承此地址。已有冲突设置不会被覆盖，断开时仅移除仍指向本安装的地址。代理和时区不在此处发布。Tapit 保留原应用、签名、图标及 Codex 配置，不需要辅助功能。该地址变量、路径和部分实验协议依赖 Desktop 版本，升级后应复测。
- macOS 自动恢复窗口可能早于后台任务。Tapit 仅在正常关机前 10 秒内确认所有已加载的会话都在授权范围、空闲且没有后台终端，开机实例早于 Dock、在启动时间窗内、没有置前且无交互时，才请求[正常退出](https://developer.apple.com/documentation/appkit/nsrunningapplication/terminate%28%29)并串行重开。Tapit 比对查询前后的会话集合，遇到非空闲状态、超出授权的项目、无效分页或集合变化即取消本次恢复。若最后一次查询因连接中断或超时未完成，仅在 1.5 秒内同时收到退出信号时保留上一份仍然新鲜的记录。不会把会话 ID 列表写入关机记录。
- 窗口可能短暂重开。实际恢复由 Desktop 自己完成，当前会话先加载，其他历史会话按需加载。Tapit 只核对应用身份、进程名和父子关系、启动时间与距上次交互的时长，不读取输入内容。无法确认时进入 `private`，保留原应用。等工作结束后正常退出，待 `ready` 再点原图标。也可在同一项目执行带 `--reopen` 的接入命令。
- 通过 `open --env … -a ChatGPT` 启动原应用可以继续共享本机服务。仅给新应用的时区和代理变量不会自动作用于独立 App Server。Tapit 也不会在自动恢复时执行 shell 别名。
- 解除接入用 `tapit disconnect codex`。共享服务检测到活动任务、审批、后台终端或无法确认安全时会拒绝断开。空闲时正常退出桌面，卸载自己的后台任务，仅清除仍指向本安装的地址，然后重新打开原先正在运行的桌面。设备 Daemon 独立运行，其他 Agent 连接保留。若还需停止设备服务，可执行 `tapit daemon uninstall`，手机授权单独撤销。旧版本由 Codex 任务内嵌 Daemon 时，需在空闲时断开旧接入，再用新版接入。
- 有独立共享服务时，使用 `tapit connect codex --socket /absolute/path/to/codex.sock --project /absolute/project`。这个入口只绑定已有服务，不安装启动项或改动桌面。其他平台不提供本次 macOS 启动集成。

## 授权与限制

- 在本机默认配置、自动发现且未指定普通对话目录时，桌面的日期目录下可以使用包含中文、空格或大写字母的会话目录名。Tapit 仍核对当前账号、原生项目归属、实际工作目录和本地环境。普通对话不会因此取得新的文件审批目录。
- 模型列表包含宿主公开的无强度选项模型。此时只传模型 ID，不生成强度。会话所属提供商的模型目录可独立于 Fast 状态读取。

- 默认调用 `project/list` 动态获取本地项目。也可显式指定 `--discover-projects`。手机刷新时同步项目、目录和名称。项目为空时保留新建入口。Tapit 不会把磁盘上的其他文件夹注册为 Codex 项目。
- 多目录项目只列一次，按 App Server 的根目录顺序选择新会话的工作目录。已有会话按原生项目 ID 和实际工作目录匹配。如果共享目录的历史会话缺少项目 ID，优先匹配唯一的单目录项目。仍无法判断归属时不重复展示。重命名保留手机侧的项目标识，删除项目或更换根目录会使旧的新建请求失效。
- `--project` 可重复，用于限定精确工作目录，要求单根且唯一匹配。已归档、临时和附属会话不进入列表。新建前复核原生项目和工作目录。`--redact-titles` 隐藏列表里的会话标题，不隐藏会话正文。
- 默认开放列表、历史、增量、续聊、原生轮次中断和中断后继续。已有会话的模型与推理强度可从宿主读回，空闲时可切换。选择范围和默认强度取自 `model/list`。本次发送的覆盖值和旧轮次的记录单独处理，缺失的历史字段留空。历史显示用户与助手可见文本和可取回的用户图片，不展示思考内容和工具输出。单条消息最多 8000 个码点。
- 首条消息、续聊与中途引导可将 Daemon 已校验的 PNG、JPEG、WebP 图片随正文一次提交给 Codex。正文保留文件引用，App Server 还会向当前会话的模型发送图片内容与本机缓存路径。Tapit 不将消息里出现的路径自动转成图片，也不为图片单独发起轮次。[原生图片输入隔离测试](../local_images_live_darwin_test.go) 使用 `TAPIT_CODEX_IMAGE_CLI` 指向本地官方 CLI。
- [用户图片历史](../input_history_live_darwin_test.go) 识别原生内嵌图、系统临时目录中的 Codex 剪贴板图片和当前会话可读的已授权项目图片。原生记录仅含文本时，Tapit 只提取完整 Desktop 包装中的请求和文件名，不按这些文字去打开文件。剪贴板文件已失效时保留文件名。上传缓存由 Daemon 单独核对归属。单图最多 16 MiB，每页合计最多 32 MiB，优先最近消息。内嵌数据仍受本地 App Server 单帧 16 MiB 的限制。
- `--stop-all` 额外开放同一项目中目标线程及其已加载子线程的中断与终端清理。只向 App Server 发送经检查的线程、轮次与进程 ID，不在操作系统中按进程名结束任务。目标在操作过程中变化、跨目录、无法确认父子关系或超出范围时会拒绝或返回未确认。
- `permission.read` 提供已打开会话的审核方式和沙箱，默认仅查看。电脑只指定 `--permission-switch` 时可在空闲会话切换审核人，保留原有沙箱。由 Codex 评估请求可能减少人工审批。电脑同时明确指定 `--allow-full-access` 后，符合宿主策略的内置预设才开放完全访问。该模式允许 Codex 在项目外操作并访问网络，后续操作可能不再要求审批。退出时尽量恢复原沙箱，来源不明时回到只读。详见[设置、同步边界和隔离实测](settings.md)。
- 启用原生新建和 `--permission-switch` 后，可为新会话首轮选择审核方式。未指定时继承宿主设置。选择人工或自动审核时沿用宿主的内置只读或工作区沙箱。完全访问还需 `--allow-full-access` 和可用的只读回退。Tapit 先校验 `thread/start` 返回的实际权限、审核人、工作区与项目，再通过 `turn/start` 发送首条消息。无法核实时不发送正文。
- 已配对设备可在明确确认后请求原生归档或删除。删除会从宿主移除会话，不能当作归档使用。仅开放归属明确的本地空闲会话。操作前复核原生项目、会话与末轮状态，已加载会话还检查后台终端和队列。操作后核对普通和归档清单。宿主拒绝或结果不明时不重试，不改记录文件。
- 本机隔离实测使用 App Server `0.180.0-alpha.5.1`。其非实验协议提供 `thread/archive` 和 `thread/delete`。握手未列出完整方法，管理入口按该版本及以上的 `0.x` 版本判断，其他版本需另行核实。不同客户端之间的状态检查与操作不具备原子性。[隔离测试](../manage_live_darwin_test.go) 可用 `TAPIT_CODEX_MANAGE_CLI` 指定本地官方 CLI 后运行。
- `--write-root` 只能指定某个已授权项目的根目录。只转交直接子文件、单个新建的简单 `.txt` 或 `.md` 文本补丁。不会允许目录授权、覆盖或批量修改。`--command-approval` 单独开启命令确认。命令在已授权目录发起，可能修改目录外的内容，务必检查整个命令。默认只处理一次允许和宿主提供的拒绝或取消，不接受永久规则修改。未转交的操作仍需在桌面处理。这些选项控制转交范围，不会收紧原 Agent 的权限。
- `--edit-root` 单独允许审核源码补丁。每个请求最多 16 个文件，路径和差异合计 32 KiB，限新建或更新，批准前复查父目录和旧文件。`--network-approval` 单独转交可识别的网络访问请求。`--allow-session-approvals` 只在原始命令或网络请求明示会话选项时才有效。[原生审批边界](approval-contract.md)
- 审批卡片跟随实际请求。手机重连或 Tapit 服务重启后须重新读取，核对新卡才可决定。App Server 更换后旧卡片失效。点「继续任务」会核对最后一个中断轮次并调用空输入的 `turn/start`，不会重复发送旧消息或批准新请求。此行为依赖具体版本。
- 本机 `codex.json` 和托管计划 `codex-dock/plan.json` 保存项目与套接字路径，权限为 `0600`。审批和读取游标只在 Daemon 内存中保留。共享服务以私有套接字权限和本机账户作为信任边界，请使用专用私有目录以及可信设备。
