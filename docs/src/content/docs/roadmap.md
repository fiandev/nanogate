---
title: Roadmap
description: Current status and planned future phases for NanoGate.
---

NanoGate is developed in phases. Phase 1 (the core gateway) is complete and usable in production; the phases that follow build on that foundation in dependency order. This page tracks what has shipped, what is in flight, and what is planned next.

## Status at a glance

| Phase | Title | Status | Depends on |
| --- | --- | --- | --- |
| 1 | Core MCP Gateway | **Complete** | — |
| 2 | Dynamic Config Hot-Reload | **Complete** | Phase 1 |
| 3 | Backend Load Balancing | **Complete** | Phase 1, Phase 2 |
| 4 | Web GUI Dashboard | Planned | Phase 1–3 |

Each phase is additive: NanoGate keeps its current lazy-loading, fault-isolation, and authentication behavior as the default, and later phases layer new capabilities on top without changing the northbound MCP contract.

```mermaid
flowchart LR
    P1["Phase 1 — Core Gateway<br/>Complete"]
    P2["Phase 2 — Hot-Reload<br/>Complete"]
    P3["Phase 3 — Load Balancing<br/>Complete"]
    P4["Phase 4 — Web Dashboard<br/>Planned"]

    P1 -->|"stable base"| P2
    P2 -->|"pool membership changes go live"| P3
    P3 -->|"telemetry from pools"| P4

    classDef done fill:#dcfce7,stroke:#16a34a,color:#14532d;
    classDef next fill:#fef3c7,stroke:#d97706,color:#451a03;
    classDef later fill:#f1f5f9,stroke:#64748b,color:#0f172a;
    class P1,P2,P3 done;
    class P4 next;
```

`fill` sets the node background; `color` sets the label text. Keep them paired so every status badge stays high-contrast in both light and dark site themes.

## Phase 1 — Core MCP Gateway (Complete)

The core gateway is implemented and tested. It covers everything needed to put NanoGate in front of a set of MCP servers today:

**Transports**
- Northbound `stdio` (NDJSON) and `http` (Streamable HTTP `POST /mcp`, legacy `GET /sse` + `POST /message`, `GET /health`)
- Southbound `stdio` (process management, curated env allowlist, stderr tailing) and `http` (JSON/SSE streaming, `Mcp-Session-Id`)

**Routing & optimization**
- Concurrent startup probing, capability registry caching, and deterministic namespace collision resolution
- Singleflight lazy spawning, idle-timeout process pruning, and per-child fault isolation

**Security & configuration**
- Constant-time Bearer / `X-API-Key` authentication and `.env` + `${ENV}` secret expansion

For the design behind these features, see [Architecture](/concepts/architecture/), [RAM optimization](/concepts/ram-optimization/), [Namespacing](/concepts/namespacing/), and [Security](/guides/security/).

## Phase 2 — Dynamic Config Hot-Reload (Complete)

**Goal:** apply changes to `nanogate.yaml` — adding, removing, or updating downstream servers — at runtime without dropping active northbound LLM client connections.

