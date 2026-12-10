BIN      := bin/lore
GO       ?= go
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION)

# Pinned dev tools, run via `go run` so nothing has to be installed globally.
STATICCHECK := $(GO) run honnef.co/go/tools/cmd/staticcheck@v0.8.2
SQLC        := $(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1

.PHONY: build go web lint test test-short sqlc fmt clean

build: web go

go:
	$(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/lore

# Builds the UI into web/dist, which `go build` embeds (package web).
# web/public/.gitkeep keeps web/dist in git so the Go build works without npm.
web:
	cd web && npm ci --no-audit --no-fund && npm run build

lint:
	$(GO) vet ./...
	$(STATICCHECK) ./...

# Integration tests start PostgreSQL via testcontainers-go and need a running Docker.
test:
	$(GO) test ./...

# Unit tests only (integration tests skip themselves with -short).
test-short:
	$(GO) test -short ./...

sqlc:
	$(SQLC) generate

fmt:
	gofmt -w cmd internal migrations

clean:
	rm -rf bin
