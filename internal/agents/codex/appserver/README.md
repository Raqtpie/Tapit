# Codex 共享 App Server

[官方 App Server 协议](https://learn.chatgpt.com/docs/app-server) · [实测版本的协议定义](https://github.com/openai/codex/tree/rust-v0.180.0-alpha.5/codex-rs/app-server-protocol/src/protocol/v2)

**在手机上使用 Codex 时，请让 Mac 保持唤醒并让 Codex Desktop 继续运行。** Desktop 启动应用自带的官方 CLI，Tapit 与桌面应用通过同一个本机 App Server 操作会话。退出应用后，手机上的 Codex 会离线。重新打开原应用即可恢复连接，原有配对保留。

## macOS 使用方法

使用支持 cgo 的 macOS 版 `tapit`，可在本仓库执行 `make build` 构建。先在 Codex Desktop 登录，结束所有任务、审批、排队消息和后台终端，保存草稿，按 ⌘Q 退出应用。仅关闭窗口时，应用可能仍在运行。

在终端选择一种接入范围。下方命令接入 Codex Desktop 已有及随后新增的本地项目。已配对设备能查看历史、继续会话，Agent 可使用已有工具权限。

```sh
tapit connect codex
```

如需限定项目，请在首次接入时改用下面的命令。将示例目录换成本机实际项目。`--native-create` 允许在明确匹配的已有项目中新建会话。改变范围时先[断开接入](#断开接入)。

```sh
tapit connect codex \
  --project "$HOME/personal/project-a" \
  --project "$HOME/personal/project-b" \
  --native-create
```

接入命令会打开原版桌面应用。以后直接从 Dock 打开即可。Tapit 不会自动退出或重开运行中的桌面应用。默认资料目录为 `~/.tapit`，也可始终指定相同的绝对 `--home`。首次接入自动初始化 Tapit 配置与存储。若对应的前台 Daemon 尚未启动，会自动安装独立的[设备登录服务](../../../../docs/architecture.md#中继与电脑后台服务)。手机仍需[配置中继与配对](../../../../docs/pairing.md)。

## 连接状态

用 `tapit status` 查看 `Codex Dock`，对应 JSON 中的 `codex_dock`。升级进度另见 `Codex handoff`，对应 JSON 中的 `codex_handoff`。若提示 `restart-required`，先按下节完成升级。

| 状态 | 含义及处理 |
| --- | --- |
| `ready` | Desktop 正在使用共享 App Server。项目列表可能仍在加载 |
| `waiting-for-desktop` | 登录项已就绪。请从 Dock 打开桌面应用 |
| `private` | 桌面已在运行，Tapit 尚未核实共享连接。等桌面启动完成后再次检查。仍是此状态时，等工作结束后按 ⌘Q 退出，再从 Dock 打开 |
| `restart-required` | 旧版服务仍在运行。请按下节步骤启用新版登录项 |
| `offline` | 无法确认登录项或本机连接在线。请检查 macOS 是否允许 Tapit 登录项在后台运行 |
| `conflict` | 请检查其他 Tapit 配置和已有的 Codex 启动设置。Tapit 不接管不明服务 |

## 版本维护

`tapit upgrade` 会暂存新版 Codex 登录辅助程序，也可用 `tapit plugins upgrade codex` 单独更新。项目、授权和启动变量保持不变。`tapit plugins list` 中的版本对应登录辅助程序，桌面是否在线请用 `tapit status` 单独核实。参见[升级说明](../../../../docs/installation.md#升级与版本检查)。

从 v0.2.0 迁移或看到 `restart-required` 时，请手动切换。如果只有 `Codex Dock` 提示 `restart-required`，旧服务可能仍在运行，先用新版 CLI 运行 `tapit plugins upgrade codex` 核对并暂存新版本。

1. 保存草稿，结束所有 Codex 任务、审批、排队消息和后台终端，按 ⌘Q 退出 Codex Desktop。
2. 在终端用刚升级的 CLI 运行 `tapit plugins restart codex`。旧版后台服务仍在运行时，命令核实归属并连续两次检查全部已加载会话是否空闲，包括手机授权范围外的会话。若检查失败，先处理提示的问题再手动重试。Tapit 不会在后台安排重试。
3. 登录项注册成功后，从 Dock 手动打开 Desktop，再用 `tapit status` 确认 `ready`。升级结果 `completed` 只表示登录项切换完成。桌面应用启动后才会提供 App Server。

`codex-dock/upgrade.json` 保存本次注册、版本、构建、进程、时间及结果，不记录会话 ID、正文或启动变量。

## 代理和时区

首次接入时可重复使用 `--env KEY=VALUE`。未提供时不增加这些变量。请按需选择下列项目，示例端口需要替换为本机实际值。如果 Codex 已经打开，先结束所有任务，保存工作并按 ⌘Q 退出。

```sh
tapit connect codex \
  --env HTTP_PROXY=http://127.0.0.1:7890 \
  --env HTTPS_PROXY=http://127.0.0.1:7890 \
  --env ALL_PROXY=socks5://127.0.0.1:7891 \
  --env NO_PROXY=localhost,127.0.0.1,::1 \
  --env TZ=Asia/Shanghai
```

- 仅支持上面五个大写变量。每个键只写一次。代理接受 `http`、`https`、`socks5`、`socks5h` 地址，不接受账号、密码、路径、查询参数或片段。`NO_PROXY` 接受逗号分隔的主机、IP、CIDR 或 `*`。`TZ` 使用 UTC 或有效的 IANA 时区名。不会读取 shell 别名、展开变量或执行命令。请勿在命令行输入凭证。
- 这些设置以明文保存在当前用户私有的 `codex-dock/plan.json`，权限为 `0600`。Desktop 每次启动官方 App Server 时，Tapit 都会重新检查并应用这些设置。执行 `connect` 时打开的桌面实例也会收到这些设置，子进程可能继承。Tapit 不修改系统代理，也不将这些变量发布到图形登录环境。以后从 Dock 打开的桌面本身使用 macOS 原有环境，它启动的 App Server 仍应用已保存的设置。
- 同一项目和授权参数下，重连可省略全部 `--env`，也可按任意顺序传入相同设置。修改或移除变量需要先 `tapit disconnect codex`，再带上希望保留的项目、权限和变量重新接入。断开会删除启动计划。重新接入后手机可能需要从列表重选会话。
- 仅 macOS 托管的 Codex 支持此选项。`--socket`、`--all`、AGY 和 CC 不支持。当前没有 `--proxy` 或 `--arg`。这些设置作用于共享 App Server。内置浏览器或应用更新可能走自己的网络配置。

## 运行方式和兼容性

- 测试对象是 `/Applications/ChatGPT.app` 中捆绑的 Codex CLI。Tapit 把自己的启动程序和接入计划保存在 `$TAPIT_HOME/codex-dock/`，登记当前用户的 `~/Library/LaunchAgents/dev.tapit.codex.plist`。macOS 可能提示新增后台项目。[Apple 的用户级后台任务说明](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html)介绍了登录时的加载方式。
- 为支持原 Dock 图标，登录项只在当前用户的图形登录环境中设置 `CODEX_CLI_PATH`，指向私有目录中的 `codex-dock/codex`。随后启动的其他图形应用也可能继承该路径。登录项本身不启动 App Server。Desktop 先于登录项恢复时，可能进入 `private`，请按上表处理。
- 当官方桌面应用通过标准输入输出启动 `app-server` 时，Tapit 沿用桌面提供的运行环境和启动参数，将监听方式切换为私有 Unix 套接字并应用已保存的代理与时区设置。[本机转发程序](../bridge_relay_darwin.go)在桌面的标准输入输出和套接字上的 WebSocket 之间转换消息帧。桌面应用与 Tapit 的设备服务连接同一个 App Server。默认套接字是 `$TAPIT_HOME/codex.sock`。登录、独立 CLI、其他传输方式和无法识别的调用交给官方 CLI 处理。
- 如果桌面端的交互式 App Server 使用尚未识别的启动选项，Tapit 保持原调用方式，`tapit status` 和 `tapit doctor` 会在该进程存活期间显示 `unsupported-flag`。诊断记录独立于升级状态，只保存固定原因码和验证当前进程所需的标识。首次握手遇到 EOF 或连接重置时，在原有 18 秒内退避重试，每次重新验证本地对端。收到 HTTP 响应、身份不匹配或已开始传输后不会重连。
- Tapit 保留原应用、签名、图标及 Codex 配置，不复制登录凭证，不需要辅助功能权限。共享服务依赖 Desktop 版本支持。实测 Browser Use 可操作 Chrome 和应用内浏览器，常规 Git 命令也可用。使用 CLI 路径覆盖时，实测版本的 Desktop 跳过 ChatGPT Sites 专用的 Git 认证助手和部分 MCP 工作目录参数。通过插件授权推送并部署 Sites 站点、保存和导出演示文稿均已验证。如果其他 Git 认证方式或工具遇到兼容问题，可先断开接入，再使用原应用。
- 使用独立服务时，运行 `tapit connect codex --socket /absolute/path/to/codex.sock --project /absolute/project`。这个入口只绑定已有服务，不安装启动项或改动桌面。服务的启停和升级由你负责。其他平台不提供本次 macOS 启动集成。

## 断开接入

保存草稿，结束所有任务、审批、排队消息和后台终端，按 ⌘Q 退出 Codex Desktop，再运行 `tapit disconnect codex`。命令移除本次接入的登录项和启动计划，只清理仍指向本安装的 CLI 路径。完成后可从 Dock 手动打开原应用。通过 `--socket` 接入的外部服务继续运行。

设备 Daemon 独立运行，其他 Agent 连接保留。若还需停止设备服务，可执行 `tapit daemon uninstall`。手机授权请[单独撤销](../../../../docs/pairing.md)。

## 授权与限制

- 在本机默认配置、自动发现且未指定普通对话目录时，桌面的日期目录下可以使用包含中文、空格或大写字母的会话目录名。Tapit 仍核对当前账号、原生项目归属、实际工作目录和本地环境。普通对话不会因此取得新的文件审批目录。
- 模型列表包含宿主公开的无强度选项模型。此时只传模型 ID，不生成强度。会话所属提供商的模型目录可独立于 Fast 状态读取。
- 手机输入 `/` 可查找当前工作目录已启用的技能，插件技能可按简称搜索。主机命令执行前会重新核对会话与技能。会话空闲且宿主支持时，可用 `/plan` 切换计划模式。支持侧聊且已开启 `--native-create` 时，主任务运行中也可用 `/btw 问题` 或 `/side 问题` 在侧边会话中提问。
- 手机输入建议只接收已订阅会话中匹配当前轮次的 `thread/prediction/updated` 完成通知。App Server `0.180.0-alpha.5.1` 的通知不含桌面展示状态，实测会话和末轮元数据也没有对应字段。桌面发起的 `thread/sample` 结果返回原请求方，Tapit 不转交采样文本或增量，也不另发预测请求。手机可能看不到桌面输入框的灰字。[只读实机测试](../prediction_live_darwin_test.go) 需将 `TAPIT_CODEX_PREDICTION_HOME` 指向已接入 Desktop 的 Tapit 资料目录，只输出统计数量。
- 手机「设备」页使用官方 App Server 的 `account/rateLimits/read` 读取可识别订阅的 Codex 限额，显示各周期剩余百分比和下次重置时间。其他功能或模型的限额、点数余额、已过期或无法核实的读数均不显示。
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
