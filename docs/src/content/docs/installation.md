---
title: Installation
description: Requirements and ways to build NanoGate.
---

## Requirements

- Go (see `go.mod` for the minimum version)
- `make` (optional)
- Whatever runtimes your child servers need (e.g. Node.js for `npx`, Python for `python3`)

## Build from source

```sh
make build            # go build -o bin/nanogate ./cmd/nanogate
```

## Other make targets

| Target | Description |
| --- | --- |
| `make run` | Run with `nanogate.yaml` |
| `make test` | Run tests with the race detector |
| `make lint` | `go vet ./...` |
| `make fmt` | `gofmt -w .` |
| `make tidy` | `go mod tidy` |
| `make clean` | Remove `bin/` |

## Environment variables

NanoGate loads a `.env` file if present and expands `${VAR}` references inside the YAML config. Use this for secrets; see [Security](/guides/security/).
