# Changelog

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
