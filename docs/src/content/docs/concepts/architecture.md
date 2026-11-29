---
title: Architecture
description: How NanoGate connects clients to child MCP servers.
---

```mermaid
flowchart LR
  C[LLM client] -- "stdio or HTTP/SSE (northbound)" --> G[NanoGate]
  G -- stdio --> A[Child MCP A]
  G -- stdio --> B[Child MCP B]
  G -- HTTP/SSE --> R[Remote MCP]
```

## Northbound and southbound

| Side | Protocols | Description |
| --- | --- | --- |
| Northbound (client → gateway) | `stdio`, HTTP/SSE | Launched as a command by the client, or hosted as an HTTP server |
| Southbound (gateway → child) | `stdio`, HTTP/SSE | Spawned local processes or remote servers |

The two sides are independent: a client may use `stdio` while a child is a remote HTTP server, and vice versa.

## Components

| Package | Role |
| --- | --- |
| `config` | Loads and validates `nanogate.yaml`, expands `${ENV}` |
| `registry` | Merges and caches tools/resources/prompts, applies namespaces |
| `router` | Dispatches calls, strips namespaces, streams results |
| `child` | Child lifecycle: lazy spawn, fault isolation, idle stop |
| `transport/northbound` | Client-facing stdio and HTTP/SSE servers |
| `transport/southbound` | Clients to child servers |
| `optimize` | Idle pruning and memory-savings accounting |
| `auth` | Bearer / API-key middleware |
| `observability` | Structured logs and metrics |

## Request flow

1. Client calls a tool, e.g. `fs_read_file`.
2. The registry resolves the owning child and original tool name.
3. The router makes sure the child is running (spawning it if needed).
4. The call is forwarded with the namespace stripped, and the response is streamed back.
5. The child's idle timer resets.

## Fault isolation

Child crashes, timeouts and protocol errors are returned as errors for that call only. The gateway keeps running and respawns the child on the next request.
