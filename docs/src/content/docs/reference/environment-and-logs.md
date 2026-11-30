---
title: Environment files & logs
description: How NanoGate loads .env files, expands environment variables, and writes verbose logs.
---

## Environment files (`.env`)

NanoGate automatically loads `.env` files before reading `nanogate.yaml` and expands `${VAR}` references inside the YAML config.

Files are checked in this order (existing environment variables already set in your shell always take precedence):

1. `<config-dir>/.env` (next to the active config file)
2. `./.env` (current working directory)
3. `~/.nanogate/.env` (global user config directory)

See [Security](/guides/security/) for secret management best practices and child environment isolation details.

## Logs directory

When `-verbose` is enabled, NanoGate writes structured JSON logs to `stderr` **and** appends them to `~/.nanogate/logs/app.log` (creating `~/.nanogate/logs/` automatically if your home directory is writable).
