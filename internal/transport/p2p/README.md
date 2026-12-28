# P2P 源码边界

此目录是独立的 Go 模块 `tapit/internal/transport/p2p`，仅存放未编译、未运行、未测试的实验源码。Pion 依赖及校验值由本目录的 `go.mod` 和 `go.sum` 维护。仓库根模块不引用该模块，根目录的 `go mod tidy`、`go vet ./...` 和 `go test ./...` 均跳过此目录。

所有 Go 文件保留 `tapit_p2p` 构建约束。CLI、Daemon、手机端和现有中继均未接入该传输方式。
