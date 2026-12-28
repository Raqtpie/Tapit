# Android 推送

## 构建

默认不打包 Firebase Messaging。未配置时，`pushStatus(true)` 和 `pushStatus(false)` 都返回 `{platform:"fcm",state:"unavailable"}`，不会申请权限。已有普通构建缓存即可离线编译。

需要推送时，在干净的构建目录中将 `TAPIT_GOOGLE_SERVICES_JSON` 设为与应用包名匹配的外部 Android 客户端 `google-services.json` 路径，再从 `mobile/app` 运行 `npm run release:android`。服务账号密钥只供网关使用，严禁放入 App。改变或移除配置时用新的构建目录。

Expo 的 `tool/withMobileRelease.cjs` 负责复制文件、启用 Google Services 插件、注册非导出服务和点击入口，并设置 `tapit.fcm.enabled`。Gradle 只在开关开启且生成目录中存在客户端配置时选择 `src/fcm`。未开启时选择 `src/noFcm`。带推送版还需要缓存 Google Services 插件、Firebase Messaging 25.0.2 和相关依赖。[Firebase Android SDK 版本说明](https://firebase.google.com/support/release-notes/android)

## 行为

- `pushStatus(true)` 只供用户主动开启推送时调用。设备有 Google Play 服务时才检查权限。Android 13 及以上首次开启需要系统通知权限。已关闭应用通知或关闭「审批与任务更新」渠道时会返回 `denied`。`openPushSettings()` 打开系统通知设置，较低版本回退到应用详情。
- `pushStatus(false)` 不弹窗。系统已授权而用户尚未主动订阅时可返回 `granted` 且没有令牌。首次明确开启并成功取得令牌后才开启 SDK 的自动刷新。此前关闭 FCM 自动初始化与分析收集。[Firebase 初始化说明](https://firebase.google.com/docs/cloud-messaging/android/get-started)
- `onPushToken` 只发送空信号。JS 进入前台或收到该事件时，对已订阅设备调用 `pushStatus(false)` 读取当前令牌。系统权限被撤销后，`denied` 也可能带有 SDK 当前可取的令牌，供注销使用。SDK 不保证返回已轮换的旧令牌。设备或配置不可用、获取令牌失败时不要新建订阅。
- 网关只发送 HTTP v1 高优先级数据消息。`data` 只含 `event` 和 `route`。事件限 `approval`、`done`，路由限 32 位小写十六进制。禁止附带 `notification`，否则后台消息可能由系统直接展示。[Firebase 消息接收说明](https://firebase.google.com/docs/cloud-messaging/android/receive-messages)
- 本地通知只含固定的中英文提示。没有正文、设备名、会话名或批准按钮。每条消息使用独立、不可变、单次有效的 `PendingIntent`。只有点击才把路由加到内存队列，最多保留最近 32 次。启动时和收到 `onPushRoute` 空信号时，循环调用 `takePushRoute()` 到返回 `null`，再由应用通过已认证连接查询。路由不进入公开链接，也不表示用户同意任何操作。

## 验证

在本目录可独立运行队列和载荷的 JVM 回归。需要 JDK 和 Kotlin 命令行。

```sh
out="$(mktemp -d)"
kotlinc src/main/java/dev/tapit/core/PushInbox.kt test/PushInboxTest.kt -include-runtime -d "$out/inbox.jar"
java -jar "$out/inbox.jar"
```

带推送实机验收需使用专用测试项目和装有 Google Play 服务的设备。应分别核对初装未授权、拒绝、允许、系统设置撤销和令牌轮换，再用两条不同路由的数据消息核对前后台通知、冷启动和连续点击。仅执行上述离线测试不能证明 FCM 已送达。
