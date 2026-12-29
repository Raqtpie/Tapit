# Changelog

## 0.1.1 · Unreleased / 尚未发布

- Tap the status line above a finished reply to review progress, tool activity and screenshots. Related images open in a swipeable gallery. Command groups indicate when only a summary or status reached the phone.
- Long-press a conversation to rename it when the desktop agent supports that action. Claude deletion uses the confirmation in Tapit and checks the desktop result.
- See steering messages immediately and read Codex answers alongside the original questions. Claude compaction notes and duplicate wrap-up summaries stay out of the conversation.
- View Claude widgets, Codex generated images and supported interactive visuals in chat. This update also improves Claude session sync and first-turn model and effort selection.

### 中文

- 点击最终答复上方的状态行，可以展开进度、工具记录和截图。图片支持左右滑动查看。命令只同步了摘要或状态时，会显示相应说明。
- 长按会话可在桌面端支持时重命名。删除 Claude 会话时，Tapit 会使用手机上的二次确认并核对桌面端结果。
- 引导消息即时显示，Codex 的答复保留原问题。Claude 的上下文压缩记录和重复总结不再占用对话区。
- 对话中可以查看 Claude 可视化组件、Codex 生成的图片和支持的交互式图表。改进了 Claude 会话同步和新建时的模型与强度设置。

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
