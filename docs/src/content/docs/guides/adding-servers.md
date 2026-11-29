---
title: Adding MCP servers
description: Configure stdio and HTTP child servers.
---

## stdio server

```yaml
- name: heavy_python_ml_tool
  protocol: stdio
  command: python3
  args: ["heavy_mcp.py"]
  lazy_load: true
```

`command` is required.

## HTTP/SSE server

```yaml
- name: remote_database
  protocol: http
  url: "https://api.internal.company.com/mcp/sse"
  auth_token: "${DB_MCP_TOKEN}"
  headers:
    X-Tenant: acme
  cookies:
    session: "${DB_SESSION}"
```

`url` is required. `headers` and `cookies` are optional; their names must not be empty.

## Rules

- `name` is required and must be unique.
- `protocol` must be `stdio` or `http`.
- Use `${ENV}` for secrets.
