# Changelog

## 0.2.0 · Unreleased

- Open the right drawer for a conversation summary. Side chats, child sessions, agents and forks have separate sections. Supported chats open on their own thread, with separate drafts. The title still opens chat details.
- Review associated worktrees, Git branches, pull requests, sources, tasks and files when the desktop makes them available. You can also save a GitHub pull request link on this phone.
- Type / or ／ to search shortcuts and supported host commands above the keyboard. Review arguments before running a command or choose to keep a path as plain text.
- Request an editable next-message suggestion in supported Codex and Claude chats. Automatic suggestions are off by default. Enabling them for the open chat can use an extra model request per completed turn. Sending always requires a separate action.
- Start an isolated worktree from a local branch in supported Git projects. Tapit checks the starting commit and target directory before sending your first message.
- Refresh the Antigravity project list when the drawer opens. Project discovery includes authorized folders with no conversation history.
- On Mac, updating the managed Codex worker no longer restarts Codex Desktop in the background. Choose when to quit Desktop and run the manual restart.
- Improved large offline HTML previews on Android, shared the WebKit resource filter across iOS previews and reduced timeline redraws while text streams.
- Open a reply file without saving a separate copy. Android can open an APK in the system installer for confirmation. iOS offers Quick Look for supported files.

### 中文

- 从右侧抽屉查看摘要，侧边会话、子会话、子智能体和聊天分支分别展示。可对话的目标有独立的消息和草稿。点标题仍可打开详情。
- 查看桌面提供的工作树、Git 分支、PR、来源、任务和交付文件。可单独在本机保存 GitHub PR 关联。
- 输入 / 或 ／ 在键盘上方搜索快捷操作和受支持的宿主命令。支持填写参数、确认执行，也能把路径作为普通文字保留。
- Codex 和 Claude 支持请求下一句建议，填入后可以编辑，发送仍需手动确认。自动建议默认关闭，开启后仅本次打开会话有效，每次完成任务后可能额外消耗一次模型请求。
- 支持在符合条件的本地 Git 项目里选择起始分支并创建独立工作树。发送首条消息前核对提交与目录。
- 打开侧栏时更新 Antigravity 项目。在自动发现模式下，没有历史会话的授权项目也可显示。
- Mac 不再为更新托管的 Codex Worker 自动重启桌面应用。用户自行选择退出桌面和执行手动重启的时机。
- 改进 Android 大体积离线 HTML 预览，修正并复用 iOS 离线拦截规则，减少流式输出时历史时间线的重复渲染。
- 回复中的文件可以直接打开，也可单独保存。Android 支持打开 APK 并在系统安装界面确认，iOS 支持用快速查看预览兼容文件。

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
