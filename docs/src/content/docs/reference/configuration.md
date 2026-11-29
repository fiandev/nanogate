---
title: Configuration
description: Full nanogate.yaml reference.
---

NanoGate looks for the file given by `-config`, then `./nanogate.yaml`, then `configs/default.yaml`. `${ENV}` references are expanded before parsing.

## Example

```yaml
gateway:
  northbound_protocol: stdio
  optimization:
    idle_timeout_seconds: 300

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: fs_
```

## `gateway`

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `northbound_protocol` | `stdio` \| `http` | `stdio` | How clients connect |
| `listen` | string | `:8080` (http) | HTTP listen address |
| `auth_token` | string | none | Bearer/API key for HTTP |
| `optimization.idle_timeout_seconds` | int | `300` | Idle time before stopping a child (≤0 → 300) |

## `mcp_servers[]`

| Key | Type | Applies to | Description |
| --- | --- | --- | --- |
| `name` | string | all | Required, unique |
| `protocol` | `stdio` \| `http` | all | Required |
| `command` | string | stdio | Required for stdio |
| `args` | string[] | stdio | Command arguments |
| `url` | string | http | Required for http |
| `auth_token` | string | http | Bearer token sent to the child |
| `headers` | map | http | Extra HTTP headers |
| `cookies` | map | http | Cookies |
| `namespace_prefix` | string | all | Prefix to avoid collisions |
| `lazy_load` | bool | all | Default `true` for stdio, `false` for http |
