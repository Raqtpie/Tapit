# Tapit 设备与电脑之间的协议

已配对连接只使用一套帧。`Frame.Encode` 和 `Decode` 校验消息类型、字段、标识和 256 KiB 帧上限。含重复键、未知字段、格式不符的审批或多个互斥结果的帧会被拒绝。错误不包含消息内容。`device.hello` 不能代替连接认证。

## 一次握手，逐个 Agent 协商

1. 手机用 `DeviceHello{DeviceID, After, Offer}` 声明支持范围。`ClientOffer()` 仅列出已接入的客户端能力。
2. `HostOffer` 把宿主本地功能名按域分组。`Negotiate` 逐域取双方最高共同版本及功能交集，各域从修订号 1 开始。没有交集的域省略。无效声明不产生可用能力。
3. `DeviceSnapshot.Agents` 中每个可用 Agent 有独立 `Offer`。连接重建或刷新握手时重新协商，离线项不保留旧能力。会话 ID 为不透明值，路由按连接和明确的 Agent 选择。
4. `HostRequest(body, offer)` 生成本地调用参数。电脑用 `HostReply(hostRequest, result, offer)` 生成回复。手机按同样的协商结果构造本地请求，再用 `ClientReply(hostRequest, reply, offer)` 核对并生成界面数据。握手使用手机声明，其余调用使用对应 Agent 的交集。内存视图不能直接用作网络请求。

| 功能域 | 范围 |
|---|---|
| `controls` | 会话、历史、停止、发消息、模型、权限和提问 |
| `approvals` | 结构化审批、范围、目录层级、网络、变更和电脑端等待状态 |
| `recovery` | 继续、继续受阻、审批等待超时和新建前准备 |
| `telemetry` | Agent 剩余额度 `usage`、会话活动、时间、公开步骤 `step`、只读变更 `changes`、上下文用量 `context`、历史问答 `replies`、过程记录 `process` |
| `attachments` | 上传分块 `chunks`、带附件的中途引导 `steer` |
| `push` | 设备级的 `fcm` 和 `apns`，通过连接的私有握手协商 |

`SessionList.Intent` 默认为普通列表，`start-options` 查询首轮选项，`prepare-start` 只在用户主动准备指定项目时使用。`SessionHistory.Wake` 同样需要明确的用户操作。协商和轮询不会自动请求唤醒。

### 剩余额度

手机在 `device.hello` 中声明 `telemetry.usage`。只有协商成功且可用的 Agent 才能在 `device.snapshot.agents[]` 中附带 `usage.windows`。本地对应能力是 `agent.usage`。旧手机不会收到新字段。没有可靠数据时省略整个 `usage`，保留 Agent 的其他能力。

- Codex 和 Claude Code 返回 1 至 3 个时长不同的订阅窗口。`window_minutes` 为 1 至 525600 分钟，`remaining` 为 0 至 100 的整数百分比，`resets_at` 为下次重置的 Unix 时间戳，单位为秒。剩余 0% 需要显式报告。
- Antigravity 只按原生模型或共享额度组列出剩余百分比，最多 32 项。每项的 `model` 为 1 至 80 个 Unicode 字符的单行显示名。同一名称和窗口时长的组合只出现一次。未知时长或重置时间分别用 `window_minutes=0` 或 `resets_at=0` 表示。

两端在生成快照时移除已到重置时间的项目。慢查询可以在后续握手中返回结果。电脑按宿主实例在内存中合并 Codex 和 Antigravity 的查询，正常情况下每分钟最多读取一次。Claude Code 取当前有效的插件上报。快照不包含账户标识、套餐名、凭证或原始响应。

## 读取和审批

