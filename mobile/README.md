# 移动端

[正式 App](app/README.md) 使用 React Native 和 Expo。Android 与 iOS 共用 [Go 通信层](app/native/)、[协议](../protocol/README.md)和设备认证逻辑。通过 [Android 测试入口](app/native/emulator_test.go) 在隔离环境接入正式 Daemon 与本地回环中继。模拟数据从 Agent 适配器边界开始。

[构建与签名](app/README.md#构建) · [设备配对](../docs/pairing.md) · [会话文件与预览](../docs/reply-content.md)
