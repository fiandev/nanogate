---
title: Log
description: Bagaimana NanoGate menulis log verbose.
---

Ketika `-verbose` diaktifkan, NanoGate menulis log JSON terstruktur ke `stderr` **dan** menambahkannya ke `~/.nanogate/logs/app.log` (folder `~/.nanogate/logs/` dibuat otomatis jika direktori home bisa ditulis).

Berikut contoh tampilan isi file log:

```sh
$ cat ~/.nanogate/logs/app.log
{"time":"2026-11-29T21:45:08.078866108+07:00","level":"INFO","msg":"using config","path":"nanogate.yaml"}
{"time":"2026-11-29T21:45:12.955186598+07:00","level":"WARN","msg":"child stderr","server":"local_filesystem","line":"Secure MCP Filesystem Server running on stdio"}
```
