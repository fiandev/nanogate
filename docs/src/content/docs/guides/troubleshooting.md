---
title: Troubleshooting
description: Common problems and fixes.
---

## Config errors

| Message | Cause |
| --- | --- |
| `invalid northbound_protocol` | Value is not `stdio` or `http` |
| `server name missing or duplicated` | Every server needs a unique `name` |
| `command required` | stdio server without `command` |
| `url required` | http server without `url` |
| `invalid protocol` | Server protocol is not `stdio` or `http` |

## Tools missing in the client

Check the server's namespace prefix; tools appear as `<prefix><tool>`.

## First call is slow

The lazy child is being spawned. Set `lazy_load: false` for latency-critical servers.

## Garbled output in stdio mode

Something is writing to stdout. Logs must go to stderr.

## Debugging

Run with `-verbose` to see structured logs on stderr.
