# Contributing to Tapit

Bug reports, small fixes, translation updates and new host test cases are welcome. English and Chinese are both fine.

## Reproduce a problem

Include your OS, Tapit version, desktop agent and version, the action you took, what you expected and what happened. For a sync issue, say which device acted first and whether the agent was idle, running or waiting for input. Use a disposable project and synthetic text for screenshots and examples.

Please keep pairing codes, private conversations and credentials out of issues. See [Security](SECURITY.md) for sensitive reports.

## Where to work

| Area | Start here |
| --- | --- |
| CLI, device service and storage | [CLI](internal/cli/) · [Daemon](internal/daemon/) · [SQLite](internal/storage/sqlite/) |
| Desktop integration | [Codex](internal/agents/codex/appserver/) · [Claude Code](internal/agents/cc/mod/) · [Antigravity](internal/agents/agy/plugin/) |
| Phone | [UI and data](mobile/app/src/) · [Go client](mobile/app/native/) · [Native module](mobile/app/modules/tapit-core/) |
| Device protocol and relay | [Protocol](protocol/) · [Relay](internal/server/) · [Deployment](deploy/) |

Keep host-specific behavior in the adapter. For a new operation, check what the host actually supports and add a test for the unavailable case. For actions that can modify a session, also test a disconnect or a second device answering first.

## Check a change

From the repository root, with Go 1.26+, Make and Node.js 22.23 or later, run the checks relevant to your change.

```sh
make check
make windows-build
make smoke
node --test internal/agents/cc/mod/*.test.mjs
```

`make check` runs a module consistency check, vet and race tests. The local smoke test builds both binaries and uses temporary data. For a Docker relay change, also run `./scripts/smoke-relay.sh` with a local Docker engine. The experimental P2P module is separate from the main build.

For the mobile client, keep the whole checkout and run

```sh
cd mobile/app
npm ci --ignore-scripts
npm run check
npm test
```

The [mobile build guide](mobile/app/README.md) covers native builds and the checks that require generated Android or iOS projects. Keep UI strings in both languages and include a screenshot for visual changes. If you change a Claude Code Mod source module, follow its [build instructions](internal/agents/cc/mod/README.md#开发和构建) to refresh the embedded artifact.

## Build and release

Business-code pull requests to `main` run [read-only checks](.github/workflows/ci.yml) for Go, Windows command builds, the Claude Mod, mobile tests and both Android permission variants. These checks do not use signing secrets.

Run **Actions → Build and release → Run workflow** to test a commit.
Pull requests to `main` that change the release workflow or its Python scripts
run the same checks. These jobs use Linux, skip production signing and never
publish, even when a manual run selects a tag. Download
`tapit-<version>-unsigned` for the three relays (Linux x64, Linux ARM64 and
macOS ARM64), the unsigned Android ARM64 APK and `SHA256SUMS`.

The desktop CLI uses native macOS frameworks. Run `python3 scripts/release.py mac`
from a clean Apple silicon checkout to test the committed source, build the
CLI, run the smoke test and save the verified archive in `dist/`. This command
does not upload anything.

For a release, commit the version changes, Android build number, download
links and bilingual changelog on `main`. On an Apple silicon Mac with GitHub
CLI write access to the repository, use the following sequence.

1. Push a new stable `vX.Y.Z` tag on the release commit. This starts the Linux
   builds and Android signing workflow.
2. On the same commit, run `python3 scripts/release.py mac --upload`. It checks
   the remote tag, tests and packages the Mac CLI, then uploads it to a matching
   draft. Existing assets are never overwritten.
3. The publish job waits up to five minutes after the cloud builds finish for
   the Mac archive. It verifies the archive, generates a combined checksum
   list and checks all five files and the list against the draft before
   publishing. If the Mac build is late, finish the upload and re-run only
   the publish job while the signed build artifact is available (seven days).

Before the first tagged build, restrict the GitHub `release` environment to
release tags and configure its environment secrets. Use
`TAPIT_ANDROID_KEYSTORE_BASE64` for the base64-encoded production PKCS#12
keystore and `TAPIT_ANDROID_STORE_PASSWORD` for its password. Set
`TAPIT_ANDROID_KEY_ALIAS` if the alias differs from `tapit-release`, and
`TAPIT_ANDROID_KEY_PASSWORD` if the key has a separate password. Only the
isolated signing job receives these values. The fingerprint must match
[SECURITY.md](SECURITY.md#android-releases).

## Commit messages

Use [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/) with a short, imperative English subject. Use `type: summary` for a project-wide change or `type(scope): summary` for a specific component. Keep each commit focused on one change.

| Change | Example |
| --- | --- |
| New feature | `feat(mobile): support image attachments during a turn` |
| Bug fix | `fix(cc): hide unavailable model aliases` |
| Internal restructuring with unchanged behavior | `refactor(daemon): share upload validation across message types` |
| Documentation | `docs: explain USB pairing` |
| Tests | `test(codex): cover steering after reconnect` |

Use `build`, `ci`, `perf` or `chore` when those describe the change more accurately. For a breaking change, add `!` before the colon and explain how to migrate in the commit body.

## Submit a pull request

Describe the user-visible change, list the checks you ran, and call out what remains unverified. Distinguish a simulated agent response from a real desktop test. Check `git diff --check` and review staged files before submitting. Keep local configuration, captures, generated native projects and signing files out of the commit.

## 中文说明

欢迎直接用中文提交问题或改动。反馈同步问题时，请注明系统、Tapit 与 Agent 版本、两端操作顺序、当时的任务状态和预期结果。请用示例项目复现，截图不要包含真实会话、个人路径和配对信息。

提交标题遵循 [Conventional Commits](#commit-messages)，用简短的英文动词短语描述改动。新增功能用 `feat`，修复问题用 `fix`，保持外部行为不变的重构用 `refactor`。范围可选，每次提交聚焦一项改动。涉及破坏性变更时，在冒号前加 `!` 并在正文说明迁移方法。

上面的命令分别覆盖 Go、Windows 编译、中继、Claude Code 插件和手机端。改动界面时请同步中英文文案，附上相关截图。提交时说明已验证的平台和未覆盖的场景，并区分模拟数据与真实宿主测试。涉及安全或隐私时请先看[安全说明](SECURITY.md)。