Hot-reload watches the config file, validates and diffs the new definition, and reconciles only the parts that changed. Unaffected children keep their running state and in-flight calls are never interrupted. It is on by default and can be disabled with `-no-reload`; see [CLI](/reference/cli/#hot-reload) and [Configuration](/reference/configuration/#hot-reload). Only `mcp_servers[]` is live-reloadable — changes to gateway settings log `restart required`.

```mermaid
sequenceDiagram
    autonumber
    actor Op as Operator
    participant File as nanogate.yaml
    participant GW as Gateway
    participant Reg as Registry
    participant CM as Child Manager
    participant LLM as LLM Client (northbound)

    Op->>File: Add / remove / update a server
    File-->>GW: Change detected
    GW->>GW: Parse and validate new config
    GW->>Reg: Diff capabilities / apply adds / updates / removals
    GW->>CM: Reconcile children (stop removed + keep unchanged)
    Note over GW,CM: Unchanged children and in-flight calls survive the reload
    GW-->>LLM: Refreshed ListTools / ListResources / ListPrompts
    LLM->>GW: CallTool on a newly added server
    GW->>CM: Lazy-spawn on first call
    CM-->>GW: Result
    GW-->>LLM: Result — session never disconnected
```

**Key behaviors**
- The watcher polls with a `SHA-256` content hash and a debounce window (`500ms` interval and `150ms` debounce by default), so partial writes and atomic-renaming editors do not trigger spurious reloads.
- Invalid configs are rejected atomically: the last known-good configuration stays active and an error is logged. Server names are logged; secrets never are.
- Added and updated servers follow the lazy-load lifecycle and are spawned on first call. Updated servers are drained (no new calls, in-flight calls finish) before re-probe, never force-killed; a failed probe rolls that server back to its last-good definition.
- Removing a server stops its child gracefully and withdraws its namespaced capabilities from the registry; unchanged servers keep their running state.
- Active northbound sessions (stdio pipes and HTTP/SSE streams) remain connected throughout. Clients receive MCP `notifications/{tools,resources,prompts}/list_changed` and should re-list; `initialize` advertises `listChanged: true`.
- Reload counters are available in the metrics snapshot under `reload` (total, failures, added, updated, removed, last success/failure).
- `.env` changes do not trigger reload; `${ENV}` is re-expanded from the process environment on reload. `Gateway.ReloadNow(ctx)` is a manual hook — there is no SIGHUP trigger in this phase.

## Phase 3 — Backend Load Balancing (Complete)

**Goal:** route tool calls across pools of identical backend MCP server instances for higher throughput and redundancy.

One logical server definition in `mcp_servers[]` can map to multiple `instances[]` (supporting both `stdio` and `http` endpoints with inheritance from server-level defaults). The registry exposes a single namespaced capability set, while `pool.Balancer` selects a healthy instance per call. Phase 2 hot-reload reconciles pool membership at runtime, draining only removed or modified instances while unaffected instances keep serving.

```mermaid
flowchart TD
    LLM["LLM Client"] --> NB["Northbound transport<br/>(stdio / HTTP-SSE)"]
    NB --> Router["Auth + Router<br/>(namespace stripped)"]
    Router --> Pool{"Logical server:<br/>pool selector"}

    Pool -->|"call 1"| A["Instance A<br/>(stdio)"]
    Pool -->|"call 2"| B["Instance B<br/>(stdio)"]
    Pool -->|"call 3"| C["Instance C<br/>(HTTP/SSE)"]

    A --> Health["Health checks / failure ejection"]
    B --> Health
    C --> Health
    Health -.->|"update healthy set"| Pool

    A & B & C --> Result["Streamed result to client"]
```

**Key behaviors**
- Pluggable selection strategies configured per logical server via `strategy` (`round_robin` by default, `least_latency` using EWMA latency, or custom strategies registered via `pool.RegisterStrategy`).
- Passive failure ejection (`health_check.failure_threshold`, default `1`) isolates failed calls to the failing instance and ejects it for `health_check.cooldown_seconds` (default `30s`) before half-open retry; single-instance servers bypass ejection so respawn behavior is preserved.
- Optional periodic active `ping` health checks (`health_check.interval_seconds > 0`) probe running, eager, or cooldown-elapsed instances while leaving stopped `lazy_load` instances asleep.
- Capabilities are probed once per logical server (falling back across pool instances if one fails), so the registry cache does not grow with pool size.
- Lazy loading and idle pruning apply independently to every instance in a pool (`<server>/<instance>`).

## Phase 4 — Web GUI Dashboard (Planned)

**Goal:** provide a real-time web interface to inspect active vs. stopped child processes, estimated RAM savings, per-child latency, and tool invocation statistics.

The dashboard is read-only: it consumes the same internal state and metrics NanoGate already tracks, exposed through a local, authenticated snapshot/metrics API. It will not change how MCP clients connect to the gateway.

```mermaid
flowchart LR
    subgraph Internal["NanoGate internals"]
        CM["Child Manager<br/>states & uptime"]
        Opt["Optimizer<br/>RAM saved"]
        Obs["Observability<br/>latency & errors"]
        Reg["Registry<br/>tool counts"]
    end

    subgraph API["Local metrics API"]
        Snap["Snapshot + metrics endpoint<br/>(Bearer / API-key protected)"]
    end

    subgraph UI["Web GUI"]
        View["Dashboard<br/>processes · RAM · latency · tools"]
    end

    CM --> Snap
    Opt --> Snap
    Obs --> Snap
    Reg --> Snap
    Snap --> View
```

**Key behaviors**
- Live view of each child's state (`stopped`, `starting`, `running`, `failed`) and last-used time.
- Estimated RAM saved from idle pruning, using the same accounting as the shutdown log.
- Per-child request counts, latency, and error rates, plus aggregate tool invocation statistics.
- Access is gated by the existing authentication layer; the dashboard never exposes secrets from the config.

## Out of scope

The following are intentionally not on the near-term roadmap:

- Building new MCP servers — NanoGate only multiplexes existing ones.
- Persisting tool results or acting as a cache for downstream data.
- Hot-reloading the auth credentials' underlying secret store beyond re-reading `${ENV}` from the refreshed config.

Roadmap items are ordered by dependency and may change as the project evolves. For the currently available flags and configuration keys, see [CLI](/reference/cli/) and [Configuration](/reference/configuration/).
