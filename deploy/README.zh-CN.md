# 部署 Tapit 中继

[English](README.md) · [回到中文首页](../README.zh-CN.md)

`tapit-server` 默认只绑定数字回环地址。Docker 模式只把端口发布到宿主机回环。手机和 Daemon 都主动连出，远程访问时，在服务器同机的 HTTPS 入口终止 WSS，然后用 WebSocket 转发到回环端口。手机与电脑之间还有独立的[端到端认证和加密](../docs/pairing.md)。

## 本机

```sh
tapit-server --listen 127.0.0.1:7788
```

在另一个终端运行 `curl -fsS http://127.0.0.1:7788/healthz`。已经初始化的 Tapit 可用 `tapit doctor --relay 127.0.0.1:7788` 创建一对临时连接并双向验证随机数据。

## 电脑公钥准入

也可以直接在 [v0.1.2 发布页](https://github.com/Raqtpie/Tapit/releases/tag/v0.1.2) 下载 Linux AMD64、Linux ARM64 或 macOS ARM64 的中继文件。用 `SHA256SUMS` 核对文件，再用 `chmod +x` 添加执行权限。下方容器方式从源码构建。

每台允许使用中继的电脑只做一次登记。配对时仍由电脑给手机授权。中继只保存启动配置里的电脑公钥，不需要数据库。先在电脑准备好最终的 WSS 地址，域名和前缀必须与之后使用的一致。生成公钥不需要中继已经上线。

```sh
# 仅新配置需要执行 init
tapit init --relay wss://relay.example.com
tapit relay-key --relay wss://relay.example.com
```

命令只输出公钥。只复制这一行到服务器。每个 Tapit 配置按中继地址保留独立的签名密钥。生成后该地址需要启用公钥准入，不会自动降级。更新正在使用的中继会断开连接。安排空闲时段操作，参见[CLI 和后台程序升级](../docs/installation.md)。

**Docker Compose 部署**　在服务器上的仓库根目录运行以下命令。需要 Docker 及支持 `--wait` 和 `start_interval` 的 Compose。入口证书和 Nginx 由部署者管理。

```sh
export TAPIT_RELAY_HOST='替换为电脑输出的一行公钥'
docker compose -f deploy/compose.yaml up -d --build --wait
curl -fsS http://127.0.0.1:7788/healthz
```

可通过 `TAPIT_RELAY_PORT` 改宿主机回环端口，保持反代上游一致。Compose 配置要求非空公钥，容器只读、以非 root 运行，镜像不包含 CLI、手机、Agent、数据库或用户配置。`--container` 在容器内监听所有 IPv4 接口，只用于隔离容器网络。请保持[端口发布到回环地址](https://docs.docker.com/engine/network/port-publishing/)，不要将不受信任的容器加入此网络。重新部署和 `docker compose -f deploy/compose.yaml down` 时沿用相同的环境变量。

**直接运行二进制**　同一进程可重复传 `--allow-host`，一台电脑一项。删除一项并重启后，该电脑无法重新建通道。保留至少一项，删除最后一项时应停服务并撤掉公网入口。未配置公钥准入的本机模式不进行公钥校验，不能直接开放。

```sh
tapit-server --listen 127.0.0.1:7788 --allow-host "$TAPIT_RELAY_HOST"
```

## 受限公网 WSS

下面是现有 Nginx HTTPS 站点的示例片段。需提前准备可验证的服务器证书，替换示例地址为电脑和手机允许使用的出口 IP。`192.0.2.10` 是文档示例，不会放行实际用户。正式入口应启用电脑公钥准入和连接限额。额外的 `allow` 与 `deny all` 适用于固定出口的受控试验。这两条规则会阻止换网后的手机。只有确认公钥保护已生效并另外评估访问控制、配额和带宽后，才考虑调整来源限制。路径只用于路由，不能充当访问口令。

```nginx
# http {}
limit_req_zone  $binary_remote_addr zone=tapit_arrivals:1m rate=6r/s;
limit_conn_zone $binary_remote_addr zone=tapit_peers:1m;

# 在已有的 TLS server {} 内
location = /v1/relay {
    allow 192.0.2.10;
    deny all;
    limit_req zone=tapit_arrivals burst=12 nodelay;
    limit_conn tapit_peers 16;
    access_log off;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_buffering off;
    # 已配对连接空闲上限为 10 分钟，代理多留 1 分钟。
    proxy_read_timeout 660s;
    proxy_send_timeout 660s;
    proxy_pass http://127.0.0.1:7788/v1/relay;
}
```

示例只发布精确的中继路径。若站点已有路径前缀，可以将 `location` 改为 `/tapit/v1/relay`，上游路径仍为 `/v1/relay`，客户端用 `wss://relay.example.com/tapit/v1/relay`。其他位置不要转发到此监听端口。不要记录 WebSocket 握手头、通道号或二维码。上游若还有代理，应在真实来源可见的位置限制访问。先验证 Nginx 配置再重新加载。参见 [Nginx WebSocket 代理](https://nginx.org/en/docs/http/websocket.html)。

回到已登记的电脑检查端到端转发，并按需启动设备服务和配对。

```sh
tapit doctor --relay wss://relay.example.com
tapit daemon install
tapit pair --relay wss://relay.example.com
```

`daemon install` 针对 macOS，已由 `connect` 启动时可以跳过。前台模式请在独立终端运行 `tapit daemon`。`doctor` 通过只说明中继连接与双向转发成功，配对及 Agent 操作另行验证。

## 可选的推送网关

默认只转发手机和电脑之间的会话流量。需要 FCM 或 APNs 时，另行配置[推送网关](../docs/push-gateway.md)和[电脑端](../docs/push-delivery.md)。桌面端 Webhook 可以单独使用。

## 容量与状态

`GET /v1/relay` 使用 WebSocket 子协议 `tapit.relay.v1`、`X-Tapit-Channel`（64 位十六进制）和 `X-Tapit-Role`（`daemon` 或 `mobile`）。每个通道各允许一个角色。拒绝带 Origin、查询参数和重复路由头的请求。双方收到文本 `ready` 后仅转发非空二进制帧，单帧上限 512 KiB。每个进程最多 128 个内存通道，等待对端 30 秒，配对后的空闲读超时 10 分钟，任一端断开后关闭另一端。

中继无数据库、中心账号或离线消息队列。活跃连接必须在同一进程相遇。多实例时需要按通道号将两端路由给同一个实例，普通轮询会拆散连接。入口能看到地址、角色、通道、电脑公钥、数据大小与时序。启用准入后，每台电脑最多持有 16 个通道，包含配对、自检和等待手机的连接。最多并发 32 个签名验证，每个超时 4 秒。手机只能加入已由电脑建立的通道。配对和控制权仍由两端校验。限额不能替代入口限流和带宽保护。详见[公钥准入协议](../docs/relay-admission.md)。
