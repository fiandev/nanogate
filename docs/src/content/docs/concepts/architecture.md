---
title: Architecture
description: How NanoGate multiplexes northbound clients and southbound child MCP servers.
---

NanoGate is structured as a modular Go gateway (`internal/`) with a thin CLI entrypoint (`cmd/nanogate/`). It decouples how the LLM client talks to the gateway (**northbound**) from how the gateway talks to downstream MCP servers (**southbound**).

```mermaid
graph TD
    subgraph Northbound ["Northbound Interface (LLM Client Layer)"]
        LLM["LLM Client / Orchestrator<br/>(e.g., Claude Desktop, Custom Agent)"]
    end

    subgraph Gateway ["MCP Gateway Core Engine"]
        NB_Adapter["Northbound Protocol Adapter<br/>(stdio / HTTP-SSE Inbound Server)"]
        Auth["Auth & Security Layer<br/>(Bearer Token / API Key Validation)"]
        
        subgraph ControlPlane ["Control & Routing Plane"]
            ConfigLoader["Config Manager<br/>(Parses nanogate.yaml)"]
            Aggregator["Registry Aggregator & Namespacer<br/>(Handles ListTools, Collisions)"]
            Cache["Capability Schema Cache<br/>(Tools, Resources, Prompts)"]
            Router["Request Router & Dispatcher"]
            Security["Path Security Engine<br/>(allow / ask / always-ask / deny)"]
            TokenSaver["Token Saver & RTK Manager<br/>(Response Compaction)"]
        end

        subgraph OptimizationEngine ["RAM Optimization Engine"]
            ProcessPool["Child Process Manager & Pool"]
            LazyLoader["Lazy Loader Spawner"]
            IdlePruner["Idle Timeout Pruner & Monitor"]
        end

        SB_Adapter["Southbound Protocol Adapter<br/>(stdio Executor / SSE Client)"]
    end

    subgraph Southbound ["Southbound Interface (Child MCP Servers)"]
        Child1["Child MCP 1 (stdio)<br/>e.g., File System<br/><i>(Lazy-loaded / Idle pruned)</i>"]
        Child2["Child MCP 2 (HTTP/SSE)<br/>e.g., Remote DB Server"]
        Child3["Child MCP N (stdio)<br/>e.g., Heavy ML Tool<br/><i>(Lazy-loaded / Idle pruned)</i>"]
    end

    %% Flow Connections
    LLM -->|"stdio / HTTP-SSE Request"| NB_Adapter
    NB_Adapter --> Auth
    Auth --> ConfigLoader
    ConfigLoader --> Aggregator
    Aggregator <--> Cache
    
    %% Execution Route
    NB_Adapter -->|"Tool Call / Execution"| Router
    Router <-->|"Path Policy / Elicitation"| Security
    Router <--> TokenSaver
    Router --> ProcessPool
    ProcessPool <--> LazyLoader
    ProcessPool <--> IdlePruner
    
    ProcessPool --> SB_Adapter
    SB_Adapter -->|"Spawned stdio Process"| Child1
    SB_Adapter -->|"HTTP / SSE Call"| Child2
    SB_Adapter -->|"Spawned stdio Process"| Child3
```

## Lazy Loading & Routing Execution Flow

```mermaid
sequenceDiagram
    autonumber
    actor LLM as LLM Client
    participant GW as MCP Gateway
    participant Cache as Capability Cache
    participant PM as Process Manager
    participant Child as Child MCP (stdio)

    Note over LLM, Child: 1. Bootstrapping Phase
    GW->>Cache: Load cached schemas from nanogate.yaml
    LLM->>GW: ListTools()
    GW-->>LLM: Return aggregated & namespaced tools (Child process remains offline)

    Note over LLM, Child: 2. Tool Execution Phase (Lazy Load Trigger)
    LLM->>GW: CallTool("fs_read_file")
    GW->>GW: Strip namespace ("fs_") -> "read_file"
    GW->>PM: Check child process status ("local_filesystem")
    
    alt Process is Offline
        PM->>Child: Spawn stdio process (npx ...)
        Child-->>PM: Ready
    end

    PM->>Child: Forward "read_file" request
    Child-->>PM: Return execution result
    PM->>GW: Reset idle timer for "local_filesystem"
    GW-->>LLM: Stream result to LLM Client

    Note over LLM, Child: 3. Idle Pruning Phase
    loop Inactivity Monitoring
        PM->>PM: Check idle duration > idle_timeout_seconds
        PM->>Child: Send SIGTERM (Terminate idle process)
        Child-->>PM: Process exited (RAM released)
    end
```

## Northbound vs. Southbound

| Side | Supported Protocols | Role |
| --- | --- | --- |
| **Northbound** (Client → Gateway) | `stdio`, HTTP/SSE (`POST /mcp`, `GET /sse` + `POST /message`) | Accepts MCP JSON-RPC 2.0 requests from the LLM client or orchestrator. |
| **Southbound** (Gateway → Child) | `stdio`, Streamable HTTP/SSE | Spawns local child processes (`exec.CommandContext`) or sends HTTP POST requests to remote MCP servers. |

Because the two sides are independent, NanoGate performs **seamless protocol translation**: an LLM client connected over local `stdio` can invoke tools hosted on a remote authenticated HTTP/SSE server, and an HTTP client can invoke local `stdio` scripts.

## Package Overview

