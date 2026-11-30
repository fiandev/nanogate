---
title: Security
description: Authentication, secret management, and child process environment isolation.
---

NanoGate is designed to safely bridge local developer tools and remote APIs without leaking credentials across child processes or exposing unauthenticated HTTP endpoints.

### 1. HTTP Authentication

When `gateway.protocol` is `http`, protect the gateway by setting `gateway.auth_token`:

```yaml
gateway:
  protocol: http
  listen: "127.0.0.1:8080"
  auth_token: "${GATEWAY_TOKEN}"
```

- Clients must send either `Authorization: Bearer <token>` (case-insensitive `Bearer` prefix) or `X-API-Key: <token>`.
- Token verification hashes both values with SHA-256 and compares them using `crypto/subtle.ConstantTimeCompare` to prevent timing side-channels.
- `GET /health` remains unauthenticated so load balancers and process supervisors can probe liveness without credentials.
- If `gateway.auth_token` is empty, HTTP authentication is disabled—only do this on trusted loopback interfaces.

:::caution
NanoGate serves plain HTTP. When exposing `http` mode beyond `127.0.0.1`, place it behind a TLS-terminating reverse proxy (Caddy, Nginx, Traefik) or private tunnel.
:::

```yaml
  - name: github
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-github"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"
```

### 2. Logging & Redaction

- NanoGate never logs `gateway.auth_token`, child `auth_token`, `headers`, or `cookies`.
- In `stdio` mode, all logs and startup banners are written to `stderr` (and `~/.nanogate/logs/app.log` when `-verbose` is set), never `stdout`.

See [Logs](/reference/logs/) for more details about logs.

### 3. Child Process Environment Isolation

When NanoGate spawns a `stdio` child process, **it does not forward your entire shell environment**. This prevents a third-party MCP server from reading `GATEWAY_TOKEN`, cloud credentials, or tokens belonging to other MCP servers.

```mermaid
flowchart LR
    subgraph Host["Host / Shell Environment"]
        Allow["Allowlisted System Vars<br/>(PATH, HOME, TMPDIR, DISPLAY, ...)"]
        Secrets["Other Host Secrets<br/>(GATEWAY_TOKEN, AWS_*, other tokens)"]
    end

    subgraph Config["nanogate.yaml (per-server env:)"]
        Explicit["Explicit Server Env<br/>(e.g. GITHUB_PERSONAL_ACCESS_TOKEN)"]
    end

    Filter["NanoGate Child Env Builder"]

    subgraph Child["Isolated stdio Child Process"]
        ChildEnv["Child Process Env<br/>Allowlisted Vars + Explicit Server Env"]
    end

    Allow -->|"forwarded"| Filter
    Secrets -.->|"blocked"| Filter
    Explicit -->|"injected"| Filter
    Filter --> ChildEnv
```

Only a curated allowlist of system/desktop variables is inherited automatically:
- `PATH`, `HOME`, `TMPDIR`, `USER`, `LANG`, `LC_ALL`
- `SSL_CERT_FILE`, `SSL_CERT_DIR`, `NODE_EXTRA_CA_CERTS`
- `DISPLAY`, `WAYLAND_DISPLAY`, `XAUTHORITY`, `DBUS_SESSION_BUS_ADDRESS`
- `XDG_RUNTIME_DIR`, `XDG_CACHE_HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`
- `PLAYWRIGHT_BROWSERS_PATH`

Any secret a specific `stdio` server needs must be explicitly granted in that server's `env:` block.
