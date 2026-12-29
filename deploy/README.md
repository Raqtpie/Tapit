# Deploy a Tapit relay

[简体中文](README.zh-CN.md) · [Desktop and Android setup](../docs/getting-started.md)

The relay joins two outbound WebSocket connections. Your computer runs the agent and owns the list of paired phones. The relay keeps channels in memory and needs no account database. It sees connection metadata, including IP addresses, channel IDs, sizes and timing. Session traffic stays encrypted between the phone and computer.

For a USB-only trial, use the [local connection](../docs/getting-started.md#local-connection) instead of provisioning a server.

## 1. Register your Mac

Choose a WSS address on a server you control and replace the example below. The address must match the one you use for pairing, including any path prefix. You can generate the key before the relay is running.

```sh
# Run init for a fresh profile only.
tapit init --relay wss://relay.example.com
tapit relay-key --relay wss://relay.example.com
```

Copy only the public key printed by the second command. Each profile uses a separate key per relay address. After registering a key, the client requires host authentication for that address. Do not copy the Tapit profile or the QR code to the server.

## 2. Start the relay

[Download a relay binary](https://github.com/Raqtpie/Tapit/releases/tag/v0.1.1) for Linux AMD64, Linux ARM64 or macOS ARM64. Verify the download against `SHA256SUMS`, then use `chmod +x` to make it executable. The Compose option below builds from source.

On the server, from a checkout of this repository, set the public key and start Docker Compose. Your Compose version must support `--wait` and `start_interval`.

```sh
export TAPIT_RELAY_HOST='REPLACE_WITH_THE_PUBLIC_KEY'
docker compose -f deploy/compose.yaml up -d --build --wait
curl -fsS http://127.0.0.1:7788/healthz
```

The container runs as a non-root user with a read-only filesystem. Compose publishes only the host loopback port. Keep the same environment for later Compose operations. Set `TAPIT_RELAY_PORT` to change the published port and update your proxy accordingly.

Alternatively, build a native binary with Go 1.26+ and supply one `--allow-host` per trusted computer.

```sh
go build -o tapit-server ./cmd/tapit-server
./tapit-server --listen 127.0.0.1:7788 --allow-host "$TAPIT_RELAY_HOST"
```

Without any `--allow-host` options, the relay does not check computer keys. Keep that mode local. To remove the last trusted computer, take down the public endpoint and stop the relay. To remove a phone, use `tapit devices revoke DEVICE_ID` on the computer.

## 3. Forward WSS

Use an HTTPS entry point with a trusted certificate. This example goes in an existing Nginx configuration. Replace the documentation IP with the allowed egress addresses for **both** devices before testing. An IP allowlist will also block a phone when it switches networks. For roaming, plan ingress controls, connection limits and bandwidth limits alongside computer key admission.

```nginx
# http {}
limit_req_zone  $binary_remote_addr zone=tapit_arrivals:1m rate=6r/s;
limit_conn_zone $binary_remote_addr zone=tapit_peers:1m;

# In the existing TLS server {}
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

Expose only the exact relay location. Keep the daemon health port private. Avoid logging request headers, channel identifiers and pairing data. For a prefixed route, set the public location to `/tapit/v1/relay`, keep the upstream at `/v1/relay` and use `wss://relay.example.com/tapit/v1/relay` on the Mac.

## 4. Verify and pair

On the registered Mac, check the relay, [connect an agent](../docs/getting-started.md#connect-an-agent), then pair the phone.

```sh
tapit doctor --relay wss://relay.example.com
tapit pair --relay wss://relay.example.com
```

`doctor` opens two test connections and verifies data in both directions. It does not check the phone’s network or the agent’s permissions. A new pairing stores the address for that device. Existing pairings keep their previous address.

## Operations

- Each channel needs both connections on **one relay process**. Ordinary round-robin routing across replicas can separate the two peers. A restart drops active connections. Clients can reconnect using their existing bindings.
- A process supports 128 in-memory channels. With host admission enabled, a computer can hold 16, including pairing and diagnostic channels. Check [relay admission](../docs/relay-admission.md) and [the server implementation](../internal/server/) for details.
- The relay has no offline message queue. [Mobile push delivery](../docs/push-gateway.md) is a separate opt-in service on `POST /v1/push`. [Desktop webhooks](../docs/push-delivery.md) can run independently.
- To exercise admission, rejection and reconnect on an isolated local stack, run `./scripts/smoke-relay.sh` from the repository root. To stop your own deployment, run `docker compose -f deploy/compose.yaml down` with its original environment.