协商 `telemetry.process` 后，历史中的助手行可带 `process`。类型 `note` 是公开进度，`answer` 仍须结合轮次结束状态判断，`view` 是工具查看的图片。`turn` 和 `after` 是可选的轮次与步骤定位标识。查看记录的 `viewed` 是图片数，`files` 与 `process.previews` 按序对应可用原图和缩略图。两者仅使用当前连接、宿主和会话的文件句柄。原图可能缺失，此时保留查看数量。未协商时宿主沿用旧的历史分页。

协商 `telemetry.replies` 后，Codex 历史中的用户答复可带 `replies` 数组。每项包含原题 `question` 和回答 `answer`。文本字段保留可读的逐题问答，兼容只显示文本的客户端。历史问答不包含可再次提交的请求标识。

会话管理通过 `session.manage` 指定 `session_id`、`project`、`action` 和 `confirmed`。重命名需协商 `controls.session.rename` 和 `agent.route`，目标行需有 `can_rename`。保存时发送 `action=rename` 和新名称 `title`。归档和删除不接受新名称。三种操作均需在宿主回读确认，结果不明时禁止自动重试。

Claude Desktop 可能在另一条会话中请求删除确认。插件已开始处理、但未在请求期限内给出最终回执时，返回 `session.result`，其中 `accepted=false`、`code=desktop_delete_pending`。协商 `recovery.session.delete-pending` 和 `agent.route` 后，Claude 会话列表的目标行可带 `delete_pending`。可见范围内的确认会话以 `source` 指向其 ID，手机从当前列表解析标题。这个提示不授予审批权限。等待期间不开放该行的管理操作，用户在电脑端处理后可刷新列表。后台仅在内存中保留待核对的请求，收到对应终态回执或等待满 15 分钟后解除限制。超时、断连和列表缺项都不能作为删除成功的回执。

`session.read` 只传 `session_id`、可选的 `turn_id`、`step`、`offset`。偏移按 Unicode 码点计算。`session.read.result` 在 `delta`、`question`、`approval` 中恰选一项，并核对原会话。业务失败另用 `session.result`。

`message.steer` 单独协商，携带 `session_id`、`turn_id` 和 `text`，只向指定的进行中轮次补充内容。附带文件时还需协商 `attachment.steer`、`attachment.chunks`、`agent.route` 和 `message.send`，采用同一会话的临时上传编号。宿主核对实时状态。该操作使用命令 ID 去重，失败时不可自动转为普通发送。

`ApprovalRequest` 保留会话、实例、轮次、调用和审批五个标识。`grants` 中每个选项都包含 `choice` 和 `scope`。普通单次作用于本次操作，目录请求的单次作用于本轮。目录范围统一为 `directory.path` 和 `directory.access`。文件请求另列实际目标，目录会话选项需要用户单独选择。命令前缀通过 `rule.prefix` 逐参数展示，宿主的文字规则通过 `rule.display` 展示，两者互斥。拒绝的原生语义由 `negative` 标明。

决定只带完整引用、选择及适用时的父目录层数，不能提交路径、命令或规则。`ValidateDecision` 核对当前提案、选择和期限。实际派发前，宿主仍需核对活跃请求、目标及允许范围。协商本身不产生授权。

## 只读会话数据

下列请求均由手机主动发起，显式指定 Agent 和 `session_id`，能力逐项协商。宿主不可用、未观测到所需数据或响应无法与请求对应时，返回 `session.result` 的 `not_available`。已确认的空列表返回 `[]`。这些读取不提交命令或请求唤醒。

若握手刷新时撤回了某项能力，手机原生桥对已排队的下列读取或 `message.steer` 在本地返回 `not_available`，保留连接。这些请求不会发往不支持该能力的宿主。

| 本地能力 | 请求 | 回包 |
|---|---|---|
| `session.step` | `session.steps.read` 带 `turn_id` | `session.steps` 返回整轮当前快照。每个 `step_id` 保留最新状态，取最近至多 96 项，按 `sequence` 递增排列 |
| `session.context` | `session.context.read` | `session.context` 的 `used_tokens` 是宿主观测的单次上下文用量。只有明确上限时才传 `limit_tokens` |
| `session.changes` | `session.changes.read` 可带 `scope`、`turn_id` 和 `cursor` | `session.changes` 返回实际范围、可选分支名和变更文件页。每项使用工作区内相对路径，可选 `diff`、`truncated`、`add` 和 `del` |

