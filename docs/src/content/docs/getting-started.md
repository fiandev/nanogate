---
title: Getting started
description: Build and run NanoGate with your first MCP server in a few minutes.
---

NanoGate is an **MCP Gateway** written in Go. It sits between your LLM client (Claude Desktop, Cursor, or a custom agent) and multiple downstream MCP servers (`stdio` or HTTP/SSE), exposing all of their tools, resources, and prompts through a single MCP endpoint.

## 1. Install or run NanoGate

Run directly with `npx` (requires Node.js 18+, no global install):

```sh
npx -y @fiandev/nanogate --help
```

Or install globally via npm:

```sh
npm install -g @fiandev/nanogate
```

Or install the prebuilt binary on Linux and macOS:

```sh
curl -fsSL https://nanogate.fiandev.com/install | sh
```

Or build from source (requires Go 1.27.1 or newer):

```sh
git clone https://github.com/fiandev/nanogate
cd nanogate
make build
```

This compiles `./cmd/nanogate` into `bin/nanogate` — if you built from source, use `./bin/nanogate` in the commands below instead of `nanogate`. For Windows `.exe`, `.rpm` packages, Android ARM64, and `go install`, see [Installation](/installation/).

## 2. Create `nanogate.yaml`

Create a `nanogate.yaml` file (or copy `configs/default.yaml.example` from the repository):

```yaml
gateway:
  protocol: stdio
  optimization:
    idle_timeout_seconds: 300

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

:::tip
`nanogate.yaml` and `.env` are gitignored by default so you never accidentally commit local paths or secrets.
:::

## 3. Verify startup

Run NanoGate from your terminal to verify that it probes your downstream servers and builds its capability cache:

```sh
nanogate -config nanogate.yaml
```

On startup, NanoGate probes each configured server concurrently, caches its capabilities, stops lazy `stdio` children right away, and prints a summary to `stderr`:

```text
NanoGate MCP Gateway
  Config:       nanogate.yaml
  Protocol:     stdio
  Idle timeout: 300s

Downstream Servers:
  SERVER            PROTOCOL  STATUS  TOOLS  RESOURCES  PROMPTS
  local_filesystem  stdio     ready   11     0          0

Client Config (Claude Desktop / Cursor):
{
  "mcpServers": {
    "nanogate": {
      "command": "/absolute/path/to/nanogate",
      "args": [
        "-config",
        "/absolute/path/to/nanogate.yaml"
      ]
    }
  }
}
```

Press `Ctrl+C` (`SIGINT`) to exit cleanly.

## 4. Connect your LLM client

Instead of configuring every MCP server individually inside Claude Desktop or Cursor, configure **only NanoGate** using the JSON snippet printed at startup:

```json
{
  "mcpServers": {
    "nanogate": {
      "command": "/absolute/path/to/nanogate",
      "args": ["-config", "/absolute/path/to/nanogate.yaml"]
    }
  }
}
```

When your client connects:
1. `tools/list` returns every cached tool from every healthy server (for example `fs_read_file`), **without spawning** any lazy `stdio` child processes.
2. When the LLM calls `fs_read_file`, NanoGate spawns `local_filesystem` on demand, strips the `fs_` prefix, forwards `read_file`, and returns the result.
3. After 300 seconds of inactivity, NanoGate gracefully stops `local_filesystem` to reclaim RAM.

## Next steps

- Learn how the gateway works under the hood in [Architecture](/concepts/architecture/)
- Explore [RAM optimization](/concepts/ram-optimization/) and [Namespacing](/concepts/namespacing/)
- Configure [HTTP/SSE mode](/guides/http-mode/) for remote or shared deployments
- Browse the full [Configuration reference](/reference/configuration/)
