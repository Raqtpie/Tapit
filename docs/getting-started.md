# Set up Tapit

[简体中文](installation.md) · [Project overview](../README.md)

Tapit runs your coding agent on your computer. The desktop service and the mobile app both connect to a relay. You can test the whole connection on a Mac with an Android device, then set up a server when you need remote access.

## Platforms

| Component | Current scope |
| --- | --- |
| Desktop | macOS, tested on Apple Silicon. Desktop integration uses the signed-in macOS user’s session. Install and sign in to each agent you intend to use. |
| Android | The release script targets ARM64. Use a physical phone with USB debugging or an ARM64 emulator for local testing. |
| iOS | Source and build configuration are included. Requires a Mac, Xcode and CocoaPods. The Android walkthrough below does not certify iOS behavior. |
| Relay | A standalone Go binary or [Docker Compose on Linux](../deploy/README.md). No database required. |
| Other desktops | Windows amd64 is a cross-build check. Linux can build the tools. The macOS agent integrations have separate platform requirements. |

## Desktop tools

**From a CLI archive**, open the extracted directory and run the following commands. Check that the package came from a source you trust. The included checksums only verify its contents.

```sh
shasum -a 256 -c SHA256SUMS
./tapit install
export PATH="$HOME/.local/bin:$PATH"
tapit --version
```

**From source**, use a Mac with Go 1.26+, Make, and the Xcode command line tools. In the repository root, run

```sh
make build
./bin/tapit install
export PATH="$HOME/.local/bin:$PATH"
tapit --version
```

The macOS binaries are not signed with an Apple Developer ID or notarized. You can build from source if macOS restricts a downloaded binary.

The installer places `tapit` in `~/.local/bin` and leaves your shell files alone. Run commands as the same user who runs your desktop apps. The CLI archive does not include the server or mobile app. You can use an existing relay, or build the relay from source. In a checkout, `make smoke` starts and stops both Go services in a temporary profile.

## Android app

