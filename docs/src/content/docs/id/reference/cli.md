---
title: CLI
description: Flag command-line, output startup, signal, dan perilaku logging untuk nanogate.
---

Referensi antarmuka baris perintah (CLI) `nanogate`, flag, output startup, dan penanganan signal.

## Sinopsis

```sh
nanogate [flags]
```

## Flag

| Flag | Tipe | Default | Deskripsi |
| --- | --- | --- | --- |
| `-config` | `string` | `./nanogate.yaml`, lalu `configs/default.yaml` | Path ke file konfigurasi YAML. |
| `-verbose` | `bool` | `false` | Mengaktifkan log JSON terstruktur (level `info`) pada `stderr` dan `~/.nanogate/logs/app.log`. |
| `-quiet` | `bool` | `false` | Menyembunyikan banner ringkasan startup pada `stderr`. |
| `-no-reload` | `bool` | `false` | Mematikan hot-reload konfigurasi (aktif secara default). |
| `-reload-interval` | `duration` | `500ms` | Seberapa sering file konfigurasi diperiksa perubahannya. |
| `-reload-debounce` | `duration` | `150ms` | Berapa lama hash file baru harus stabil sebelum reload diterapkan. |
| `-version` | `bool` | `false` | Menampilkan versi NanoGate lalu keluar. |

## Contoh

Jalankan dengan file konfigurasi tertentu:

```sh
./bin/nanogate -config /path/to/nanogate.yaml
```

Jalankan dengan log terstruktur verbose untuk debugging:

```sh
./bin/nanogate -config nanogate.yaml -verbose
```

Jalankan tanpa banner startup (untuk launcher klien `stdio` otomatis yang hanya ingin JSON-RPC di `stdout`):

```sh
./bin/nanogate -config nanogate.yaml -quiet
```

Periksa file konfigurasi lebih jarang dengan jendela stabilitas lebih panjang:

```sh
./bin/nanogate -config nanogate.yaml -reload-interval 1s -reload-debounce 500ms
```

Matikan hot-reload dan wajibkan restart saat konfigurasi berubah:

```sh
./bin/nanogate -config nanogate.yaml -no-reload
```

## Hot-Reload

Hot-reload aktif secara default. Saat aktif, NanoGate memantau file dari `-config`, menerapkan perubahan pada `mcp_servers[]` saat berjalan, dan memberi tahu klien MCP melalui `notifications/{tools,resources,prompts}/list_changed` agar mereka memuat ulang daftar kemampuan. Sesi LLM tetap terhubung. Perubahan pada pengaturan level gateway (protocol, listen, auth token, idle timeout) akan mencatat `restart required` alih-alih berlaku langsung. Lihat [Konfigurasi](/id/reference/configuration/#hot-reload) untuk detail lengkap.

Konfigurasi yang tidak valid saat reload ditolak secara atomik; konfigurasi valid terakhir tetap aktif dan NanoGate tetap melayani permintaan.

## Signal & Perilaku Keluar

- NanoGate mendengarkan `SIGINT` dan `SIGTERM`.
- Saat menerima signal (atau `stdin` `EOF` pada mode `stdio`), gateway berhenti menerima permintaan, mematikan idle reaper, menutup semua server child, dan mencatat ringkasan metrik akhir (`total_requests`, `total_errors`, `active_children`, `ram_saved_bytes`) jika `-verbose` aktif.
- Konfigurasi tidak valid atau file tidak terbaca saat startup mencetak error ke `stderr` dan keluar dengan kode `1`.
- `SIGHUP` belum ditangani pada fase ini; gunakan `Gateway.ReloadNow(ctx)` jika kamu menyematkan NanoGate dan butuh pemicu manual.

## Output Startup

Kecuali `-quiet` diberikan, NanoGate menulis ringkasan startup ke `stderr` setelah semua server hilir selesai diperiksa:
- Path konfigurasi aktif, protokol northbound, dan nilai `idle_timeout_seconds`
- Tabel pemeriksaan per server (`SERVER`, `PROTOCOL`, `STATUS`, `TOOLS`, `RESOURCES`, `PROMPTS`)
- Detail koneksi:
  - Pada mode `http`: base URL, endpoint (`/mcp`, `/sse`, `/message`, `/health`), dan status autentikasi
  - Pada mode `stdio`: potongan JSON `mcpServers` siap tempel untuk Claude Desktop dan Cursor

### Contoh Output

```text
NanoGate MCP Gateway
  Config:       nanogate.yaml
  Protocol:     stdio
  Idle timeout: 300s

Downstream Servers:
  SERVER                PROTOCOL  STATUS  TOOLS  RESOURCES  PROMPTS
  local_filesystem      stdio     ready   14     0          0
  public_memory_server  stdio     ready   9      1          0
  weather               stdio     ready   6      0          0
  github                http      ready   44     4          2
  browser               stdio     ready   25     0          0

Client Config (Claude Desktop / Cursor):
{
  "mcpServers": {
    "nanogate": {
      "command": "/home/fiandev/tools/NanoGate/bin/nanogate",
      "args": [
        "-config",
        "/home/fiandev/tools/NanoGate/nanogate.yaml"
      ]
    }
  }
}
```
