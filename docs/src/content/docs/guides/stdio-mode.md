---
title: stdio mode
description: Run NanoGate as a command launched by your LLM client.
---

Set `northbound_protocol: stdio` (the default):

```yaml
gateway:
  northbound_protocol: stdio
```

The client launches NanoGate and talks MCP over stdin/stdout.

:::caution
In stdio mode **stdout is reserved for the MCP protocol**. All logs go to stderr. Never print to stdout from wrappers around the gateway.
:::

Use `-verbose` to enable verbose logging and `-quiet` to suppress the startup banner.
