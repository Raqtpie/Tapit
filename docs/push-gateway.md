# 自托管推送网关

`tapit-server` 默认只运行中继。启用推送后，同一监听地址增加 `POST /v1/push`。它只把唤醒通知转交给指定平台，不保存设备登记、会话、消息或离线队列。电脑使用普通 Webhook 时可以跳过网关，详见[电脑端推送配置](push-delivery.md)。

## 启用

1. 准备独立的高强度随机令牌，分别注入网关和 Daemon 进程的 `TAPIT_PUSH_GATEWAY_TOKEN`。填写原值，限 32 至 4096 个可见 ASCII 字符，不能含空白。不要复用中继公钥、配对信息或平台凭证。
2. 按下表配置至少一个平台。凭证文件放在仓库和镜像外，只给网关服务账户读取。每个文件上限 64 KiB。修改配置或轮换密钥后重启服务。
3. 按[中继部署说明](../deploy/README.zh-CN.md)启动 `tapit-server`，在受信任的 HTTPS 入口另行转发精确路径 `/v1/push`。在电脑端将 `TAPIT_PUSH_GATEWAY_URL` 设为完整地址，例如 `https://gateway.example.test/v1/push`。
4. 核对手机应用使用对应项目与推送环境。手机只需向已配对的电脑登记设备令牌。网关令牌和平台私钥均不下发给手机。

| 网关进程的环境变量 | 用途 |
| --- | --- |
| `TAPIT_FCM_SERVICE_ACCOUNT_FILE` | Android 使用的 Firebase 服务账号 JSON 文件路径。启用 FCM HTTP v1 并给账号发送权限。网关使用文件内的 `project_id`、`client_email`、`private_key` 和可选的 `private_key_id`。私钥使用 PKCS#8 格式的 RSA 密钥，至少 2048 位。 |
| `TAPIT_APNS_KEY_FILE` | Apple 签发的 APNs 签名密钥文件路径，使用 PKCS#8 格式的 P-256 `.p8` 文件。 |
| `TAPIT_APNS_TEAM_ID` | Apple Developer 的十位 Team ID。 |
| `TAPIT_APNS_KEY_ID` | 与签名密钥配套的十位 Key ID。 |
| `TAPIT_APNS_BUNDLE_ID` | 实际安装的 iOS 应用的 Bundle ID，作为 APNs 主题。 |
| `TAPIT_APNS_SANDBOX` | 可选。开发环境填 `true`。省略或填 `false` 使用生产环境。密钥、设备令牌与应用必须属于所选环境。 |

仅使用 Android 时清除全部 APNs 配置。仅使用 iOS 时清除 FCM 配置。两者可以同时启用。配置不完整、令牌格式有误或凭证文件无效时，服务在监听前退出。启动时不向平台请求认证，因此通过健康检查仍需另行确认平台权限、项目和设备是否匹配。关闭网关时清除上表变量及服务端共享令牌，重启服务并移除对应的反向代理配置。

容器镜像包含出站 HTTPS 需要的 CA 证书。默认 Compose 未注入推送变量。使用容器时，通过自己的运行时配置向服务传入变量和只读文件挂载，路径填写容器内路径，确保 UID 65532 可以读取。不要把凭证复制到构建上下文。

## HTTPS 入口

网关的 Bearer 认证独立于中继的 `--allow-host`。掌握共享令牌的一方可以为配置的平台提交设备令牌。请限制来源、设置入口连接和请求限额，关闭该路径的访问日志、请求体采集、授权头记录和 HTTP 调试跟踪。下面的片段可加入现有 Nginx TLS 站点，保留原有 WebSocket 配置。

```nginx
location = /v1/push {
    access_log off;
    client_max_body_size 32k;
    client_body_timeout 5s;
    proxy_http_version 1.1;
    proxy_request_buffering off;
    proxy_set_header Authorization $http_authorization;
    proxy_read_timeout 15s;
    proxy_next_upstream off;
    proxy_pass http://127.0.0.1:7788/v1/push;
}
```

