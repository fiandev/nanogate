---
title: Getting started
description: Run NanoGate with your first MCP server in a few minutes.
---

NanoGate is an **MCP Gateway**. It sits between your LLM client and many downstream MCP servers (`stdio` or HTTP/SSE) and exposes them as a single MCP connection. By lazy-loading child processes it dramatically reduces RAM usage.

## 1. Build

```sh
git clone https://github.com/fiandev/nanogate
cd nanogate
make build        # outputs bin/nanogate
```

## 2. Create a config

Create `nanogate.yaml` in the project root:

```yaml
gateway:
  northbound_protocol: stdio
  optimization:
    idle_timeout_seconds: 300

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: fs_
```

## 3. Run

```sh
./bin/nanogate -config nanogate.yaml
```

## 4. Point your client at it

Configure your LLM client (e.g. Claude Desktop) with only the gateway:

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

Your client now sees every tool from every configured server, e.g. `fs_read_file`.

## Next steps

- [Architecture](/concepts/architecture/)
- [Configuration reference](/reference/configuration/)
- [Run in HTTP mode](/guides/http-mode/)