| Package | Responsibility |
| --- | --- |
| `cmd/nanogate` | Parses CLI flags, resolves config and `.env` paths, wires signal handling (`SIGINT`/`SIGTERM`). |
| `internal/cli` | Renders the startup summary table and client connection snippet to `stderr`. |
| `internal/config` | Loads `.env` files, expands `${ENV}` variables, unmarshals and validates `nanogate.yaml`. |
| `internal/gateway` | Top-level orchestrator: probes downstream servers on boot, populates the registry, starts the child manager and northbound transport. |
| `internal/registry` | Thread-safe capability cache for tools, resources, and prompts; handles namespace prefixing and reverse lookups. |
| `internal/router` | Handles `initialize`, `notifications/initialized`, `ping`, and `*/list` locally; enforces path security checks, rewrites namespaced parameters, and forwards `tools/call`, `resources/read`, and `prompts/get`. |
| `internal/security` | Evaluates path-based tool/resource access rules (`allow`, `ask`, `always-ask`, `deny`), normalizes paths/symlinks, and caches per-session `ask` approvals. |
| `internal/child` | Manages child lifecycle states (`stopped`, `starting`, `running`, `failed`), singleflight lazy spawning, fault isolation, and idle stopping. |
| `internal/optimize` | Runs the background idle `Reaper` and computes estimated RAM savings. |
| `internal/tokensaver` | Manages `rtk` release auto-download (SHA-256 verified), enforces opt-in telemetry off (`RTK_TELEMETRY_DISABLED=1`), and compacts `tools/call` text payloads. |
| `internal/transport/northbound` | Implements the client-facing `StdioServer` and `HTTPServer`. |
| `internal/transport/southbound` | Implements `StdioClient` (NDJSON over pipes + curated env allowlist) and `HTTPClient` (JSON/SSE + `Mcp-Session-Id`). |
| `internal/auth` | Constant-time Bearer token / `X-API-Key` HTTP middleware. |
| `internal/observability` | Structured `log/slog` JSON logging and thread-safe per-child latency/error/RAM metrics. |

## Startup & Probing Lifecycle

1. **Config & Env Loading**: NanoGate loads `.env` files (without overwriting existing process env vars), expands `${VAR}` in `nanogate.yaml`, and validates all server definitions.
2. **Token Saver Init (Optional)**: When `gateway.optimization.token_saver.enabled` is `true`, `tokensaver.Manager.Init` resolves or auto-downloads the `rtk` release binary (verifying SHA-256 against `checksums.txt`), writes `[telemetry]\nenabled = false` to an isolated `config.toml`, and prepares `RTK_TELEMETRY_DISABLED=1` + `PATH` for `stdio` child processes.
3. **Concurrent Probing**: `Gateway.Run` probes all configured `mcp_servers` concurrently:
   - Acquires a client (spawning `stdio` or connecting `http`), runs the MCP `initialize` + `notifications/initialized` handshake.
   - Queries `tools/list`, `resources/list`, and `prompts/list` (ignoring JSON-RPC `-32601` Method Not Found if a server doesn't implement resources or prompts).
   - Stores the returned capabilities in `registry.Registry`.
   - If `lazy_load` is `true` (default for `stdio`), immediately stops the child process (`stopIfIdle`) so it consumes zero RAM while idle.
4. **Eager Children & Reaper**: `child.Manager.Start` launches the background `optimize.Reaper` and starts any servers configured with `lazy_load: false`.
5. **Serving**: The northbound server starts accepting client requests until `SIGINT`, `SIGTERM`, or EOF.

## Request Flow

When an LLM client invokes a tool (for example `fs_read_file`):

1. **Northbound Decode**: `StdioServer` or `HTTPServer` parses the JSON-RPC 2.0 request.
2. **Route & Strip Namespace**: `router.Router` looks up `fs_read_file` in `registry.Registry`, resolving it to server `local_filesystem` and original tool name `read_file`. It rewrites `params.name` to `read_file`.
3. **Path Security Check**: If `security` is enabled, `security.Engine` extracts and normalizes any file/folder paths in the request and evaluates server-specific then global rules:
   - `allow`: proceeds immediately.
   - `deny`: blocks the call with a policy error (`CallToolResult{IsError: true}` for `tools/call`).
   - `ask`: prompts the client via MCP `elicitation/create` once per session (falling back to `deny` if the client does not support elicitation) and caches the approval for that session.
   - `always-ask`: prompts via `elicitation/create` on every call without caching.
4. **Singleflight Acquire**: `child.Manager` checks the server's state. If `stopped` or `failed`, a single goroutine transitions it to `starting`, spawns the process, and completes the MCP handshake while any concurrent callers wait on `startDone`.
5. **Forward & Stream**: `Call` or `CallStream` sends the request to the southbound client. In HTTP mode with `Accept: text/event-stream`, SSE chunks are flushed to the client without buffering.
6. **Token Saving (Optional)**: When `token_saver` is enabled, `router.Router` compacts `tools/call` text content above `min_bytes` (stripping ANSI escape sequences and redundant whitespace) before returning the response.
7. **Release & Metric**: `activeCalls` is decremented, `lastUsed` is updated, and per-child request count and latency are recorded in `observability.Metrics`.

## Fault Isolation

Downstream MCP servers are untrusted external processes and network endpoints:

- **Startup probe failures**: If one child fails to start or respond during boot, NanoGate logs a warning, marks that server as failed in the startup banner, and continues running with all other healthy servers.
- **Runtime crashes & transport errors**: If a `stdio` child exits unexpectedly or an `http` child returns a transport error during a call, `child.Manager` transitions that child to `StateFailed`, closes its client, and returns a JSON-RPC error only for the affected request(s). The last 10 lines of `stdio` `stderr` are attached to the error for diagnostics.
- **Automatic recovery**: On the next request to that server, `child.Manager` spawns a fresh child instance automatically.
