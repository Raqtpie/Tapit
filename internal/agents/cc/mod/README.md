# Claude Desktop Code 接入

支持 macOS 上已信任的本地 Code 项目。需要 PATH 中可执行的原生 `claude`、可用的 `sandbox-exec`、已配置好的 Desktop 和支持 [Mods](https://code.claude.com/docs/en/plugins/mods/overview) 的引擎。

## 操作

在 Mac 上安装原生 `claude`，完成 Claude Desktop 的登录和工作区信任。使用[安装说明](../../../../docs/installation.md)初始化 Tapit。以下示例使用安装后的 CLI，路径换成允许配对手机访问的目录。

```sh
tapit connect cc \
  --project "$HOME/personal/project-a" \
  --project "$HOME/personal/project-b" \
  --native-create
```

手动配置「普通对话」时，可单独指定 `--general-dir`，也能和 `--project` 一起使用。用户级自动发现且允许原生新建时，可以省略这个参数，详见[注册范围和冷启动](#注册范围和冷启动)。手动指定的目录需要事先存在并受信任。

```sh
tapit connect cc \
  --general-dir "$HOME/personal/cc-conversations" \
  --native-create
```

普通对话由 Claude Desktop Code 运行，Tapit 不读取 Claude 普通聊天页。按项目接入时，插件在指定的普通对话目录注册。用户级接入时沿用同一个插件。普通对话与命名项目不能指向同一目录。普通对话目录不能是根目录、用户主目录或其上级，也不能与 Tapit 数据目录相同或互相包含。`--write-root` 只适用于 `--project`。

1. 在 Claude Desktop 的 Code 页打开一个已授权的普通会话。如果尚无可用引擎，先在电脑发一条消息。已打开的会话仍未加载新版插件时，可在其中一个会话执行 `/reload-plugins`。自动发现只需要一个可用入口即可索引其他项目。可选 `--session local_<UUID>` 为第一项目提供一个已知入口。该参数不会将项目权限收窄到一条会话。
2. 在手机点「打开 Claude Code 会话」。Mod 通过本机 Desktop 会话工具索引当前项目和其他获准项目。打开休眠会话时，Tapit 会尝试在已运行的 Claude Desktop 中打开该会话。所选会话必须有 Mod 实例返回匹配的 Desktop ID 才能读取和发送。首次加载请等候索引同步后点刷新。
3. `--native-create` 允许手机从空闲的已连接会话向选定目录发起新建。核实目标后，插件尽早尝试一次原生分离。**分离前，子会话的结果可能回传父会话并触发额外模型调用。** 结果未确认时，先刷新列表核对，避免重复创建。
4. 新会话标题取首条正文的前 22 个 Unicode 码点，换行和连续空白会先合并为空格，超过时加省略号。加 `--redact-titles` 会在手机列表隐藏标题，新建时也会改用随机代号作为桌面标题。手机打开会话时仍会收到正文。
5. 使用 `tapit disconnect cc` 撤销这次项目注册。如果 Desktop 中会话仍常驻，执行 `/reload-plugins` 卸载已载入的模块。需要变更显式授权范围时先断开再重新接入。

### 打开休眠会话

Claude Desktop 自动更新后，已收录的会话可能还在，但插件尚未上线。手机主动点开会话或点「重试」时，Tapit 核对本机登记、项目和目标会话。在其他引擎在线时只打开目标会话。如果所有桌面引擎都在休眠，首次跳转 4 秒后仍未绑定，Tapit 可打开无参数的 Code 空白页，再等 10 秒返回同一会话。这会改变桌面显示的页面，不会提交消息。待恢复的工作树只尝试打开原会话。

每次跳转前均核对正在运行且已就绪的桌面实例。应用退出、更换实例、项目移除或插件重新绑定时停止恢复。列表刷新、翻页、后台轮询和手机重连不会发起桌面唤醒。若应用已关闭，请先在电脑上打开 Claude Desktop，再在手机点击「重试」。

### 侧聊与删除

Desktop 的会话列表通常不含查询方。Tapit 用 `get_session(self)` 核对查询方，通过 `startedBy` 或 `parentSessionId` 识别直接父会话。父子关系明确且双方属于同一已授权项目时，带 `sideChat` 标记的侧聊和其他子会话分别归入父会话摘要。父会话休眠时也保留分组，点开具体会话后，由该会话的插件核实能否发送。已独立、父会话缺失或关系冲突的会话仍在外层显示。

删除前后都核对包含归档项的完整列表和当前插件身份。列表缺项、目标变化或宿主拒绝时不会自动重试。更新后，旧引擎需要重载插件才能处理删除。用 `tapit doctor --json` 的 `cc_creation` 查看分组情况。`side_catalog_sessions` 和 `child_catalog_sessions` 分别统计能上报侧聊、子会话的引擎数，`grouped_side_chats` 和 `grouped_child_chats` 分别统计已归入摘要的侧聊和子会话。

## 注册范围和冷启动

用户级插件识别 Claude Desktop 从 `.claude/spares` 预启动的引擎。临时目录不注册为项目。首个主会话轮次会重新核对引擎 ID、当前根目录、桌面会话和授权范围。调用方无法确认这些信息时，审批保留在原生端。

默认在指定的项目本地注册。使用 `--user-plugin` 通过[官方插件管理器](https://code.claude.com/docs/en/plugins/install)在当前用户下只安装一次。Claude 自己维护插件登记。Tapit 不读取账户令牌。

- 指定了 `--project` 或 `--general-dir` 时，默认仍只连接列出的目录。只有额外传入 `--discover-projects` 才会自动包含后续项目。
- 未指定任何目录时，`tapit connect cc --user-plugin --native-create --desktop-modes` 自动发现本机 Code 项目。一个已核实的会话通过原生 `list_sessions` 获取侧栏，其他项目无需逐个唤醒。只处理有效的本地目录，排除远程、已归档和预热会话。工具需要询问或被拒绝时，插件不会绕过检查。
- 工作树经 `.git` 与主仓 `.git/worktrees/<条目>/gitdir` 双向核实后归入主仓，同一路径上的不同会话分别显示。打开会话时，插件重新核实该引擎和实际工作区。变更读取使用会话所在工作树，文件和命令审批不继承主仓授权。目录仍存在但无法核实归属的工作树会被跳过。项目发现依赖 Desktop 侧栏，不遍历项目目录或会话文件。下述建议任务另需核对当前会话的原生队列。
- Claude 清理工作树后，如果主仓已接入，且侧栏仍将这条本地会话的工作目录和工作树指向该仓 `.claude/worktrees` 下同一个已消失的目录，列表会保留它。只有手动打开会话才会请求 Claude Desktop 恢复工作区。Tapit 只传原会话 ID，等该会话自己的插件确认新工作树属于同一个仓库后才允许操作，不会用主仓目录代替。
- 若 Desktop 恢复会话后仍列出原工作树，Tapit 只核对当前本机连接对应的 `~/.claude/sessions/<PID>.json`。桌面会话 ID、引擎 ID、进程号和实际目录必须一致，且两个工作树都必须能反向核实到同一主仓。侧栏保留原项目，工作目录跟随引擎。此关联只保存在内存中，重启后重新核实。
- 同时启用用户级插件、自动发现和 `--native-create` 且未指定 `--general-dir` 时，首次有效的项目同步会为「普通对话」新建私有目录 `~/Documents/Tapit/Claude`。已有同名目录即使为空也原样保留，Tapit 尝试另建带本次注册编号后缀的目录。无法安全创建或目录名额已满时，其他项目仍可同步。普通对话不继承项目的文件或命令审批。首次打开该目录时，Desktop 可能要求在电脑上确认信任。
- 已有上述权限组合的接入可沿用原登记。更新 Daemon 并重启后，已加载的用户级插件会重新同步普通对话目录。要同时索引其他项目和工作树，请确保至少一个入口加载新版 Mod。手机仅在宿主给出创建能力时开放直接发送，首轮模型和强度以该入口对目标目录提供的组合为准。
- 在 macOS 上，Claude Desktop 为未选项目的会话自动生成 `scratch-workspaces` 下的临时目录。Tapit 将自动发现的这类会话合并显示在「普通对话」中，隐藏空的临时目录。打开或继续会话仍使用原目录，新建会话只使用已授权的普通对话目录。手动指定的项目和其他位置的同名项目保留原分组。
- 自动发现的路径、目录身份和项目编号只保存在本机私有文件 `desktop-projects.json`。重启后会复核目录身份。断开接入会清理索引，保留普通对话工作区和其中的文件。

以下回归使用隔离主目录和原生测试引擎。

```sh
TAPIT_TEST_CC_BINARY="$(command -v claude)" go test -tags cc_offline -count=1 -race -run '^TestUserPluginScope$' ./internal/agents/cc
```

[桌面索引](../desktop_hints.go)仅缓存已核实的会话 ID、对应授权项目 ID、目录身份、接入编号和是否等待工作树恢复。所有引擎退出后可以从列表尝试重新定位。缓存条目没有标题、正文或控制能力，必须等目标引擎完成一次新的绑定。刷新以新的 Desktop 结果为准。断开接入会清理索引。若 Desktop 尚未运行，新建入口不会自行拉起应用。

[原生链接](https://support.claude.com/en/articles/14729294-open-claude-desktop-with-a-link)指定目录时每次都需确认。实机中，预填和键入均未产生可接管的桌面 ID，首条发出后才绑定。

## 独立 CLI 对照实验

需要独立选择第三方模型时，在接入时为明确的项目增加 `--cli-create`。例如下方命令同时保留原有的 Desktop 新建能力。已经接入时，先完成正在运行的任务，记下原有选项再断开重连。组件升级不会扩大既有授权。

```sh
tapit connect cc --project "$HOME/personal/demo" --native-create --cli-create
```

| 手机里的目标 | 首轮和后续消息 |
|---|---|
| `demo` | 原有 Claude Desktop Code 会话与创建工具，需要桌面提供可用入口 |
| `demo · CLI` | 由电脑上的原生 `claude` 启动独立对话，没有父会话要求。默认用于文字和问答。另行选择 `--cli-tools` 才会给指定目录开放受限工具 |

选中带 CLI 后缀的项目新建会话后，手机才请求该项目的模型目录。电脑用无会话持久化的 Claude Code 进程读取候选，未向模型发送文本。首条提交前用全新进程复查名单、项目及程序文件身份。申请模型后核对该引擎实际选择，通过才向标准输入写一次首条正文。模型 ID 的 `[1m]` 是上下文标记，属于选择的一部分。历史按引擎实际回报显示，可能不带这个标记。Desktop 自定义模型没有提供能力信息时，只提供模型选择。独立 CLI 接受没有 `behavesAs` 的自定义 ID 和显式强度，会遵守宿主上限。[模型配置](https://code.claude.com/docs/en/model-config)介绍了模型和上下文标记。若引擎或供应商实际执行了不同档位，Tapit 不能由请求值推断最终推理量。

- 仅适用于明确选择的已信任本机项目。使用正式 [Claude Code CLI](https://code.claude.com/docs/en/cli-reference) 和临时加载的项目 Mod。Tapit 不需要 API 密钥参数，也不转发父进程的提供商凭证、代理或全部环境。CLI 自己加载用户级设置，用户钩子和组织策略仍可能生效。仅在当前交互式 shell 配置的提供商不保证可用。CLI 二进制被替换或项目目录身份变化时，需要重新核对接入。
- 新建、续聊、读取与中断走原有 Tapit 协议。独立入口限制可用工具，运行内容由本地 Claude Code 管理。电脑端会为已创建的会话保存引擎 ID 和所属授权项目的对应关系，重启后列表使用代号，点开时由原生 `--resume` 读取历史。Tapit 不扫描其他 CLI 历史，不上传配置对象，也不猜测 Desktop 会话 ID。断开 CC 接入会移除上述对应关系，保留 Claude Code 自己的历史。
- `--cli-tools` 只在指定了 `--cli-create` 的连接生效。CLI 只启用与当前已授权工作目录匹配的 `--write-root` 和 `--command-root` 工具，沿用用户原有权限模式。已允许的操作只核对工具和目录边界。只有引擎发出[交互式审批请求](https://code.claude.com/docs/en/agent-sdk/user-input)，且会话、调用、输入、权限模式都匹配时，手机才会收到审批卡。受限命令的影响范围可能超出工作目录。独立 CLI 不提供 Edit 和持久允许。
- 守护进程退出会一同关闭其 CLI 子进程。一个仍在等待的审批在独立索引旁留下空的 `.waiting` 文件。重新打开会话时，由 `--resume` 读取宿主实际保存的历史，手机可选择「继续任务」。首次继续或发新消息会消耗标记。旧引用、输入和决定不会随之恢复。宿主还没保存的会话、突然断电或目录失效都可能导致无法恢复。
- 一个连接最多运行 8 个 CLI 进程，含短暂的模型查询。空闲约 5 分钟后可释放。重连或重复点击不会自动重发首条。此入口没有打通 Desktop 自动收录。若要求出现在 Desktop 的项目侧栏中，请选择原桌面项目。
- [控制台转桌面的官方条件](https://code.claude.com/docs/en/desktop) 与 [Desktop 链接支持的参数](https://support.claude.com/en/articles/14729294-open-claude-desktop-with-a-link) 适用。测试环境的第三方提供商无法通过 `--desktop --model` 启动同一条 Desktop 会话。

## 桌面发送的图片

手机读取历史时，Mod 只使用当前已绑定主会话的消息。普通记录提供文本和行 UUID，[Messages API 视图](https://github.com/anthropics/claude-code/blob/v2.1.358/mods/types/claude-code.d.ts#L981-L1019)提供结构化内容块。两者的用户消息次序、正文和读取前后的会话位置能对上时，才提取用户消息顶层的内联 JPEG、PNG、WebP 或 GIF。配对规则见[原生消息接口](https://github.com/anthropics/claude-code/blob/v2.1.358/mods/types/claude-code.d.ts#L17389-L17539)。不会根据正文、系统提示或工具结果打开文件、下载网址或读取其他会话。

单张最多 16 MiB，每页从最新消息起最多 32 MiB。Mod 通过原有私有套接字分块发送，与本次历史读取绑定，桥接层不落盘。只含图片且能确认图片块存在、无法取得预览时保留 `[Image]`。旧宿主拒绝结构化读取、消息已压缩合并，或者无法可靠匹配原行时只保留原有文本。已用合成消息和真实本地套接字验证。

## 原生输入建议

Tapit 只转发已绑定 Desktop 主会话的原生输入建议。[Claude Code 2.1.358 的 `prompt.suggest`](https://github.com/anthropics/claude-code/blob/v2.1.358/mods/types/claude-code.d.ts#L14474-L14536) 必须标明 `origin.kind === 'suggestion'`，并从 `next(e)` 返回 `isShown === true`。Tapit 还会核对当前完成轮、工作区和文本安全性。建议最多保留 30 秒，不读取输入框草稿，也不主动请求预测。[Agent SDK 的 `prompt_suggestion`](https://code.claude.com/docs/en/agent-sdk/typescript#sdkpromptsuggestionmessage) 只说明已生成候选，缺少展示回执。

`tapit doctor --json` 的 `cc_creation.prompt_suggestions` 仅统计当前在线的 Desktop 会话。每个会话在本次绑定内达到同一阶段只计一次，建议过期后仍可核对计数。诊断不含会话标识、正文或建议文字。

| 字段 | 计入条件 |
|---|---|
| `registered_sessions` | Mod 注册了输入建议相关钩子。 |
| `reporting_sessions` | 当前绑定已上报诊断。 |
| `callback_sessions` | Mod 收到宿主主会话的原生 `prompt.suggest`。 |
| `shown_sessions` | 宿主回执明确允许展示。 |
| `accepted_sessions` | 桥接层收到并通过校验的建议。 |
| `read_sessions` | 桥接层在 `session.read` 结果中返回过建议。此项无法确认手机是否实际绘制。 |

旧版 daemon 不提供此诊断。旧版 Mod 缺少回调计数时，`reporting_sessions` 可能低于 `registered_sessions`。只有上报诊断的会话才计入后续各项。计数不影响手机协商或建议转发。

macOS 上可用以下命令对比 [`--prompt-suggestions`](https://code.claude.com/docs/en/cli-reference) 设为 `false` 和 `true` 时的输出。两组均使用隔离引擎、相同的回环服务和 4 轮合成输入，每轮结束后等待 1.2 秒。开关仅用于离线测试。

```sh
TAPIT_TEST_CC_BINARY="$(command -v claude)" go test -v -race -tags cc_offline -count=1 -run '^TestOfflineClaudePromptDiagnostics$' ./internal/agents/cc
```

用 Desktop 自带的 2.1.358 引擎运行时，关闭组收到 0 条 SDK 候选，启用组收到 3 条，均与对应测试会话和固定回复匹配。两组 Mod 都已注册并上报，原生回调、展示回执和转发均为 0。这组测试只覆盖无界面引擎。

### Desktop 实机复测

在 macOS Claude Desktop 20.10192.0、Claude Code 2.1.358 上，用一个独立的项目级 Mod 观察同一条本地 Code 会话。3 轮普通对话均收到 `turn.start` 和 `turn.complete`。第 2、3 轮都目视确认输入框出现原生灰字，3 轮合计收到 0 次 `prompt.suggest` 和 0 次建议类 `ui.offer`。当前版本无法通过这些事件直接复用桌面灰字。

第 3 轮结束后，临时 Mod 在该测试会话里检查了 6 次 [`$.prompt.read()`](https://github.com/anthropics/claude-code/blob/v2.1.358/mods/types/claude-code.d.ts#L4219-L4231)，每次都是空文本、光标在开头。空闲时的 [`PromptHint`](https://github.com/anthropics/claude-code/blob/v2.1.358/mods/types/claude-code.d.ts#L15849-L15889) 是输入框下方的提示行，返回的文字也为空。`$.session.info()` 和 Desktop 的 `get_session(self)` 均未提供可识别的建议字段。正式插件不轮询输入框。

升级宿主后，先用空白输入框确认出现原生灰字，再对照当前绑定的回调和展示计数。没有灰字的回合只能用于检查接入状态。复测不采纳建议，不记录正文，结束后移除临时 Mod 并归档测试会话。

## 建议任务

Claude Desktop 的 [Suggested task](https://code.claude.com/docs/en/desktop#start-a-task-that-claude-suggests) 可以在原会话中处理。普通 `wrap_up` 快捷回复仍只发送用户选择的文字。建议任务要求主会话有成功的 `start_session` 提案回执，并且 Desktop 仍将对应编号列为待处理。助手正文会保留。该轮只有摘要的 `wrap_up` 不再重复显示。

当前回复里的文字建议和 `verify` 建议可在手机点选。点选只发送按钮上的文字，保留输入框草稿。没有建议的摘要不生成按钮。Claude 通过 `SendUserFile` 成功发出的图片和文件归到同一轮回复，读取时仍检查当前会话的文件权限和文件身份。

在 macOS 上，只有已绑定的 Desktop 引擎返回了这类提案，Tapit 才在本机 `Claude` 和 `Claude-3p` 的 `claude-code-sessions` 目录下定位与当前 Desktop ID 精确同名的元数据文件。只列出两级目录以核对唯一位置，不列出会话文件，也不读取登录设置或其他会话正文。还需核对引擎 ID、实际工作区、提案标题及公开任务说明。手机收到的是不透明引用、标题、公开说明和当前可用操作。已处理、过期、正在启动、已修改或无法核对的任务会被略过。

- **启动新会话**需要已启用 `--native-create` 且通过原生创建权限检查。仅向原会话的 `start_session` 传递该提案编号，随后核对新会话和来源。保留 Desktop 的原生任务设置及会话层级。
- **在这里执行**先向 Desktop 撤回这张待处理卡，收到对应编号的明确回执后，再将显示的任务说明作为用户消息发送到原会话。这是两个操作。若第二步未完成，卡片可能已撤回，请先核对原会话。
- **关闭**仅请求撤回当前提案。已启动的任务不受影响。

操作要求原会话空闲。手机点击时会重新核对提案与权限，其他设备已处理的卡片不能再发起任务。结果不明确时不会自动补发。请刷新会话和列表核对 Desktop 的实际状态。

## 在手机上回答问题

已绑定的 Code 会话调用 `AskUserQuestion` 时，支持提问的手机和原生窗口都可作答。可单选、多选或填写其他答案。一次提交整组问题，先完成的一端生效。手机离线时可直接在电脑上作答。重新连上后，只要原生问题仍在等待且会话和调用仍匹配，手机可继续回答。新版 Mod 在同一原生工具调用期间只保留临时问题编号。手机会核对编号、题目和选项，电脑端重启后可把未提交的草稿带入新卡，旧卡失效。必须由用户确认才会提交，未发送输入不落盘。

插件通过官方 [Mod 工具事件](https://code.claude.com/docs/en/plugins/mods/events)保留原生调用，仅在主会话的内置提问通过宿主检查并等待用户回答时同步。用户提交的选项和文本按 [Claude 的问题与回答格式](https://code.claude.com/docs/en/agent-sdk/user-input) 交给同一次工具调用。无需 `--write-root`，不会代答文件审批、授权提示或计划确认。宿主若拒绝提问，例如 `dontAsk` 模式，手机不会收到问题。

新旧会话都要在发起提问前载入插件。加载前就已弹出的窗口、带预览的选项、结构不兼容的问题、子代理及其他插件发起的交互保留在原生端。取消、中断或换轮后，旧回答失效。提交后若连接中断，请先刷新会话核对结果。

## 运行中补充消息

已连接的 Desktop 引擎需要报告 `message.steer`。手机按会话与正在执行的轮次提交补充消息，只把宿主已接受的消息标记为成功。原轮已结束、需要用户决策或不支持时不能改走普通发送。中途补充保留下一轮已选的模型与权限。附带文件时，电脑先核对上传引用，将缓存文件路径随消息交给宿主。文件访问仍取决于宿主。引擎未必将这条补充另存成用户气泡。

引导时，手机按当前回合的工具序号分隔前后步骤。若桌面将补充内容写入独立用户消息，插件会按工具调用 ID 和消息 UUID 标记其位置。部分引擎只把补充内容交给正在执行的回合，不单独写入历史。此时手机保留本次访问中的本地气泡，不向桌面重复提交。

[引擎回归](../steering_darwin_test.go)覆盖工具执行期间、流已结束、超时和重复请求。长工具运行可能使本地回执先超时，宿主随后仍有机会在原轮接收。此时先查看对话，不自动补发。

## 订阅额度

已连接的 Desktop 或独立 CLI 引擎会在 Mod 读取上下文时，一并检查宿主[最近一次响应提供的额度窗口](https://github.com/anthropics/claude-code/blob/v2.1.358/mods/types/claude-code.d.ts#L18140-L18169)。手机只显示 5 小时和 7 天窗口的剩余百分比与重置时间。插件将[已用百分比](https://github.com/anthropics/claude-code/blob/v2.1.358/mods/types/claude-code.d.ts#L17680-L17699)四舍五入取整后从 100 扣除。重置时间已过的窗口会隐藏，等待宿主提供新读数。

Tapit 只根据 `$.session.usage().rateLimits` 判断，不读取登录信息、请求账户接口或唤醒引擎。API 密钥模式下通常没有订阅读数，网关的 `spend_limit` 也不会显示。多个在线引擎报告相同的额度周期和重置时间时，各周期取较低的剩余百分比。没有有效读数、周期集合不同或重置时间冲突时，手机隐藏额度。其他设备产生的用量要等本机宿主收到更新后才能反映。

## 模型和思考强度

- 会话的可选项来自引擎 `$.config.list()` 的模型行和下述模型选择配置。强度按[官方支持范围](https://code.claude.com/docs/en/model-config)及 `maxEffortLevel` 限制。模型别名解析、账号额度、组织政策和最终降档由宿主决定。本机 Magpie 的公开元数据与显式登记的远端网关使用不同的发现方式，见下文。引擎未提供选项时仍可按默认设置发送。
- `model.read` 读取当前会话自己的选项。在 Desktop 的 `get_session("self")` 与引擎 `$.session.model()` 一致时，报告当前模型和 Desktop 返回的强度。Desktop 缺少模型字段时只报告引擎读值，二者冲突则不报告。一次消息指定的选项只在该轮 `turn.step` 使用，历史里的模型取自宿主回复。宿主可能调整强度，Tapit 会隐藏无法核实的覆盖值。
- 手机可以为下一条消息临时指定模型和强度。切换模型和调整强度分别核实 `set_session_model` 和 `set_session_effort`。只有一个模型时仍可按宿主选项调节强度。空闲会话每次只改动一项。只操作当前会话，不改全局偏好。原生确认卡需在电脑处理，结果不明时刷新核实。工具只识别特定模型 ID 时可能拒绝别名。

已有会话中，手机保留尚未发送的临时选择。电脑未明确提供强度时显示「默认」，打开选择器时定位到 Medium，直接发送仍沿用电脑设置。手机主动指定的选项只作用于下一条。

插件为 Desktop 安装两个固定的单轮 Skill，在来源隐式档位与所选档位相同、目标默认值可能不同时使用。只允许插件发起，不给模型增加工具授权。模板只展开一次性标记。插件核对原文、模板与首步档位后才确认提交。模型输入末尾可能多一个换行。宿主未提供匹配命令时，仍会过滤已知冲突的档位。

### 第三方模型

本机 Magpie 可以用数字别名、带 `.anthropic.claude-…` 的别名或供应商部署 ID 表示同一个模型。Tapit 保留桌面菜单中的完整 ID。核对公开元数据时才去掉末尾的 `[1m]`。例如桌面提供 `team/claude-opus-5-5[1m]` 时，只有网关用 `team/claude-opus-5-5` 查询后返回了目录中的 `team/claude-opus-5.5`，才能使用该记录。显示名和版本相似都不足以确定路由。

在已经核实的本机 Magpie 会话中，Tapit 还会按原名查询 Claude 内置别名。仅当单项接口明确返回 404 时暂时隐藏该选项，之后自动复查。超时、拒绝访问、服务错误或不完整的目录都不能证明模型不存在。版本号来自实际部署 ID 或已核实的名称，不根据别名推断。

部署身份由本机目录与单项详情的 ID 核对。显示名允许常见标点和重名，重名时选择器另列路由 ID。显示名缺失、过长或含敏感内容时保留原有名称，已核实的推理档位不受影响。

只有当前引擎已提供的选项才会出现在菜单。强度取引擎策略、公开目录和单项详情的交集。只提供单一强度时，手机显示该值。元数据在四分钟后开始刷新，五分钟过期，明确冲突的映射立即失效。新建时，已核对的部署还必须通过目标项目的选项和权限检查。在新引擎确认所选模型、强度之前，Tapit 保留首条消息正文。

`tapit doctor --json` 的 `cc_creation.native_models` 是所有活跃引擎报告的不同 ID 总数，可能同时包含内置选项、别名、供应商部署。用 `picker_counts` 分别查看各引擎的总数、别名、内置项、部署、已匹配目录的部署、有强度数据的选项和可用于新建的选项。这些计数不带会话标识、目录或模型名称。

在 Desktop 工具说明和权限允许时，优先使用原生选择器报告的部署。当前宿主只提供校验诊断。插件给当前会话的 `set_session_model` 传无效 ID `/`，核对前后读值，确认没有变化才使用返回的清单。成功缓存 5 分钟。工具需要确认、返回格式不匹配或不含当前模型时沿用其他来源。按引擎公布的全局上限和 `modelSettings` 单模型上限中较低者筛选。工具校验是一条与版本有关的路径，不能代替供应商的实际能力说明。

Claude Code 2.1.348 的 `$.config.list()` 可能只列出内置项。插件按键读取 [`modelPicker` 和 `availableModels`](https://code.claude.com/docs/en/settings-reference#modelpicker)，保留 `replaceBuiltInOptions` 选择规则，同时兼容只配置了 `availableModels` 的会话。还支持[单个自定义模型](https://code.claude.com/docs/en/model-config#add-a-custom-model-option)的 `ANTHROPIC_CUSTOM_MODEL_OPTION`。默认不扫描环境、读取账户文件或请求网关目录。只有网关内部知道的条目可能不在菜单中。

CC Mod 从桌面目录获取模型选项，支持 `bedrock/us.anthropic.claude-opus-5` 等版本化路由，以及本地明确列出的 `gateway/group/sonnet` 这类分组别名。第三方条目仅传 2 至 80 位的简短 ASCII 模型 ID，可带一级供应商前缀、数字版本号、`@500k` 等数字变体和一个 `[1m]` 上下文标记，例如 `deepseek-v4.1-flash-ioa`、`magpie-cursor/grok4.7` 和 `hy4`。大小写与斜杠保留，不发送自定义标签、说明或设置对象。网址、资源 ARN、带空格的名称、长随机串和疑似敏感字段会被过滤。请避免把个人或账户信息写在模型名称里。

使用公开模型目录时，可在接入命令中加上 `--model-origin`。只填实际网关的 HTTPS 源，可包含端口。HTTP 只接受本机回环。不要传用户名、密钥、路径、尾斜杠、查询参数或完整接口地址。

```sh
tapit connect cc --project "$HOME/personal/project-a" --model-origin https://gateway.example
```

- 指定的源保存在电脑端的接入配置中。只有已绑定的 Desktop 会话可以查询。插件按键读取 `ANTHROPIC_BASE_URL` 做匹配，只接受同一源或多一个尾斜杠。已有 `modelPicker` 或 `availableModels` 时优先使用本机配置，未明确开放目录时不发请求。
- 插件异步匿名请求 `GET /v1/models?limit=1000`，无用户请求正文、会话 ID 或认证头，不跟随重定向。成功或失败都按会话缓存 5 分钟。拒绝访问、超时、返回分页、当前具体模型不在结果中时保留原有本地选项。只有可以辨认的版本化 Claude 路由参与自动发现，显示名称和说明不会传给手机。这无法保证所有部署都与桌面菜单完全一致。
- 不读取网关密钥或套用桌面登录态。需要鉴权的网关可沿用明确配置的模型列表。

未声明已知能力的第三方模型只提供默认强度。显式配置了 `behavesAs` 时可按对应版本提供引擎支持的强度。该字段不证明上游实际执行了某一强度，也不保证 Desktop 把两个不同的模型 ID 视为同价或同一系列。

### 从手机发起新建

开启 `--native-create` 后，手机可在已登记的目标项目下发起新的 Desktop Code 会话。首次信任由 Desktop 处理。

在实测的 2.1.358 引擎中，模型创建会话会命中内置询问规则。插件只在上面已开放新建、用户本人又在用户级或本地设置中精确允许 `mcp__ccd_session__start_session` 时，才对该内置规则接受已配对用户直接发出的创建操作。用户级工具规则也会影响其他项目中的 Claude Code，不能只限 Tapit。接入和升级均不会自动添加规则。撤销时移除自己为此添加的那一项即可。明确询问、拒绝、受管上限或来源无法区分时仍不开放。文件、命令和其他工具的审批流程不变。

手机新建支持按需唤醒。Desktop 重新运行且没有活动引擎时，普通列表请求只返回已核实的会话代号。手机点「新建会话」才请求一次准备。Tapit 尝试打开最后一次提供索引的原会话或指定入口。若未绑定，会先打开不带目录、任务或消息的 Code 空白页，再返回同一 ID。这会改变桌面当前页面。等入口重新上线并通过创建检查后才允许发送。没有旧入口时仍需在 Desktop 建立一条。可以用 `tapit --json doctor` 核对 `cc_creation`。

### 新建会话时选模型

同时启用 `--user-plugin` 和 `--native-create` 时，可从原生目录选择与发起会话不同的模型和强度。要求 Desktop 原生工具和目标项目允许这项操作，包括 `set_session_model`、`set_session_effort`、查看和分离目标。Tapit 不会在接入时自动添加这些用户级允许规则。

发起方用一次性标记创建新会话，核实 ID、项目、父子关系与分离状态。未脱敏时标题已含首条内容的短摘要。目标插件在首次提交时检查本机的待处理请求，在新会话上设置选择并从宿主读回，再领取一次正文。首个模型步骤核对同一引擎、轮次和选项。目标插件没有成功加载时，宿主仍可能处理初始化标记。设置不能确认时可能留下一条未完成的会话。请先查列表再决定是否重新发起。

如果 Desktop 将新会话的强度设为来源会话的档位，已核实的 Magpie 别名可通过引擎的单轮参数应用手机指定的强度。Tapit 在交付正文前和首个模型步骤核对部署、允许档位、桌面原值及本轮请求，后续轮次仍使用桌面设置。`tapit --json doctor` 的 `cc_creation.attempts.last_failure_stage` 仅记录最近取消时的阶段，不记录消息或模型请求。

不具备上述条件时，原生直接创建仍按各项能力和发起方的选项限制。只有实际提供的组合才可选。

| 可用空闲入口 | 可供首轮选择的范围 |
| --- | --- |
| Opus | 当前精确 ID、菜单中同家族的其他精确 ID、Sonnet 和 Haiku |
| Sonnet | 当前精确 ID、菜单中同家族的其他精确 ID 和 Haiku |
| Haiku 或 Fable | 当前精确 ID 和菜单中同家族的其他精确 ID |
| 第三方模型 | 已核实的当前完整 ID。授权范围内有多个空闲第三方会话时，分别提供各自的入口 |

这些范围取自 Claude Desktop 20.3155.1 随附的 `ccd_session.start_session` 工具说明及[公开模型价格](https://platform.claude.com/docs/en/about-claude/pricing)。`fresh` 本地启动只接受同家族或更低档的选择。宿主可能忽略更高档的选择。Tapit 排除 `best` 和 `opusplan` 等自动路由别名。若菜单只列出目标家族的 `sonnet` 或 `haiku` 别名，会传入该别名，并核对子会话返回的家族。指定完整模型 ID 时要求返回完全一致的 ID。供应商或 Desktop 版本也可能拒绝别名。

Mod 先用 Desktop 只读权限检查核实每个已登记项目的创建能力，不向模型发送试探消息。遇到通用权限询问时，不通过插件 MCP 调用替用户回答。明确允许后，Mod 才会报告允许新建的项目范围。电脑取该范围与当前项目清单的交集，并优先本项目入口。多个空闲入口时，`start_models` 汇总各入口能独立承接的模型和强度组合。每次只挑选一个确实报告过所选组合、当前仍可用的入口。创建前再次核对父会话、目录、引擎、模型及强度。在直接创建路径中，一次 `start_session` 带上首条正文和选择，创建后通过 `get_session` 复核子会话。Tapit 不改写父会话模型，不发送占位请求或自动重试。Desktop 仍可能把子会话的输出送入父会话。创建未确认时，请先在桌面核对是否已经启动。

[官方 CLI 的 `--desktop` 参数](https://code.claude.com/docs/en/cli-reference)只支持打开目录或接续已有会话，不能同时传入新正文和 `--model`。目标插件尚未加载时，可打开能提供所需模型的 Desktop 会话作为入口。

### 首轮权限

同时使用 `--user-plugin`、`--native-create` 和 `--desktop-modes` 且可按上文方式核实首条消息时，项目才可能提供 `start_permissions`。可单选权限，也可以一并指定模型和强度。发起会话只提交一次性标记和通用标题。新会话确认自身已分离、项目与引擎匹配后，才在自己的 `self` 上检查原生权限工具。需要改变时只调用一次。桌面记录和引擎模式一致、版本匹配后才放行正文，首个模型步骤还会复核。来源不支持或目标拒绝时不会自动换模式发送。若原生会话已经创建，请先在桌面核对。

### 原生归档与删除

需要另一条已绑定的空闲 Desktop 会话，对目标 ID 的 `archive_session` 或 `delete_session` 工具检查必须为允许。两种操作都需用户确认，仅限已核实的本地空闲会话。工作树、未分离的子会话和独立 CLI 不提供这些操作。归档后读取原生归档标记，删除前后对照包含归档的完整原生目录。宿主仍可拒绝或要求电脑确认。结果不明时不重试，不直接改写桌面历史或项目文件。

上述新增路径由合成 Mod 和隔离桥接测试覆盖，实际可用性取决于 Desktop 版本及原生工具授权。

## 权限与实现

- 默认只读。Mod 从 `$.state.get({plugin:'engine',key:'mode'})` 读取模式和版本，随本机会话心跳上报。会话未激活、当前引擎不支持读取、模式未知或最新样本超过 2 秒时，Tapit 返回不可用。
- `--permission-switch` 只允许空闲会话从手动模式进入计划模式。宿主必须提供并允许原生 `EnterPlanMode`，提交后另一次心跳确认 `plan` 和新版本才报告成功。退出需在桌面确认。Tapit 不更改用户默认偏好。
- `--desktop-modes` 通过 Desktop 当前会话的 `set_session_permission_mode` 切换普通模式，先检查工具权限，再读取新模式及版本。提升权限仍可能需电脑确认。
- 用户级插件配合 `--desktop-modes` 还会注册 `ExitPlanMode` 的两条命令 Hook。根据 [Claude Code 文档](https://code.claude.com/docs/en/hooks#exitplanmode)，终端 `/plan` 可能改为直接进入规划模式。保持 Tapit 可执行文件在安装路径。Tapit 只对手机主动发起且能核实为空白的本次退出开放二次确认。有计划或证据不足时保留桌面审阅。退出后按电脑实际模式回读，可能恢复 Auto。
- **Desktop 的权限决定**。Mod 在六种模式下都保留宿主的原始决定。只有真实 `PermissionRequest` 能产生审批卡。工具预检、丢失的心跳和过期的回执都不能生成审批。无法核实的询问继续由宿主处理。参见[隔离对照](../mode_commands_darwin_test.go)。
- `--command-root DIR` 只限定手机可处理的 Bash 请求。主会话、当前目录和项目根必须匹配。宿主发出可核实的原生询问后，手机可以处理含引号、重定向、管道或 `&&` 的单行前台命令，完整命令最多 5,000 字节。复合命令只提供单次决定。含不可见控制字符、后台运行或参数发生变化的请求仍由电脑确认。目录只约束发起位置。
- `--stop-all` 需有活跃且支持 `TaskStop` 的 Mod。只处理当前主轮次以及同一目录中由 Mod 观察并核对归属的 Bash 和本地 Agent。前台调用走 `tool.run` 取消，后台任务按宿主发回的任务 ID 逐项停止。不会扫描或强杀系统进程。旧轮次、其他项目、插件自行创建的任务、团队成员及无法建立归属的进程不包含在内。未确认的任务可能仍在运行，请回桌面核对。普通中断保持只停止主轮次。
- 默认使用本地 [插件作用域](https://code.claude.com/docs/en/plugins-reference)，会更新各项目 `.claude/settings.local.json` 的插件声明和 Claude 插件注册表。注册命令使用临时 HOME、最小环境和 macOS 沙箱限制文件、网络和账户服务访问。沙箱不可用时停止安装。插件由 Desktop 自己运行，使用已配置的推理服务，可能消耗现有额度。
- 远程发送本身允许 Agent 在当前桌面权限内执行工作。请只配对可信设备并授权合适的项目。审批默认关闭。可用 `--write-root` 指定一个已选项目的根目录，接收其直接子文件的 `Write` 请求。仅限简单 ASCII 文件名，`.txt` 或 `.md` 后缀，内容最多 4096 个 UTF-16 单元。审批时复核目录和目标文件身份及元数据。链接、非普通文件和明确的宿主拒绝不能通过 Tapit 放行。其他操作仍遵循原生权限。这个选项无法限制整个 Agent 的文件系统权限。
- `--edit-root DIR` 单独允许审查一个已选普通项目根目录下的单个现有源码文件。仅限简单 ASCII 文件名和源码后缀、非可执行、无链接、最多 256 KiB 的 UTF-8 正文。旧文必须非空且只出现一次，不支持 `replace_all`。新旧文各最多 4096 个 UTF-16 单元，差异最多 16 KiB。手机收到带上下文的 unified diff。目录或文件身份、正文摘要或参数变化会使审批失效。会拒绝隐藏路径、控制字符及常见敏感文件名或差异标识，仍需人工检查正文。最终写入由 Claude Code 执行，Tapit 无法锁住整个文件系统。
- Claude 的单个 `Edit` 调用只操作一个文件。多个独立调用没有共同的原子审批，Tapit 不把它们合并。单次编辑、文件和命令审批相互独立。新范围默认关闭。经授权后由宿主将已确认的原生项目规则写入本地，Tapit 不编辑 Claude 的设置文件。
- **macOS 用户级原生审批**。`--user-plugin` 按指定的审批根分别为 Write、Edit 和 Bash 注册 PreToolUse、[PermissionRequest](https://code.claude.com/docs/en/hooks#permissionrequest)、PostToolUse 和 PostToolUseFailure。命令以参数数组调用同一安装位置的 `tapit cc-native-hook`。普通 Manual 模式、受支持的主会话、可核实的本地项目及原生询问均匹配时，手机与桌面可以对同一次询问作答。单次允许或拒绝均会使旧卡失效。原生策略、其他插件要求的询问和无法核实的请求仍由桌面处理。
- **身份与恢复**。普通 PermissionRequest 不一定有调用 ID。桥同时核对 Mod 和外部钩子的引擎、会话、项目、轮次、调用、原文及目标。相同输入重复出现时，无法区分的后一次保留在桌面。其他独立调用仍可单独审查。重载后只核实原生等待，重启服务后只能由同一未决定回调恢复。审批引用可更新，旧决定不会生效。出现断桥、重载或换进程时，手机需要重新确认。临时标记不保存决定或正文。
- **有效期**。等待时间由宿主决定。外部钩子的命令超时配置为 24 小时，这是配置上限，未通过 24 小时实测。项目 Mod 只有收到身份匹配的原生权限事件时才会等待。普通工具检查超时不会生成过期审批或继续任务的入口。
- **继续任务**。手机只在确有中断或原调用超时且已核实对应批次结束时才允许用户提出继续。派发只发一条新消息，拒绝也不会自动重试。插件会识别宿主 [prompt.submit 的明确拒收](https://github.com/anthropics/claude-code/blob/v2.1.358/mods/types/claude-code.d.ts#L14047-L14091)，保留手机草稿。每个会话仅留最近一次阻止继续的轮次摘要，用于跨设备去重。
- 私有 Unix 套接字位于 Tapit 的 `cc` 目录，不监听 TCP。依赖同一操作系统用户账户的隔离。历史来自 `$.session.messages()`，仅取用户和助手的可见文字。常见宿主指令会被隐藏，历史正文中用户主动包含的敏感信息仍可能对配对手机可见。程序不解析登录文件、令牌、CLI 对话库或桌面私有数据库。
- Mod 在下一轮前保留当前回答的结束快照，最多 240,000 个 Unicode 码点。遇到断线或缺块时按需重传。若正文前缀变化，每台手机的下一次读取都会重置。超长或重传仍不完整时显示截断提示。历史页另有单条 12,000 个 UTF-16 单元及整帧上限。升级后请重载 Mod。
- [历史行](https://github.com/anthropics/claude-code/blob/v2.1.355/mods/types/claude-code.d.ts#L17376-L17422)不含时间。插件用宿主时钟记录主轮次开始和结束的时刻，确认本轮回答后，按行 ID 和正文匹配提问和最终回复。整轮耗时仅来自 [`turn.complete.durationMs`](https://github.com/anthropics/claude-code/blob/v2.1.355/mods/types/claude-code.d.ts#L21389-L21412)。插件只在内存保留最近 300 条消息的附加信息，重载前的记录、未确认的回复和缺乏行 ID 的旧宿主不会补填时间。
- 包含本机未归档的 Desktop Code 会话，已核实的 Git 工作树按主仓归组。首次查询 2,000 条，结果满页时扩大读取窗口。受宿主可返回的记录和本地通信大小限制。手机每页读取 50 条并继续翻页。宿主工具、深链和第三方模型别名可能随客户端版本变化。模型来源参考 [Claude Code 的 Mod 类型定义](https://github.com/anthropics/claude-code/blob/v2.1.355/mods/types/claude-code.d.ts)。

### 审批范围

macOS 用户级插件配合显式项目和[接入选项](../../../../docs/installation.md#接入选项)提供以下能力。先核对当前项目、主会话、原始提案及最新状态。手机只回复引用与选择，不生成权限规则。

- 按完整 Bash 命令授权当前会话或保存为项目本地规则。用户明确选择会话时，仅将宿主提出的精确命令收窄至本会话。沙箱外命令需另行开放并单次确认。
- 已授权专用目录中的普通文本文件可触发只读或读写选项。Read 限精确递归只读建议，Write 或 Edit 需同时匹配已登记目录、文件及原生建议。二次确认后由宿主施加仅本会话的目录规则，作用范围包括子目录和其中的其他文件。不切换整个会话的权限模式。
- WebFetch 可仅允许本次，或把原卡提供的精确主机保存在当前项目。Bash 的沙箱网络询问仍留在桌面。插件若连续确认当前轮等待权限且无可答卡，只向手机报告等待状态，不传推测的原因、域名或决定。
- 已安装的宿主规则仍由 Claude 管理。Tapit 不保留可复用的授权决定，不根据上次命令内容自行放行。对同一条命令，只有新的原生询问才能产生新的手机卡。

### 目录审批

新接入的用户级插件可跟随原生 Read、Write 和 Edit 请求，无需预先登记所请求的目录。使用固定目录选项时仍按相应的旧范围处理。自动发现项目可以接收原生文件审批，发现项目本身不会赋予访问权限。只有同一请求有效，才会用手机确认的相对层数生成本会话的一条递归规则。不会把原卡中顺带提供的权限模式切换一起提交。

如果手机没有收到卡片，请先核对会话、项目范围和电脑端是否仍在等待同一项请求。

## 版本维护

`tapit plugins upgrade cc` 按已经授权的项目，调用本机插件管理器更新并核对安装缓存。`tapit plugins list` 的 `current` 表示磁盘版本已匹配。旧引擎是否已经重载需要在桌面会话核对。参见[升级说明](../../../../docs/installation.md)。

## 开发和构建

[入口模块](src/hooks.mjs) 登记宿主事件。[状态](src/state.mjs)、[会话绑定](src/binding.mjs)、[心跳](src/heartbeat.mjs)、[传输](src/transport.mjs) 分别维护当前引擎的上下文。使用 Node.js 22 在本目录执行以下命令。安装时 Go 直接嵌入生成的 `register.js`，用户电脑无需运行构建脚本。

```sh
node build.mjs
node build.mjs --check
node --test register.test.mjs
```

只编辑 `src/*.mjs`，然后一并提交生成文件。新增模块须列入 [构建清单](build.mjs)。使用单行具名导入，在文件末尾列出具名导出。宿主会静态检查各个 Hook 和 `$` 上下文的调用，因此处理函数要保留顶层声明。构建过程保留声明名，验证每个内部导入及唯一的设置占位符。

- [输入校验](src/inputs.mjs) 只投递已知字段。新增宿主注解可忽略，既有字段的大小写冲突、会改变操作的参数和审批期间的输入变化会阻止授权。原始 JSON 重复键在 Go 入口校验。
- [审批](src/review.mjs) 要求首次等待时绑定审批编号，决定后核对同一请求的收件回执。缺失编号或回执时不执行手机许可。原生审批的事件绑定由 [原生调用模块](src/native.mjs) 处理。
- [退出规划模式](src/plans.mjs) 仅缓存菜单提示，最长 1 秒。实际操作前两次核对当前宿主策略。每次读取待确认的计划状态都重新检查文件。
- [增量发送](src/deltas.mjs) 每个步骤最多并行发送一批可见文字。传输中到达的片段会合并，宿主逐帧输出照常继续。步骤结束时等待最后的批次，轮次或会话切换时丢弃尚未发送的旧内容。心跳仍按完整结构发送，最终回复按需补齐缺块。

## 离线回归

在仓库根目录可用 `TAPIT_TEST_CC_BINARY="$(command -v claude)" go test -tags cc_offline -count=1 -run "^TestOfflineClaudeSteer$" ./internal/agents/cc` 检查中途引导。也可以指定 macOS 上可信的 `claude.app/Contents/MacOS/claude`，测试会把整个应用束复制到隔离目录。模型服务和桌面工具由回环测试程序提供。

真实引擎与模拟桌面工具的审批回归可以用 `TAPIT_TEST_CC_BINARY="$(command -v claude)" go test -tags cc_offline -count=1 -race -run '^TestNativeClassicApproval$' ./internal/agents/cc` 在 macOS 沙箱中启动。可设置 `TAPIT_CC_CLASSIC_WAIT=32m` 并添加 `-timeout 35m` 测量客户端离线。该测试要求引擎实际投递这些事件。

在仓库根目录运行 `go test -race ./internal/agents/cc` 和 `node --test internal/agents/cc/mod/register.test.mjs` 即可验证合成输入和并发边界。macOS 还可用可信的原生 CLI 执行真实引擎回归。需要可用的 `sandbox-exec`，测试不会安装插件或注册服务。

```sh
TAPIT_TEST_CC_BINARY="$(command -v claude)" go test -count=1 -race -tags cc_offline -run '^TestOfflineClaude$' ./internal/agents/cc
```

加环境变量 `TAPIT_TEST_CC_LONG_WAIT=1` 会额外等待 125 秒，验证重连后同一审批仍可使用。

已用 Claude Code 2.1.348 在临时 HOME 装载生产 Mod。沙箱仅允许固定响应的回环服务和测试私有套接字。真实引擎回归覆盖模型请求参数、Bash、Write、Edit 单次允许与拒绝、中断待批 Write 后旧请求失效、70,002 码点中英文及 emoji 回复在桥接中断后恢复、进入计划模式及回读。另在隔离 CLI 实测主轮与子 Agent 各自的前台和后台命令停止，独立对照进程继续运行。

Desktop 的 MCP 请求按应用自带的公开工具说明构造。测试里接收这些请求的 Desktop 工具由本地夹具提供，覆盖首轮参数及子会话校验、单项模型或强度修改、等待原生确认的模式变更。跨模型测试使用两个真实的 2.1.348 引擎。唯一的父引擎运行 Opus 5.5，夹具捕获一次 `start_session`。测试将捕获的首条正文、`sonnet` 和 `low` 原样交给另一个隔离引擎，核对回环服务仅收到一条对应的 Sonnet 5.5 低强度主请求。测试没有启动图形界面、连接实际账户或调用真实模型。Desktop 自身是否接受别名、实际弹卡及新建子会话仍需在授权的 Desktop 环境验证。

第三方测试另启一组隔离引擎，父会话仅有 `availableModels`。核对 `hy4` 同 ID 首轮，验证三种示例 ID 在真实引擎发出的请求与历史回读中一致。回环服务按收到的模型名返回固定文本，无法验证第三方服务是否实际提供该模型或执行了请求的强度。
