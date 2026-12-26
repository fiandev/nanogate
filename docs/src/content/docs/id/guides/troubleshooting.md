---
title: Solusi masalah
description: Diagnosis dan perbaikan masalah umum konfigurasi, transport, dan server child.
---

Halaman ini menjelaskan beberapa masalah umum yang mungkin kamu temui saat menjalankan NanoGate beserta solusinya.

## Error Konfigurasi & Validasi

### Daftar Pesan Error

| Pesan Error | Penyebab & Solusi |
| --- | --- |
| `invalid protocol` | `gateway.protocol` harus `stdio` atau `http` (atau kosongkan untuk `stdio`). |
| `server name missing or duplicated` | Setiap entri di bawah `mcp_servers` wajib punya `name` yang unik dan tidak kosong. |
| `server <name>: command required` | Server `stdio` belum memiliki `command`. |
| `server <name>: url required` | Server `http` belum memiliki `url`. |
| `server <name>: invalid protocol` | `protocol` harus `stdio` atau `http`. |
| `server <name>: env name must not be empty` | Periksa apakah ada kunci kosong di bawah `env:` pada server `stdio`. |
| `server <name>: header name must not be empty` | Periksa apakah ada kunci kosong di bawah `headers:` pada server `http`. |
| `server <name>: cookie name must not be empty` | Periksa apakah ada kunci kosong di bawah `cookies:` pada server `http`. |

## Variabel Environment Hilang di Child `stdio`

Terkadang server child `stdio` mengeluhkan API key yang hilang (misalnya `GITHUB_TOKEN is not set`) walaupun sudah di-export di shell atau ditulis di `.env`.

NanoGate menyaring variabel environment yang diwariskan melalui allowlist keamanan agar secret tidak bocor ke semua proses child.

### Solusi

Petakan variabel tersebut secara eksplisit di blok `env:` server tersebut pada `nanogate.yaml`:

```yaml
mcp_servers:
  - name: github
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-github"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"
```

## Error Header `Authorization` Kosong pada Child `http`

Kamu mendapat pesan `empty Authorization header (check configured token or env var)` karena mengatur `headers: { Authorization: "Bearer ${MY_TOKEN}" }`, tetapi `MY_TOKEN` belum diisi sehingga menjadi `"Bearer "`.

### Solusi

Isi `MY_TOKEN` di shell atau file `.env`, atau gunakan field `auth_token: "${MY_TOKEN}"` pada konfigurasi server:

```yaml
mcp_servers:
  - name: remote_api
    protocol: http
    url: "https://mcp.example.com/mcp"
    auth_token: "${REMOTE_BEARER_TOKEN}" # saat hanya butuh bearer token
    headers:
      X-API-Key: "${REMOTE_API_KEY}" # saat butuh header kustom
    cookies:
      session: "${REMOTE_SESSION_COOKIE}" # saat butuh cookie
    namespace_prefix: "remote_"
```

## Tool Tidak Muncul atau Namanya Berubah

- Cek `namespace_prefix` pada server: tool akan muncul sebagai `<prefix><tool>` (dengan `_` ditambahkan otomatis jika belum ada).
- Jika dua server punya nama tool yang sama tanpa `namespace_prefix` yang berbeda, NanoGate otomatis menambahkan awalan `<server_name>_`.
- Jalankan `./bin/nanogate -config nanogate.yaml` di terminal untuk memeriksa tabel startup dan pastikan `STATUS` bernilai `ready` dan `TOOLS` > `0`.

## Panggilan Tool Pertama Terasa Lambat

Karena server `stdio` memakai `lazy_load: true` secara default, panggilan pertama setelah startup (atau setelah `idle_timeout_seconds`) perlu menyalakan proses child dan menjalankan handshake MCP `initialize`. Untuk server yang harus selalu cepat merespons, atur `lazy_load: false`:

```yaml
mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp", "./"]
    namespace_prefix: "fs_"
    lazy_load: false # langsung menyala saat startup

  - name: memory_graph
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-memory"]
    lazy_load: true # baru menyala saat dipakai
```

## Klien Terputus di Mode `stdio`

`stdout` dikhususkan sepenuhnya untuk pesan NDJSON JSON-RPC 2.0. Pastikan script pembungkus di sekitar `nanogate` tidak mencetak apa pun ke `stdout`. Gunakan `-quiet` jika klien kamu tidak menangani banner startup di `stderr` dengan baik.

## Mengaktifkan Log Verbose

Jalankan NanoGate dengan `-verbose` untuk mengeluarkan log JSON terstruktur (`log/slog`) ke `stderr` dan `~/.nanogate/logs/app.log`:

```sh
./bin/nanogate -config nanogate.yaml -verbose
```

Jika child `stdio` mengalami crash, NanoGate otomatis menyertakan hingga 10 baris terakhir dari `stderr` child tersebut ke dalam pesan error.
