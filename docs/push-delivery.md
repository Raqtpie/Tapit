# 电脑端推送配置

推送默认关闭。需要通过 FCM 或 APNs 唤醒已登记的手机时，配置[推送网关](push-gateway.md)。想把通知发往自己指定的地址时，配置电脑端 Webhook。两者可以同时开启，每台电脑只配置一个 Webhook。

## 配置 Daemon

在启动 `tapit daemon` 的进程环境中设置对应变量，改动后重启该进程。使用登录服务时，请核对服务进程的环境。仅在另一个终端中设置变量不会影响已运行的 Daemon。

| 环境变量 | 填写内容 |
| --- | --- |
| `TAPIT_PUSH_GATEWAY_URL` | 完整网关地址，例如 `https://gateway.example.test/v1/push`。路径须写全，不带查询参数。 |
| `TAPIT_PUSH_GATEWAY_TOKEN` | 与网关一致的独立随机令牌，32 至 4096 个可见 ASCII 字符，不能含空白。填写原始值，发送端会添加 `Bearer ` 前缀。 |
| `TAPIT_PUSH_WEBHOOK_URL` | Webhook 完整接收地址。Bark 地址要带推送键，ntfy 地址要带主题。 |
| `TAPIT_PUSH_WEBHOOK_TYPE` | 可省略，默认为 `generic`。另可填 `bark` 或 `ntfy`。 |

网关的两个变量必须同时设置。Webhook 类型需要对应的 URL。配置校验失败时，发送端会报错，两条通道都不会启用。关闭某个通道时清除它的两个变量。网关令牌、Webhook 地址和主题应按密钥保管，避免写入仓库、日志或共享截图。FCM 服务账号和 APNs 私钥仅在网关侧配置。

地址须使用 HTTPS。隔离测试也可使用 `http://127.0.0.1:8080/wake`、`http://[::1]:8080/wake` 等数字回环地址。禁止在地址中使用用户信息或片段。发送端直连配置的地址，忽略代理环境变量，不跟随重定向。若接收方有反向代理，请填写最终的 HTTPS 地址。

## 接收方能看到什么

[匿名唤醒对象](../protocol/push.go)只有 `event` 和 `route`。事件为 `approval`（待审批）或 `done`（任务完成）。路由是独立随机生成的 16 字节标识，编码为 32 个小写十六进制字符。接收方可以看到事件类型、路由和到达时间。通知不含项目名、真实会话 ID、正文、文件、命令或可执行的审批决定。详情需经 Tapit 私有连接读取。

**网关**收到带 `Authorization: Bearer <令牌>` 的 JSON POST 请求。外层的 `platform` 和设备 `token` 仅供网关投递，示例如下。

```json
{"platform":"fcm","token":"synthetic-device","wake":{"event":"approval","route":"0123456789abcdeffedcba9876543210"}}
```

平台为 `fcm` 或 `apns`。设备令牌为 1 至 4096 个可见 ASCII 字符，APNs 令牌还须可解码为十六进制字节。设备令牌和网关 Bearer 令牌都不会转发到 Webhook。

**Webhook** 接收 POST 请求。以下示例使用同一事件与路由，`\n` 表示换行。

| 类型 | 发送内容 |
| --- | --- |
| `generic` | JSON 对象 `{"event":"approval","route":"0123456789abcdeffedcba9876543210"}` |
| `bark` | JSON 对象 `{"title":"Tapit","body":"approval\n0123456789abcdeffedcba9876543210"}`。见 [Bark POST 文档](https://github.com/Finb/Bark/blob/master/docs/tutorial.md)。 |
| `ntfy` | 以 `Title: Tapit` 请求头发送 UTF-8 纯文本 `approval\n0123456789abcdeffedcba9876543210`。见 [ntfy 发布文档](https://docs.ntfy.sh/publish/)。 |

## 失败处理与验证

网关请求最长等待 12 秒，Webhook 最长 5 秒。调用方可以提前取消。发送端只把 HTTP 2xx 视为接收成功，不确认手机是否展示通知。网络错误、重定向、限流和其他非 2xx 状态均返回失败，不自动重试。错误中不包含请求地址、令牌或响应正文。

在仓库根目录运行 `go test -race -count=1 ./internal/push` 可复查发送端。测试只用本机回环 HTTP 服务与合成令牌，核对请求内容、配置校验、错误脱敏、取消、超时和重定向处理。未连接真实 FCM、APNs、Bark 或 ntfy 服务。

## 事件与设备生命周期

电脑约每 5 秒检查一次宿主状态。首次完整读取建立基线，不补发历史提醒。只有核实过的审批以及宿主明确标识的电脑审批提示会触发 `approval`。用户选择题单独处理。任务从第一次观察到运行或等待起满 30 秒，之后变为结束、中断或失败，才触发 `done`。两次检查之间出现又结束的事件可能不会触发提醒。没有开启任一通道时不启动观察任务。

同一个设备、Agent、会话和同类事件在 5 秒内合并。不同设备各有独立的随机路由，路由有效期 7 天，审批有效期由原宿主决定。Webhook 使用另一个独立随机标识，不能通过它查询手机会话。观察器和网关都不保留通知正文。通知没有待审批内容，也不能用于代替确认。

推送登记保存在电脑本地的 SQLite，重启或临时掉线后仍然有效。电脑撤销设备、解除绑定或收到匹配的注销时，清除该登记和路由。手机本地离线删除不能保证已通知电脑，此时应在电脑端撤销设备。

## 上线前检查

手机的通知点击与回到原会话可以在隔离环境测试。FCM 和 APNs 的实际投递需要匹配包名、签名和推送配置的设备。发布启用推送的版本前，请分别确认锁屏、冷启动、撤销授权及关闭提醒后的表现。
