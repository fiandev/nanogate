---
title: Troubleshooting
description: Diagnose and fix common configuration, transport, and child server issues.
---

This page explains several common issues you might encounter while running NanoGate.

## Configuration & Validation Errors

### List of Error Messages
| Error Message | Cause & Fix |
| --- | --- |
| `invalid protocol` | `gateway.protocol` must be `stdio` or `http` (or omitted for `stdio`). |
| `server name missing or duplicated` | Every entry under `mcp_servers` requires a non-empty, unique `name`. |
| `server <name>: command required` | A `stdio` server is missing `command`. |
| `server <name>: url required` | An `http` server is missing `url`. |
| `server <name>: invalid protocol` | `protocol` must be `stdio` or `http`. |
| `server <name>: env name must not be empty` | Check for blank keys under `env:` on a `stdio` server. |
| `server <name>: header name must not be empty` | Check for blank keys under `headers:` on an `http` server. |
| `server <name>: cookie name must not be empty` | Check for blank keys under `cookies:` on an `http` server. |

## Missing Environment Variables in `stdio` Children

Sometime you got an error like, `stdio` child server complains about a missing API key (e.g., `GITHUB_TOKEN is not set`) even though it is exported in your shell or `.env`.

NanoGate filters inherited environment variables through a security allowlist so secrets aren't leaked to every child process.

### Problem Solving

Explicitly map the variable in that server's `env:` block in `nanogate.yaml`:

```yaml
mcp_servers:
  - name: github
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-github"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"
```

## Empty `Authorization` Header Error on `http` Child

You got `empty Authorization header (check configured token or env var)`
because you configured `headers: { Authorization: "Bearer ${MY_TOKEN}" }`, but `MY_TOKEN` was unset so `os.ExpandEnv` expanded it to `"Bearer "`

### Problem Solving

Define `MY_TOKEN` in your shell or `.env` file, or use the top-level `auth_token: "${MY_TOKEN}"` field on the server.

```yaml
mcp_servers:
  - name: remote_api
    protocol: http
    url: "https://mcp.example.com/mcp"
    auth_token: "${REMOTE_BEARER_TOKEN}" ## when just require bearer token
    headers:
      X-API-Key: "${REMOTE_API_KEY}" ## when you need custom header
    cookies:
      session: "${REMOTE_SESSION_COOKIE}" ## when you need cookie
    namespace_prefix: "remote_"
```

## Tools Not Appearing or Renamed Unexpectedly

- Check `namespace_prefix` on the server: tools appear as `<prefix><tool>` (with `_` appended if missing).
- If two servers share the same tool name without distinct `namespace_prefix` values, NanoGate automatically prefixes the colliding tools with `<server_name>_`.
- Run `./bin/nanogate -config nanogate.yaml` in a terminal to inspect the startup table and verify that `STATUS` is `ready` and `TOOLS` > `0`.

## First Tool Call Is Slow

Because `stdio` servers default to `lazy_load: true`, the first call after startup (or after `idle_timeout_seconds`) spawns the child process and runs the MCP `initialize` handshake. For latency-sensitive servers, set `lazy_load: false` on that server entry.

```yaml
mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp", "./"]
    namespace_prefix: "fs_"
    lazy_load: false ## this will load on startup

  - name: memory_graph
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-memory"]
    lazy_load: true ## this will load on demand
```

## Client Disconnects in `stdio` Mode

`stdout` is strictly reserved for JSON-RPC 2.0 NDJSON messages. Ensure any wrapper script around `nanogate` does not print to `stdout`. Use `-quiet` if your client does not handle `stderr` startup banners cleanly.

## Enabling Verbose Logs

Run NanoGate with `-verbose` to emit structured JSON logs (`log/slog`) to `stderr` and `~/.nanogate/logs/app.log`:

```sh
./bin/nanogate -config nanogate.yaml -verbose
```

If a `stdio` child crashes, NanoGate automatically includes up to the last 10 lines of that child's `stderr` in the returned error message.
