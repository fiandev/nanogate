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
| `-no-reload` | `bool` | `false` | Disable config hot-reload (it is on by default). |
| `-reload-interval` | `duration` | `500ms` | How often the config file is polled for changes. |
| `-reload-debounce` | `duration` | `150ms` | How long a changed file hash must stay stable before a reload is applied. |
| `-version` | `bool` | `false` | Print the NanoGate version and exit. |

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

Poll a slowly-written config less often, with a longer stability window:

```sh
./bin/nanogate -config nanogate.yaml -reload-interval 1s -reload-debounce 500ms
```

Disable hot-reload and require a restart for config changes:

```sh
./bin/nanogate -config nanogate.yaml -no-reload
```

## Hot-Reload

Hot-reload is on by default. When enabled, NanoGate watches the file passed with `-config`, applies changes to `mcp_servers[]` at runtime, and notifies connected MCP clients with `notifications/{tools,resources,prompts}/list_changed` so they can re-list capabilities. LLM sessions stay connected. Changes to gateway-level settings (protocol, listen address, auth token, idle timeout) log `restart required` instead of taking effect live. See [Configuration](/reference/configuration/#hot-reload) for the full behavior and the `reload` metrics counters.

An invalid config found during a reload is rejected atomically; the last-good config stays active and NanoGate keeps serving. `Gateway.ReloadNow(ctx)` is available as a programmatic hook, but there is no SIGHUP trigger in this phase.

## Signals & Exit Behavior

- NanoGate listens for `SIGINT` and `SIGTERM`.
- On signal (or `stdin` `EOF` in `stdio` mode), it stops the northbound server, cancels the idle reaper, closes all running child servers, and logs a final metrics summary (`total_requests`, `total_errors`, `active_children`, `ram_saved_bytes`) when `-verbose` is enabled.
- Invalid configs or unreadable config files print the error to `stderr` and exit with code `1` at startup. A config that becomes invalid while running is rejected by the reload watcher, logged, and does not stop the gateway.
- `SIGHUP` is not handled in this phase; use `Gateway.ReloadNow(ctx)` if you embed NanoGate and need a manual trigger.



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