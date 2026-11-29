---
title: Security
description: Authentication and secret handling.
---

- **Northbound HTTP** must be protected with a Bearer token or API key via `gateway.auth_token`.
- **Southbound HTTP** children can receive `auth_token`, `headers` and `cookies`.
- **Secrets** belong in environment variables (`${ENV}`) or an untracked `.env` file. Never commit real tokens; `nanogate.yaml` and `.env*` are gitignored (only `.env.example` is tracked).
- NanoGate never logs tokens or secrets.
- Bind to `127.0.0.1:PORT` or put it behind TLS when exposing HTTP mode beyond localhost.
