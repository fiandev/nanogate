---
title: Mode HTTP/SSE
description: Jalankan NanoGate sebagai server HTTP persisten dengan endpoint Streamable HTTP dan legacy SSE.
---

Pada mode `http`, NanoGate berjalan sebagai server web yang menerima koneksi MCP melalui **Streamable HTTP** maupun **legacy HTTP+SSE**, sambil tetap mengelola server child `stdio` lokal dan `http` remote di balik layar.

## Konfigurasi

Atur `protocol: http`, pilih alamat `listen` (default `:8080`), dan tentukan `auth_token`:

```yaml
gateway:
  protocol: http
  listen: "127.0.0.1:8080"
  auth_token: "${GATEWAY_TOKEN}"
  optimization:
    idle_timeout_seconds: 300

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

Jalankan server:

```sh
export GATEWAY_TOKEN="change-me-to-a-long-random-token"
./bin/nanogate -config nanogate.yaml
```

## Endpoint

| Metode & Path | Wajib Auth | Protokol / Fungsi |
| --- | --- | --- |
| `GET /health` | Tidak | Pemeriksaan kesehatan; mengembalikan `200 OK` dengan `{"status":"ok"}`. |
| `POST /mcp` | Ya (jika `auth_token` diisi) | Endpoint MCP **Streamable HTTP**. Mendukung respons JSON, `202 Accepted` untuk notifikasi, dan SSE streaming tanpa buffering saat `Accept: text/event-stream` dikirim. |
| `GET /sse` | Ya (jika `auth_token` diisi) | Setup stream **Legacy HTTP+SSE**. Mengirim `event: endpoint` dengan `/message?sessionId=<id>` dan mengalirkan respons `event: message`. |
| `POST /message?sessionId=<id>` | Ya (jika `auth_token` diisi) | Pengiriman permintaan **Legacy HTTP+SSE**. Mengembalikan `202 Accepted` dan mengirimkan respons JSON-RPC melalui stream `/sse` yang sesuai. |

## Autentikasi

Saat `gateway.auth_token` tidak kosong, semua endpoint MCP (`/mcp`, `/sse`, `/message`) memerlukan salah satu dari:

- `Authorization: Bearer <token>`
- `X-API-Key: <token>`

Permintaan tanpa autentikasi atau token tidak valid akan menerima `401 Unauthorized` dengan `{"error":"unauthorized"}`. Lihat [Keamanan](/id/guides/security/) untuk detailnya.

## Pengujian dengan `curl`

Cek kesehatan:

```sh
curl -s http://localhost:8080/health
# {"status":"ok"}
```

Inisialisasi dan ambil daftar tool via Streamable HTTP (`POST /mcp`):

```sh
curl -s -X POST http://localhost:8080/mcp \
  -H "Authorization: Bearer $GATEWAY_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "jsonrpc": "2.0",
    "id": 1,
    "method": "tools/list"
  }'
```

Stream panggilan tool dengan SSE (`Accept: text/event-stream`):

```sh
curl -N -X POST http://localhost:8080/mcp \
  -H "Authorization: Bearer $GATEWAY_TOKEN" \
  -H "Content-Type: application/json" \
  -H "Accept: text/event-stream" \
  -d '{
    "jsonrpc": "2.0",
    "id": 2,
    "method": "tools/call",
    "params": {"name": "fs_read_file", "arguments": {"path": "/tmp/hello.txt"}}
  }'
```

## Batas Permintaan & Shutdown

- Ukuran maksimum body HTTP adalah **10 MiB** (`10 << 20` byte).
- `ReadHeaderTimeout` diatur ke **10 detik**.
- Saat menerima `SIGINT` atau `SIGTERM`, NanoGate berhenti menerima permintaan baru, memberi sinyal penutupan ke sesi SSE aktif, menunggu hingga **5 detik** untuk shutdown HTTP yang rapi, lalu menutup semua server child.