步骤只含可公开的摘要，最长 480 字节。`type=tool` 的工具类别限 `read`、`write`、`edit`、`search`、`command`、`web`、`agent`、`other`。`type=summary` 不带工具名。适配器在源头排除隐式思考、原始参数、敏感内容和绝对路径。没有实测耗时就省略 `duration_ms`。单个 `turn.step` 不作为手机发起的请求。

变更范围 `turn` 必须指定真实轮次，其他范围不带 `turn_id`。`branch` 依赖可靠的本地分叉点，无法确定时首屏可返回 `workspace`，表示仅有工作区变更。省略范围时默认读取工作区。续页带回实际范围与上页的 `next` 作为 `cursor`。未知的差异和统计字段省略，不能据此推断零变更。

## 助手收尾与文件引用

- `session.page` 的助手条目可携带 `progress` 和 `files`。CC 的 `progress.plan` 也可在当前轮的 `session.steps.plan` 中刷新。普通文字建议使用 `message.send` 携带 `suggestion` 标识和完整的选项文字，由当前会话复核。它不构成审批或工具调用。
- CC 的任务建议包含在 `progress.tasks` 中。每条回复最多 8 条建议，`id`、`title` 和展示摘要 `prompt` 的 UTF-8 上限分别为 256 字节、512 字节和 16 KiB。无操作或未协商 `session.task` 和 `agent.route` 时只看摘要。只有原卡提供的 `actions` 可以展示为按钮。
- 选择任务时 `session.task` 必须指定 `agent=cc`，正文只含原 `session_id`、任务 `id` 及一个 `action`。`here` 在本会话继续，`start` 新开会话，`dismiss` 关闭建议。手机不回传摘要或另拟指令，电脑在执行前重新核对原卡，结果通过 `session.result` 返回。
- 用户发出的图片通过 `files` 提供与该会话绑定的引用。用户条目只接受形如 `tapit-image:///image-1.png` 的显示地址，支持 jpg、png、webp、gif。用户可以只发图。助手的普通文件引用不使用此地址。适配器提供给电脑的原图字节和原始文件名不会写入图片引用。
- Claude Desktop 成功发送的附件使用 `tapit-output:///文件名`，文件名经过 URL 转义。显示地址不含电脑目录，不能单独用于读取。下载仍使用当前连接和会话的文件引用，读取前复核宿主权限与文件身份。
- Codex 已完成的 `imageGeneration` 作为助手图片显示，使用 `tapit-output:///generated-N.png` 等引用。Claude Desktop 主会话中已完成的 `mcp__visualize__show_widget` 保留在原位置，使用 `tapit-visual:///visual-N.html`。仅包含这类输出时助手的 `text` 可以为空。原始字节仅在电脑端按会话和当前连接缓存，仍通过 `session.file.read` 或 `session.file.stream` 读取。
- Codex 可视化标记指向的 HTML 使用同一条回复的文件引用。对于普通对话，读取前核对宿主权限及会话自己的 `visualizations` 目录。普通 Markdown 链接不自动作为交互组件加载。
- `controls` 中的 `session.file.read` 以 `session_id`、`ref` 和 `offset` 请求数据。首块省略 `version`，后续必须使用收到的版本和下一字节偏移。`session.file.block` 携带版本、名称、总大小与最多 128 KiB 数据。引用由当前连接的历史响应提供，连接重建后重取历史。文件变化、不可访问或旧引用返回 `not_available`。
- [手机端显示和权限边界](../docs/reply-content.md)

## 文件上传

