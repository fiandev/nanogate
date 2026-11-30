---
title: CLI
description: Command-line flags, startup output, signals, and logging behavior for nanogate.
---

Reference for the `nanogate` command-line interface, flags, startup output, and signal handling.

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


## Signals & Exit Behavior

- NanoGate listens for `SIGINT` and `SIGTERM`.
- On signal (or `stdin` `EOF` in `stdio` mode), it stops the northbound server, cancels the idle reaper, closes all running child servers, and logs a final metrics summary (`total_requests`, `total_errors`, `active_children`, `ram_saved_bytes`) when `-verbose` is enabled.
- Invalid configs or unreadable config files print the error to `stderr` and exit with code `1`.



## Startup Output

Unless `-quiet` is passed, NanoGate writes a startup summary to `stderr` once all downstream servers have been probed:
- Active config path, northbound protocol, and configured `idle_timeout_seconds`
- Per-server probe table (`SERVER`, `PROTOCOL`, `STATUS`, `TOOLS`, `RESOURCES`, `PROMPTS`)
- Connection details:
  - In `http` mode: base URL, endpoints (`/mcp`, `/sse`, `/message`, `/health`), and auth status
  - In `stdio` mode: ready-to-paste `mcpServers` JSON snippet for Claude Desktop and Cursor

### Expected Output

```text
NanoGate MCP Gateway
  Config:       nanogate.yaml
  Protocol:     stdio
  Idle timeout: 300s

Downstream Servers:
  SERVER                PROTOCOL  STATUS  TOOLS  RESOURCES  PROMPTS
  local_filesystem      stdio     ready   14     0          0
  public_memory_server  stdio     ready   9      1          0
  weather               stdio     ready   6      0          0
  github                http      ready   44     4          2
  browser               stdio     ready   25     0          0

Client Config (Claude Desktop / Cursor):
{
  "mcpServers": {
    "nanogate": {
      "command": "/home/fiandev/tools/NanoGate/bin/nanogate",
      "args": [
        "-config",
        "/home/fiandev/tools/NanoGate/nanogate.yaml"
      ]
    }
  }
}
```