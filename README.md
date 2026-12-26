# NanoGate

**One MCP endpoint for all your MCP servers, with a tiny RAM footprint.**

![nanogate](./docs/public/assets/thumb_nanogate.jpg)

NanoGate is a lightweight Model Context Protocol (MCP) Gateway written in Go. It sits between your LLM client (Claude Desktop, Cursor, custom orchestrators) and any number of downstream `stdio` or HTTP/SSE MCP servers, exposing them as a single unified MCP connection.

## Key Features

- **Universal Protocol Multiplexing**: Connect clients over `stdio` or HTTP/SSE (Streamable HTTP `POST /mcp` and legacy `GET /sse` + `POST /message`) and route to any mix of local `stdio` and remote HTTP/SSE MCP servers.
- **Lazy Loading & Idle Pruning**: `stdio` child processes are lazy-loaded by default—spawned on the first `tools/call`, `resources/read`, or `prompts/get`, and gracefully stopped after `idle_timeout_seconds` (default `300s`).
- **Capability Caching**: `tools/list`, `resources/list`, and `prompts/list` are served directly from NanoGate's in-memory registry without waking stopped children.
- **Automatic Namespacing**: Explicit `namespace_prefix` support plus automatic `<server_name>_` collision resolution, stripped transparently before forwarding to children.
- **Fault Isolation**: A crashing or misbehaving child server only fails the in-flight request; NanoGate stays up and respawns the child on the next call.
- **Token Saver Layer (`rtk`)**: Optional `tools/call` text compaction plus automatic `rtk` (`rtk-oss` / `rtk`) release binary download with SHA-256 verification, `PATH` injection for `stdio` children, and opt-in telemetry forced off (`RTK_TELEMETRY_DISABLED=1` and `config.toml`).
- **Path-Based Tool Security**: Rule-based access control for `tools/call` and `resources/read` with 4 permits (`allow`, `ask`, `always-ask`, `deny`), global + per-server rules, hot-reload, and interactive MCP `elicitation/create` confirmation (falling back to `deny` if unsupported).
- **Built-in MCP Setup & Secret Management**: Exposes a built-in `add-mcp` guide (`nanogate://skills/add-mcp`, prompt `nanogate_add_mcp`) and `nanogate_set_env` tool so agents can add servers and persist secrets (with MCP elicitation support and auto-reload) without ever seeing or editing `.env` directly.
- **Secure Agent Skill Installation**: Built-in `nanogate_skill_*` tools treat agent skills as untrusted code—staging into quarantine, running structural static scans (run-on-install/run-on-load, `allowed-tools` wildcards, bundled `node_modules`, embedded binaries, encoded/compressed exec loaders, anti-forensics, undeclared capabilities), enforcing no auto-execution, pinning approvals to exact SHA-256 hashes in `skills.lock`, creating read-only snapshots with live integrity checks, checking local revocation lists, recording an append-only audit log, and supporting incident isolation.
- **Security by Default**: Constant-time Bearer / `X-API-Key` authentication for HTTP northbound, `.env` + `${ENV}` secret expansion, and a strict environment variable allowlist for `stdio` child processes.

## Quick Start

### 1. Build from source

Requires Go (`1.27+` per `go.mod`).

```sh
git clone https://github.com/fiandev/nanogate
cd nanogate
make build
```

This produces `bin/nanogate-<version>` (replace `<version>` or use the installed `nanogate` binary).

### 2. Configure `nanogate.yaml`

The easiest way is to run the interactive setup & tutorial TUI:

```sh
nanogate wizard
```

It walks you through choosing `stdio` or `http` mode, adding MCP servers (with presets for Filesystem, Fetch, GitHub, or custom servers), saving secrets to `.env`, and prints a ready-to-paste client config.

Or copy `configs/default.yaml.example` to `nanogate.yaml` (gitignored) and customize it manually:

```yaml
gateway:
  protocol: stdio
  optimization:
    idle_timeout_seconds: 300
    token_saver:
      enabled: false      # set true to enable response compaction & auto-download rtk
      provider: rtk
      auto_download: true
      edition: oss        # oss (Apache-2.0) | standard
      telemetry: false    # opt-in telemetry is always disabled

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

### 3. Run

```sh
nanogate -config nanogate.yaml
```

In `stdio` mode, NanoGate prints a startup summary (including a ready-to-paste `mcpServers` JSON snippet) to `stderr` and speaks JSON-RPC 2.0 over `stdin`/`stdout`.

## CLI Commands

| Command | Description |
| --- | --- |
| `nanogate` | Start the MCP gateway (defaults to `./nanogate.yaml`). |
| `nanogate wizard` | Launch the interactive setup & tutorial TUI (`-config`, `-no-color`). |
| `nanogate update` | Check GitHub Releases and self-update with SHA-256 verification (`-check`, `-version`, `-force`). |
| `nanogate version` | Print the installed NanoGate version. |

## Built-in Tools

| Tool | Purpose |
| --- | --- |
| `nanogate_set_env` | Persist/update an env var without exposing `.env` (supports MCP elicitation + auto-reload). |
| `nanogate_skill_install` | Stage a skill into quarantine and run static security scanning without executing code. |
| `nanogate_skill_approve` | Approve & activate a skill pinned to its exact SHA-256 `content_hash` (+ read-only snapshot). |
| `nanogate_skill_list` | List skills with verdict, hash, revocation status, and live integrity status. |
| `nanogate_skill_read` | Read an active skill file after verifying revocation and SHA-256 integrity. |
| `nanogate_skill_isolate` | Disable a skill for incident response while preserving snapshot & audit logs. |
| `nanogate_skill_remove` | Remove active/quarantined files while preserving audit history. |

Built-in guides are exposed as resources (`nanogate://skills/add-mcp`, `nanogate://skills/install-skill`) and prompts (`nanogate_add_mcp`, `nanogate_install_skill`).

## Documentation

Full documentation is built with Astro Starlight in [`docs/`](docs/):

```sh
cd docs
bun install
bun run dev     # http://localhost:4321
bun run build
```

## Development

```sh
make test   # go test -race ./...
make lint   # go vet ./...
make fmt    # gofmt -w .
make tidy   # go mod tidy
```
