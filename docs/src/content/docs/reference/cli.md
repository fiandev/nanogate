---
title: CLI
description: Command-line flags, startup output, signals, and logging behavior for nanogate.
---

## Synopsis

```sh
nanogate [flags]
```

## Flags

| Flag | Type | Default | Description |
| --- | --- | --- | --- |
| `-config` | `string` | `./nanogate.yaml`, then `configs/default.yaml` | Path to the YAML configuration file. |
| `-verbose` | `bool` | `false` | Enable structured JSON logs (`info` level) on `stderr` and `~/.nanogate/logs/app.log`. |
| `-quiet` | `bool` | `false` | Suppress the startup summary banner on `stderr`. |

## Examples

Run with an explicit config file:

```sh
./bin/nanogate -config /path/to/nanogate.yaml
```

Run with verbose structured logging for debugging:

```sh
./bin/nanogate -config nanogate.yaml -verbose
```

Run silently (for automated `stdio` client launchers that only want JSON-RPC on `stdout`):

```sh
./bin/nanogate -config nanogate.yaml -quiet
```

## Startup Output

Unless `-quiet` is passed, NanoGate writes a startup summary to `stderr` once all downstream servers have been probed:
- Active config path, northbound protocol, and configured `idle_timeout_seconds`
- Per-server probe table (`SERVER`, `PROTOCOL`, `STATUS`, `TOOLS`, `RESOURCES`, `PROMPTS`)
- Connection details:
  - In `http` mode: base URL, endpoints (`/mcp`, `/sse`, `/message`, `/health`), and auth status
  - In `stdio` mode: ready-to-paste `mcpServers` JSON snippet for Claude Desktop and Cursor

## Signals & Exit Behavior

- NanoGate listens for `SIGINT` and `SIGTERM`.
- On signal (or `stdin` `EOF` in `stdio` mode), it stops the northbound server, cancels the idle reaper, closes all running child servers, and logs a final metrics summary (`total_requests`, `total_errors`, `active_children`, `ram_saved_bytes`) when `-verbose` is enabled.
- Invalid configs or unreadable config files print the error to `stderr` and exit with code `1`.
