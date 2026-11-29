---
title: CLI
description: Command-line flags for the nanogate binary.
---

```sh
nanogate [flags]
```

| Flag | Default | Description |
| --- | --- | --- |
| `-config` | `./nanogate.yaml`, then `configs/default.yaml` | Path to the config file |
| `-verbose` | `false` | Verbose logging |
| `-quiet` | `false` | Suppress the startup banner |

The gateway shuts down gracefully on `SIGINT` / `SIGTERM`.