Install the signed ARM64 APK from [GitHub Releases](https://github.com/Raqtpie/Tapit/releases/tag/v0.4.2). Tapit Preview uses a different application ID. Pair the new app first and revoke the old pairing once you have confirmed the new one. For future upgrades, install the new Tapit APK over the existing app without clearing its data.

### Build from source

Use Node.js 22.23 or a newer compatible version, npm, a JDK, Android SDK, platform tools and NDK 27.1.12297006. Keep the whole repository together. Gradle builds the shared Go library from the parent directories.

```sh
cd mobile/app
npm ci --ignore-scripts
npm run android
```

Keep Metro running for this development build. Expo Go cannot load the native Tapit module. For a standalone APK, use `npm run release:android` instead. The default release APK is unsigned. Supply your own signing configuration before installing it. See [Android signing, optional Firebase configuration and iOS builds](../mobile/app/README.md#构建). The default build works without push credentials.

## Local connection

For an Android emulator or a USB-connected phone, `adb reverse` lets the app reach the Mac’s loopback relay. Keep the device connected. If several devices are attached, select one with `adb -s SERIAL reverse …`.

For the downloaded Mac relay, run `chmod +x tapit-server-0.4.2-darwin-arm64` and `./tapit-server-0.4.2-darwin-arm64 --listen 127.0.0.1:7788` in the download directory. Keep it running. If you built from source, run this instead from the repository root.

```sh
./bin/tapit-server --listen 127.0.0.1:7788
```

In the second terminal, use a fresh Tapit profile for the following steps.

```sh
export PATH="$HOME/.local/bin:$PATH"
adb reverse tcp:7788 tcp:7788
tapit init --relay 127.0.0.1:7788
tapit doctor --relay 127.0.0.1:7788
```

Look for `Relay    ok`. Continue with [Connect an agent](#connect-an-agent). To test pairing on its own, run `tapit daemon` in another terminal with the same profile, then [pair](#pair-a-phone). An empty chat list is expected until you connect an agent.

To stop the test, stop the foreground processes with Ctrl+C and run `adb reverse --remove tcp:7788`. A local pairing needs that forwarding rule each time. For access over Wi-Fi or cellular, use the remote flow below.

## Remote connection

Follow the [relay guide](../deploy/README.md) to set up WSS and register your computer’s relay public key. Both devices must reach the same address. Only register the public key printed by `tapit relay-key`. Keep the agent and its credentials on the computer.

If you already paired over USB, leave your existing profile in place. Use the final WSS address with `tapit relay-key --relay`, `tapit doctor --relay` and `tapit pair --relay`. A new invitation creates a new route. Existing devices keep their original relay. Review `tapit devices` and revoke the temporary pairing when you no longer need it.

## Connect an agent

Choose one option. The examples below use the Mac’s current directory as an existing, trusted project for Codex or Claude Code. Run them from the project you mean to share. A paired phone can read and send messages in connected sessions using the agent’s existing access.

| Agent | Connect one project | Notes |
| --- | --- | --- |
| Codex | `tapit connect codex --project "$PWD"` | Finish active work and quit Codex Desktop with ⌘Q. The command opens the original app. [How sharing works](#codex-on-macos) |
| Claude Code | `tapit connect cc --user-plugin --project "$PWD"` | Requires Claude Desktop Code, the native `claude` executable on PATH, and Mod support. The plugin installs for the user. The project filter limits what Tapit shares. [Claude integration](../internal/agents/cc/mod/README.md) |
| Antigravity | `tapit connect agy --project "Atlas"` | Use your project’s exact name or ID in place of Atlas. Open the desktop app and check that `agy` and `/usr/bin/python3` are available. [Antigravity integration](../internal/agents/agy/plugin/README.md) |

Omitting `--project` in these examples enables discovery of eligible local projects, including new ones. Repeat `--project` to specify multiple projects. For an existing connection, check `tapit plugins list` before changing scope. Wait for tasks and approvals to finish before disconnecting or replacing a plugin.

On macOS, connecting an agent normally starts a per-user service. If you already started a foreground daemon, leave its terminal running. Check `tapit status` and `tapit doctor` before pairing.

### Codex on macOS

**Keep Codex Desktop running while you use Codex on your phone.** Quitting Desktop takes Codex offline in Tapit. Your phone stays paired. The next time you need Codex, open Desktop from the Dock and check `tapit status` for `ready`.

The `dev.tapit.codex` login item sets only `CODEX_CLI_PATH` in your macOS login environment. It points to a Tapit executable in your private profile. Desktop still launches its bundled Codex CLI with its usual session context. A local process translates between Desktop’s standard input and output and WebSocket messages on a private Unix socket. Tapit connects to that same App Server. Other CLI calls pass through to the bundled CLI. Tapit does not copy login credentials or modify the app bundle.

You can add `--env HTTPS_PROXY=http://127.0.0.1:7890` or `--env TZ=Asia/Shanghai` to the initial connection command. Replace the examples with your own settings. Tapit applies [saved proxy and time zone settings](../internal/agents/codex/appserver/README.md#代理和时区) to the App Server and to the Desktop instance opened by `connect`. They stay out of the macOS login environment.

**Compatibility.** Browser Use worked in Chrome and the in-app browser during testing. Ordinary Git commands also worked. With a CLI override, the tested Desktop version skips the Git authentication helper for ChatGPT Sites and some extra MCP working directory settings. We successfully pushed and deployed a Sites project with plugin authorization and saved and exported a presentation. If another Git authentication method or tool fails, [disconnect Codex](#revoke-or-upgrade) and reopen Desktop.

If you already run a separate App Server, use `tapit connect codex --socket /absolute/path/to/codex.sock --project "$PWD"`. You manage that server yourself. This option leaves Desktop and its login environment alone.

### More actions

- **Start chats.** Add `--native-create` at connection time. Claude Desktop needs an available regular session. If none exists, send a message in one trusted desktop project first. A new session can briefly be nested under that session. The parent may receive a result before detachment.
- **Review requests.** Tapit forwards eligible host prompts. For example, `tapit connect codex --project "$PWD" --command-approval` enables command review for that project. Enabling review does not approve a command. A host prompt that Tapit cannot represent stays on the computer.
- **Change permissions.** Read `tapit connect --help` first. Permission switching, persistent grants and individual approvals are different actions. Some integrations need additional host authorization.
- **Steer a task.** Select **Settings → Messages during a task → Steer now** or tap the arrow on a queued item. On supported turns the app can include an attachment. Codex can receive a native image. Claude Code and Antigravity get a file reference that the agent must be allowed to read.
- **Find commands.** Type `/` in a Codex chat to search the current project’s enabled skills, including plugin skills by short name. When available, use `/plan` to switch plan mode or `/btw` to ask a side question during a task.
- **Open related chats.** Find linked Claude side and child chats in the parent’s **Summary**. If the native `/btw` command is unavailable, choose an existing side chat and review the draft there before sending.

## Pair a phone

```sh
tapit pair
```

Keep the terminal open. Open **Devices → Add device**, scan the QR code, verify the destination and confirm on the phone. You can also use `tapit pair --qr-file /path/to/new-image.png` and import the image privately. Use a new filename. Tapit removes it on normal exit.

Treat the QR code as an invitation to control the connected projects. It is single-use, expires after two minutes by default, and has no second approval on the computer. Never post it in a log or issue.

Open **Chats** and expand a project. For a first check, send a harmless request in an existing conversation and verify the response on both devices.

## Check remaining quota

Open **Devices** and look under each agent on the connected computer. Tapit shows the percentage remaining and, when available, the next reset in your phone’s time zone. If an agent has more than four entries, tap **Show all quotas**. Pull down to refresh. The desktop may reuse a recent reading. [See the Devices screen with sample limits](images/usage.png)

- **Codex** uses subscription limits reported by the App Server. Free accounts, metered plans, separate credits and model-specific limits are excluded.
- **Claude Code** shows the latest five-hour and seven-day limits available from an online plugin. API key accounts usually lack these readings. Tapit ignores gateway spending limits.
- **Antigravity** shows limits by model group when Desktop provides them, or by individual model otherwise. Models can share a limit, so the percentages cannot be added up. If the period or reset time is unknown, Tapit omits that field.

Tapit hides missing, expired or unverified readings. It never fills in a missing value with 0% or estimates an allowance from a chat’s context usage.

If you upgraded the CLI, check `tapit plugins list` for outdated plugins. When the agents are idle, use `tapit plugins upgrade cc` and then `/reload-plugins` in existing Claude sessions. For Antigravity, keep the app open with Tapit Link enabled and run `tapit plugins upgrade agy`.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| No connection | Check `tapit status`, then `tapit doctor --relay ADDRESS`. The doctor checks the relay independently of the agent. Verify USB forwarding or the WSS certificate, route and host registration. |
| Empty projects | Confirm the same desktop account, project scope and agent instance. Open the session in the desktop app. Check `tapit plugins list`. |
| Codex is offline | Run `tapit status`. For `waiting-for-desktop`, open Desktop from the Dock. If `private` persists after startup, finish your work, quit with ⌘Q and open Desktop again. For `offline` or `conflict`, check the login item and any other Codex launch settings. For `restart-required`, [activate the upgrade](#upgrade-the-cli-and-plugins). |
| Claude deletion is pending | Check the chat named on the phone or look for **Awaiting input** in Claude Desktop. Respond there, then refresh **Chats**. Check the result before requesting deletion again. |
| Claude shows chats but no active engine | Open Claude Desktop on the Mac, then tap the chat on the phone. Allow about 20 seconds for the session to reconnect. If Desktop is still starting, tap Retry once it is ready. This may switch the Code page on the Mac. Drafts stay on the phone. |
| Claude cannot start a session | Run `tapit doctor`. If the Mod was installed while a session was open, use `/reload-plugins` in that session. Make sure an eligible session is idle and the host allows creation. |
| A tool is waiting on the computer | Check the original desktop prompt. Some request types require desktop confirmation. After an uncertain result, check the session before resending. |
| No background notification | Push is optional and off by default. A short Android background connection is separate from [push delivery](push-delivery.md). |

## Revoke or upgrade

```sh
tapit devices
tapit devices revoke DEVICE_ID
```

Replace `DEVICE_ID` with the ID printed for that phone. Removing the computer on the phone only removes its local binding.

To stop sharing Codex through Desktop, finish all tasks, resolve approvals, clear the queue and close any background terminals. Save drafts, quit Desktop with ⌘Q and run `tapit disconnect codex`. Reopen Desktop yourself from the Dock. Other agents stay connected. For an external App Server, `tapit disconnect codex` leaves the server running. To disconnect another agent, use `tapit disconnect cc` or `tapit disconnect agy`.

`tapit uninstall --disconnect` removes managed integrations and the CLI and preserves profile data. Quit Codex Desktop first if you use the managed connection. Revoke unwanted devices before uninstalling.

### Upgrade the CLI and plugins

Wait until the agents are idle. For a source build, run `make build` and `./bin/tapit upgrade` from the repository root. For a packaged CLI, verify `SHA256SUMS` inside the new extracted directory with `shasum -a 256 -c SHA256SUMS` and run `./tapit upgrade` there. Inspect `tapit plugins list` and run `tapit plugins upgrade --all` if needed.

**Migrating from v0.2.0 or seeing `restart-required` for Codex?** The CLI upgrade normally stages the new login helper. If you skipped that step or are unsure, run `tapit plugins upgrade codex` with the updated CLI. Both commands leave Desktop running until you choose to switch.

The Codex version in `tapit plugins list` belongs to the login helper. Use `tapit status` to check whether Desktop is connected.

1. Finish all Codex tasks, resolve approvals, clear the queue and close any background terminals. Save drafts and quit Desktop with ⌘Q. Closing a window leaves the app running.
2. Run `tapit plugins restart codex` from Terminal using the updated CLI. If the old service is still busy or the command cannot verify ownership, resolve the problem and retry. Tapit schedules no automatic retry.
3. Once registration succeeds, reopen Desktop from the Dock and look for `ready` in `tapit status`. Your existing project scope and pairing stay in place.

`tapit upgrade --skip-codex-worker` skips the Codex component. `tapit upgrade --skip-daemon` keeps the current device daemon. External App Servers connected with `--socket` remain under your control.
