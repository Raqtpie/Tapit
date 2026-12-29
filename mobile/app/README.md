# Tapit Mobile

React Native + Expo 的 iOS 和 Android 客户端。`index.ts` 加载正式应用入口。初次使用需要扫描或导入 `tapit pair` 生成的二维码。工程中没有内置账号、模拟聊天列表或用户凭证。

- [原生协议](../../protocol/README.md) · [桌面配对说明](../../docs/pairing.md)
- [English setup guide](../../docs/getting-started.md#android-app) · [本机试用](../../docs/installation.md#本机试用)

## 构建

在本仓库中构建，保留根目录的 `go.mod`、`protocol`、`internal/security` 和 `internal/transport/relay`。本机验证用 Node 22.23.2、npm、Expo 58、React Native 0.88.2、Go 1.26.12、JDK、Android SDK、NDK 27.1.12297006 和 Android 15 arm64 模拟器。JS 依赖固定在 `package-lock.json`。手机端需要自定义原生模块，Expo Go 无法加载。

```sh
cd mobile/app
npm ci --ignore-scripts
npm run check
npm test
go test -race ./native
npm run release:android
```

### Android

[正式 APK](https://github.com/Raqtpie/Tapit/releases/tag/v0.2.0) 的应用 ID 是 `io.github.raqtpie.tapit`，0.2.0 的 `versionCode` 为 4。后续公开升级包必须保留这个应用 ID 和正式签名，并递增 `versionCode`。请核对[证书指纹](../../SECURITY.md#android-releases)。自行构建的版本使用自己的签名，请勿尝试覆盖官方安装。

`npm run release:android` 使用已安装的 Expo 模板生成 Android 工程，构建 ARM64 安装包，启用 R8、资源裁剪和 JS 包压缩。已有完整 Gradle 缓存时可用 `npm run release:android -- --offline`。日常调试可用 `npm run android`。

默认产物为 `android/app/build/outputs/apk/release/app-release-unsigned.apk`，可用于检查包体和依赖，安装前需要签名。Release 不会使用 debug 密钥。正式构建可在进程环境或本地的 `android/local.properties` 中提供以下四项。只要存在任一签名环境变量，就要求四项全部来自环境。只有四项环境变量均未设置时才读取本地属性。缺项或无效文件会中止打包。签名产物在同目录的 `app-release.apk`。覆盖安装要求签名与已安装版本一致。

| 环境变量 | 用途 |
|---|---|
| `TAPIT_ANDROID_KEYSTORE` | 外部 keystore 文件的绝对路径 |
| `TAPIT_ANDROID_STORE_PASSWORD` | keystore 密码 |
| `TAPIT_ANDROID_KEY_ALIAS` | 签名密钥别名 |
| `TAPIT_ANDROID_KEY_PASSWORD` | 签名密钥密码 |

运行 `python3 tool/check-android-release.py android/app/build/outputs/apk/release/app-release-unsigned.apk` 可离线检查 32 MB 上限、原生库的 16 KiB 对齐、JNI 入口及扫码依赖。签名包使用相应文件名。此检查不校验签名或代替设备实测。

如需 [Android FCM 推送](modules/tapit-core/android/README.md)，在生成工程前将 `TAPIT_GOOGLE_SERVICES_JSON` 设为外部客户端 `google-services.json` 路径。Expo 会复制该文件到本地生成目录并启用 Gradle 插件。默认包不包含 FCM。停用时使用新的构建目录，防止复用旧配置。请勿将配置文件、签名文件、密码或生成工程提交到仓库。

本地属性文件由构建者保管，运行清理式 prebuild 前应在生成目录之外保留本机配置。预生成后执行 `python3 tool/check-native-config.py` 校验原生设置，也可用 `--platform android` 或 `--platform ios` 单独检查。脚本不读取签名密钥或密码。

### iOS

需要完整 Xcode、iOS SDK 与 CocoaPods。在 macOS 上执行 `npx expo prebuild --platform ios --no-clean` 后再用 `npm run ios`。在 Xcode 构建阶段确保 `go` 在 PATH 中。Expo 自动发现 `modules/tapit-core`，Android Gradle 和 iOS CocoaPods 的编译阶段调用 `tool/native.sh`。根部的 `android/`、`ios/` 由 Expo 生成，平台实现位于 `modules/tapit-core/`。

## 客户端模块

文本使用 i18next、react-i18next 与 expo-localization，展示状态通过 Zustand 分区订阅。Expo 的系统栏、相册、触感、剪贴板和渐变模块负责系统交互。身份在原生层管理。扫码预览通过一次性引用移交识别结果，避免邀请字符串进入 JS。AsyncStorage 分开写入界面偏好、备注、浏览时间和步数。iOS 新安装不会自动读取旧实验版本的 Keychain 记录，需要重新配对。

## 二维码回归

先编译 Android Release。将 `TAPIT_QR_CLASSPATH` 设为编译后的 Kotlin 类目录（`modules/tapit-core/android/build/tmp/kotlin-classes/release` 的绝对路径）、ZXing core 3.5.3 和 kotlin-stdlib 的 JAR 路径，使用系统 classpath 分隔符。确保命令行可用 JDK。在 `mobile/app` 运行 `go test -count=1 -v -run '^TestAndroidQrImages$' ./native`。测试用与 CLI 相同的 PNG 生成器创建 512 张合成图，逐个核对正式 Android 解码结果，结束后删除临时文件。测试数据不包含真实邀请。

## 数据路径

1. 手机扫描二维码或在系统选择器中读取选中的二维码图片。原生模块检查一次性邀请，把目标中继和电脑公钥指纹交给 UI 核对。显示名称是手机端备注。
2. Go 端使用项目已有中继与帧编码，在 WebSocket 字节流内用 TLS 1.3 建立双向认证连接。系统信任用于外层 WSS，内层验证二维码固定的公钥、自签名、证书生命周期和名称。每台电脑的配对记录独立，Android 使用 Keystore 管理的 AES-GCM 密钥加密，iOS 代码使用仅本设备解锁时可读的 Keychain 条目。私钥材料和邀请不进入 JS 层。Android 硬件保护的是包装密钥，配对私钥由原生 Go 代码在内存中使用。
3. `src/data/client.ts` 只在前台轮询。切换电脑会关闭旧连接，迟到的回应不能写入新设备。返回前台先在原连接上查询设备和当前会话，连接失效后重新认证。短暂切换选择器保留草稿。正在上传的批次若被中断则关闭原连接，防止暂存文件在后台继续提交。会话历史和未发送正文存在内存，最近浏览只保存有限的 ID、步数与浏览时间。忘记设备只删除本机绑定和相应记录，电脑端撤销需要使用 `tapit devices revoke`。
4. 首页面向当前电脑。按 `session.activity` 能力请求每页活动摘要并按电脑、Agent、会话去重。状态不完整时显示已核实数量的下限或「—」。未读来自可用的本地浏览记录和消息步数。列表不会自动唤醒所有会话。
5. 会话页和左侧抽屉的项目行只负责折叠与展开。空项目展开显示「暂无会话」，获授权时显示新建胶囊。已打开的会话顶部按 `can_create` 和 Agent 能力显示新建加号。发送时立即显示气泡，首条消息收到宿主确认后才加入会话列表。首轮选项按电脑返回的项目能力展示。历史与增量分开处理，按电脑返回的 Unicode 游标读流。模型和思考强度按会话选择，仅用于下一轮，实投模型缺失时不推测。
6. 审批绑定当前设备和完整的五项请求标识，支持拒绝或本次允许。电脑单独开放且宿主范围可核实时，支持[本轮、会话、项目或用户级审批](../../docs/installation.md#接入选项)。过期、断线、状态未确认时禁用审批，已提交的决定不会自动重放。只有确认中断且宿主支持继续时可发起新一轮。只有已授权并报告能力时，才提供对应的关联停止。运行列表只提交核对过的主轮次。见[各 Agent 适用范围](../../docs/architecture.md#接入层)。
7. 排队只在当前前台会话、已确认前一轮正常完成时继续。断线、离开会话、审批或中断时暂停，程序退出不保留待发正文。执行结果未知时需先同步，普通草稿不自动重发。
8. 多设备同时发送时，电脑明确返回 `accepted:false`、`turn_busy` 后，手机保留草稿及本次所选模型和强度，暂停已有队列，主动重读历史和当前轮次。原草稿需要用户手动发送。审批明确返回 `accepted:false`、`approval_unavailable` 时，手机停用原请求并刷新会话，仅新收到且有效的审批可以操作。两种刷新都不唤醒 CC。旧服务返回 `rejected_or_unknown`、未知结果码或响应与操作不匹配时，仍需先核对记录。
9. Codex 的 `step` 仅在同一次向前翻页过程中有效，刷新首屏后从新游标按需加载更早消息。窗口重叠时忽略过时的响应。设备详情里的配对尾号来自 `device.paired` 的 `device_id`，用于核对 `tapit devices` 的末八位。电脑端撤销时仍使用完整 ID。
10. 用户气泡长按与铅笔按钮都可打开编辑浮层，将副本填入输入框，已有草稿时追加在末尾。取消不改变草稿。历史与运行中的任务不受影响。新进入会话及主动发送时跟随最新回复，上翻后暂停跟随。接近顶部时自动加载更早的消息，顶部显示进度，加载后保持阅读位置，失败时可在原处重试。审批提示与对应的轮次和请求绑定。

## 消息显示

[三家 Agent 的回复内容、文件权限与验收边界](../../docs/reply-content.md)

助手历史和流式回复使用相同的 [Markdown 解析](src/data/markdown.ts)和[原生组件](src/ui/AssistantMarkdown.tsx)。点按 Markdown 网页链接或带 `http://`、`https://` 的网址，会交给系统打开。流式末尾仍在生成的网址会等到边界明确或回复结束。选字、滚动和渲染本身不会打开网页。代码块和行内代码里的纯网址保持原文。

代码块、展开的命令与文件片段、源码预览和审批中的代码使用[本地语法高亮](src/data/syntax.ts)。优先采用代码块语言标签或文件名。未标语言的代码仅根据明确特征推断，无法识别时保留原文。流式代码按完整行着色，最后一行随输入显示。高亮只改变文字颜色，选区和复制保留原文。

远程图片只显示替代文本。助手引用的本机文件与图片可按需从电脑读取。任务列表不可操作。Markdown 解析过程不执行 HTML、不访问外部资源。用户消息与审批内容直接显示原文。复制获取收到的原始文本。超过 65,536 个 UTF-16 码元或结构过于复杂的回复回退为完整可选文本。依赖许可见 [Markdown 依赖声明](MARKDOWN-NOTICES.txt)。

Claude Desktop 的可视化组件、Codex 生成的图片和带可视化标记的本地 HTML 会在对应回复中显示。交互组件在隔离的离线页面中运行，支持自包含的 HTML、SVG 和内联脚本。需要外部脚本或网络服务的组件可能无法完整显示。点击展开按钮可全屏查看，文件入口可保存原件。

Android 的「打开文件」通过专用 FileProvider 提供一份临时副本的只读访问。仅在用户点「打开安装包」时发起 APK 查看请求，由系统处理安装来源授权和安装确认。当前 GitHub 分发包声明了 `REQUEST_INSTALL_PACKAGES`，如改为商店分发，请先核对[商店对该权限的要求](https://support.google.com/googleplay/android-developer/answer/12085295)。iOS 对支持的格式提供快速查看。保存操作独立于打开，原有的下载目录和分享入口保留。

只有 Agent 声明 `session.timing` 时，历史查询才加 `include_timing: true`。时间按手机当地日历显示，只有已完成且具备真实 `duration_ms` 的助手历史回复在正文上方显示整轮用时。下方仅显示消息时间和操作图标。缺失字段直接隐藏，流式消息等待宿主返回最终历史。

## 界面与宿主能力

客户端提供三栏导航、项目树、左右抽屉、悬浮强度滑轨、模型列表、排队编辑、审批卡、设备页、独立设置、中文和英文、日夜主题。首轮选项、归档、删除、过程和文件差异按宿主实际能力提供。全局默认权限、任意历史改写和唤醒睡眠中的电脑未接入。权限信息以电脑为准，缺失数据不会用示例值填充。新建设备采用二维码邀请及指纹核对。手机端不做六位数字配对，也没有全机停止入口。

## 消息、附件和会话操作

- 新建会话先选择宿主能在首轮前核实的权限。未选择时沿用桌面设置。拒绝首条消息后保留草稿和选择。宿主已创建空记录时，桌面可能暂时保留空会话。
- 正常发送直接显示用户气泡。电脑明确拒收后恢复输入，结果未知时只读核对，禁止自动补发。运行中的输出按约 960 毫秒的时间窗平滑显示，完成、中止、审批和回读历史时立即显示已收到的全部正文。
- 输入框的加号提供拍照、图片和文件选择。选择时只在手机暂存，点发送后才用当前连接分块传输。每条消息最多 16 个非空附件，合计 128 MiB。仅有附件时使用本地化的简短提示。已支持附件引导的会话可以直接发送，也能从排队列表中手动引导。上传后再次核对原会话、轮次和等待审批状态，失败时保留原文与附件，不自动补发。输入框里的附件不会随建议卡或审批发出。
- 电脑把副本保存在用户缓存目录，文件名和本机路径会随消息传给该会话。已发送的缓存约 24 小时后清理。Codex 对支持的图片另附原生图像输入。普通文件及 CC、AGY 的附件仍需宿主有权读取该路径，可能触发原生审批。清理副本不会撤销已经发送给模型或写入宿主历史的内容。
- 历史图片仅从已绑定会话的授权引用获取。文本里的路径、网址或标签不授权下载。代码块右上角可单独复制，未闭合或截断的末块等完整后再提供按钮。
- 长按已有会话，可按桌面端支持的操作重命名、归档或删除。重命名保留历史、草稿和队列。删除前二次确认，明确成功后才移除本机列表和最近浏览记录。
- Claude Desktop 的「建议任务」使用宿主原始任务 ID，启动、撤回和在此执行分别核对。「在此执行」需要先撤回原生提案，再在当前会话发送用户确认过的内容。若第二步失败，原卡可能已撤回。普通回复建议沿用点击后直接发送、保留输入框草稿的行为。

## 通知与短时续连

Android 在已连接的界面离开时尝试启动短时前台服务。最多维持 5 分钟，返回前台或断开最后一条连接时停止。系统提前中止时，应用会在返回后重连并核对当前会话。

系统通知需另行配置[电脑服务](../../docs/push-delivery.md)和[网关](../../docs/push-gateway.md)。Android 参见 [FCM 构建](modules/tapit-core/android/README.md)。iOS 在 Expo prebuild 前设置 `TAPIT_APNS_ENVIRONMENT=development` 或 `production`，同时使用支持推送的相应签名。没有平台配置的构建保留关闭状态，启动时不请求通知权限。

授权后按电脑分别选择审批和任务结束提醒。手机只保存开关偏好。点击系统通知会重新请求会话，已经处理的审批不再显示为待办。离线时在手机删除电脑，电脑可能收不到注销请求。可以在电脑撤销该设备，同时清除对应的登记和路由。

## 会话摘要和输入工具

- 点标题看原有会话详情。右上角菜单或从右缘滑入可展开摘要，查看关联对话、代码与来源。刷新时保留当前列表，收到新结果后再开放会话跳转。支持的分区由当前桌面提供。侧边会话、子会话、子智能体和聊天分支分开展示。可写目标有各自的输入框和草稿。只提供历史时隐藏输入框。返回可回到来源会话。
- 右侧摘要只展示电脑提供的 PR 关联、分支、工作树和已有文件更改。没有记录的分组会自动隐藏。
- 在空白输入框输入 / 或 ／，或从加号菜单打开命令。Tapit 快捷操作和电脑提供的命令分组。填好参数后确认执行。要发送路径或其他以斜杠开头的文字，先选择「按普通文本保留」。
- 支持侧聊的 Codex 会话可输入 `/btw 问题`，确认后在独立侧聊提问。主任务运行时也能使用，压缩和审查仍需空闲。Claude 优先使用插件实际提供的内置命令。插件未提供新建命令时，`/btw` 可以选择已有侧聊，问题只填入空草稿，由你确认发送。
- Codex 和 Claude 仅在宿主提供了当前已完成回合的原生输入建议时显示灰字。点「填入」可编辑，再单独发送。Tapit 不为此发起模型请求。未收到原生建议时，输入框保持普通样式。实际可用性取决于桌面版本及其分发的事件。
- 新对话默认使用原目录。对于支持的本地单仓库项目，在发送首条消息前可点输入框左下角「＋」，开启「独立工作树」并选择起始分支。当前仅支持配对电脑上的本地项目。Codex 使用主目录旁的新检出，起始为分离 HEAD。Claude Desktop 和 Antigravity 通过各自宿主创建。独立检出不会复制主目录的未提交改动，端口与外部服务仍可能共享。分支移动或核验失败后请检查宿主，已创建的工作树可能需要手动清理。

### 隔离验证

在仓库根目录将 TAPIT_LAB_SESSION_TOOLS 设为 1、TAPIT_LAB_DIR 设为尚未创建的临时绝对路径，运行 Go 的 TestAndroidLab。该测试使用内存状态、本机中继和模拟宿主。只给测试模拟器映射输出的本地端口并导入临时二维码。Codex 的 Atlas、Claude 的 Atlas 和 Antigravity 的 Orbit 提供不同能力，可以检查命令、子会话路由、只读历史、建议、工作树和撤回。测试结束时在该目录创建 stop 文件，删除模拟器及临时二维码。

同时设置 `TAPIT_LAB_VISUAL=1` 可在 Codex 的 Atlas 项目里打开「离线可视化边界测试」。检查 4 MiB 的 HTML 在消息内和全屏都能显示末尾的中文，点按测试按钮后状态应更新。
