---
title: HTTP/SSE mode
description: Host NanoGate as a persistent HTTP server with Streamable HTTP and legacy SSE endpoints.
---

In `http` mode, NanoGate runs as a persistent web server that accepts MCP connections over both **Streamable HTTP** and **legacy HTTP+SSE**, while continuing to manage local `stdio` and remote `http` child servers behind the scenes.

## Configuration

Set `northbound_protocol: http`, choose a `listen` address (defaults to `:8080`), and configure `auth_token`:

```yaml
gateway:
  northbound_protocol: http
  listen: "127.0.0.1:8080"
  auth_token: "${GATEWAY_TOKEN}"
  optimization:
    idle_timeout_seconds: 300

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

Start the server:

```sh
export GATEWAY_TOKEN="change-me-to-a-long-random-token"
./bin/nanogate -config nanogate.yaml
```

## Endpoints

| Method & Path | Auth Required | Protocol / Purpose |
| --- | --- | --- |
| `GET /health` | No | Health check; returns `200 OK` with `{"status":"ok"}`. |
| `POST /mcp` | Yes (when `auth_token` is set) | **Streamable HTTP** MCP endpoint. Supports JSON responses, `202 Accepted` for notifications, and unbuffered SSE streaming when `Accept: text/event-stream` is sent. |
| `GET /sse` | Yes (when `auth_token` is set) | **Legacy HTTP+SSE** stream setup. Emits `event: endpoint` with `/message?sessionId=<id>` and streams `event: message` responses. |
| `POST /message?sessionId=<id>` | Yes (when `auth_token` is set) | **Legacy HTTP+SSE** request submission. Returns `202 Accepted` and delivers the JSON-RPC response over the matching `/sse` stream. |

## Authentication

When `gateway.auth_token` is non-empty, all MCP endpoints (`/mcp`, `/sse`, `/message`) require either:

- `Authorization: Bearer <token>`
- `X-API-Key: <token>`

Unauthenticated or invalid requests receive `401 Unauthorized` with `{"error":"unauthorized"}`. See [Security](/guides/security/) for details.

## Testing with `curl`

Check health:

```sh
curl -s http://localhost:8080/health
# {"status":"ok"}
```

Initialize and list tools over Streamable HTTP (`POST /mcp`):

```sh
curl -s -X POST http://localhost:8080/mcp \
  -H "Authorization: Bearer $GATEWAY_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "jsonrpc": "2.0",
    "id": 1,
    "method": "tools/list"
  }'
```

Stream a tool call with SSE (`Accept: text/event-stream`):

```sh
curl -N -X POST http://localhost:8080/mcp \
  -H "Authorization: Bearer $GATEWAY_TOKEN" \
  -H "Content-Type: application/json" \
  -H "Accept: text/event-stream" \
  -d '{
    "jsonrpc": "2.0",
    "id": 2,
    "method": "tools/call",
    "params": {"name": "fs_read_file", "arguments": {"path": "/tmp/hello.txt"}}
  }'
```

## Request Limits & Shutdown

- Maximum HTTP request body size is **10 MiB** (`10 << 20` bytes).
- `ReadHeaderTimeout` is set to **10 seconds**.
- On `SIGINT` or `SIGTERM`, NanoGate stops accepting new requests, signals active SSE sessions to close, waits up to **5 seconds** for graceful HTTP shutdown, and closes all child servers.
