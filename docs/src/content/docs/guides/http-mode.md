---
title: HTTP/SSE mode
description: Host NanoGate as a persistent HTTP server.
---

```yaml
gateway:
  northbound_protocol: http
  listen: ":8080"
  auth_token: "${GATEWAY_TOKEN}"
```

- `listen` defaults to `:8080`.
- HTTP mode requires Bearer / API-key authentication; see [Security](/guides/security/).
- Responses are streamed without buffering.

```sh
export GATEWAY_TOKEN=change-me
./bin/nanogate -config nanogate.yaml
```
