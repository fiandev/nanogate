---
title: stdio mode
description: Run NanoGate as a local command launched by Claude Desktop, Cursor, or another MCP client.
---

In `stdio` mode (the default), your LLM client spawns `nanogate` as a subprocess and exchanges newline-delimited JSON-RPC 2.0 (NDJSON) messages over `stdin` and `stdout`.

## Configuration

Set `northbound_protocol: stdio` (or omit it, as `stdio` is the default):

```yaml
gateway:
  northbound_protocol: stdio
  optimization:
    idle_timeout_seconds: 300

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

## Client Setup (Claude Desktop / Cursor)

Point your client at the compiled `nanogate` binary and your `nanogate.yaml` file:

```json
{
  "mcpServers": {
    "nanogate": {
      "command": "/absolute/path/to/bin/nanogate",
      "args": ["-config", "/absolute/path/to/nanogate.yaml"]
    }
  }
}
```

When you run `./bin/nanogate -config nanogate.yaml` manually in a terminal, NanoGate prints this exact JSON snippet (with resolved absolute paths) to `stderr` so you can copy and paste it directly.

:::tip
If your client spawns `nanogate` from a working directory other than the repo root, always pass **absolute paths** to both the `nanogate` binary and `-config`.
:::

## Protocol Discipline (`stdout` vs `stderr`)

:::caution
In `stdio` mode, **`stdout` is strictly reserved for the MCP JSON-RPC protocol**. Any non-JSON bytes written to `stdout` will corrupt the protocol stream and break the client connection.
:::

NanoGate enforces this strictly:
- Startup banners (`cli.RenderStartup`) are written to `stderr`.
- Structured JSON logs (`log/slog`) are written to `stderr` (and `~/.nanogate/logs/app.log`) when `-verbose` is enabled.
- Child `stdio` server `stderr` output is captured by NanoGate and logged as warnings—never mixed into NanoGate's `stdout`.

If you wrap `nanogate` in a shell script, make sure the wrapper does not `echo` anything to `stdout`, or pass `-quiet` if you want to suppress the startup banner on `stderr`.

## Flags for `stdio` Mode

- `-quiet`: Suppress the startup summary banner on `stderr`.
- `-verbose`: Enable structured JSON logs on `stderr` and `~/.nanogate/logs/app.log`.
- `-config <path>`: Specify the config file explicitly.

## Concurrent Dispatch & Shutdown

`StdioServer` reads NDJSON lines from `stdin` and dispatches each request concurrently in its own goroutine, synchronizing responses back to `stdout` with a write mutex. When `stdin` reaches `EOF` or the process receives `SIGINT`/`SIGTERM`, NanoGate waits for in-flight requests to finish and cleanly closes all running child servers.
