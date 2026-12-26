---
title: Konfigurasi
description: Skema lengkap nanogate.yaml, nilai default, aturan validasi, dan ekspansi variabel lingkungan.
---

NanoGate dikonfigurasi cukup dengan satu file YAML: `nanogate.yaml`.

## Pencarian File Konfigurasi

Jika `-config` tidak diberikan, NanoGate mencari file konfigurasi dengan urutan:
1. `./nanogate.yaml` di direktori kerja saat ini
2. `configs/default.yaml` di direktori kerja saat ini
3. `configs/default.yaml` di sebelah binary `nanogate` (atau satu direktori di atasnya)

Sebelum mem-parse YAML, NanoGate memuat file `.env` (`<config-dir>/.env`, `./.env`, `~/.nanogate/.env`) lalu mengekspansi referensi `${VAR}` / `$VAR` dengan `os.ExpandEnv`.

## Contoh Lengkap

```yaml
gateway:
  protocol: http        # stdio | http (default: stdio)
  listen: "127.0.0.1:8080"         # default: ":8080" saat protocol http
  auth_token: "${GATEWAY_TOKEN}"   # Bearer / X-API-Key token untuk mode HTTP
  optimization:
    idle_timeout_seconds: 300      # default: 300 (nilai <= 0 menjadi 300)

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
    lazy_load: true

  - name: github
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-github"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"
    namespace_prefix: "gh_"

  - name: remote_api
    protocol: http
    url: "https://mcp.example.com/mcp"
    auth_token: "${REMOTE_BEARER_TOKEN}"
    headers:
      X-API-Key: "${REMOTE_API_KEY}"
    cookies:
      session: "${REMOTE_SESSION_COOKIE}"
    namespace_prefix: "remote_"
    lazy_load: false
```

## `gateway`

| Kunci | Tipe | Default | Deskripsi |
| --- | --- | --- | --- |
| `protocol` | `"stdio" \| "http"` | `"stdio"` | Protokol transport yang diekspos ke klien LLM. |
| `listen` | `string` | `":8080"` (saat `http`) | Alamat TCP untuk server HTTP northbound. |
| `auth_token` | `string` | `""` (nonaktif) | Token Bearer atau `X-API-Key` yang diharapkan untuk permintaan HTTP northbound. |
| `optimization.idle_timeout_seconds` | `int` | `300` | Detik ketidakaktifan sebelum menghentikan child lazy-loaded. Nilai `<= 0` menjadi `300`. |

## `mcp_servers[]`

Setiap item di dalam `mcp_servers` mendefinisikan satu server MCP hilir.

### Field Umum

| Kunci | Tipe | Wajib | Default | Deskripsi |
| --- | --- | --- | --- | --- |
| `name` | `string` | Ya | — | Identitas unik server. Dipakai di log, metrik, dan prefix fallback saat bentrok. |
| `protocol` | `"stdio" \| "http"` | Ya | — | Transport yang dipakai NanoGate untuk berkomunikasi dengan child ini. |
| `namespace_prefix` | `string` | Tidak | `""` | Awalan untuk tool, URI resource, dan prompt server ini. `_` ditambahkan otomatis jika belum ada. |
| `lazy_load` | `bool` | Tidak | `true` (`stdio`), `false` (`http`) | Menahan child tetap berhenti sampai salah satu kemampuannya dipanggil. |

### Field Server `stdio`

| Kunci | Tipe | Wajib | Deskripsi |
| --- | --- | --- | --- |
| `command` | `string` | Ya | Perintah executable yang dijalankan (misalnya `npx`, `python3`, `uvx`). |
| `args` | `string[]` | Tidak | Argumen baris perintah untuk `command`. |
| `env` | `map[string]string` | Tidak | Variabel environment tambahan untuk proses child (digabung dengan allowlist aman NanoGate). |

### Field Server `http`

| Kunci | Tipe | Wajib | Deskripsi |
| --- | --- | --- | --- |
| `url` | `string` | Ya | URL endpoint HTTP/SSE server MCP hilir. |
| `auth_token` | `string` | Tidak | Bearer token yang dikirim sebagai `Authorization: Bearer <token>`. |
| `headers` | `map[string]string` | Tidak | Header HTTP tambahan di setiap permintaan. Nama header tidak boleh kosong. |
| `cookies` | `map[string]string` | Tidak | Cookie HTTP yang dilampirkan di setiap permintaan. Nama cookie tidak boleh kosong. |

## Hot-Reload

NanoGate memantau file konfigurasi yang dimuat dan menerapkan perubahan `mcp_servers[]` saat berjalan. Reloading **aktif secara default**; gunakan `-no-reload` untuk mematikannya. Watcher dapat diatur dengan `-reload-interval` (default `500ms`) dan `-reload-debounce` (default `150ms`). Lihat [CLI](/id/reference/cli/) untuk daftar flag lengkap.

### Apa yang bisa berubah langsung

Hanya `mcp_servers[]` yang dapat di-reload langsung:
- Server yang ditambahkan atau diperbarui diperiksa sekali saat reload agar kemampuannya dipublikasikan; server lazy kemudian baru dijalankan pada panggilan pertama.
- Server yang diperbarui di-drain dulu sebelum diperiksa ulang agar panggilan yang berjalan selesai dengan aman.
- Jika pemeriksaan ulang gagal, server tersebut dikembalikan ke definisi valid terakhir sementara perubahan lain tetap diterapkan.
- Server yang tidak berubah mempertahankan state berjalan dan cache kemampuannya.

Perubahan pada `gateway.protocol`, `gateway.listen`, `gateway.auth_token`, dan `optimization.idle_timeout_seconds` memerlukan restart (`restart required`).

### Deteksi dan keamanan

Watcher membandingkan hash konten `SHA-256` dan hanya memicu perubahan setelah hash stabil selama jendela debounce. Konfigurasi tidak valid ditolak secara atomik sehingga konfigurasi valid terakhir tetap berjalan.

File `.env` hanya dimuat saat startup, sehingga mengubah `.env` saja tidak memicu reload. Referensi `${ENV}` diekspansi ulang dari environment proses setiap kali config di-reload.

### Perilaku di sisi klien

Sesi LLM northbound tidak pernah terputus. Perubahan diumumkan melalui notifikasi MCP `notifications/tools/list_changed`, `notifications/resources/list_changed`, dan `notifications/prompts/list_changed`.

### Metrik

Snapshot metrik menyertakan objek `reload` dengan counter kumulatif:

| Field | Deskripsi |
| --- | --- |
| `total` | Total percobaan reload, baik diterima maupun ditolak. |
| `failures` | Reload yang ditolak (config tidak valid atau gagal baca/parse). |
| `added`, `updated`, `removed` | Perubahan server yang tercatat pada percobaan reload. |
| `last_success_unix`, `last_failure_unix` | Timestamp Unix reload terakhir yang berhasil / gagal (`0` jika belum ada). |