每个 Agent 独立协商 `attachment.chunks` 和 `agent.route`。上传帧必须在外层指定 Agent。每帧的目标要么是已有会话的 `session_id`，要么是首条消息的 `project`，并分别要求 `message.send` 或 `session.start`。两者不可同时指定。

1. `attachment.begin` 声明目标、随机生成的 32 位小写十六进制 `attachment_id`、显示名、无参数的小写媒体类型、非零字节数和 64 位十六进制 SHA-256。显示名最长 255 个 UTF-8 字节，禁止路径分隔符、控制符及双向文字覆盖符。
2. `attachment.chunk` 传输最多 128 KiB 原始字节，JSON 中的 `data` 用 Base64 编码。首块的字节偏移为 0，后续偏移必须连续，最后一块必须设置 `final`。电脑验证总长度和内容摘要。取消使用 `attachment.cancel`，同时带上原目标和编号。这三种操作成功均返回 `session.result`，其中 `accepted` 为真且 `code` 为 `submitted`。
3. 上传完成后，`session.start`、`message.send` 或 `message.steer` 带上 `attachments` 编号数组及非空文字。每条消息最多 16 个文件，合计不超过 128 MiB。没有附件时省略该字段。建议卡回复不能附加文件。手机不能提交电脑上的文件路径作为附件，只有接收端能将已验证的编号解析为本地文件。

每次上传都用新编号，上传状态随连接断开失效。旧连接的编号不能在新连接里继续使用。上传成功仅表示文件块已送达，消息本身需要单独确认。

## 后台提醒

电脑只在配置推送网关后通过 `device.snapshot.offer.push` 返回支持的平台交集。这些帧不带外层 Agent。网关由电脑配置，手机不能给出服务地址。

- 手机在已认证的设备连接中发送 `device.push.register`，包含平台、设备令牌和所选事件。更新令牌或偏好覆盖当前设备的登记。`device.push.unregister` 按平台和令牌注销。注销或撤销配对会同时清除对应路由，临时掉线不影响登记。
- 每条外发通知的业务数据只有 `event`（`approval` 或 `done`）和 `route`（16 字节随机数编码成的 32 位小写十六进制）。平台投递需要另外提供收件令牌。真实的 Agent、会话、项目、命令、文件和正文都不随通知外发。
- 点击后手机发送 `device.push.resolve`，只带 `route`。电脑核对配对、路由和有效期后，才在加密连接上返回 `device.push.target` 的 `agent` 和 `session_id`。手机重新核对会话目录和最新状态。通知不携带审批引用，也不能自动提交决定。
- [电脑端与 Webhook](../docs/push-delivery.md)和[独立推送网关](../docs/push-gateway.md)均默认关闭。

## 验证

在仓库根目录执行以下命令。测试使用内存数据，不需要宿主、服务或推送配置。

```sh
go test -race -vet=all ./protocol/...
GOOS=windows GOARCH=amd64 go build ./protocol/...
```

## 文件流和短时保活

- 移动端通过每次 `device.hello` 的 `controls.device.keepalive` 声明能力。只有 `device.snapshot.offer` 中也包含该项时，手机才可在空闲的已认证连接上发单字节 `0x02`。电脑刷新读超时，不回帧，也不打断 Follow。每次重新协商均以新交集为准。保活不延长审批或授权期限。
- 下载先协商每个 Agent 的 `session.file.stream`。请求携带历史条目返回的引用、版本、起始偏移和批次长度。收到 JSON 头后，二进制块依次为 `0x01`、标志（0 结束、1 继续、2 中止）、两字节请求编号长度、八字节偏移、请求编号和原始数据。整数使用大端序。空文件只返回头。仍在传输的文件每批重新核对归属与身份。
- 手机首批请求 128 KiB，后续按吞吐量调整，在 32 KiB 至 1 MiB 间以约半秒为目标。等待同一连接的审批与停止请求可在批次间执行。单次阻塞仍受网络和传输超时影响。上传继续使用 `attachment.chunk` 的 JSON 与 Base64 格式。

