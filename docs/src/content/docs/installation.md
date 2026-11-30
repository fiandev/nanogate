---
title: Installation Quide
description: Requirements, building from source, and Make targets.
---

NanoGate offers a wide range of installation methods; choose the one that suits the device you are using.

## Requirements

- **Prebuilt binaries / install script**: no runtime dependencies required
- **`npx` / `npm`**: Node.js `18` or newer
- **Building from source**: Go `1.27.1` or newer (see `go.mod`) and optional `Make`
- **Child server runtimes**: whatever your configured `stdio` MCP servers require (for example Node.js/`npx`, `uvx`, `python3`, or Docker)

## Quick install

### npx quick start

Run NanoGate directly with `npx` without a global install:

```sh
npx -y @fiandev/nanogate --help
npx -y @fiandev/nanogate -config nanogate.yaml
```

Or install the `nanogate` CLI globally:

```sh
npm install -g @fiandev/nanogate
nanogate --help
```

On install or first run, `@fiandev/nanogate` downloads the matching prebuilt binary from the GitHub Release for that version and verifies its SHA-256 checksum against `checksums.txt`. Supported platforms: Linux, macOS, and Windows (`x64`/`amd64` and `arm64`).

### quick installer (Linux and macOS)

```sh
curl -fsSL https://nanogate.fiandev.com/install | sh
```

This downloads the matching prebuilt binary for your OS and CPU from the latest GitHub Release, verifies its SHA-256 checksum, and installs it to `/usr/local/bin` (or `~/.local/bin` when that is not writable).

Pin a version or change the install directory (note: the variable goes on `sh`, not on `curl`):

```sh
curl -fsSL https://nanogate.fiandev.com/install | NANOGATE_VERSION=0.1.0 sh
curl -fsSL https://nanogate.fiandev.com/install | NANOGATE_BIN_DIR=~/.local/bin sh
```

### Other distributions (Windows, RPM, Android, archives)

Every tagged release on the [GitHub Releases page](https://github.com/fiandev/nanogate/releases) includes `checksums.txt` (SHA-256) and the following assets:

- **Windows (`amd64`, `arm64`)**: standalone `nanogate-<version>-windows-<arch>.exe` executables and `.zip` archives
- **RPM (`x86_64`, `aarch64`)**: `.rpm` packages for Fedora, RHEL, and openSUSE
- **Linux (`amd64`, `arm64`) & macOS (`amd64`, `arm64`)**: `.tar.gz` archives
- **Android (`arm64`)**: `nanogate_<version>_android_arm64.tar.gz`

## Manual installation

### Build from source

```sh
git clone https://github.com/fiandev/nanogate
cd nanogate
make build
```

`make build` runs `go build -o bin/nanogate ./cmd/nanogate`. You can also install directly into your `$GOBIN`:

```sh
go install github.com/fiandev/nanogate/cmd/nanogate@latest
```

### Makefile targets

| Target | Command | Description |
| --- | --- | --- |
| `make build` | `go build -o bin/nanogate ./cmd/nanogate` | Compile the `nanogate` binary |
| `make run` | `go run ./cmd/nanogate -config nanogate.yaml` | Run directly with `nanogate.yaml` |
| `make test` | `go test -race ./...` | Run all unit and end-to-end tests with the race detector |
| `make lint` | `go vet ./...` | Run static analysis checks |
| `make fmt` | `gofmt -w .` | Format all Go source files |
| `make tidy` | `go mod tidy` | Sync `go.mod` and `go.sum` |
| `make clean` | `rm -rf bin` | Remove compiled binaries |

For `.env` file loading and log output locations, see [Environment files & logs](/reference/environment-and-logs/).
