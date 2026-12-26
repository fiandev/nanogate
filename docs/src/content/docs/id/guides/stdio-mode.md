---
title: Mode stdio
description: Jalankan NanoGate sebagai perintah lokal yang dibuka oleh Claude Desktop, Cursor, atau klien MCP lainnya.
---

Pada mode `stdio` (default), klien LLM kamu menjalankan `nanogate` sebagai subproses dan bertukar pesan JSON-RPC 2.0 per baris (NDJSON) melalui `stdin` dan `stdout`.

## Konfigurasi

Atur `protocol: stdio` (atau kosongkan, karena `stdio` adalah default):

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

## Pengaturan Klien (Claude Desktop / Cursor)

Pastikan `nanogate` sudah terpasang (lihat [Instalasi](/id/installation/)). Cari path lengkapnya dengan `which nanogate`, lalu arahkan klien kamu ke binary tersebut dan file `nanogate.yaml`:

```sh
which nanogate
```

```json
{
  "mcpServers": {
    "nanogate": {
      "command": "/usr/local/bin/nanogate",
      "args": ["-config", "/absolute/path/to/nanogate.yaml"]
    }
  }
}
```

Saat kamu menjalankan `nanogate -config nanogate.yaml` di terminal, NanoGate menampilkan potongan JSON ini (dengan path absolut yang sudah diresolve) ke `stderr` sehingga bisa langsung disalin dan ditempel.

:::tip
Klien GUI seperti Claude Desktop dan Cursor sering kali berjalan dengan `PATH` minimal, jadi gunakan path lengkap dari `which nanogate` (dan path absolut untuk `-config`) dibandingkan nama perintah singkat atau path relatif.
:::

## Disiplin Protokol (`stdout` vs `stderr`)

:::caution
Pada mode `stdio`, **`stdout` dikhususkan sepenuhnya untuk protokol MCP JSON-RPC**. Byte non-JSON apa pun yang tertulis ke `stdout` akan merusak aliran protokol dan memutus koneksi klien.
:::

NanoGate menjaga ini secara ketat:
- Banner startup (`cli.RenderStartup`) ditulis ke `stderr`.
- Log JSON terstruktur (`log/slog`) ditulis ke `stderr` (dan `~/.nanogate/logs/app.log`) saat `-verbose` aktif.
- Output `stderr` dari server child `stdio` ditangkap oleh NanoGate dan dicatat sebagai warning — tidak pernah tercampur ke `stdout` NanoGate.

Jika kamu membungkus `nanogate` di dalam shell script, pastikan script pembungkus tidak melakukan `echo` ke `stdout`, atau gunakan `-quiet` untuk menyembunyikan banner startup di `stderr`.

## Flag untuk Mode `stdio`

- `-quiet`: Menyembunyikan banner ringkasan startup pada `stderr`.
- `-verbose`: Mengaktifkan log JSON terstruktur pada `stderr` dan `~/.nanogate/logs/app.log`.
- `-config <path>`: Menentukan file konfigurasi secara eksplisit.

## Dispatch Paralel & Shutdown

`StdioServer` membaca baris NDJSON dari `stdin` dan mengirim setiap permintaan secara paralel di goroutine masing-masing, lalu menyinkronkan respons kembali ke `stdout` dengan write mutex. Ketika `stdin` mencapai `EOF` atau proses menerima `SIGINT`/`SIGTERM`, NanoGate menunggu permintaan aktif selesai lalu menutup semua server child dengan rapi.
