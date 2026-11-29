---
title: Configuration
description: Complete nanogate.yaml schema, defaults, validation rules, and environment expansion.
---

NanoGate is configured with a single YAML file (commonly `nanogate.yaml`).

## Config File Resolution

If `-config` is not passed, NanoGate looks for a config file in this order:
1. `./nanogate.yaml` in the current working directory
2. `configs/default.yaml` in the current working directory
3. `configs/default.yaml` next to the `nanogate` executable (or one directory above it)

Before parsing YAML, NanoGate loads `.env` files (`<config-dir>/.env`, `./.env`, `~/.nanogate/.env`) and expands all `${VAR}` / `$VAR` references with `os.ExpandEnv`.

## Full Example

```yaml
gateway:
  northbound_protocol: http        # stdio | http (default: stdio)
  listen: "127.0.0.1:8080"         # default: ":8080" when protocol is http
  auth_token: "${GATEWAY_TOKEN}"   # Bearer / X-API-Key token for HTTP mode
  optimization:
    idle_timeout_seconds: 300      # default: 300 (values <= 0 become 300)

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
    lazy_load: true

  - name: github
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-github"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"
    namespace_prefix: "gh_"

  - name: remote_api
    protocol: http
    url: "https://mcp.example.com/mcp"
    auth_token: "${REMOTE_BEARER_TOKEN}"
    headers:
      X-API-Key: "${REMOTE_API_KEY}"
    cookies:
      session: "${REMOTE_SESSION_COOKIE}"
    namespace_prefix: "remote_"
    lazy_load: false
```

## `gateway`

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `northbound_protocol` | `"stdio" \| "http"` | `"stdio"` | Transport protocol exposed to the LLM client. |
| `listen` | `string` | `":8080"` (when `http`) | TCP address for the HTTP northbound server. |
| `auth_token` | `string` | `""` (disabled) | Expected Bearer token or `X-API-Key` for HTTP northbound requests. |
| `optimization.idle_timeout_seconds` | `int` | `300` | Seconds of inactivity before stopping a lazy-loaded child. Values `<= 0` default to `300`. |

## `mcp_servers[]`

Each item in `mcp_servers` defines a downstream MCP server.

### Common Fields

| Key | Type | Required | Default | Description |
| --- | --- | --- | --- | --- |
| `name` | `string` | Yes | — | Unique identifier for the server. Used in logs, metrics, and fallback collision prefixes. |
| `protocol` | `"stdio" \| "http"` | Yes | — | Transport used by NanoGate to talk to this child. |
| `namespace_prefix` | `string` | No | `""` | Prefix prepended to this server's tools, resource URIs, and prompts. A trailing `_` is added automatically if omitted. |
| `lazy_load` | `bool` | No | `true` (`stdio`), `false` (`http`) | Whether to keep the child stopped until a capability is invoked. |

### `stdio` Server Fields

| Key | Type | Required | Description |
| --- | --- | --- | --- |
| `command` | `string` | Yes | Executable to spawn (for example `npx`, `python3`, `uvx`). |
| `args` | `string[]` | No | Command-line arguments passed to `command`. |
| `env` | `map[string]string` | No | Extra environment variables passed to the child process (merged on top of NanoGate's safe allowlist). Empty values are omitted; empty keys fail validation. |

### `http` Server Fields

| Key | Type | Required | Description |
| --- | --- | --- | --- |
| `url` | `string` | Yes | Downstream MCP HTTP/SSE endpoint URL. |
| `auth_token` | `string` | No | Bearer token sent as `Authorization: Bearer <token>`. Takes precedence over `headers.Authorization`. |
| `headers` | `map[string]string` | No | Additional HTTP headers sent with every request. Header names must be non-empty. |
| `cookies` | `map[string]string` | No | HTTP cookies attached to every request. Cookie names must be non-empty. |
