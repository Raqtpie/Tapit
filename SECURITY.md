# Security and data handling

## Reporting a security problem

Keep sensitive details out of public issues, pull requests and attachments. If **Report a vulnerability** is available in the repository’s **Security** tab, use it. Otherwise, open an issue asking the maintainer for a private reporting channel without disclosing the problem.

A private report should identify the affected Tapit version, platform and agent, the expected behavior and the observed impact. Use synthetic examples. Do not send live credentials, pairing codes, account files or unredacted logs.

## What a pairing allows

A paired phone can read and act on sessions within the computer’s configured agent scope. That can include projects added later when discovery is enabled. Review `tapit connect --help` before enabling creation, permission switching or saved approvals. Your desktop agent still runs tools with its existing access.

Treat a QR code and its invitation URI as temporary device access. The first client to complete a valid pairing is registered. If you lose a phone or share an invitation accidentally, inspect the list on the computer and revoke any unrecognized device.

```sh
tapit devices
tapit devices revoke DEVICE_ID
```

Replace `DEVICE_ID` with the entry you intend to revoke. Forgetting the computer on a phone removes its local pairing. Uninstalling the CLI preserves data on the computer. Revocation cannot undo tasks that already ran.

## Android releases

The official app is **Tapit**, application ID `io.github.raqtpie.tapit`. The SHA-256 fingerprint of the signing certificate is

```text
33c6581aebd2ac7a41e9a88db3d8b09647c86a0fb0f9a9580f79c61fdbf2a6d6
```

Check it with Android SDK Build Tools. The signing certificate identifies the publisher across updates. The file checksum in `SHA256SUMS` verifies a particular download.

```sh
apksigner verify --verbose --print-certs tapit-0.4.2-android-arm64.apk
```

Use the published APK for in-place upgrades. Preview builds and independently signed builds have different installation identities. Keep the old installation until you have verified that the new app can connect. Revoke only the old device entry.

## Where data goes

| Component | Data it handles |
| --- | --- |
| Computer | The Tapit profile, normally `~/.tapit`, includes private keys, a local database, paired devices and optional notification registrations. Protect the entire profile and its backups. Agents keep their own session history. |
| Phone | The native client protects pairing material with platform storage. The app keeps preferences and recent-session metadata locally. Selected files and downloads can leave copies on the phone. |
| Usage limits | When available, the paired phone receives the remaining percentage, period, reset time and any Antigravity model or group label. The usage data excludes account IDs, plan names, credentials and raw provider responses. |
| Relay | Paired endpoints authenticate each other over TLS 1.3. The relay forwards encrypted traffic. It can observe addresses, channel identifiers, message sizes and timing, and can delay or drop connections. Keep its listener and the daemon’s health port private. |
| Attachments | The computer caches uploaded files. Their contents or paths can reach the agent and its model provider. Removing a cache entry does not erase the host’s history. |
| Optional notifications | The gateway sees a delivery token, event type and opaque route. A webhook recipient sees the event and route. The notification payload excludes chat text, commands and file names. The phone retrieves details over the paired connection. |

For managed Codex on macOS, the login item sets `CODEX_CLI_PATH` to an executable in your Tapit profile. Other apps launched in this login session can inherit the path. The [local connection](docs/getting-started.md#codex-on-macos) uses the official CLI and a private Unix socket. Tapit does not copy Codex login credentials. Optional proxy and time zone values are stored in plain text in the private `codex-dock/plan.json` file. Keep credentials out of those values.

When a paired phone requests a LAN connection over its authenticated relay, the daemon listens on selected private IPv4 interfaces at temporary ports. Each listener accepts only its paired key and local subnet. The phone stores endpoint hints with its protected pairing record. Revocation closes the direct path too.

See [pairing](docs/pairing.md), [relay admission](docs/relay-admission.md), [file access](docs/reply-content.md) and [push delivery](docs/push-delivery.md).

## 中文说明

正式应用 ID 为 `io.github.raqtpie.tapit`。可用 Android SDK 的 `apksigner verify --verbose --print-certs` 核对[正式签名指纹](#android-releases)。`SHA256SUMS` 记录单个安装包的文件摘要。首次从 Tapit Preview 迁移，请先完成正式版配对，确认可用后再撤销旧设备授权。以后请保留应用数据，直接覆盖安装同一签名的正式版。

请勿在公开 Issue 或 PR 中披露安全问题的细节。若仓库的 **Security** 页面提供 **Report a vulnerability**，请通过该入口私下报告。否则请仅公开询问私下联系方式。报告请附版本、平台、Agent 和影响范围，使用合成样例。

配对后的手机可以读写电脑已接入的会话。使用自动发现时，今后新增的项目也可能在授权范围内。二维码和邀请链接请保密。若设备丢失或邀请泄露，请在电脑运行 `tapit devices`，确认后用 `tapit devices revoke 设备ID` 撤销授权。手机端忘记设备或卸载 CLI 都不能代替电脑端撤销。

在 Mac 上托管接入 Codex 时，登录项将 `CODEX_CLI_PATH` 指向 Tapit 私有目录下的程序。随后启动的其他图形应用也可能继承这个路径。[本机连接](docs/installation.md#在-mac-上使用-codex)使用官方 CLI 和私有 Unix 套接字。Tapit 不复制 Codex 登录凭证。可选的代理和时区设置以明文保存在私有文件 `codex-dock/plan.json` 中，请勿在这些设置中输入凭证。

手机可以通过配对连接收到剩余百分比、周期、重置时间和 Antigravity 的模型或分组名称。额度信息不含账号 ID、套餐名、凭证或服务商的原始响应。

已配对手机经中继认证后，可以请求电脑在私有 IPv4 接口上临时监听。直连只接受同一子网内指定配对设备的公钥。手机将地址与配对记录一起保存在受保护的存储中，撤销配对也会断开直连。

请保护整个 Tapit 配置目录及备份。配对两端加密会话流量，中继仍能看到地址、通道、大小和时序。上传的文件或路径可能交给桌面 Agent 及其模型服务。可选推送只携带事件和随机路由信息，推送网关还会收到投递所需的设备令牌。详见[设备配对](docs/pairing.md)、[文件范围](docs/reply-content.md)和[通知配置](docs/push-delivery.md)。
