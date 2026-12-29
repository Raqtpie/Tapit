# Changelog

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
