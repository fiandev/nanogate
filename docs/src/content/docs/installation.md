---
title: Installation
description: Requirements, building from source, Make targets, and environment setup.
---

## Requirements

- **Go**: `1.27.1` or newer (see `go.mod`)
- **Make**: optional, for convenience targets in `Makefile`
- **Child server runtimes**: whatever your configured `stdio` MCP servers require (for example Node.js/`npx`, `uvx`, `python3`, or Docker)

## Quick install (Linux and macOS)

```sh
curl -fsSL https://nanogate.fiandev.com/install | sh
```

This downloads the matching prebuilt binary for your OS and CPU from the latest GitHub Release, verifies its SHA-256 checksum, and installs it to `/usr/local/bin` (or `~/.local/bin` when that is not writable).

Pin a version or change the install directory (note: the variable goes on `sh`, not on `curl`):

```sh
curl -fsSL https://nanogate.fiandev.com/install | NANOGATE_VERSION=0.1.0 sh
curl -fsSL https://nanogate.fiandev.com/install | NANOGATE_BIN_DIR=~/.local/bin sh
```

Windows users: download the `.exe` from the [GitHub Releases page](https://github.com/fiandev/nanogate/releases).

## Build from source

```sh
git clone https://github.com/fiandev/nanogate
cd nanogate
make build
```

`make build` runs `go build -o bin/nanogate ./cmd/nanogate`. You can also install directly into your `$GOBIN`:

```sh
go install ./cmd/nanogate
```

## Makefile targets

| Target | Command | Description |
| --- | --- | --- |
| `make build` | `go build -o bin/nanogate ./cmd/nanogate` | Compile the `nanogate` binary |
| `make run` | `go run ./cmd/nanogate -config nanogate.yaml` | Run directly with `nanogate.yaml` |
| `make test` | `go test -race ./...` | Run all unit and end-to-end tests with the race detector |
| `make lint` | `go vet ./...` | Run static analysis checks |
| `make fmt` | `gofmt -w .` | Format all Go source files |
| `make tidy` | `go mod tidy` | Sync `go.mod` and `go.sum` |
| `make clean` | `rm -rf bin` | Remove compiled binaries |

## Environment files (`.env`)

NanoGate automatically loads `.env` files before reading `nanogate.yaml` and expands `${VAR}` references inside the YAML config.

Files are checked in this order (existing environment variables already set in your shell always take precedence):

1. `<config-dir>/.env` (next to the active config file)
2. `./.env` (current working directory)
3. `~/.nanogate/.env` (global user config directory)

See [Security](/guides/security/) for secret management best practices and child environment isolation details.

## Logs directory

When `-verbose` is enabled, NanoGate writes structured JSON logs to `stderr` **and** appends them to `~/.nanogate/logs/app.log` (creating `~/.nanogate/logs/` automatically if your home directory is writable).
