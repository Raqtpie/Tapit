GO ?= go
GOFLAGS ?= -mod=readonly
BIN := bin

.PHONY: build test check smoke package

build:
	mkdir -p "$(BIN)"
	CGO_ENABLED=$$(if [ "$$($(GO) env GOOS)" = darwin ]; then echo 1; else echo 0; fi) $(GO) build $(GOFLAGS) -trimpath -o "$(BIN)/" ./cmd/tapit
	CGO_ENABLED=0 $(GO) build $(GOFLAGS) -trimpath -o "$(BIN)/" ./cmd/tapit-server

package: build
	GO="$(GO)" ./scripts/package-cli.sh

test:
	$(GO) test $(GOFLAGS) ./...

check:
	$(GO) mod tidy -diff
	$(GO) vet $(GOFLAGS) ./...
	$(GO) test $(GOFLAGS) -race ./...

smoke: build
	./scripts/smoke.sh

.PHONY: windows-build
windows-build:
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GO) build $(GOFLAGS) ./cmd/...
