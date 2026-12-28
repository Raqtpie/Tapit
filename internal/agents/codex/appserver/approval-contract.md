# Codex 原生审批边界

核对版本为 CLI `0.180.0-alpha.5.1`。依据本机 `codex app-server generate-ts --experimental` 生成的类型、[同版决策源码](https://github.com/openai/codex/blob/rust-v0.180.0-alpha.5.1/codex-rs/protocol/src/approvals.rs)、[官方审批说明](https://learn.chatgpt.com/docs/app-server#approvals)和隔离项目实测。**手机只展示本次有效请求中电脑已授权的选项。** 协议枚举列出了各类请求可能出现的决策。

| 请求 | 宿主定义与证据 | Tapit 当前范围 |
| --- | --- | --- |
| 普通命令 | **实测**。本次 `echo` 只给出 `accept`、`acceptWithExecpolicyAmendment`、`cancel` | `--command-approval` 开放单次允许及相应拒绝或取消。人工命令、向终端写入输入留在电脑 |
| 会话允许 | [命令决策](https://github.com/openai/codex/blob/rust-v0.180.0-alpha.5.1/codex-rs/app-server-protocol/schema/typescript/v2/CommandExecutionApprovalDecision.ts)有 `acceptForSession`。隔离实测 `on-request` 和 `granular` 下的普通命令，包括前缀提案、组合命令和输出重定向，均未提供此项 | 还须启用 `--allow-session-approvals`，且当前普通命令或托管网络请求的 `availableDecisions` 明列此项。缺失时不推断 |
| 持久规则 | 命令前缀提案可能让[后续匹配命令免审](https://learn.chatgpt.com/docs/agent-configuration/rules)。网络策略变更可指定主机及允许或拒绝。本次只观察到命令规则提案，未写入规则 | 不提交命令或网络规则变更，不把规则提案显示为会话允许 |
| 托管网络 | `networkApprovalContext` 携带主机与协议。同目的地请求可能共用一次提示。[同版策略用例](https://github.com/openai/codex/blob/rust-v0.180.0-alpha.5.1/codex-rs/core/src/config/mcp_network_policy_tests.rs)区分普通预设与管理策略。普通预设实测对未列入清单的本机目标直接拒绝，显式允许后直接放行，两者均无审批请求 | 需单独开启 `--network-approval`，只有主机、协议和本次决策选项完整时才能显示网络卡。会话选项还需电脑授权和宿主明列。隔离客机连续三轮验证单次允许、拒绝、同会话复用和新会话重新询问 |
| 目录授权 | [文件请求](https://github.com/openai/codex/blob/rust-v0.180.0-alpha.5.1/codex-rs/app-server-protocol/schema/typescript/v2/FileChangeRequestApprovalParams.ts)的 `grantRoot` 表达会话内目录写入意图。官方标为不稳定，是否实际生效未确认。[文件决策](https://github.com/openai/codex/blob/rust-v0.180.0-alpha.5.1/codex-rs/app-server-protocol/schema/typescript/v2/FileChangeApprovalDecision.ts)虽含会话允许，也不能据此保证目录授权 | 不转交目录授权或文件会话允许 |
| 补丁 | **实测**。一次 `apply_patch` 请求可以包含更新和新增。审批请求通过会话、轮次、工具项关联 `fileChange.changes`，整份请求只有一个决策 | `--write-root` 仅限直属单个简单文本新文件。`--edit-root` 可审核符合[补丁检查](../patch.go)的新增与更新，提交前复核原文件。不能只批准其中几项 |
| 删除和改名 | [变更类型](https://github.com/openai/codex/blob/rust-v0.180.0-alpha.5.1/codex-rs/app-server-protocol/schema/typescript/v2/PatchChangeKind.ts)含 `delete`，移动目标由 `update.move_path` 表示。旧样本只验证了拒绝删除，未验证允许删除或改名 | 包含任一此类操作的补丁整体留在电脑 |
| 命令附带单文件写权限 | **实测**。`additionalPermissions` 配合 `exec_permission_approvals` 会生成仅提供 `accept` 和 `cancel` 的命令卡。此实验项在本版默认关闭，未开启时同一合成调用没有审批也没有写入 | 另需 `--command-file-root DIR` 与 `--command-approval --project DIR`。仅限本次命令，完整展示命令和文件名，不能授予会话范围 |
| 独立权限请求 | 实测 `item/permissions/requestApproval` 可单独申请文件写入，回复范围为[本轮或本会话](https://github.com/openai/codex/blob/rust-v0.180.0-alpha.5.1/codex-rs/app-server-protocol/schema/typescript/v2/PermissionGrantScope.ts)。隔离测试仅拒绝了请求 | 整轮授权、目录、额外网络、混合或多目标权限均留在电脑 |

[适配器](../events.go)按原 JSON-RPC 请求回复。同一工具项可能产生多个回调。`serverRequest/resolved` 表示请求已答复或清除，执行结果另看 `item/completed`。隔离实测中，拒绝时两个文件都保持原状，单次允许时两项均生效。待批期间由外部改写原文件后，适配器拒绝旧卡。即使分段提交补丁也未观察到原生 [`item/fileChange/patchUpdated`](https://github.com/openai/codex/blob/rust-v0.180.0-alpha.5.1/codex-rs/app-server-protocol/schema/typescript/v2/FileChangePatchUpdatedNotification.ts)，该事件引发旧卡撤销与新卡生成仍仅通过合成事件验证。

## 单文件权限与复验

[单文件检查](../command_file.go)只接受本地命令首次申请，须同时有明确的允许与否定选项。宿主 `fileSystem.write` 和 `entries` 必须指向同一直属现有文本文件。仅限简单名称的 `.txt` 或 `.md`，最大 1 MiB，排除可执行文件和链接。提交前再核对目录、文件身份及内容。批准会执行整条命令，所列文件是它额外获得的写权限，宿主原有权限继续有效。Tapit 不开启宿主实验项。

[官方 App Server 实测](../approval_live_darwin_test.go)中，拒绝保留了原文件，待批时外部改写使旧卡失效。只有旧授权的订阅者收不到新卡。重连时旧引用无效，用新引用单次批准后指定文件实际改变。下一轮无授权重写失败。同一命令获准写入指定文件后，紧接着写入相邻文件也失败，前一项写入仍保留。以下用例使用临时主目录、本机 CLI 和固定回环回复，默认跳过。

```sh
TAPIT_CODEX_APPROVAL_CLI="$CODEX_CLI" go test -race ./internal/agents/codex \
  -run '^TestIsolatedCodexCommandFile$' -count=3 -v
```

[手动联调夹具](../approval_phone_darwin_test.go)改用 `-run '^TestIsolatedCodexPhoneApproval$' -count=1 -timeout=45m -v`，另设 `TAPIT_CODEX_PHONE_APPROVAL=file`。用 `PHONE_READY` 输出的私有套接字和项目连接独立 Tapit，按每次 `PHONE_WAIT` 提示创建空的触发文件，再依次取消、单次允许、取消。夹具不代答。托管网络仅在已有回环审核策略的一次性断网客机内改用 `TAPIT_CODEX_PHONE_APPROVAL=network TAPIT_CODEX_OFFLINE_GUEST=1`。预期顺序为单次允许、取消、允许本会话、自动复用、在新会话取消。
