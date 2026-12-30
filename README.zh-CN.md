<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="mobile/app/assets/mark-dark.png">
    <img src="mobile/app/assets/mark-light.png" width="72" alt="">
  </picture>
</p>

<h1 align="center">Tapit</h1>

<p align="center">
  在手机上接着用电脑里的 <strong>Codex、Claude Code 和 Antigravity</strong>。
</p>

<p align="center">
  <a href="README.md">English</a> · <b>简体中文</b> · <a href="docs/installation.md">安装与升级</a> · <a href="deploy/README.zh-CN.md">自托管</a> · <a href="LICENSE">MIT</a>
</p>

<p align="center">
  <a href="https://github.com/Raqtpie/Tapit/releases/download/v0.4.2/tapit-0.4.2-android-arm64.apk"><b>下载 Android ARM64</b></a> · <a href="https://github.com/Raqtpie/Tapit/releases/download/v0.4.2/tapit-0.4.2-darwin-arm64.tar.gz"><b>下载 Mac 客户端</b></a> · <a href="https://github.com/Raqtpie/Tapit/releases/tag/v0.4.2">v0.4.2 全部文件</a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/zh-sessions-dark.png">
    <img src="docs/images/zh-sessions.png" width="30%" alt="按项目浏览三种 Agent 的会话">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/zh-guide-dark.png">
    <img src="docs/images/zh-guide.png" width="30%" alt="查看运行中任务的实时回复">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/zh-approval-dark.png">
    <img src="docs/images/zh-approval.png" width="30%" alt="查看 Claude Code 的文件内容并决定是否写入">
  </picture>
</p>

<p align="center"><sub>Android 模拟器实拍，使用示例会话。</sub></p>

在电脑上交给 Agent 的任务，出门后也能跟进。它需要你确认时，打开手机上的同一条会话，查看具体改动，决定允许还是拒绝。Agent 继续在 Mac 的原项目里工作。

- **跟进进度。** 按项目浏览三家 Agent 的会话，实时查看回复，展开工具输出，核对文件改动。
- **中途补充要求。** 发文字或截图给当前任务，也可以把消息排到下一轮，或停止当前任务。
- **处理待办。** 回答 Agent 的提问，审批电脑端发来的请求。具体能做哪些操作，取决于宿主能力和你的接入授权。

Tapit 通过自托管中继配对。已配对设备在同一私有 IPv4 子网内优先[局域网直连](docs/pairing.md#局域网直连)，离开后自动回到中继。手机和电脑相互验证身份，会话内容端到端加密。无需注册 Tapit 账号。**使用期间请让电脑保持唤醒和联网。** 通过 Mac 桌面应用接入 Codex 时，请保持 Codex Desktop 运行。退出应用后，手机上的 Codex 会离线。

## 在 Android 上开始使用

**v0.4.2** 提供 Android ARM64 客户端、Apple 芯片 Mac 的命令行工具，以及适用于 Linux AMD64、Linux ARM64 和 macOS ARM64 的中继。另提供 [iOS 源码和 Windows 编译说明](docs/installation.md#平台与构建)。

**已接入 Codex 的用户**请先结束任务并[升级 CLI](docs/installation.md#升级与版本检查)，再按 ⌘Q 退出 Codex Desktop。在终端运行 `tapit plugins restart codex`，成功后从 Dock 重新打开桌面应用。通过 `--socket` 接入的外部服务不受影响。

### 1. 安装手机和电脑客户端

安装上方的 APK。首次从 Tapit Preview 切换时，两个应用可共存，请在正式版重新配对。以后安装同一签名的新版 APK 即可覆盖升级。[查看签名指纹及更新说明](SECURITY.md#android-releases)。

在 Mac 上下载 CLI 压缩包，按 [SHA256SUMS](https://github.com/Raqtpie/Tapit/releases/download/v0.4.2/SHA256SUMS) 核对文件，解压后在包内运行

```sh
shasum -a 256 -c SHA256SUMS
./tapit install
export PATH="$HOME/.local/bin:$PATH"
```

也可以从源码[构建电脑端](docs/installation.md#从源码构建)和[手机端](mobile/app/README.md#构建)。在仓库根目录运行 `make smoke` 可用临时目录验证基础服务，无需登录 Agent。

### 2. 选择连接方式

| 使用场景 | 接入方式 |
| --- | --- |
| 在电脑旁用 Android 手机或模拟器试用 | [USB 本机试用](docs/installation.md#本机试用)。通过 `adb reverse` 连接本机中继，无需服务器或域名。 |
| 离开电脑后继续使用 | [部署自托管中继](deploy/README.zh-CN.md)，配置 WSS 入口，登记电脑公钥，用 `tapit doctor` 验证连通性。 |

### 3. 接入 Agent 并配对

先从下表**任选一条命令**。这些命令会接入符合条件的本地项目，包括今后打开的新项目。如需限定范围，请先查看[项目筛选与权限选项](docs/installation.md#接入选项)。

| 桌面 Agent | 命令 | 接入前准备 |
| --- | --- | --- |
| [Codex](internal/agents/codex/appserver/README.md) | `tapit connect codex` | 结束任务后按 ⌘Q 退出 Codex Desktop。接入命令会打开原应用。 |
| [Claude Code](internal/agents/cc/mod/README.md) | `tapit connect cc --user-plugin` | 先安装原生 `claude` 命令。此操作会为当前用户注册 Claude Desktop Code 插件。 |
| [Antigravity](internal/agents/agy/plugin/README.md) | `tapit connect agy` | 打开桌面应用，并确认终端可以运行 `agy`。 |

运行 `tapit pair`，保持终端打开。在手机上进入 **设备 → 添加设备**，扫描二维码，核对电脑信息后确认配对。打开 **会话** 即可接着聊。邀请默认两分钟后过期，**请勿分享二维码**。

打开 **设备** 可查看[剩余额度和重置时间](docs/installation.md#查看剩余额度)。Codex 和 Claude Code 按订阅周期显示，Antigravity 按模型组或单个模型显示。

## 更多文档

- [更新日志](CHANGELOG.md)
- [安装、权限与故障排查](docs/installation.md) · [设备配对与撤销](docs/pairing.md) · [会话文件与预览](docs/reply-content.md)
- [部署中继](deploy/README.zh-CN.md) · [可选推送与 Webhook](docs/push-delivery.md) · [安全与数据处理](SECURITY.md)
- [架构](docs/architecture.md) · [通信协议](protocol/README.md) · [参与贡献](CONTRIBUTING.md)

Tapit 是独立项目。项目自有代码采用 [MIT 许可证](LICENSE)。第三方组件和商标归各自权利人所有。
