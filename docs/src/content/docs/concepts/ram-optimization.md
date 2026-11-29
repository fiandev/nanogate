---
title: RAM optimization
description: Lazy loading, idle pruning and capability caching.
---

Every `stdio` MCP server is a separate process. NanoGate keeps them out of memory until needed.

## Lazy loading

`stdio` servers are **lazy by default**. They are spawned on the first tool call. Set `lazy_load: false` to start one eagerly.

## Idle timeout

If a child hasn't been used for `gateway.optimization.idle_timeout_seconds` (default `300`), it is stopped gracefully. The next call respawns it.

```yaml
gateway:
  optimization:
    idle_timeout_seconds: 120
```

## Capability caching

`ListTools`, `ListResources` and `ListPrompts` are served from a cache built from each child's capabilities, so listing never wakes a stopped child.

## Targets

- >70% lower idle RAM with 50+ `stdio` servers versus direct client connections
- Routing overhead < 10 ms (P95 < 15 ms)
- 100+ registered children and 50+ concurrent calls
