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

Install the signed ARM64 APK from [GitHub Releases](https://github.com/Raqtpie/Tapit/releases/tag/v0.1.2). Tapit Preview uses a different application ID. Pair the new app first and revoke the old pairing once you have confirmed the new one. For future upgrades, install the new Tapit APK over the existing app without clearing its data.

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

For the downloaded Mac relay, run `chmod +x tapit-server-0.1.2-darwin-arm64` and `./tapit-server-0.1.2-darwin-arm64 --listen 127.0.0.1:7788` in the download directory. Keep it running. If you built from source, run this instead from the repository root.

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
| Codex | `tapit connect codex --project "$PWD"` | Quit Codex normally first. Tapit manages a shared local App Server. Reopen Codex from the Dock. [Proxy and lifecycle](../internal/agents/codex/appserver/README.md) |
| Claude Code | `tapit connect cc --user-plugin --project "$PWD"` | Requires Claude Desktop Code, the native `claude` executable on PATH, and Mod support. The plugin installs for the user. The project filter limits what Tapit shares. [Claude integration](../internal/agents/cc/mod/README.md) |
| Antigravity | `tapit connect agy --project "Atlas"` | Use your project’s exact name or ID in place of Atlas. Open the desktop app and check that `agy` and `/usr/bin/python3` are available. [Antigravity integration](../internal/agents/agy/plugin/README.md) |

Omitting `--project` in these examples enables discovery of eligible local projects, including new ones. Repeat `--project` to specify multiple projects. For an existing connection, check `tapit plugins list` before changing scope. Wait for tasks and approvals to finish before disconnecting or replacing a plugin.

On macOS, connecting an agent normally starts a per-user service. If you already started a foreground daemon, leave its terminal running. Check `tapit status` and `tapit doctor` before pairing.

### More actions

- **Start chats.** Add `--native-create` at connection time. Claude Desktop needs an available regular session. If none exists, send a message in one trusted desktop project first. A new session can briefly be nested under that session. The parent may receive a result before detachment.
- **Review requests.** Tapit forwards eligible host prompts. For example, `tapit connect codex --project "$PWD" --command-approval` enables command review for that project. Enabling review does not approve a command. A host prompt that Tapit cannot represent stays on the computer.
- **Change permissions.** Read `tapit connect --help` first. Permission switching, persistent grants and individual approvals are different actions. Some integrations need additional host authorization.
- **Steer a task.** Select **Settings → Messages during a task → Steer now** or tap the arrow on a queued item. On supported turns the app can include an attachment. Codex can receive a native image. Claude Code and Antigravity get a file reference that the agent must be allowed to read.

## Pair a phone

```sh
tapit pair
```

Keep the terminal open. Open **Devices → Add device**, scan the QR code, verify the destination and confirm on the phone. You can also use `tapit pair --qr-file /path/to/new-image.png` and import the image privately. Use a new filename. Tapit removes it on normal exit.

Treat the QR code as an invitation to control the connected projects. It is single-use, expires after two minutes by default, and has no second approval on the computer. Never post it in a log or issue.

Open **Chats** and expand a project. For a first check, send a harmless request in an existing conversation and verify the response on both devices.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| No connection | Check `tapit status`, then `tapit doctor --relay ADDRESS`. The doctor checks the relay independently of the agent. Verify USB forwarding or the WSS certificate, route and host registration. |
| Empty projects | Confirm the same desktop account, project scope and agent instance. Open the session in the desktop app. Check `tapit plugins list`. |
| Claude cannot start a session | Run `tapit doctor`. If the Mod was installed while a session was open, use `/reload-plugins` in that session. Make sure an eligible session is idle and the host allows creation. |
| A tool is waiting on the computer | Check the original desktop prompt. Some request types require desktop confirmation. After an uncertain result, check the session before resending. |
| No background notification | Push is optional and off by default. A short Android background connection is separate from [push delivery](push-delivery.md). |

## Revoke or upgrade

```sh
tapit devices
tapit devices revoke DEVICE_ID
```

Replace `DEVICE_ID` with the ID printed for that phone. Removing the computer on the phone only removes its local binding. To stop sharing an agent, run `tapit disconnect codex`, `tapit disconnect cc` or `tapit disconnect agy`.

After a source update, run `make build` and `./bin/tapit upgrade` from the repository root when the agents are idle. For a packaged CLI, verify `SHA256SUMS` inside the extracted directory with `shasum -a 256 -c SHA256SUMS` and run `./tapit upgrade` there. Inspect `tapit plugins list` and run `tapit plugins upgrade --all` if needed. `tapit uninstall --disconnect` removes managed integrations and the CLI but preserves profile data. Revoke unwanted devices first.

On macOS, `tapit upgrade` and `tapit plugins upgrade codex` schedule an idle restart when the managed Codex worker changes. You can close the terminal after scheduling it. The handoff waits for all loaded threads, approvals, queued turns and background terminals to finish. If the desktop is connected, Tapit asks it to quit normally and reopens it after the shared App Server is ready. A closed desktop stays closed. Check `tapit status` for the handoff result and `tapit plugins list --json` for installed and running versions. External App Servers are left alone. Use `tapit upgrade --skip-codex-worker` to skip this component or `tapit upgrade --skip-daemon` to leave the shared device daemon running its existing build.