## 会话摘要、输入工具和工作树

当前连接需与目标 Agent 协商 agent.route 及相应特性。输入建议属于 telemetry，通过已有的 session.read 返回。摘要、命令和工作树属于 controls。只有 session.start 继续使用原有的正文路由，其他请求用帧的 agent 确定宿主。普通会话在需要项目绑定时沿用 @general。断线后重新协商，来自旧连接的目标和操作不能沿用。

| 特性 | 请求 | 应答 | 用途 |
| --- | --- | --- | --- |
| session.panel | session.panel.read | session.panel | 按 session_id 和 project 读取一次分组信息。incomplete 为真表示还有未核验或超出上限的内容。 |
| session.commands | session.commands.read | session.commands | 列出允许在当前会话执行的命令。展示名称和来源，保留宿主提供的 id。 |
| session.commands | session.command | session.command.result | 经用户确认后发送 id、可选 args 和 confirmed。回执 text 仅用于展示。started 表示需跟踪新回合。 |
| session.prompt-suggestion | session.read | session.read.result | 可选的 delta.prompt_suggestion 只随原生事件到达后的完成回合返回。未提供时立即隐藏。 |
| session.steer-position | session.history | session.page | Claude Code 的用户消息可带 `steer.turn` 和 `steer.through`，指向同一回合中补充消息之前的最后一个工具序号。仅供排列过程，与历史分页游标无关。 |
| session.reply-key | session.history / session.read | session.page / session.read.result | Codex 用不透明 reply_key 匹配历史与实时回复，避免引导后重复显示。 |
| session.worktree | session.workspace.read | session.workspace | 帧和正文均绑定 agent，按 project 返回可选本地分支 name 及完整 revision，另需 session.start。 |

面板条目的 id 用于分组内去重。只有带 can_open、session_id、project 的独立目标才可进入。还要满足 session.history，写入需有 can_send、message.send 及目标操作本身的能力。子智能体仅展示信息或历史。打开相关会话后，所有消息、审批和排队均绑定目标自己的会话与回合，返回时恢复来源。PR、工作树与来源链接只提供展示信息。

命令和工作树新建复用既有的请求认领机制。命令在提交时复核当前轮次与可用项。命令执行不明时保留草稿，不自动重试或降级成消息。

客户端和宿主通过 telemetry 的 `prompt-suggestion` 协商原生提示，依赖 `agent.route` 和 `session.read`。协商成功只说明接收链路可用，无法据此判断桌面是否产生或转发了建议。

- Codex 只接受已订阅线程当前回合的 `thread/prediction/updated` 完成结果。桌面调用 `thread/sample` 得到的返回值不会自动作为这类通知交给其他客户端。
- Claude Desktop 需要插件收到宿主的 `prompt.suggest` 回调，并由宿主返回 `isShown: true`。SDK 输出的 `prompt_suggestion` 本身不包含展示确认。

可显示的文本是 512 字节以内的单行普通文字，最多保留 30 秒，缺失、失效和错轮都隐藏。没有主动生成请求。用户点「填入」后仍需手动发送。这与回复中的快捷选项和 Claude 任务卡相互独立。

`device.lan` 是设备级可选能力。仅在已配对的中继握手同时启用该能力时，`device.snapshot` 才能提供最多四个私有 IPv4 地址和端口。直连继续使用相同的认证、协议协商和指令去重规则。

创建时可在 session.start 中附加 worktree 对象，字段 base 为选定本地分支，revision 为该分支当时的 40 或 64 位小写十六进制提交号。主机核验原仓库、基准和新工作树，再向目标会话交付正文。新会话的 project 仍为原授权项目。创建失败不改用共享目录，不删除已经由宿主创建的对象。不传 worktree 即保持原有行为。
