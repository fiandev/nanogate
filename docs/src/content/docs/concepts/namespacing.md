---
title: Namespacing
description: How tool name collisions are resolved.
---

When two servers expose the same tool name (e.g. `search_database`), NanoGate namespaces them automatically so the client sees unique names.

- If `namespace_prefix` is set, it is used (e.g. `fs_` → `fs_read_file`).
- Otherwise the server `name` is used as the prefix.

When a call is routed, the gateway **strips the namespace** before forwarding, so the child receives its original tool name.

```yaml
mcp_servers:
  - name: sales_mcp
    protocol: stdio
    command: sales-mcp
    namespace_prefix: sales_mcp_
  - name: hr_mcp
    protocol: stdio
    command: hr-mcp
    namespace_prefix: hr_mcp_
```

Both servers' `search_database` become `sales_mcp_search_database` and `hr_mcp_search_database`.
