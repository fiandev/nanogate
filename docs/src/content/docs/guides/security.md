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

### 4. Tool-Call Path Security (`allow`, `ask`, `always-ask`, `deny`)

NanoGate can enforce path-based access control on `tools/call` and `resources/read` before any request reaches a downstream server. This prevents tools from reading or modifying sensitive files, folders, or paths.

#### Permit Modes

| Permit | Behavior |
| --- | --- |
| `allow` | Forwards the call immediately without prompting. |
| `ask` | Prompts the user via MCP `elicitation/create` on first access. Once approved, the decision is cached for the active session (`sessionID` + `server` + `path`). |
| `always-ask` | Prompts the user via MCP `elicitation/create` on **every** matching call without caching. |
| `deny` | Blocks the call immediately and returns an error (`isError: true` for `tools/call`). |

:::note
If the connected client does not advertise the MCP `elicitation` capability (or declines/times out), both `ask` and `always-ask` automatically fall back to `deny`.
:::

#### Configuration (`nanogate.yaml`)

Define global rules under `gateway.security` and optionally override them per server under `mcp_servers[].security`:

```yaml
gateway:
  protocol: stdio
  security:
    enabled: true
    default_permit: allow       # allow | ask | always-ask | deny
    ask_timeout_seconds: 60     # elicitation timeout (default: 60)
    rules:
      - path: "/etc/**"
        permit: deny
      - path: "~/.ssh/**"
        permit: deny
      - path: "**/.env*"
        permit: ask
      - path: "/root/**"
        permit: always-ask
      - path: "/workspace/**"
        permit: ask
        tools: ["write_*", "delete_*"] # optional tool-name glob filter

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp", "./"]
    security:
      default_permit: deny      # allowlist mode for this server
      rules:
        - path: "/tmp/**"
          permit: allow
```

#### Evaluation & Normalization

- **Path extraction & normalization**: NanoGate inspects path-like arguments (`path`, `file_path`, `dir`, `source`, `dest`, `uri`, arrays, and embedded path tokens in shell commands), expands `~`, resolves relative traversal (`../`), and resolves existing parent symlinks before matching.
- **Rule precedence**: Server-specific rules are evaluated before global `gateway.security.rules`, followed by `default_permit`. When a single tool call references multiple paths, the most restrictive permit wins (`deny` > `always-ask` > `ask` > `allow`).
- **Hot-reload**: Updating `gateway.security` or `mcp_servers[].security` in a watched `nanogate.yaml` applies immediately without restarting NanoGate.

### 5. Agent Skill Installation Security

NanoGate treats every agent skill as **untrusted code**, not plain documentation. When installing skills through the built-in `nanogate_skill_*` tools, NanoGate enforces defense-in-depth controls modeled against malicious skill campaigns (such as LeaderboardCoup):

- **Quarantine & Structural Static Scanning**: Newly staged skills enter `quarantine/` first and are scanned without executing any code. Detection uses structural rules (not filenames) covering run-on-install directives, run-on-load `!` commands, overbroad `allowed-tools`, bundled `node_modules/`, embedded executables (ELF/PE/Mach-O), compressed/encoded blobs paired with dynamic execution, self-overwriting/anti-forensics code, hardcoded ephemeral hosts, and dangerous capability combinations.
- **Capability Manifests & Diffs**: Actual capabilities (filesystem paths, network domains, spawned commands, env vars) are extracted and compared against optional declared manifests (`skill.manifest.json/yaml` or `SKILL.md` front matter). Undeclared capabilities raise high-severity findings.
- **No Auto-Execution**: Installing, loading, or reading a skill never runs its scripts. `SKILL.md` directives and `allowed-tools` are treated as untrusted requests, and reads include a security notice when auto-execution hints exist.
- **Immutable SHA-256 Pinning & `skills.lock`**: Approvals are strictly pinned to the exact directory SHA-256 `content_hash`. Re-scanning occurs at approval time to prevent TOCTOU swaps. Updates are treated as fresh installs with file and capability diffs.
- **Read-Only Snapshots & Live Integrity Checks**: Approved skills are snapshotted read-only (`0500`/`0400`) outside the active directory before activation. Every `list` and `read` verifies the live active directory hash and marks tampered skills disabled while keeping the snapshot as evidence.
- **Revocation List & Append-Only Audit Log**: A local `revocations.json` can revoke skills by exact SHA-256 hash or structural rule-ID combinations. All lifecycle events are recorded in `audit.jsonl` outside active skill directories.
- **Incident Isolation**: `nanogate_skill_isolate` immediately disables a skill, preserves its snapshot and audit history, and returns exposed capabilities plus recovery steps.

See [Installing Agent Skills](/guides/skills/) for the full workflow, tool reference, and state directory layout.
