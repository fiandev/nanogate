# NanoGate

**One MCP endpoint for all your MCP servers, with a tiny RAM footprint.**

NanoGate is a lightweight Model Context Protocol (MCP) Gateway written in Go. It sits between your LLM client (Claude Desktop, Cursor, custom orchestrators) and any number of downstream `stdio` or HTTP/SSE MCP servers, exposing them as a single unified MCP connection.

Instead of keeping dozens of idle Node.js or Python MCP processes resident in memory, NanoGate probes and caches their capabilities at startup, stops lazy `stdio` children immediately, spawns them on demand when a tool is called, and prunes them again after an idle timeout.

## Key Features

- **Universal Protocol Multiplexing**: Connect clients over `stdio` or HTTP/SSE (Streamable HTTP `POST /mcp` and legacy `GET /sse` + `POST /message`) and route to any mix of local `stdio` and remote HTTP/SSE MCP servers.
- **Lazy Loading & Idle Pruning**: `stdio` child processes are lazy-loaded by default—spawned on the first `tools/call`, `resources/read`, or `prompts/get`, and gracefully stopped after `idle_timeout_seconds` (default `300s`).
- **Capability Caching**: `tools/list`, `resources/list`, and `prompts/list` are served directly from NanoGate's in-memory registry without waking stopped children.
- **Automatic Namespacing**: Explicit `namespace_prefix` support plus automatic `<server_name>_` collision resolution, stripped transparently before forwarding to children.
- **Fault Isolation**: A crashing or misbehaving child server only fails the in-flight request; NanoGate stays up and respawns the child on the next call.
- **Token Saver Layer (`rtk`)**: Optional `tools/call` text compaction plus automatic `rtk` (`rtk-oss` / `rtk`) release binary download with SHA-256 verification, `PATH` injection for `stdio` children, and opt-in telemetry forced off (`RTK_TELEMETRY_DISABLED=1` and `config.toml`).
- **Path-Based Tool Security**: Rule-based access control for `tools/call` and `resources/read` with 4 permits (`allow`, `ask`, `always-ask`, `deny`), global + per-server rules, hot-reload, and interactive MCP `elicitation/create` confirmation (falling back to `deny` if unsupported).
- **Security by Default**: Constant-time Bearer / `X-API-Key` authentication for HTTP northbound, `.env` + `${ENV}` secret expansion, and a strict environment variable allowlist for `stdio` child processes.

## Quick Start

### 1. Build from source

Requires Go (`1.27+` per `go.mod`).

```sh
git clone https://github.com/fiandev/nanogate
cd nanogate
make build
```

This produces `bin/nanogate`.

### 2. Configure `nanogate.yaml`

Copy `configs/default.yaml.example` to `nanogate.yaml` (gitignored) and customize your servers:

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
./bin/nanogate -config nanogate.yaml
```

In `stdio` mode, NanoGate prints a startup summary (including a ready-to-paste `mcpServers` JSON snippet) to `stderr` and speaks JSON-RPC 2.0 over `stdin`/`stdout`.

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