网关直连平台 HTTPS 地址，忽略环境代理，不跟随重定向。放行相应的出站 TCP 443 和 HTTP/2。Android 需要 `oauth2.googleapis.com` 和 `fcm.googleapis.com`，iOS 按所选环境需要 `api.sandbox.push.apple.com` 或 `api.push.apple.com`。服务时钟须保持准确。

## 请求和隐私

发送端提供单个 `Authorization: Bearer <令牌>` 和 `Content-Type: application/json`。请求体上限 32 KiB，不接受查询参数、浏览器 Origin、压缩内容、重复或未知字段。以下内容使用合成标识。

```json
{"platform":"fcm","token":"synthetic-device","wake":{"event":"approval","route":"0123456789abcdeffedcba9876543210"}}
```

- `platform` 仅允许已配置的 `fcm` 或 `apns`。设备 `token` 为 1 至 4096 个可见 ASCII 字符。APNs 令牌还须能解码成十六进制字节。
- [Wake](../protocol/push.go) 仅允许 `approval` 或 `done` 事件。路由由电脑独立随机生成，16 字节编码为 32 个小写十六进制字符。网关能检查格式，无法证明随机性。
- 网关和对应平台能看到设备令牌、事件类型、路由和请求时间。应用数据不含会话 ID、标题、正文、命令、文件名或审批决定。手机重新建立私有连接后才能读取详情。网关进程仅在内存中缓存平台认证令牌与限流计数。

Android 使用服务账号签发 RS256 断言，换取仅用于 Firebase Messaging 的短期 OAuth 令牌。FCM 消息使用高优先级，仅在 `data` 中发送事件和路由，通知由原生服务显示。[Google 服务账号认证](https://developers.google.com/identity/protocols/oauth2/service-account) [FCM HTTP v1](https://firebase.google.com/docs/cloud-messaging/send/v1-api) [Android 消息字段](https://firebase.google.com/docs/reference/fcm/rest/v1/projects.messages)

iOS 使用 ES256 签发 APNs 令牌，首次请求时生成，复用 50 分钟后按需更新。事件和路由置于顶层，`aps` 仅包含固定提醒 “Open Tapit to view the update.” 和默认提示音。[Apple 令牌认证](https://developer.apple.com/documentation/usernotifications/establishing-a-token-based-connection-to-apns) [APNs 请求格式](https://developer.apple.com/documentation/usernotifications/sending-notification-requests-to-apns)

网关请求平台最多保留未送达的匿名提醒 24 小时。手机上线时仍有机会收到通知。平台是否实际送达取决于设备和网络状态。提醒不延长审批期限，打开后以当前会话为准。[FCM 消息有效期](https://firebase.google.com/docs/cloud-messaging/customize-messages/setting-message-lifespan) [APNs 投递行为](https://developer.apple.com/documentation/usernotifications/sending-notification-requests-to-apns)

## 状态与验证

网关每进程共享 16 个请求的突发额度，每秒恢复 1 个，最多同时处理 8 个已认证请求。转交平台最多等待 10 秒。没有自动重发。错误回复不包含原始凭证、请求地址或平台响应内容。

| HTTP 状态 | 含义 |
| --- | --- |
| 204 | 平台已接受。手机是否显示通知仍需设备验证。 |
| 400 / 405 / 413 / 415 | 请求格式、平台、方法、大小或媒体类型不符合要求。 |
| 401 | 共享令牌缺失、重复或不匹配。 |
| 404 | 未启用网关，或请求地址与代理配置不符。 |
| 429 | 达到进程限额。 |
| 502 | 平台认证或投递失败，也可能超时。 |

可用 `curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:7788/v1/push` 在本机检查是否挂载。关闭时应返回 404，启用时应返回 401。这项检查不会提交任何设备令牌。

仓库根目录运行 `go test -race -count=1 ./internal/pushgateway ./internal/push ./internal/server`。测试使用临时密钥、合成设备和回环 HTTP/2 服务，覆盖正式 Daemon 发送组件、网关校验、签名、平台请求内容、错误处理和限流。未连接真实 FCM 或 APNs，也未验证真机送达。
