---
title: Mulai cepat
description: Pasang dan jalankan NanoGate dengan server MCP pertamamu dalam beberapa menit.
---

NanoGate adalah **MCP Gateway** yang ditulis dengan Go. NanoGate berada di antara klien LLM kamu (Claude Desktop, Cursor, atau agen kustom) dan berbagai server MCP hilir (`stdio` atau HTTP/SSE), lalu mengekspos semua tool, resource, dan prompt mereka melalui satu endpoint MCP saja.

## 1. Pasang atau jalankan NanoGate

Pasang binary siap pakai di Linux, macOS, atau Windows (Git Bash):

```sh
curl -fsSL https://nanogate.fiandev.com/install | sh
```

Atau di Windows PowerShell:

```powershell
irm https://nanogate.fiandev.com/install.ps1 | iex
```

Atau build langsung dari source (membutuhkan Go 1.27.1 atau lebih baru):

```sh
git clone https://github.com/fiandev/nanogate
cd nanogate
make build
```

Perintah ini mengompilasi `./cmd/nanogate` menjadi `bin/nanogate` — jika kamu build dari source, gunakan `./bin/nanogate` pada perintah di bawah menggantikan `nanogate`. Untuk file `.exe` Windows, paket `.rpm`, Android ARM64, dan `go install`, lihat [Instalasi](/id/installation/).

## 2. Buat `nanogate.yaml`

Buat file `nanogate.yaml` (atau salin dari `configs/default.yaml.example` di repositori):

```yaml
gateway:
  protocol: stdio
  optimization:
    idle_timeout_seconds: 300

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

:::tip
`nanogate.yaml` dan `.env` masuk ke `.gitignore` secara default supaya kamu tidak pernah tidak sengaja melakukan commit path lokal atau secret.
:::

## 3. Verifikasi saat dijalankan

Jalankan NanoGate dari terminal untuk memastikan ia memeriksa semua server hilir dan membangun cache kemampuannya:

```sh
nanogate -config nanogate.yaml
```

Saat baru menyala, NanoGate memeriksa setiap server yang dikonfigurasi secara bersamaan, menyimpan daftar kemampuannya di cache, langsung menghentikan child `stdio` yang bersifat lazy, dan menampilkan ringkasan ke `stderr`:

```text
NanoGate MCP Gateway
  Config:       nanogate.yaml
  Protocol:     stdio
  Idle timeout: 300s

Downstream Servers:
  SERVER            PROTOCOL  STATUS  TOOLS  RESOURCES  PROMPTS
  local_filesystem  stdio     ready   11     0          0

Client Config (Claude Desktop / Cursor):
{
  "mcpServers": {
    "nanogate": {
      "command": "/absolute/path/to/nanogate",
      "args": [
        "-config",
        "/absolute/path/to/nanogate.yaml"
      ]
    }
  }
}
```

Tekan `Ctrl+C` (`SIGINT`) untuk keluar dengan aman.

## 4. Hubungkan klien LLM kamu

Alih-alih mengatur setiap server MCP satu per satu di dalam Claude Desktop atau Cursor, cukup atur **NanoGate saja** menggunakan potongan JSON yang muncul saat startup:

```json
{
  "mcpServers": {
    "nanogate": {
      "command": "/absolute/path/to/nanogate",
      "args": ["-config", "/absolute/path/to/nanogate.yaml"]
    }
  }
}
```

Saat klien terhubung:
1. `tools/list` mengembalikan semua tool yang tersimpan di cache dari setiap server yang sehat (misalnya `fs_read_file`), **tanpa menyalakan** child process `stdio` yang lazy.
2. Ketika LLM memanggil `fs_read_file`, NanoGate menyalakan `local_filesystem` sesuai kebutuhan, menghapus awalan `fs_`, meneruskan `read_file`, lalu mengembalikan hasilnya.
3. Setelah 300 detik tanpa aktivitas, NanoGate menghentikan `local_filesystem` dengan aman untuk membebaskan RAM.

## Langkah berikutnya

- Pelajari cara kerja gateway di balik layar di [Arsitektur](/id/concepts/architecture/)
- Jelajahi [Optimasi RAM](/id/concepts/ram-optimization/) dan [Namespacing](/id/concepts/namespacing/)
- Konfigurasi [Mode HTTP/SSE](/id/guides/http-mode/) untuk deployment remote atau bersama
- Lihat seluruh [Referensi konfigurasi](/id/reference/configuration/)
