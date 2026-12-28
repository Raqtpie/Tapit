# 自托管中继的电脑准入

[部署说明](../deploy/README.zh-CN.md) · [配对和端到端身份](pairing.md)

准入决定谁可以在中继创建通道。电脑本地的授权记录决定哪些手机可以操作 Agent。新增电脑时登记公钥。手机换网无需重新登记公钥，但如果公网入口另有限制来源，仍需满足入口规则。

## 连接过程

1. `tapit relay-key` 生成该电脑针对目标中继的一对独立密钥。公钥用无填充 Base64URL 表示，服务端按 `--allow-host` 读取。私钥种子明文放在 Tapit 资料目录的 `relay-*.key`，Unix 权限为 0600。请保管好资料目录，私钥不进入二维码或启动参数。删除密钥时先从对应服务端撤销公钥。
2. `daemon` 角色通过 WSS 升级请求携带 `X-Tapit-Host`。服务端先匹配允许的公钥，再发送 32 字节随机挑战。客户端用 [Go 标准库 Ed25519](https://pkg.go.dev/crypto/ed25519) 对带协议标识、角色、通道和挑战的字节串签名。只有验证通过并取得通道名额后，电脑才收到 `tapit.host.v1 admitted`。定义见 [access.go](../internal/transport/relay/access.go) 和 [admission.go](../internal/server/admission.go)。
3. 手机仍用原来的 `mobile` 角色，不携带电脑密钥。手机先到时服务端返回 HTTP 409，稍后重试连接。双方进入通道后仍以 `ready` 开始独立的内层 TLS 1.3 会话。重试连接不能重发未确认的工具操作。
4. 未登记电脑的握手返回 403。验证超时、签名无效或通道名额已满时关闭连接。此类情况可能都表现为准入失败，排查时检查地址、公钥、入口转发和连接数。普通中继与公钥模式均保留 Origin、帧大小、过期和并发检查。入口继续采用[访问限制和限流](https://cheatsheetseries.owasp.org/cheatsheets/WebSocket_Security_Cheat_Sheet.html)。

## 本地验证

```sh
# 仓库根目录，测试用的 SQLite 和通道均为临时数据
go test -race ./internal/server ./internal/transport/relay ./internal/pairing ./internal/daemon
./scripts/smoke-relay.sh
```

[协议生命周期测试](../internal/pairing/relay_lifecycle_test.go)使用本机中继，重置中继后验证手机恢复与撤销。[Compose 脚本](../scripts/smoke-relay.sh)用独立项目和临时端口构建、验证授权与拒绝、重建以及清理。
