---
title: Adding MCP servers
description: Configure local stdio and remote HTTP/SSE child MCP servers in nanogate.yaml.
---

All downstream servers are declared under `mcp_servers:` in `nanogate.yaml`. Each entry must have a unique `name` and a `protocol` of either `stdio` or `http`.

## Adding a `stdio` server

Use `protocol: stdio` for local CLI tools, Node.js (`npx`), Python (`python3`, `uvx`), or Docker-based MCP servers:

```yaml
mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
    lazy_load: true # default for stdio

  - name: github
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-github"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"
    namespace_prefix: "gh_"
```

### Key `stdio` details

- **`command`** is required; **`args`** is optional.
- **`env`**: Pass per-server environment variables explicitly. Because NanoGate filters the inherited parent environment through a strict allowlist (for security), API keys and tokens **must** be listed under `env:` for the child process to see them. Empty values are omitted.
- **`lazy_load`**: Defaults to `true` for `stdio`. Set `lazy_load: false` to keep a latency-critical child running permanently from startup.

## Adding an `http` server

Use `protocol: http` for remote or containerized MCP servers exposing Streamable HTTP / SSE:

```yaml
mcp_servers:
  - name: remote_database
    protocol: http
    url: "https://api.internal.company.com/mcp"
    auth_token: "${DB_MCP_TOKEN}"
    headers:
      X-Tenant: "acme"
      X-API-Key: "${DB_API_KEY}"
    cookies:
      session: "${DB_SESSION_COOKIE}"
    namespace_prefix: "db_"
```

### Key `http` details

- **`url`** is required.
- **`auth_token`**: Optional. When set, NanoGate sends `Authorization: Bearer <token>` on every request (overriding any `Authorization` key in `headers`).
- **`headers`**: Optional map of custom HTTP headers. Header names must not be empty. If you specify `Authorization` manually in `headers`, NanoGate validates that it is non-empty (so an unexpanded `${VAR}` fails fast with a clear error instead of sending `Bearer `).
- **`cookies`**: Optional map of cookies attached to every request (sorted deterministically by cookie name). Cookie names must not be empty.
- **`Mcp-Session-Id`**: NanoGate automatically captures `Mcp-Session-Id` from server responses and sends it on subsequent requests to that child.
- **`lazy_load`**: Defaults to `false` for `http` servers.

## Validation Rules

NanoGate validates `mcp_servers` at startup and exits with a descriptive error if:
- `name` is missing or duplicated across servers
- `protocol` is not `stdio` or `http`
- A `stdio` server is missing `command`, or has an empty/whitespace key in `env`
- An `http` server is missing `url`, or has an empty/whitespace key in `headers` or `cookies`

## Built-in `add-mcp` Skill & `nanogate_set_env`

NanoGate exposes built-in MCP primitives so connected agents can register new downstream servers and manage secrets safely without touching `.env` directly:

| Primitive | Name / URI | Purpose |
| --- | --- | --- |
| Resource | `nanogate://skills/add-mcp` | Markdown guide pointing to the active `nanogate.yaml` path and setup rules. |
| Prompt | `nanogate_add_mcp` | Loads the same setup guide as a prompt message. |
| Tool | `nanogate_set_env` | Validates and persists an env var into NanoGate's `.env` file (without exposing its path), updates the running process environment, and triggers hot-reload when enabled. |

- When the client supports MCP `elicitation/create`, agents can omit `value` in `nanogate_set_env` and NanoGate will prompt the user interactively.
- NanoGate also advertises these instructions in the MCP `initialize` response (`instructions` field).
