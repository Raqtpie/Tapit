# Tapit CLI 安装与维护

[English](getting-started.md) · [中文首页](../README.zh-CN.md) · [部署中继](../deploy/README.zh-CN.md)

## 平台与构建

[v0.4.2 安装包](https://github.com/Raqtpie/Tapit/releases/tag/v0.4.2)支持 Apple 芯片 Mac 和 Android ARM64。Linux 可运行中继，Windows amd64 做命令行工具编译检查。三家桌面 Agent 的接入方式依赖 macOS。iOS 提供原生工程配置与源码，需要完整的 Xcode、iOS SDK 和 CocoaPods。

正式 Android 客户端的应用 ID 为 `io.github.raqtpie.tapit`。旧的 Tapit Preview 单独安装，迁移时请在正式版重新配对。正式版升级请保留原应用及其数据，直接安装后续同签名版本。

使用与桌面 Agent 相同的用户安装。CLI 压缩包只含命令行程序及文档，手机 App 和中继可另行构建。安装 CLI 只会写入程序和安装记录，不启动 Agent，也不会改 shell 启动文件或自动授权手机。

### 从源码构建

在 Mac 上准备 Go 1.26 或更高版本、Make 和 Xcode 命令行工具。在仓库根目录执行

```sh
make build
./bin/tapit install
export PATH="$HOME/.local/bin:$PATH"
tapit --version
```

`make build` 同时生成 `./bin/tapit-server`。安装命令只安装 CLI。需要独立 CLI 包时，用 `make package` 生成适用于本机系统架构的压缩包和校验文件。若只想验证基础服务，可先运行 `make smoke`，无需安装插件。

Android 需要 Node.js 22.23 或兼容版本、npm、JDK、Android SDK、平台工具和 NDK 27.1.12297006。保留完整仓库，在 `mobile/app` 中运行 `npm ci --ignore-scripts` 和 `npm run android` 进行开发调试。独立安装包请按[手机端构建说明](../mobile/app/README.md#构建)配置签名。默认构建无需配置推送。

### 从 CLI 压缩包安装

解压你信任的安装包，在解压目录执行下面的命令。文件校验用于检查内容完整性，不能单独证明发布者身份。

```sh
shasum -a 256 -c SHA256SUMS
./tapit install
"$HOME/.local/bin/tapit" --version
```

默认位置为 `~/.local/bin/tapit`。如果该目录不在 PATH 中，可以使用完整路径。命令示例中的 `tapit` 指安装后的文件，`./tapit` 指解压目录中的文件。可用 `./tapit install --bin-dir /绝对路径` 指定其他位置。Linux 缺少 `shasum` 时可用 `sha256sum -c SHA256SUMS`。

CLI 的安装记录为相邻的 `.tapit-install.json`，包含版本、二进制摘要和对应的 Tapit 数据目录。相同文件重复安装不会覆盖其他程序。若目标已被手工安装的文件或别的工具占用，请改用空目录。不要用 sudo，不要用共享可写目录。

`--home`、`TAPIT_HOME`、`~/.tapit` 按此前顺序决定数据目录。使用自定义目录时，在所有维护命令中保持一致。首次使用需要配置中继，执行 `tapit init`、适用的 `tapit connect` 与 `tapit pair`。使用公钥准入的服务器还需要登记 `tapit relay-key` 输出的公钥。

## 本机试用

只用一部开启 USB 调试的 Android 手机或一个 ARM64 模拟器即可。连接手机并在电脑上确认 `adb devices` 能看到它。如果有多台设备，请用 `adb -s 序列号 reverse …` 指定一台。

若使用发布包，在下载目录运行 `chmod +x tapit-server-0.4.2-darwin-arm64` 和 `./tapit-server-0.4.2-darwin-arm64 --listen 127.0.0.1:7788`。若使用源码构建，则在仓库根目录运行下方命令。保留中继所在的终端。

```sh
./bin/tapit-server --listen 127.0.0.1:7788
```

在第二个终端用新配置执行

```sh
export PATH="$HOME/.local/bin:$PATH"
adb reverse tcp:7788 tcp:7788
tapit init --relay 127.0.0.1:7788
tapit doctor --relay 127.0.0.1:7788
```

看到 `Relay    ok` 后，按下节接入 Agent。只想验证配对时，另开一个终端，在相同配置下运行 `tapit daemon`，再执行 `tapit pair`。此时会话列表为空属于正常情况。

测试结束后用 Ctrl+C 停止自己启动的前台进程，在电脑执行 `adb reverse --remove tcp:7788`。这个配对依赖 USB 端口转发。若要在外出时使用，请按[远程部署说明](../deploy/README.zh-CN.md)配置 WSS 中继。已有配置时用 `tapit relay-key --relay 地址` 登记公钥，用 `tapit doctor --relay 地址` 自检，用 `tapit pair --relay 地址` 重新配对。旧配对仍保留原中继地址。

## 连接第一个项目

从下表任选一项。Codex 和 Claude Code 的示例需要先进入你希望接入的现有项目。`--project` 可以重复指定，以下三条命令去掉此选项和对应参数会启用自动发现。

| Agent | 接入一个项目 | 前置条件 |
| --- | --- | --- |
| Codex | `tapit connect codex --project "$PWD"` | 结束任务后按 ⌘Q 退出 Codex Desktop。接入命令会打开原应用 |
| Claude Code | `tapit connect cc --user-plugin --project "$PWD"` | 需要原生 `claude` 命令和支持 Mod 的 Claude Desktop。插件按用户安装，Tapit 仅共享指定项目 |
| Antigravity | `tapit connect agy --project "Atlas"` | 替换为项目名或 ID。需要桌面应用运行，并能使用 `agy` 和 `/usr/bin/python3` |

macOS 默认安装用户登录服务。若你已运行前台 Daemon，请保留对应终端。运行 `tapit status` 和 `tapit doctor` 检查后，用 `tapit pair` 生成一次性邀请。在手机的「设备 → 添加设备」扫描二维码，核对信息后确认。在「会话」中展开项目并打开一条已有会话，发送一条简单消息，核对电脑端是否同步。

请保护二维码。默认有效期两分钟，电脑端不会再次弹窗确认。需要从相册导入时，用 `tapit pair --qr-file /路径/新文件.png`，正常结束后电脑自动删除生成的文件。详见[配对与撤销](pairing.md)。

需要手机新建会话时，接入时加 `--native-create`。选择「设置 → 任务进行中发送消息 → 立即引导」可在宿主支持时追加图文，也能点队列中的箭头引导当前任务。Codex 可以收到原生图片，Claude Code 和 Antigravity 收到的是文件引用，读取仍受宿主权限约束。

### 在 Mac 上使用 Codex

**在手机上使用 Codex 时，请保持 Codex Desktop 运行。** 退出应用后，手机上的 Codex 会离线。以后直接点原 Dock 图标打开即可，手机无需重新配对。用 `tapit status` 核对[连接状态](../internal/agents/codex/appserver/README.md#连接状态)。

登录项 `dev.tapit.codex` 只在当前用户的图形登录环境中设置 `CODEX_CLI_PATH`，指向 Tapit 私有目录中的启动程序。Desktop 仍用自己的环境启动随应用安装的官方 CLI。Tapit 在本机的标准输入输出和私有 Unix 套接字之间转发消息，与 Desktop 共用同一个 App Server。Tapit 不复制登录凭证，也不修改应用包。首次接入时可用 `--env` 设置[代理和时区](../internal/agents/codex/appserver/README.md#代理和时区)。

实测常规 Git 命令和 Browser Use 可用。指定 CLI 路径时，实测版本的 Desktop 会跳过 ChatGPT Sites 专用的 Git 认证助手和部分 MCP 工作目录参数。通过插件授权推送并部署 Sites 站点、保存和导出演示文稿均已验证。如果其他 Git 认证方式或工具遇到兼容问题，可先[断开 Codex](#断开接入)再使用原应用。

若已有独立的 App Server，可用 `tapit connect codex --socket /绝对路径/codex.sock --project "$PWD"` 接入。服务由你自行维护，此命令不改动桌面或登录环境。

## 查看剩余额度

打开手机的「设备」，在当前在线电脑的 Agent 下方查看剩余百分比和已知的下次重置时间。时间按手机所在时区显示。单个 Agent 超过四项时，点「展开全部额度」。可以下拉刷新，电脑端可能会复用最近的读数。 [查看含示例额度的设备页截图](images/zh-usage-dark.png)

- **Codex** 使用 App Server 返回的订阅额度。免费账号、按量计费的账号、单独购买的点数和特定模型的限额均不显示。
- **Claude Code** 使用在线插件收到的 5 小时或 7 天[订阅限额](../internal/agents/cc/mod/README.md#订阅额度)。API 密钥模式通常没有订阅读数，网关的消费上限也不会显示。
- **Antigravity** 优先显示桌面端提供的[模型组额度](../internal/agents/agy/plugin/README.md#模型额度)，无法取得分组时按模型显示。多个模型可能共用额度，不能把百分比相加。宿主没有提供周期或重置时间时，手机会省略相应信息。

缺失、过期或无法核实的读数会隐藏。Tapit 不会用会话的上下文占用量估算订阅用量，也不会把未知值显示成 0%。

升级 CLI 后，用 `tapit plugins list` 检查是否需要升级插件。等任务空闲后，用 `tapit plugins upgrade cc` 升级 Claude 插件，并在已有会话中执行 `/reload-plugins`。升级 Antigravity 插件时保持桌面和 Tapit Link 运行，执行 `tapit plugins upgrade agy`。

## 升级与版本检查

从源码升级时，先等桌面任务、审批、终端及手机发送操作结束，再在仓库根目录执行 `make build` 和 `./bin/tapit upgrade`。使用压缩包升级时也要等任务空闲。确认升级包指向正确的系统架构。在新版解压目录执行以下命令。

```sh
shasum -a 256 -c SHA256SUMS
./tapit upgrade
tapit status --json
tapit plugins list
```

也可从已安装的版本调用 `tapit upgrade --from /路径/新版/tapit --sha256 可信的二进制SHA256`。这里传可执行文件本身的 64 位十六进制摘要，不能传压缩包摘要。升级仅使用本地文件。直接在已安装的程序上执行不带参数的 `tapit upgrade` 只会按该版本同步本机组件，不会查询网络或自动下载。

- 升级会核对安装归属、文件摘要和版本，拒绝覆盖不明文件及降级。替换 CLI 和需要同步的托管副本，重启原本已加载的 Daemon。设备会短暂断线，重新同步前请勿重发操作。前台自行运行的服务需要手动重开。
- macOS 上的 Codex 更新会暂存新版接入程序，保留当前项目范围和授权。已接入 v0.2.0 的用户请按下文步骤[手动启用新版 Codex 接入](#手动启用新版-codex-接入)。更新不会自动退出或重新打开桌面。通过 `--socket` 接入的外部 App Server 不受影响。
- 新服务健康或版本检查失败时尝试恢复旧文件和原服务。回退只覆盖此次程序文件替换，不回滚 SQLite 迁移或 Agent 执行的工具操作。突然断电、强杀、磁盘故障不能保证整个过程原子完成。若报告残余锁或备份，先确认没有另一个安装进程，并保留备份作排查。

## Claude Desktop 新建诊断

Claude Desktop 更新后，手机可能仍能看到旧会话，但没有在线引擎。保持 Claude Desktop 运行，在手机点开需要的会话，等待约 20 秒。若显示未就绪，请先在电脑上打开应用，等启动完成后在手机点「重试」。此过程可能切换桌面的 Code 页面，不会发送草稿。[查看唤醒流程](../internal/agents/cc/mod/README.md#打开休眠会话)

运行 `tapit doctor`。已接入 CC 时会列出在线和空闲的桌面会话数。项目序号按照接入顺序编号，单独指定的普通对话目录排在最后。`tapit doctor --json` 的 `cc_creation` 对象只包含状态和数量，不含目录、标题、模型、规则原文或账户字段。不会启动新的 Claude 进程、发送模型消息或请求批准。未接入 CC 的电脑不显示这一段。

| 状态 | 含义 |
|---|---|
| `no_session`、`busy` | 暂时没有可用的桌面会话，或所有会话都还在忙 |
| `disabled`、`unavailable` | 没有在 Tapit 启用原生新建，或当前监听器不支持检查 |
| `checked` | 逐一查看 `projects` 的结果。至少一个空闲会话明确许可时为 `ready`。实际提交仍要核对参数和模型 |
| `ask`、`rule_ask` | 需要确认。后者表示命中明确的询问规则，不能依据它推断具体来源或账号类型 |
| `denied`、`restricted` | 宿主拒绝，或限制条件无法满足或核实 |
| `no_tool`、`unknown`、`mixed` | 没有提供创建工具、没有当前检查结果，或各会话返回的限制不同 |

展示来自本机插件最近一次检查。若在宿主调整了设置，等待约半分钟或等新会话激活后再核实。请勿为了解决某个项目无法新建而把整组 MCP 工具设成始终允许。

## 接入选项

`tapit connect agy` 默认发现本机桌面项目和普通对话，包括接入后新增的项目。只想同步普通对话时用 `tapit connect agy --general`。可以重复指定 `--project` 限定项目，或用 `--session` 仅接入一条已有会话。新建能力单独通过 `--native-create` 启用。升级保留已有范围。

`tapit connect codex` 默认发现当前及随后新增的 Codex 本地项目。加 `--native-create` 允许在这些项目中创建会话。需要限定范围时再重复指定 `--project DIR`。单独使用 `--general-dir` 时只接入指定普通对话目录。项目列表不依赖运行命令时所在的目录。详见[项目范围](../internal/agents/codex/appserver/README.md#授权与限制)。

macOS 上的 Claude Desktop Code 可让手机处理原生单次询问。使用用户级插件，按需指定审批目录。只有宿主实际发起询问时，Tapit 才转发符合接入范围的请求。只想续聊时不需要增加这些选项。以下示例同时开启单文件写入、单文件修改和前台命令三项，实际接入时按需选用，保留其他已用选项。

```sh
tapit connect cc --user-plugin --project "$HOME/personal/demo" \
  --write-root "$HOME/personal/demo" --edit-root "$HOME/personal/demo" \
  --command-root "$HOME/personal/demo"
```

若已按相同范围接入，先处理完待审批事项，再升级电脑端和插件。安装后请保持 Tapit 可执行文件在原路径。已打开的会话需等新版插件加载。只有同一次原生询问能被唯一识别时，手机才会提供「仅本次允许」和「拒绝」。任一端先处理，另一端的旧卡就失效。同一轮出现相同输入、并发调用或项目归属无法确认时，请看桌面原卡。手机没有收到卡片不代表请求已结束。

用户级插件可在 Claude Desktop 预启动的引擎接到首条消息时核对实际项目。只有成功绑定后，手机才能看到这条会话的审批。

手机主动中断后，可在原会话尝试继续。多台手机同时点继续时，电脑只派发一次，收到明确未派发回执的手机会读取最新状态。如果在 Claude Desktop 点了停止，桌面可能同时拒收插件提交的普通消息。请在桌面继续一次，再从手机手动发送保留的草稿。历史同步失败时，App 会暂停受影响的待发队列。

Antigravity 使用 Tapit Link。先处理待审批请求，再执行 `tapit plugins upgrade agy`。

引擎重启时手机暂时撤下审批，等 Link 重新核对当前步骤。原请求可能已被 AGY 取消。若整轮中断，可点「继续任务」。若 AGY 已恢复生成并结束该轮，可在原会话发消息继续。新请求一律重新决定。主动断开接入或完整目录中已没有这个会话时，手机退出对话。

请逐个接入 Agent。`connect --all` 和 `disconnect --all` 不执行批量变更。`plugins upgrade --all` 仍可升级已接入插件。旧配对继续有效，升级不会扩大原授权。需要增加权限时，应将新选项加到该 Agent 原有的完整接入命令中。

| 选项 | 适用范围 |
| --- | --- |
| `--user-plugin` | CC 由官方插件管理器在当前用户范围内只安装一次。会更新该用户的 Claude 插件设置。不指定目录时允许已配对手机接入后续打开并核实的本地 Code 项目。指定目录时仍按清单限制。不能与独立 CLI 实验并用。 |
| `--discover-projects` | AGY 和 Codex 未指定范围时默认启用。CC 可与 `--user-plugin` 和显式目录一起使用。不会增加固定的文件或命令审批目录。 |
| `--session-read-root DIR` | 将只读审批固定在指定绝对目录。Codex 目录须在显式项目内，可选本轮或本会话。CC 限已登记项目与原生 Read 精确建议。AGY 可对已登记目录第一层的普通文本文件展示本次读取和本会话递归只读两个选项，后者需二次确认。 |
| `--session-write-root DIR` | 将读写审批固定在指定绝对目录。Codex 需显式项目，依赖宿主实验权限请求。CC 要求已登记的 `--write-root` 或 `--edit-root` 发起项目及精确匹配的原生建议。AGY 的专用目录须与只读、单次文本及源码审批目录分开。 |
| `--command-file-root DIR` | Codex 需开启 `--command-approval`，并使用 `--project DIR` 或 `--discover-projects`。仅在指定目录实际属于已发现项目时提供该文件审批。允许审核命令为单个已存在的普通文本文件请求的额外写权限，用户仅能允许本次或拒绝。依赖宿主开放的实验接口，Tapit 不修改宿主实验设置。 |
| `--cli-create` | 为显式选择的 CC 项目增加独立 CLI 入口。该入口无需已存在的 Desktop 会话，支持文字和用户问答。由宿主读取自己的用户级设置。 |
| `--cli-tools` | 需要 `--cli-create` 与已明确指定的 `--write-root DIR` 或 `--command-root DIR`。工具限定在已启用的范围内，沿用独立 CLI 的权限模式，只转发确实到达标准输入输出通道的审批。 |
| `--native-command` | AGY 仅在同时指定 `--command-root DIR` 时转发能核实的原生命令卡。此选项不会强制触发询问。 |
| `--permission-switch` | Claude Code 仅支持空闲时从手动进入规划模式，退出需电脑确认。Codex 只切换允许的审核人。AGY 由宿主提供可切换的档位。 |
| `--allow-full-access` | Codex 配合 `--permission-switch`，允许在可核实的内置沙箱和完全访问之间切换。进入完全访问时会移除该会话的沙箱限制并关闭常规询问。手机需单独确认。自定义配置和宿主强制限制保持原样。 |
| `--desktop-modes` | CC 开启原生权限切换，提升权限可能还要在桌面确认。配合用户级插件会为退出规划登记 Hook。已有计划由桌面审阅，空白退出需手机二次确认。 |
| `--edit-root DIR` | 单独授权源码差异审批。指定一个已选项目的绝对路径。CC 和 AGY 限定可核实的单文件修改，Codex 支持一次请求内的多文件新建和更新。不会授予整个目录的免审权限。 |
| `--network-approval` | Codex 托管网络请求，主机和协议需要完整可核实。只处理本地环境声明的原生请求。仅在宿主发出托管请求时可操作，已用离线客机内的回环目标通过真实审批验证。 |
| `--allow-session-approvals` | CC 仅对匹配的 Bash 建议开放本会话的精确规则。Codex 还需 `--command-approval` 或 `--network-approval`，且原卡列出会话允许。AGY 的命令前缀见下行。不会写入长期规则。 |
| `--outside-sandbox-approval` | CC 和 AGY 允许复核明确的沙箱外命令。AGY 需 `--native-command --command-root DIR`。同时启用会话审批时，对符合条件的电脑端沙箱外请求遵循 AGY 自身策略，已有许可可能直接执行。仅原卡明确给出本对话选项才可复核前缀。Codex 无法可靠区分执行环境，开启后给所有普通命令加上可能在沙箱外执行的提醒。 |
| `--allow-persistent-approvals` | 允许手机二次确认宿主提出的长期规则。Codex 的用户级命令前缀可影响其他项目，CC 的 Bash 精确规则和 WebFetch 域名保存在当前项目本机设置中。AGY 配合 `--session-read-root DIR` 可始终允许读取原卡所示的单个文件路径，适用于本机当前用户的所有项目和会话。不能持久授权目录、命令或写入。 |
| `--web-fetch-approval` | CC 为 WebFetch 的 HTTP 或 HTTPS 域名请求开启审批。只展示可核实的主机，不会授权 Bash 访问网络。 |
| `--command-root DIR` | 限定手机可接收命令审批的工作目录。CC 还需明确选择 `--project DIR`，AGY 还需 `--native-command`。目录只限定发起位置。未出现宿主询问就没有手机卡片。 |
| `--command-approval` | Codex 原生命令审批，限定在接入的项目内。即使没有开启额外提醒，宿主也可能在沙箱外执行该命令。 |
| `--stop-all` | 聊天内另行确认的关联停止。CC 限当前轮及可确认的 Bash 和本地子任务。AGY 还需 `--native-stop`，仅限可核验的根会话树。Codex 限可识别的关联任务。 |
| `--write-root DIR` | 独立授权单个文本文件的操作。AGY 和 CC 支持符合限制的新建和整文件覆盖，Codex 限符合条件的新建。 |

**实时目录审批** 默认跟随宿主的原始请求。可通过 `--session-read-root` 或 `--session-write-root` 分别固定对应的目录。手机显示绝对路径，支持更改范围时会再次要求确认。接入本身不授予文件访问权。

**AGY 单文件长期读取** 需在接入时同时指定 `--session-read-root DIR --allow-persistent-approvals`，不依赖命令审批。单独升级旧接入不会开启。手机核对文件路径、全局范围并二次确认后，AGY 才保存规则。此规则按路径匹配，同路径换文件后也可能继续生效。要撤销，请在 Antigravity 的「设置 → 权限 → 高级 → 工具权限 → 文件访问规则」中移除对应路径。

CC 的固定目录、命令及 WebFetch 审批需 `--user-plugin` 和显式 `--project DIR`。命令还需要 `--command-root DIR`。选择长期规则前请核对完整内容和生效范围。断开 Tapit 不会撤回用户已经在宿主中保存的长期规则，撤销时请在相应 Agent 的设置中处理。

CC 等待电脑操作时，如果插件连续确认同一轮正在等待权限且没有可用审批卡，手机会提示「请在电脑端查看待处理请求」。提示本身没有授权按钮。电脑处理后，提示随会话状态清除。宿主未报告等待时不会出现提示。终端网络权限仍在电脑端确认，不能通过 WebFetch 的域名规则代替。

手机离线时，电脑和 Agent 需要继续运行。原生审批以宿主当前仍在等待的请求为准。CC 用户级插件用单独的原生回调等待决定，手机没有额外的倒计时。CC 独立 CLI 使用原生标准输入输出等待决定。

Tapit 服务重启后，仍然有效的原生请求需要重新核对，旧卡不能再次提交。Claude Desktop 或引擎退出可能结束原请求。只有在电脑确认本轮中断或满足过期条件时，手机才可能提供「继续任务」。点击后会尝试发起新一轮，旧授权不会沿用。桌面主动停止后，Claude 可能拒收新消息。此时请在电脑上继续。

### Claude Desktop 接入

已关联的侧边会话和子会话位于父会话的「摘要」中。返回会话列表时，手机会自动刷新。删除会话时，若 Claude Desktop 要求再次确认，请打开手机提示的会话，或在桌面侧栏查找标有「Awaiting input」的会话。处理后刷新列表，未确认结果前不要重复提交。

**启用 `--native-create` 前请留意**　桌面端可能先把新会话放在已有会话下。子会话的结果可能自动回传给父会话，触发额外模型调用。首轮结束后尝试分离也无法撤回已回传的内容。需要隔离不同对话内容时，请去掉 `--native-create`，仅接续已有会话。

多个项目可通过一次接入登记。下面的可选用户级插件会在当前系统用户范围内加载。Claude Code 自己处理设置文件，Tapit 插件按需读取已公开的模型和权限选项，网关地址与设置全文留在电脑端。只希望在指定项目里安装时，去掉 `--user-plugin`。

```sh
tapit connect cc --project "$HOME/personal/demo" --project "$HOME/personal/demo2" --native-create --user-plugin
```

如需一次登记整个 Agent，可改用下列命令。之后，凡是由用户级 Mod 核实的本地项目，已配对手机都可以连接。升级不会自动把固定目录改成自动发现。

```sh
tapit connect cc --user-plugin --native-create --desktop-modes
```

用户级插件与 `--desktop-modes` 一起使用时会在本地登记两个只匹配 `ExitPlanMode` 的命令 Hook。请保留安装时的 Tapit 可执行文件路径。根据 [Claude Code 的说明](https://code.claude.com/docs/en/hooks#exitplanmode)，终端 `/plan` 此时可能直接进入规划模式，原侧栏流程会改变。手机只对能确认无计划正文的本次退出提供独立选择，退出后读取实际模式。

CC Mod 支持在用户级插件和原生工具授权下，为新目标单独选择模型与强度。需要让手机切换权限模式时，命令另加 `--desktop-modes`。使用前请核实 Desktop 对相应操作的授权。Tapit 不自动添加工具规则。用户级授权会影响该用户的其他项目。原生模型清单使用当前会话设置工具的无效参数校验，前后比对设置并缓存清单。新建会话有可能留下初始化标记和短标题。创建未确认时先查原侧栏，避免重复。

用户级不会让未启动的桌面引擎自动常驻。Tapit 会在私有目录保存桌面上已核实的会话 ID、授权项目 ID 和目录身份。自动发现的目录路径保存在本机私有项目索引。离线会话只给出编号。手机点开旧会话或主动新建时才尝试定位原窗口，可能改变 Desktop 当前页。恢复本身不会发消息。整台电脑从未建立过可用会话时需先从 Desktop 发起一次。必须有对应的 Mod 在线才能收发消息。重连不能绕过目录信任。断开接入时清理编号索引。电脑应用可能保留历史及项目记录。

### 可选的独立 Claude Code CLI

此入口不能自动回到原 Desktop 侧栏。只在明确需要独立 CLI 执行时启用。

```sh
tapit connect cc --project "$HOME/personal/demo" --native-create --cli-create
```

手机在项目列表中选择 `demo · CLI`，打开新建页后会请求模型目录。独立会话不会自动进入 Desktop。连接时需要 PATH 中有可信的 `claude` 可执行文件。用 `--cli-tools` 时仅启用与目录匹配的授权。请先检查自己的用户钩子和组织策略，用户提供的其他 Mod 或钩子也可能影响行为。断开 CC 接入会移除 Tapit 保存的独立会话 ID 索引，保留引擎自身的历史。单纯升级不用断开。重新登记项目前请留意这一点。

CC 的 Desktop 入口中，首轮模型随项目中空闲且已接入的会话更新。只有一个 Opus 入口时也可以选当前目录允许的 Sonnet 或 Haiku。新 Mod 优先使用本项目入口，允许从其他已授权项目的空闲入口新建。第三方模型仍需一个可以核实相同完整 ID 的入口，且需 Desktop 允许实际创建操作。已有会话可按消息切换已列出的模型。Mod 读取宿主的模型选择项和限制，未声明推理能力的第三方型号沿用默认强度。首轮标题、模型与强度按创建回执复核，未知结果不会自动重试。

Codex 默认只读取权限设置。已明确授权完全访问时，允许识别 Desktop 为同一线程创建的专用可视化目录，其他项目或任意可写目录不在此范围。Desktop 仅列出部分权限选项时，桌面下一次发送可能覆盖手机选择。应以最新会话读值为准。

运行中列表的「停止全部」只提交核对过的当前主轮次，不需要 `--stop-all`。确认前后如轮次变更、出现审批或用户问题，该项会跳过。提交成功仍需以宿主实际状态为准。

系统在维护进程退出时释放文件锁。请等审批结束再维护插件。

## 插件

AGY 会话权限默认只读。运行 `tapit connect agy --session "测试会话" --permission-switch` 允许已配对手机在该会话空闲时切换请求审查、自动和极速。极速允许无限制运行命令。请替换为本机唯一的目标会话名。升级保留旧授权。原来只授权两档的用户如要开启极速，需保留原来的会话选择和接入选项并重新执行接入命令。单次文件审批需另行指定 `--write-root`。

```sh
tapit plugins list
tapit plugins upgrade agy
tapit plugins upgrade cc
tapit plugins upgrade codex
```

也可以用 `tapit plugins upgrade --all` 逐个处理已接入组件。插件来自当前 CLI 内置包，无需重新选择项目或重建手机授权。普通 CLI 升级包含 Codex 登录辅助程序。`tapit upgrade --skip-codex-worker` 跳过该组件。如果设备 Daemon 正在为其他 Agent 服务，可用 `tapit upgrade --skip-daemon` 更新 CLI 和 Codex，保留设备 Daemon 的文件和运行进程。只运行 `tapit plugins upgrade codex` 不影响 CC、AGY 或设备 Daemon。

### 手动启用新版 Codex 接入

`tapit plugins list --json` 的 `installed` 和 `running` 分别表示磁盘上和当前运行的登录辅助程序版本。同一版本号也可能有不同构建。用 `tapit status` 单独核实桌面连接。

从 v0.2.0 迁移或看到 `restart-required` 时，请在方便时完成以下步骤。如果升级 CLI 时跳过了 Codex 组件，或不确定新版是否已就位，先用新版 CLI 运行 `tapit plugins upgrade codex`。

1. 保存草稿，结束所有 Codex 任务、审批、排队消息和后台终端，按 ⌘Q 退出 Codex Desktop。只关闭窗口会让应用继续运行。
2. 在 Mac 终端用刚升级的 CLI 运行 `tapit plugins restart codex`。若旧版后台仍在运行，命令会核对归属和空闲状态。桌面尚未退出、服务仍在忙或无法核实归属时，先解决问题再手动重试。
3. 注册成功后，从 Dock 重新打开桌面应用。用 `tapit status` 确认 Codex 连接为 `ready`。无需重启 Mac 或重新配对。

| 显示 | 处理方式 |
|---|---|
| `update-available` | 查看已安装版本和内置版本。只有受管组件支持升级 |
| `reload-required` | AGY 插件文件已更新，宿主还没有报告相同版本。任务空闲后重新加载插件，必要时重开 AGY |
| `restart-required` | 已安装新构建，等待用户手动启用。没有后台倒计时 |
| `restarting` | 正在切换 Codex 登录项，完成后再打开桌面 |
| `restart-failed` | 未确认登录项切换成功。请查看 `tapit status`，确认服务状态后再重试 |
| `next-login` | 未检测到正在运行的登录辅助程序。下次启动该服务时使用已安装的副本 |
| `current` | 已安装包与内置版本一致。CC 没有运行版本回报，正在运行的桌面会话需执行一次 `/reload-plugins` 或重新启动 |
| `external` | 外部 App Server 由使用者自行管理 |
| `not-installed` | 没有该接入，不会凭空创建项目授权 |

AGY 会检查所有者标记、来源和实际副本，升级需要原侧车在线。CC 使用本机插件管理器按项目更新并比对缓存。不同 Agent 和各 CC 项目分别生效。部分失败时先看报错，排除原因后再运行同一命令。不会自动复用上次的权限审批。

## 断开接入

要断开 Mac 上托管的 Codex，请保存草稿，结束所有任务、审批、排队消息和后台终端，按 ⌘Q 退出 Codex Desktop，再运行 `tapit disconnect codex`。断开后可从 Dock 手动打开原应用。其他 Agent 连接不受影响。

## 卸载

```sh
tapit uninstall
```

如果仍有 Agent 接入，默认会拒绝卸载。可以先逐个执行 `tapit disconnect agy`、`tapit disconnect cc`、`tapit disconnect codex`，也可在所有任务结束后使用 `tapit uninstall --disconnect`。已接入托管 Codex 时，同样需要先退出 Codex Desktop。命令会依次解除当前配置的 Agent 接入并移除 Tapit 登录服务、CLI 和安装记录。部分解除失败时，已经解除的接入不会自动恢复。

**卸载保留本地数据和手机授权。** 若希望旧手机永久失去权限，卸载前先执行 `tapit devices` 和 `tapit devices revoke <设备ID>`。重装并使用同一个 Tapit 数据目录后，仍授权的手机可重新连接。已解除的 Agent 接入需重新执行 `connect`。只想暂停后台设备服务，可单独执行 `tapit daemon uninstall`。

macOS 二进制未使用 Apple Developer ID 签名或公证。如果系统限制运行下载的程序，可以按本文开头的步骤从源码构建。

## 手机回答 Agent 的问题

手机可在原会话授权范围内回答 Agent 的问题。此功能与文件或命令审批独立。可用 `tapit plugins list` 查看本机插件版本。Codex 使用共享 App Server。请等问题处理完再重启 Agent。
