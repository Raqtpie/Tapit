<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="mobile/app/assets/mark-dark.png">
    <img src="mobile/app/assets/mark-light.png" width="72" alt="">
  </picture>
</p>

<h1 align="center">Tapit</h1>

<p align="center">
  Pick up your <strong>Codex, Claude Code, and Antigravity</strong> sessions on your phone.
</p>

<p align="center">
  <b>English</b> · <a href="README.zh-CN.md">简体中文</a> · <a href="docs/getting-started.md">Setup</a> · <a href="deploy/README.md">Self-hosting</a> · <a href="LICENSE">MIT</a>
</p>

<p align="center">
  <a href="https://github.com/Raqtpie/Tapit/releases/download/v0.4.0/tapit-0.4.0-android-arm64.apk"><b>Android ARM64</b></a> · <a href="https://github.com/Raqtpie/Tapit/releases/download/v0.4.0/tapit-0.4.0-darwin-arm64.tar.gz"><b>Mac CLI for Apple silicon</b></a> · <a href="https://github.com/Raqtpie/Tapit/releases/tag/v0.4.0">All v0.4.0 downloads</a>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/sessions-dark.png">
    <img src="docs/images/sessions.png" width="30%" alt="Browse conversations by project and agent">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/guide-dark.png">
    <img src="docs/images/guide.png" width="30%" alt="Follow a running Codex task">
  </picture>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/approval-dark.png">
    <img src="docs/images/approval.png" width="30%" alt="Review a proposed file before Claude Code writes it">
  </picture>
</p>

<p align="center"><sub>Android emulator screenshots with sample conversations.</sub></p>

Step away from your desk while an agent works. When it needs a decision, open the same conversation on your phone, inspect the proposed change, and approve or decline it. Your agent keeps running on your Mac, in the original project.

- **Follow the work.** Browse projects across agents, read live replies, expand tool output, and review file changes.
- **Change direction.** Send a message or screenshot, steer a running task, queue the next request, or stop a turn.
- **Stay in control.** Answer questions and review requests from the desktop agent. Available actions depend on the host and the access you grant.

Pair through a self-hosted relay. On the same private IPv4 subnet, paired devices can [connect directly](docs/pairing.md#局域网直连). The phone automatically falls back to the relay when you leave. Your phone and computer authenticate each other and encrypt session traffic end to end. You don’t need a Tapit account. **Keep your computer awake and connected.** If you use Codex through the Mac app, leave Codex Desktop running. Quitting the app takes Codex offline in Tapit.

## Get started on Android

**v0.4.0** includes an Android ARM64 app, a Mac CLI for Apple silicon, and relay binaries for Linux AMD64, Linux ARM64 and macOS ARM64. See [platforms](docs/getting-started.md#platforms) for iOS source and Windows build coverage.

**Upgrading an existing Codex connection?** Finish your tasks, [upgrade the CLI](docs/getting-started.md#upgrade-the-cli-and-plugins) and quit Codex Desktop with ⌘Q. Run `tapit plugins restart codex` in Terminal, then reopen Desktop from the Dock. External servers connected with `--socket` are unchanged.

### 1. Install the phone app and desktop CLI

Install the APK above. If you used Tapit Preview, keep it installed while you pair the new app. Subsequent releases use the same app ID and signing key for in-place upgrades. [Check the signing fingerprint](SECURITY.md#android-releases).

On your Mac, verify the CLI archive against [SHA256SUMS](https://github.com/Raqtpie/Tapit/releases/download/v0.4.0/SHA256SUMS), extract it and run these commands inside the extracted directory.

```sh
shasum -a 256 -c SHA256SUMS
./tapit install
export PATH="$HOME/.local/bin:$PATH"
```

You can also [build both clients from source](docs/getting-started.md#desktop-tools). For a desktop-only check, run `make smoke` in a checkout. It uses temporary data and needs no agent account.

### 2. Choose how to connect

| Where you’ll use Tapit | Setup |
| --- | --- |
| At your desk, with an Android phone or emulator | [Try it over USB](docs/getting-started.md#local-connection). Use `adb reverse` and the local relay. No server or domain needed. |
| Away from your desk | [Deploy the relay](deploy/README.md) behind a WSS endpoint. Register the computer’s public key and check the relay with `tapit doctor`. |

### 3. Connect an agent and pair

Choose **one** command to start. These examples include eligible local projects, including projects you open later. See [project filters and permissions](docs/getting-started.md#connect-an-agent) to start with a narrower scope.

| Desktop agent | Command | Before you connect |
| --- | --- | --- |
| [Codex](internal/agents/codex/appserver/README.md) | `tapit connect codex` | Finish your tasks and quit Codex Desktop with ⌘Q. The command opens the original app. |
| [Claude Code](internal/agents/cc/mod/README.md) | `tapit connect cc --user-plugin` | Install the native `claude` CLI. This registers a user-level plugin for Claude Desktop Code. |
| [Antigravity](internal/agents/agy/plugin/README.md) | `tapit connect agy` | Open the desktop app and make sure `agy` is on your PATH. |

Run `tapit pair` and keep the terminal open. In Tapit, go to **Devices → Add device**, scan the QR code, verify the computer, and confirm. Open **Chats** to continue a conversation. The invitation expires in two minutes by default. **Keep the QR code private.**

Open **Devices** to see [how much quota remains and when it resets](docs/getting-started.md#check-remaining-quota). Codex and Claude Code show subscription limits. Antigravity shows limits by model group or individual model.

## Learn more

- [Changelog](CHANGELOG.md)
- [Setup, access scopes, and troubleshooting](docs/getting-started.md)
- [Relay deployment](deploy/README.md) · [Optional notifications](docs/push-delivery.md) · [Security and data handling](SECURITY.md)
- [Architecture](docs/architecture.md) · [Protocol](protocol/README.md) · [Contributing](CONTRIBUTING.md)

Tapit is an independent project. The [MIT license](LICENSE) covers Tapit’s own code. Third-party components and trademarks belong to their respective owners.
