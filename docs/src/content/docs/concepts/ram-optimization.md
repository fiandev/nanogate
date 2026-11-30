---
title: RAM optimization
description: How lazy loading, idle pruning, and capability caching minimize memory usage.
---

this page explains how NanoGate optimizes the memory usage when running many MCP servers

## Memory Savings Accounting

`internal/optimize` tracks the number of stopped/idle children and estimates RAM saved using a conservative baseline of **64 MiB (`64 * 1024 * 1024` bytes) per stopped child**. On shutdown, NanoGate logs `active_children` and `ram_saved_bytes` along with total request and error counts.

## Performance Targets

Per the NanoGate design requirements:
- **Memory reduction**: >70% lower baseline idle RAM when managing 50+ `stdio` MCPs compared to direct client connections
- **Routing overhead**: `< 10ms` per request (`P95 < 15ms`)
- **Scale**: 100+ registered child MCPs and 50+ concurrent tool calls


## Mechanism of Optimization

Every `stdio` MCP server runs as an independent OS process (often a Node.js or Python runtime consuming tens or hundreds of megabytes of RAM). When an LLM client connects to 50+ MCP servers directly, all 50+ processes sit resident in memory even if only 2 or 3 are used in a session.

NanoGate solves this with three complementary mechanisms: capability caching, lazy loading, and idle pruning.

### 1. Capability Caching

At startup, NanoGate probes each configured server once to collect its `tools/list`, `resources/list`, and `prompts/list` schemas and stores them in `registry.Registry`.

When an LLM client later sends `tools/list`, `resources/list`, or `prompts/list`, NanoGate answers directly from its in-memory cache in microseconds **without spawning or waking any child process**.

```mermaid
flowchart LR
    LLM["LLM Client"] -->|"tools/list, resources/list, prompts/list"| GW["NanoGate Gateway"]
    GW -->|"Cache Hit (microseconds)"| Reg["registry.Registry<br/>(In-Memory Schema Cache)"]
    Reg -->|"Aggregated Schemas"| LLM
    GW -.->|"Not spawned / stays offline"| Child["stdio Child Processes<br/>(0 bytes RAM)"]
```

### 2. Lazy Loading

By default:
- `stdio` servers have `lazy_load: true`
- `http` servers have `lazy_load: false`

For a lazy `stdio` server:
1. After the brief startup probe caches its capabilities, NanoGate stops the child process immediately (`stopIfIdle`).
2. The child remains in `StateStopped` (consuming **0 bytes** of child process RAM) until a client actually calls `tools/call`, `resources/read`, or `prompts/get` targeting one of its capabilities.
3. If multiple concurrent requests hit the same stopped child simultaneously, NanoGate uses **singleflight deduplication** (`StateStarting` + `startDone` channel) so the child process is spawned only once.

To keep a latency-critical `stdio` server always warm in memory, set `lazy_load: false`:

```yaml
mcp_servers:
  - name: fast_local_tool
    protocol: stdio
    command: "my-fast-mcp"
    lazy_load: false
```

### 3. Idle Pruning (`optimize.Reaper`)

NanoGate runs a background `Reaper` (`internal/optimize`) that periodically checks all configured servers and stops idle lazy-loaded children.

- **Configuration**: `gateway.optimization.idle_timeout_seconds` (defaults to `300` seconds if unset or `<= 0`).
- **Check interval**: Automatically set to `idle_timeout / 2`, clamped between `10ms` and `30s`.
- **Eligibility**: A child is stopped only when **all** of the following are true:
  - `State == StateRunning`
  - `LazyLoad == true`
  - `ActiveCalls == 0` (in-flight calls are never interrupted)
  - `now - LastUsed >= idle_timeout`

Once stopped, the child returns to `StateStopped` and will be respawned transparently on the next request.

```mermaid
flowchart LR
    Boot(["Startup"]) -->|"probe schemas"| Running["StateRunning<br/>(ActiveCalls > 0 updates LastUsed)"]
    Running -->|"stopIfIdle (lazy_load: true)<br/>or Reaper (idle >= timeout)"| Stopped["StateStopped<br/>(0 B child RAM)"]
    Stopped -->|"tools/call, resources/read,<br/>prompts/get"| Starting["StateStarting<br/>(singleflight startDone)"]
    Starting -->|"process ready"| Running
```

```yaml
gateway:
  optimization
    idle_timeout_seconds: 120 # stop lazy children after 2 minutes of inactivity
```
