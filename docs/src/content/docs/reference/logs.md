---
title: Logs
description: How NanoGate writes verbose logs.
---

When `-verbose` is enabled, NanoGate writes structured JSON logs to `stderr` **and** appends them to `~/.nanogate/logs/app.log` (creating `~/.nanogate/logs/` automatically if your home directory is writable).

this how logs looks like on log file

```sh
$cat ~/.nanogate/logs/app.log
{"time":"2026-11-29T21:45:08.078866108+07:00","level":"INFO","msg":"using config","path":"nanogate.yaml"}
{"time":"2026-11-29T21:45:12.955186598+07:00","level":"WARN","msg":"child stderr","server":"local_filesystem","line":"Secure MCP Filesystem Server running on stdio"}
```