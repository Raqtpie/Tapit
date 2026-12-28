FROM golang:1.26.12-bookworm AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN go mod download github.com/coder/websocket golang.org/x/mod
COPY cmd/tapit-server/ cmd/tapit-server/
COPY internal/release/ internal/release/
COPY internal/pushgateway/ internal/pushgateway/
COPY protocol/ protocol/
COPY internal/server/ internal/server/
COPY internal/transport/local.go internal/transport/local.go
COPY internal/transport/relay/ internal/transport/relay/
RUN GOPROXY=off go build -mod=readonly -buildvcs=false -trimpath -ldflags="-s -w" -o /out/tapit-server ./cmd/tapit-server

FROM scratch
COPY LICENSE /LICENSE
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/tapit-server /tapit-server
USER 65532:65532
EXPOSE 7788
ENTRYPOINT ["/tapit-server"]
