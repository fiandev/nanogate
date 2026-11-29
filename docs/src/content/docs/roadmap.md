---
title: Roadmap
description: Current status and planned future phases for NanoGate.
---

## Current Status (Phase 1 — Complete)

The core MCP Gateway is implemented and tested:
- Northbound `stdio` (NDJSON) and `http` (Streamable HTTP `POST /mcp`, legacy `GET /sse` + `POST /message`, `GET /health`)
- Southbound `stdio` (process management, curated env allowlist, stderr tailing) and `http` (JSON/SSE streaming, `Mcp-Session-Id`)
- Concurrent startup probing, capability registry caching, and deterministic namespace collision resolution
- Singleflight lazy spawning, idle-timeout process pruning, and per-child fault isolation
- Constant-time Bearer / `X-API-Key` authentication and `.env` + `${ENV}` secret expansion

## Planned Phases

1. **Dynamic Config Hot-Reload (Phase 2)**
   Reload `nanogate.yaml` changes (adding, removing, or updating downstream servers) without dropping active northbound LLM client connections.
2. **Backend Load Balancing (Phase 3)**
   Route tool calls across pools of identical backend MCP server instances for higher throughput and redundancy.
3. **Web GUI Dashboard (Phase 4)**
   Real-time web interface to inspect active vs. stopped child processes, estimated RAM savings, per-child latency, and tool invocation statistics.
