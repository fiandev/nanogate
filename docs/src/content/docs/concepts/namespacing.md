---
title: Namespacing
description: How NanoGate prevents and resolves tool, resource, and prompt name collisions.
---

When multiplexing many MCP servers behind one endpoint, two servers can easily expose tools, resources, or prompts with identical names (for example `search_database`, `query`, or `read_file`). NanoGate's `registry.Registry` guarantees every exposed capability has a unique name and transparently restores the original name before forwarding requests.

## How Naming Works

NanoGate applies two rules when building its merged capability index (processed deterministically in sorted order by server `name`):

### 1. Explicit `namespace_prefix`

If `namespace_prefix` is set on a server, NanoGate prepends it to all tools, resource URIs, and prompt names from that server. If the prefix does not already end with `_`, NanoGate appends `_` automatically (`fs` becomes `fs_`; `fs_` stays `fs_`).

```yaml
mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

A tool named `read_file` on `local_filesystem` is exposed to the LLM client as `fs_read_file`.

### 2. Automatic Collision Resolution

If `namespace_prefix` is **omitted**, NanoGate exposes the raw capability name (e.g. `search_database`) **as long as no other server exposes the same candidate name**.

If two or more servers produce the same candidate name (for example, both `sales_mcp` and `hr_mcp` expose `search_database` without a `namespace_prefix`, or two servers accidentally share the same `namespace_prefix`), NanoGate automatically falls back to `<server_name>_<original_name>` for the colliding items:

- `sales_mcp` → `sales_mcp_search_database`
- `hr_mcp` → `hr_mcp_search_database`

Non-colliding tools on those servers keep their unprefixed names.

## Transparent Stripping on Dispatch

When the LLM client calls `tools/call`, `resources/read`, or `prompts/get`:

1. `router.Router` looks up the exposed name/URI in `registry.Registry`.
2. It resolves the owning child server name and the original un-namespaced name/URI.
3. It rewrites the `name` (for tools/prompts) or `uri` (for resources) field in the JSON-RPC `params` back to the original value.
4. It forwards the rewritten request to the owning child server.

The child server never sees the gateway prefix and requires zero awareness of NanoGate.

## Best Practices

- **Use short, descriptive `namespace_prefix` values** (like `fs_`, `gh_`, `db_`) so tool names stay readable and predictable for the LLM even as you add more servers later.
- **Avoid changing `namespace_prefix` frequently** if you have saved prompts or agent workflows referencing specific tool names.
