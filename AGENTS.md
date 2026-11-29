# AGENTS.md — NanoGate

NanoGate is an MCP Gateway in Go: it multiplexes many downstream MCP servers (stdio / HTTP-SSE) behind one MCP endpoint and minimizes RAM via lazy loading, idle pruning and capability caching. Source of truth: [.docs/PRD.md](.docs/PRD.md).

## Tech stack
- Go (module `github.com/fiandev/nanogate`), stdlib-first; `gopkg.in/yaml.v3` for config.
- Add dependencies sparingly; justify any new one.

## Layout
```
cmd/nanogate/            entrypoint (flags, signals, wiring only)
internal/config/         gateway-config.yaml load/validate, ${ENV} expansion
internal/gateway/        top-level wiring and lifecycle
internal/registry/       merge + cache tools/resources/prompts, namespacing
internal/router/         call dispatch, namespace stripping, streaming
internal/child/          child MCP lifecycle: lazy spawn, fault isolation, idle stop
internal/transport/northbound/  LLM-facing stdio and HTTP/SSE servers
internal/transport/southbound/  clients to child stdio and HTTP/SSE servers
internal/optimize/       idle-timeout pruning, memory-savings accounting
internal/auth/           Bearer/API-key middleware
internal/observability/  logging, latency and memory metrics
configs/                 example configs (real gateway-config.yaml is gitignored)
test/                    integration tests and fake MCP servers
docs/  scripts/          documentation and helper scripts
```

## Commands
- `make build` / `make run` / `make test` (race enabled) / `make lint` (`go vet`) / `make fmt` / `make tidy`

## Conventions
- All app code in `internal/`; `cmd/` stays thin.
- Pass `context.Context` first; every goroutine must be cancellable and leak-free.
- Wrap errors with `%w`; never panic on child failure. A crashing child must never crash the gateway (fault isolation).
- Log with `log/slog` (structured); stdout is reserved for the MCP protocol in stdio mode — log to stderr only.
- Table-driven tests; test concurrency with `-race`.
- Never log tokens or secrets; secrets come from `${ENV}` in config.

## Requirements to preserve (from PRD)
- Routing overhead < 10ms per request (P95 < 15ms); support 100+ children and 50+ concurrent calls.
- stdio children are lazy by default; spawned on first tool call, stopped after `idle_timeout_seconds`, respawned on demand.
- `ListTools/Resources/Prompts` served from cache without spawning children.
- Name collisions auto-namespaced (`namespace_prefix` or server name); namespaces stripped before forwarding.
- HTTP northbound requires Bearer/API-key auth.
- Stream without buffering.

## Roadmap (don't build prematurely)
Hot-reload config → load balancing across pools → web dashboard.

## Status
Scaffold only: packages are stubs; `config` is implemented. Next: southbound clients, child manager, registry, router, northbound stdio.
