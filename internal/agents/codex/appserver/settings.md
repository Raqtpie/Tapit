# Codex 会话权限与模型

在 macOS 上使用内置 CLI 0.180.0-alpha.5.1 和独立 App Server，两个客户端均能收到对方的权限、模型与推理强度变更。**同步范围是同一台 App Server 上的当前会话。** 桌面客户端可以在下一轮提交自己的设置。Tapit 会更新显示，不会反复写入与桌面争夺控制。

## 电脑授权和手机确认

| 接入选项 | 手机可更改的权限 |
| --- | --- |
| 默认 | 只显示当前权限与沙箱 |
| `--permission-switch` | 在请求用户审批与 Codex 评估之间切换，保留当前沙箱 |
| `--permission-switch --allow-full-access` | 在上项基础上，经手机再次确认后，可进入或退出完全访问 |

**完全访问允许 Codex 处理项目目录外的文件、访问网络并免去后续审批。** 影响该会话后续轮次，包括从其他客户端发起的轮次。请只向可信设备委托此能力。电脑接入参数仅开放选择，不会立即改变任何会话。已有接入不会自动增加权限。

可切换的起点限于已授权项目的空闲会话。正在执行、等待审批、等待回答或正在恢复时不开放更改。进入完全访问要求唯一的已授权项目、无额外网络权限或自定义沙箱规则的内置预设，并通过宿主的预设及管理策略检查。对于空闲的具名内置预设，[Tapit 额外核对](../workspace.go) Desktop 自动创建的当前会话可视化目录。仅接受由服务报告的 Codex 主目录、有效创建日期和当前线程 ID 确定的规范路径，且工作区写入时只有这一条附加可写路径。路径必须真实存在，没有符号链接。这个目录不会成为 Tapit 的项目、文件审批目录或手机可见路径。自定义预设保持只读。宿主不能确认变更时，重读该会话，不自动重试或尝试其他权限接口。

退出完全访问时，选择由用户或 Codex 评估。当前连接能确认进入前的内置预设时恢复该预设。如果由其他客户端开启、服务重连后原值丢失，或原工作区写入已不再允许，保守恢复为只读。宿主禁止只读或禁止相应审核方式时，不提供该选项。

### 旧式会话

在本版宿主上，`thread/start` 直接指定 `sandbox="read-only"` 或 `sandbox="workspace-write"` 时，恢复响应中的 `activePermissionProfile` 明确为 `null`。Tapit 仅在以下条件同时满足时开放切换。

- 沙箱完整匹配本版宿主的标准结构。两种沙箱的 `networkAccess` 必须为假，工作区写入还要求 `writableRoots` 为空数组且两项临时目录排除开关都为假。
- 运行时工作区只有一个根目录，与接入项目完全匹配。管理策略与宿主预设清单允许该沙箱和目标审核方式。
- 原有电脑端授权有效。只改审核人时保留沙箱。退出由本次连接开启的完全访问时，用 `sandboxPolicy` 恢复原标准结构，并复核沙箱与空预设标识。

缺失预设字段、出现未知沙箱字段、额外可写目录、非默认限制或自定义预设时保持只读。Tapit 不将旧式会话改绑为同名预设，宿主拒绝后不会尝试另一种写法。

## 宿主读写与同步

- `permission.read` 和 `model.read` 共用一次 `thread/resume` 回读及同一版本标识。收到 `thread/settings/updated` 后使变更前的标识失效，下次轮询重新核对。读取缓存最长复用 8 秒。运行期间仅显示实际值。
- `permission.set` 切换审核人时只发送 `approvalsReviewer`。完全访问需要 `permissions=":danger-full-access"` 及 `approvalPolicy="never"`。退出时指定原预设或 `:read-only`、`on-request` 和选定审核人。[内置预设定义](https://learn.chatgpt.com/docs/config-file/config-reference)与 `permissionProfile/list`、`configRequirements/read` 共同约束可用范围。
- `model.set` 在当前会话上仅写入 `model` 和 `effort`。模型和强度必须来自当前可见的 `model/list`。选择默认强度时发送该模型的 `defaultReasoningEffort`。本版宿主传入空值会保留上次强度。事件字段为 `effort`，恢复响应字段为 `reasoningEffort`。当前配置不用于推断历史轮次实际使用的模型。
- 两类写入均在提交前重读、核对项目归属和版本，再调用 `thread/settings/update` 并回读。接口没有原子的版本条件，其他客户端仍有可能同时修改。返回值为空对象仅表示宿主已处理调用，最终以回读为准。若连接中断，宿主可能已生效，先从电脑或重新连接的手机确认。
- 上述实验性方法和字段来自该版本 [App Server 官方生成的协议](https://learn.chatgpt.com/docs/app-server)。升级后可用 `codex app-server generate-ts --experimental --out <临时目录>` 查看该版本的 `ThreadSettingsUpdateParams`、`ThreadSettingsUpdatedNotification` 和 `ThreadResumeResponse`。

## Desktop 同步验证

隔离验证使用 Desktop 26.1218.51550 和 CLI 0.180.0-alpha.5.1。在默认工作区与带自定义预设的对照组，模型和强度均跟随会话。后一组桌面下拉列表没有「帮我批准」选项，发送时可覆盖当前审核人。实测结果没有依赖或连接官方账号远控。

## 隔离复验

在仓库根目录、macOS 上执行。路径应指向已安装的官方 CLI。未显式指定时跳过该用例。

```sh
TAPIT_CODEX_SETTINGS_CLI=/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin/codex \
  go test -race ./internal/agents/codex -run '^TestIsolatedCodexSettings$' -count=1 -v
```

[隔离测试](../settings_live_darwin_test.go)创建独立的临时主目录、配置、合成项目和私有 Unix 套接字。子进程不继承用户环境，禁止访问用户目录和 IP 网络。使用无需登录的离线提供方。首次合成轮次用于建立索引，立即中断。完全访问期间不启动轮次、不运行任何工具。测试结束删除临时目录。

| 验证 | 实测结果 |
| --- | --- |
| 工作区写入 → 完全访问 → Codex 评估 | 回读依次为 `workspaceWrite`、`dangerFullAccess`、`workspaceWrite` |
| 只读 → 完全访问 → 用户审批 | 恢复 `readOnly` |
| 旧式只读及工作区写入，预设明确为空 | 单独授权审核人时不能进入完全访问。双授权测试中由独立客户端逐项核对退出后的沙箱与原值相同，预设仍为空 |
| 旧式只读会话另有第二个运行时根目录 | 不提供切换选项 |
| 对端开启完全访问，再重连退出 | 恢复 `readOnly` |
| 两客户端改变模型及强度 | 双向收到事件，先设置非默认强度，再切回宿主目录的默认值，旧版本写入被拒绝 |
| 对端用新一轮覆盖审核人与模型 | 手机侧收到变更，进行中只读，中断后仍读回对端值 |
| 独立修改设置 | 未增加任何轮次，隔离全局配置文件保持不变 |

桌面控件何时刷新由宿主决定，请以当前会话的实际回读为准。
