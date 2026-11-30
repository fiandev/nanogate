---
title: Configuration
description: Complete nanogate.yaml schema, defaults, validation rules, and environment expansion.
---

NanoGate is configured with a single YAML file `nanogate.yaml`.

## Config File Resolution

If `-config` is not passed, NanoGate looks for a config file in this order:
1. `./nanogate.yaml` in the current working directory
2. `configs/default.yaml` in the current working directory
3. `configs/default.yaml` next to the `nanogate` executable (or one directory above it)

Before parsing YAML, NanoGate loads `.env` files (`<config-dir>/.env`, `./.env`, `~/.nanogate/.env`) and expands all `${VAR}` / `$VAR` references with `os.ExpandEnv`.

## Full Example

```yaml
gateway:
  protocol: http        # stdio | http (default: stdio)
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
| `protocol` | `"stdio" \| "http"` | `"stdio"` | Transport protocol exposed to the LLM client. |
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

## Hot-Reload

NanoGate watches the loaded config file and applies changes to `mcp_servers[]` at runtime. Reloading is **on by default**; pass `-no-reload` to disable it. The watcher can be tuned with `-reload-interval` (default `500ms`) and `-reload-debounce` (default `150ms`). See [CLI](/reference/cli/) for the complete flag list. A minimal setup to try this with is `configs/example-hot-reload.yaml`.

### What can change live

Only `mcp_servers[]` is live-reloadable. Adding, removing, or updating a server is reconciled in place:

- Added and updated definitions are probed once during the reload so their capabilities can be published; lazy servers are then spawned on first call (and respawned on demand after idle pruning), as at startup.
- An updated server is drained before it is re-probed: it stops accepting new calls, in-flight calls are allowed to finish, and only then is the child replaced. NanoGate never force-kills a call in progress.
- If a re-probe fails, that server is rolled back to its last-good definition while the rest of the reload is applied.
- Unchanged servers keep their running state and cached capabilities.

Changes to `gateway.protocol`, `gateway.listen`, `gateway.auth_token`, and `optimization.idle_timeout_seconds` require a restart. NanoGate logs `restart required` with the changed field names and keeps serving with the current settings until you restart it.

### Detection and safety

The watcher polls the file and compares a `SHA-256` content hash, emitting a change only after the hash has stayed stable for the debounce window. Partial writes and atomic rename churn are tolerated: an unreadable or half-written file is ignored until a stable, readable version appears.

Each reload is parsed and validated before anything is applied. An invalid config is rejected atomically, the last-good config stays active, and an error is logged. Log messages name the affected servers but never include tokens or secrets.

`.env` files are loaded only at startup, so editing `.env` alone does not trigger a reload. `${ENV}` references in the config are re-expanded from the process environment each time the config is reloaded.

### Client-visible behavior

Northbound LLM sessions are never disconnected. Changed capabilities are announced with MCP `notifications/tools/list_changed`, `notifications/resources/list_changed`, and `notifications/prompts/list_changed`; clients should re-list tools, resources, or prompts when they receive the corresponding notification. `initialize` advertises `listChanged: true` for all three capability sets.

Embedders can trigger a reload programmatically with `Gateway.ReloadNow(ctx)`. There is no SIGHUP trigger in this phase.

### Metrics

The metrics snapshot includes a `reload` object with cumulative reload counters:

| Field | Description |
| --- | --- |
| `total` | Reload attempts, whether accepted or rejected. |
| `failures` | Rejected reloads (invalid config or read/parse error). |
| `added`, `updated`, `removed` | Server changes recorded for reload attempts, including failed reloads. |
| `last_success_unix`, `last_failure_unix` | Unix timestamp of the last accepted / rejected reload (`0` if none yet). |
