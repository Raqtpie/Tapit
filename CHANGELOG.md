# Changelog

## [0.4.2](https://github.com/Raqtpie/Tapit/releases/tag/v0.4.2) · 2026-12-30

**Open a sleeping Claude Code conversation from your phone after a Desktop update.**

- With Claude Desktop running, tap a conversation to reconnect its engine. If all engines are asleep, Tapit may briefly open a blank Code page on the Mac before returning to the selected conversation. Allow about 20 seconds.
- If Claude Desktop is closed or still starting, open it on your Mac and tap **Retry** on the phone. Your draft stays on the phone until you send it. Background refreshes and reconnects do not initiate a wake.
- In Claude Code and Antigravity, queued text starting with `/` no longer shows an unavailable option to steer the current task. You can still queue paths such as `/tmp/report.txt` as plain text for the next turn. Codex behavior is unchanged.

**Upgrading from 0.4.1** requires the Android update and the [Mac CLI and device service](https://github.com/Raqtpie/Tapit/blob/v0.4.2/docs/getting-started.md#upgrade-the-cli-and-plugins). To keep your current Codex helper running, use `./tapit upgrade --skip-codex-worker` from the verified Mac package. Existing pairings and the Claude Code and Antigravity plugins carry over.

### 中文

**Claude Desktop 更新后，手机可以按需唤醒休眠的 Claude Code 会话。**

- 保持 Claude Desktop 运行，在手机点开会话即可尝试恢复。若所有引擎都已休眠，Mac 可能短暂显示 Code 空白页，再回到选中的会话。整个过程请预留约 20 秒。
- 如果 Claude Desktop 已退出或还没就绪，请在 Mac 上打开应用，等启动完成后在手机点「重试」。草稿会保留，点发送后才会提交。后台刷新和重连不会主动唤醒会话。
- 在 Claude Code 和 Antigravity 中，以 `/` 开头的排队消息不再显示无法执行的「立即用于当前任务」。像 `/tmp/report.txt` 这样的路径仍可按普通文本排到下一轮。Codex 的行为保持不变。

**从 0.4.1 升级**时，请更新 Android 应用和 [Mac CLI 与设备后台](https://github.com/Raqtpie/Tapit/blob/v0.4.2/docs/installation.md#升级与版本检查)。如需保留现有 Codex 辅助程序，在校验后的 Mac 包目录运行 `./tapit upgrade --skip-codex-worker`。无需重新配对，也无需更新 Claude Code 和 Antigravity 插件。

## [0.4.1](https://github.com/Raqtpie/Tapit/releases/tag/v0.4.1) · 2026-12-30

**Claude Code now shows more custom model names and keeps follow-up messages in order.**

- The model picker recognizes more gateway aliases, including names with spaces and `@`. When two entries share a name, their model IDs help you tell them apart.
- When you add instructions to a running Claude Code task, earlier commands and progress notes stay above your message. Tapit also avoids repeating streamed replies when history refreshes.
- Sending a new message no longer briefly shows the previous turn’s commands under it.
- `tapit doctor --json` reports how far native Claude Code input suggestions reached. The counts omit message and suggestion text. Desktop suggestions may still be unavailable on the phone.

**To upgrade from 0.4.0**, install the Android update and [upgrade the Mac CLI and device service](https://github.com/Raqtpie/Tapit/blob/v0.4.1/docs/getting-started.md#upgrade-the-cli-and-plugins). When Claude Code is idle, run `tapit plugins upgrade cc`, then use `/reload-plugins` in open Claude Code sessions. Existing pairings are preserved.

### 中文

**Claude Code 可以显示更多自定义模型名称，运行中补充的消息也会按实际顺序排列。**

- 模型选择器能识别更多网关别名，包括含空格和 `@` 的名称。遇到同名模型时，可根据模型 ID 区分。
- 向运行中的 Claude Code 任务补充要求时，之前的命令和进度说明会留在这条消息上方。刷新历史记录时，已显示的流式回复不会重复出现。
- 发送新消息时，上一轮的命令不会再短暂出现在新消息下方。
- `tapit doctor --json` 可查看 Claude Code 原生输入建议从插件回调到手机读取的分阶段计数，不含消息正文或建议内容。桌面显示的建议仍可能无法传到手机。

**从 0.4.0 升级**时，请更新 Android 应用和 [Mac CLI 与设备后台](https://github.com/Raqtpie/Tapit/blob/v0.4.1/docs/installation.md#升级与版本检查)。等 Claude Code 空闲后运行 `tapit plugins upgrade cc`，在已打开的 Claude Code 会话里执行 `/reload-plugins`。无需重新配对。

## [0.4.0](https://github.com/Raqtpie/Tapit/releases/tag/v0.4.0) · 2026-12-30

**Paired devices can now connect directly on the same local network.** Update the phone and Mac, then connect through the relay once. No new pairing is needed. The phone prefers a reachable address on the same private IPv4 subnet and falls back to your relay when you leave. **Devices** shows the current connection. You can turn off this preference under **Settings → General**.

- A network change waits for an active download to finish if the connection still works. If it breaks, reopen the file to download it again.
- Codex keeps previous replies in place when you steer a running task. Side chats that can be activated on open no longer appear read-only. The Mac bridge reports startup problems more precisely.
- Claude Code groups temporary scratch workspaces under **Conversations**. Eligible conversations stay listed after Claude cleans up a worktree. Opening one asks Desktop to restore it in the original repository.
- Antigravity uses the bundled `agentapi` to verify the destination of supported new sessions. After a message is accepted, Tapit waits longer for the new turn to appear before asking you to sync. It retries the read without sending your message again.

**Upgrade** the Android ARM64 app and [Mac CLI and device service](https://github.com/Raqtpie/Tapit/blob/v0.4.0/docs/getting-started.md#upgrade-the-cli-and-plugins). For Antigravity, run `tapit plugins upgrade agy`. If your managed Codex connection reports `restart-required`, finish your tasks, quit Desktop with ⌘Q, run `tapit plugins restart codex` and reopen Desktop. Keep the relay available for pairing and remote access.

### 中文

**已配对的手机和电脑现在可以在局域网内直连。** 两端升级后，先通过中继连接一次，无需重新配对。在同一私有 IPv4 子网内，手机会优先直连，离开局域网或直连不可用时自动回到中继。在「设备」页能看到当前连接方式，也可以在「设置 → 通用」关闭「局域网优先直连」。

- 网络变化时，只要原连接仍可用，手机就会等正在下载的文件传完再切换。若连接已断开，需重新打开文件下载。
- Codex 任务运行中补充要求时，上一条回复会留在原位，避免重复显示。打开即可激活的侧边会话不再标成只读。Mac 上的启动诊断也更具体。
- Claude Code 自动创建的临时工作区归入「普通对话」。Claude 清理工作树后，能核实归属的会话会保留在列表中，点开时才请求桌面恢复原仓库下的工作区。
- Antigravity 在支持的场景下通过桌面自带的 `agentapi` 核对新会话归属。消息被接收后，手机会给新回合更多同步时间，减少过早出现的「重新同步」提示。重试只读取状态，不会重发消息。

**升级时**请同时更新 Android ARM64 应用和 [Mac CLI、设备后台](https://github.com/Raqtpie/Tapit/blob/v0.4.0/docs/installation.md#升级与版本检查)。使用 Antigravity 的用户请运行 `tapit plugins upgrade agy`。如果托管的 Codex 接入提示 `restart-required`，请在任务结束后按 ⌘Q 退出桌面，运行 `tapit plugins restart codex`，再自行打开桌面。请保留中继以便配对和跨网使用。

## [0.3.0](https://github.com/Raqtpie/Tapit/releases/tag/v0.3.0) · 2026-12-30

**Keep Codex Desktop running to use Codex from your phone.** On Mac, Tapit and Desktop now share the same official App Server. When you quit Desktop, Codex goes offline in Tapit. Tapit no longer runs a separate Codex worker in the background or schedules Desktop restarts.

- Codex can use its native Browser Use tools in Chrome and the in-app browser while you follow the session on your phone.
- Open **Devices** to see the percentage of your Codex or Claude Code subscription allowance remaining and the next reset time in your phone’s time zone. Antigravity shows separate quotas for each model group, or for each model when the desktop app only provides individual limits. Tapit hides expired or unverified figures.
- Ask a side question with `/btw` while Codex works. In Claude Code, you can choose an existing side chat and review your draft there if the native command is unavailable.
- Type `/` in Codex to find enabled skills in the current project, search plugin skills by short name or switch plan mode with `/plan` when supported.
- The Claude Code chat list refreshes when you return. Find linked side chats and child chats in separate groups under the parent’s **Summary**. Independent chats stay in the main list, even when their titles match.
- If Claude Desktop asks you to confirm a deletion, Tapit tells you where to look. After responding, refresh the list without submitting the request again.
- Consecutive screenshots stay in one swipeable gallery even when a question or interruption pauses a task. Thumbnails take up less space.

**If you already share Codex on your Mac**, finish active work, upgrade the CLI and quit Codex Desktop with ⌘Q. Run `tapit plugins restart codex` in Terminal. Once it succeeds, reopen Desktop from the Dock. External App Servers connected with `--socket` are unchanged.

With Tapit’s CLI override, the tested Desktop version skips the **ChatGPT Sites** Git helper and some **MCP** working directory settings. We verified ordinary Git commands, a Sites deployment with plugin authorization and presentation export. Other Git authentication methods may behave differently.

### 中文

**用手机接入 Codex 时，请保持 Mac 上的 Codex Desktop 运行。** Tapit 现在与桌面端共用同一个官方 App Server。退出桌面应用后，手机上的 Codex 随即离线。Tapit 不再在后台单独运行 Codex Worker，也不会安排自动重启桌面应用。

- 通过手机跟进会话时，Codex 可以用原生 Browser Use 工具操作 Chrome 和应用内浏览器。
- 打开「设备」，可查看 Codex 或 Claude Code 的订阅额度剩余百分比和下次重置时间。Antigravity 按模型组展示额度，桌面端只提供单个模型的数据时按模型列出。重置时间按手机所在时区显示，数据过期或桌面端无法核实时隐藏。
- Codex 执行任务时，可以用 `/btw` 在侧边会话里提问。若 Claude Code 未提供原生 `/btw` 命令，可以选择已有侧聊，核对草稿后再发送。
- 在 Codex 输入 `/` 可查找当前项目已启用的技能，也可用简称搜索插件技能。桌面端支持时，可用 `/plan` 切换计划模式。
- 返回会话列表时会刷新 Claude Code 会话。已关联的侧边会话和子会话在父会话的「摘要」中分组显示。同名的独立会话仍保留在主列表里。
- Claude Desktop 需要再次确认删除时，手机会提示去哪里确认。处理后刷新会话列表即可，无需重复提交。
- 即使任务中断或停下来等你回答问题，也能在同一图集中左右滑动查看连续截图。缩略图占用的空间更小。

**如果 Mac 已接入 Codex**，请先结束当前任务，升级 CLI，再用 ⌘Q 退出 Codex Desktop。在终端运行 `tapit plugins restart codex`，成功后从 Dock 手动重新打开桌面应用。使用 `--socket` 接入的外部 App Server 不受影响。

指定 Tapit 的 CLI 路径后，实测版本的 Codex Desktop 会跳过 **ChatGPT Sites** 专用的 Git 认证助手和部分 **MCP** 工作目录设置。常规 Git 命令、通过插件授权部署 Sites 站点和导出演示文稿均已实测通过。其他 Git 认证方式尚未验证。

## [0.2.0](https://github.com/Raqtpie/Tapit/releases/tag/v0.2.0) · 2026-12-29

- Open the right drawer for a conversation summary. Find side chats, child sessions, agents, forks, worktrees, pull requests and files in one place. Each supported chat keeps its own draft.
- Type `/` or `／` to search shortcuts and commands above the keyboard. Review arguments before running a command, or keep a path as plain text.
- Start a new chat in an isolated Git worktree from the **+** menu. Choose a local branch and review the starting commit and destination before sending the first message.
- Tap **Fill** to use a draft suggestion from Codex or Claude. Tapit only shows suggestions the desktop has already provided for the current turn.
- Open files directly from replies. Android can hand APKs to the system installer for confirmation. On iOS, preview supported files with Quick Look.
- Antigravity now refreshes the project list when you open the sidebar, including authorized folders that have no chats yet.
- On Mac, you choose when to restart Codex Desktop after a worker update. Tapit no longer closes it in the background.
- Reduced redraws while replies stream in, improved large offline HTML previews on Android and made offline resource filtering consistent across iOS previews.

### 中文

- 打开右侧抽屉即可查看会话摘要，集中查找侧边会话、子会话、子智能体、分支、工作树、PR 和文件。支持对话的会话各自保留草稿。
- 输入 `/` 或 `／`，在键盘上方搜索快捷操作和桌面端支持的命令。执行前可核对参数，也可以把路径作为普通文字发送。
- 新建会话时，点「＋」可从本地分支创建独立的 Git 工作树。发送首条消息前可核对起始提交和目标目录。
- Codex 或 Claude 为当前回合提供输入建议时，点「填入」即可编辑。Tapit 只显示桌面端已有的建议。
- 回复中的文件可以直接打开。Android 可将 APK 交给系统安装器确认，iOS 可用「快速查看」预览支持的文件。
- 打开侧栏时自动刷新 Antigravity 项目列表，已授权但还没有会话的文件夹也会显示。
- Mac 上更新 Codex Worker 后，由你决定何时重启 Codex Desktop。Tapit 不再在后台自动关闭它。
- 减少流式回复时的界面重绘，改善 Android 上的大型离线 HTML 预览，并统一 iOS 各预览页面的离线资源过滤规则。

## [0.1.2](https://github.com/Raqtpie/Tapit/releases/tag/v0.1.2) · 2026-12-29

- Fixed an Android crash that could occur when opening or scrolling through an active Codex, Claude Code, or Antigravity conversation. Tool steps can now appear before the first progress message.
- If the activity timeline fails to load, Tapit shows a short notice and keeps the conversation and message box available.

### 中文

- 修复了在 Android 上打开或滚动正在运行的 Codex、Claude Code 或 Antigravity 会话时可能出现的闪退。即使第一条进度消息尚未到达，也能正常显示工具步骤。
- 如果过程记录无法显示，Tapit 会在原处给出简短提示，仍可查看对话和输入消息。

## [0.1.1](https://github.com/Raqtpie/Tapit/releases/tag/v0.1.1) · 2026-12-29

- Tap the status line above a finished reply to review progress, tool activity and screenshots. Related images open in a swipeable gallery. Command groups indicate when only a summary or status reached the phone.
- Long-press a conversation to rename it when the desktop agent supports that action. Claude deletion uses the confirmation in Tapit and checks the desktop result.
- Steering messages appear immediately. Your answers to Codex questions stay paired with the original questions, and you can keep steering after you answer. Claude compaction notes and duplicate wrap-up summaries stay out of the conversation.
- View Claude widgets, Codex generated images and supported interactive visuals in chat. This update also improves Claude session sync and first-turn model and effort selection.
- Choose a suggested next step from Claude without losing your draft. Messages sent from the desktop no longer show extra blank lines at the end.
- On Mac, Tapit waits for Codex to become idle before restarting updated services it manages. If Codex Desktop was open, Tapit reopens it and restores the connection.

### 中文

- 点击最终答复上方的状态行，可以展开进度、工具记录和截图。图片支持左右滑动查看。命令只同步了摘要或状态时，会显示相应说明。
- 长按会话可在桌面端支持时重命名。删除 Claude 会话时，Tapit 会使用手机上的二次确认并核对桌面端结果。
- 引导消息即时显示。回答 Codex 的问题后，可以逐题回顾问答，也可以继续引导当前任务。Claude 的上下文压缩记录和重复总结不再占用对话区。
- 对话中可以查看 Claude 可视化组件、Codex 生成的图片和支持的交互式图表。改进了 Claude 会话同步和新建时的模型与强度设置。
- 点选 Claude 的下一步建议时保留输入框草稿。修复了电脑端消息在手机上显示多余尾部空行的问题。
- 在 Mac 上更新由 Tapit 管理的 Codex 后台组件时，Tapit 会等到 Codex 空闲再重启相关服务。如果 Codex Desktop 原本已打开，Tapit 会重新打开它并恢复连接。

## [0.1.0](https://github.com/Raqtpie/Tapit/releases/tag/v0.1.0) · 2026-12-28

Tapit’s first public release brings desktop coding sessions to Android.

- Browse projects and continue Codex, Claude Code and Antigravity conversations on your Mac. Follow live replies, inspect tool output and review changes.
- Send files and images, steer a running task, queue a follow-up or stop a turn. Actions depend on the desktop agent and its permissions.
- Review supported approval prompts and answer agent questions from the same conversation.
- Pair with a one-time QR code. Run the relay on Linux, macOS or Docker. Paired devices encrypt session traffic end to end.

The signed Android ARM64 APK uses `io.github.raqtpie.tapit`. If you used Tapit Preview, pair once in the new app. See [setup](docs/getting-started.md) and [signature verification](SECURITY.md#android-releases).

The Mac CLI targets Apple silicon. The macOS binaries do not have Developer ID signatures or notarization. The APK ships without Firebase configuration. Mobile push requires a configured build and gateway. iOS and Windows binaries are not included.

### 中文

Tapit 首个公开版本支持在 Android 上继续 Mac 里的编程会话。

- 按项目浏览 Codex、Claude Code 和 Antigravity 会话，查看实时回复、工具输出与文件变更。
- 发送文件和图片，给运行中的任务补充要求，将消息排到下一轮或停止任务。可用操作取决于宿主和接入权限。
- 在原会话里审批宿主发来的请求，回答 Agent 的问题。
- 用一次性二维码配对，支持在 Linux、macOS 或 Docker 上部署中继。手机和电脑之间的会话内容端到端加密。

Android ARM64 正式包使用 `io.github.raqtpie.tapit`。从 Tapit Preview 切换时需要重新配对。详见[安装说明](docs/installation.md)和[签名校验](SECURITY.md#android-releases)。

Mac CLI 面向 Apple 芯片，macOS 二进制未使用 Developer ID 签名或公证。发布的 APK 未配置 Firebase，系统推送需要另行配置客户端和网关。本次不提供 iOS 和 Windows 安装包。
