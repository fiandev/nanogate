---
title: Optimasi RAM
description: Bagaimana lazy loading, idle pruning, dan cache kemampuan menekan pemakaian memori.
---

Halaman ini menjelaskan bagaimana NanoGate menghemat pemakaian memori saat menjalankan banyak server MCP sekaligus.

## Perhitungan Penghematan Memori

`internal/optimize` melacak jumlah child yang sedang berhenti/idle dan memperkirakan RAM yang dihemat dengan patokan konservatif **64 MiB (`64 * 1024 * 1024` byte) per child yang berhenti**. Saat dimatikan, NanoGate mencatat `active_children` dan `ram_saved_bytes` beserta total permintaan dan error.

## Target Performa

Sesuai target desain NanoGate:
- **Pengurangan memori**: >70% lebih rendah saat mengelola 50+ MCP `stdio` dibanding koneksi langsung
- **Overhead routing**: `< 10ms` per permintaan (`P95 < 15ms`)
- **Skala**: 100+ server MCP child terdaftar dan 50+ panggilan tool bersamaan

## Mekanisme Optimasi

Setiap server MCP `stdio` berjalan sebagai proses OS tersendiri (sering kali runtime Node.js atau Python yang memakan puluhan hingga ratusan MB RAM). Jika klien LLM terhubung langsung ke 50+ server, seluruh 50+ proses tersebut akan terus menyala di memori walaupun hanya 2 atau 3 yang dipakai.

NanoGate mengatasi ini dengan tiga mekanisme: cache kemampuan, lazy loading, dan idle pruning.

### 1. Cache Kemampuan

Saat startup, NanoGate memeriksa setiap server sekali untuk mengambil skema `tools/list`, `resources/list`, dan `prompts/list`, lalu menyimpannya di `registry.Registry`.

Saat klien LLM meminta daftar tool/resource/prompt, NanoGate langsung menjawab dari cache memori dalam hitungan mikrodetik **tanpa menyalakan satu pun proses child**.

```mermaid
flowchart LR
    LLM["Klien LLM"] -->|"tools/list, resources/list, prompts/list"| GW["NanoGate Gateway"]
    GW -->|"Cache Hit (mikrodetik)"| Reg["registry.Registry<br/>(Cache Skema di Memori)"]
    Reg -->|"Skema Tergabung"| LLM
    GW -.->|"Tidak dijalankan / tetap offline"| Child["Proses Child stdio<br/>(0 byte RAM)"]
```

### 2. Lazy Loading

Secara default:
- Server `stdio` memakai `lazy_load: true`
- Server `http` memakai `lazy_load: false`

Untuk server `stdio` yang bersifat lazy:
1. Setelah pemeriksaan singkat saat startup menyimpan kemampuannya, NanoGate langsung menghentikan proses child (`stopIfIdle`).
2. Child tetap berada pada status `StateStopped` (**0 byte** RAM proses child) sampai klien benar-benar memanggil salah satu kemampuannya.
3. Jika beberapa permintaan datang bersamaan ke child yang sedang berhenti, NanoGate menggunakan **deduplikasi singleflight** (`StateStarting` + channel `startDone`) sehingga proses child hanya dinyalakan satu kali.

Untuk menjaga server `stdio` yang sensitif terhadap latensi agar selalu menyala, atur `lazy_load: false`:

```yaml
mcp_servers:
  - name: fast_local_tool
    protocol: stdio
    command: "my-fast-mcp"
    lazy_load: false
```

### 3. Idle Pruning (`optimize.Reaper`)

NanoGate menjalankan `Reaper` latar belakang (`internal/optimize`) yang secara berkala memeriksa semua server dan menghentikan child lazy-loaded yang sudah menganggur.

- **Konfigurasi**: `gateway.optimization.idle_timeout_seconds` (default `300` detik jika kosong atau `<= 0`).
- **Interval pengecekan**: otomatis `idle_timeout / 2`, dibatasi antara `10ms` dan `30s`.
- **Syarat penghentian**: sebuah child hanya dihentikan jika **semua** syarat berikut terpenuhi:
  - `State == StateRunning`
  - `LazyLoad == true`
  - `ActiveCalls == 0` (panggilan yang sedang berjalan tidak pernah diputus)
  - `now - LastUsed >= idle_timeout`

Setelah dihentikan, child kembali ke `StateStopped` dan akan dijalankan ulang secara otomatis pada panggilan berikutnya.

```mermaid
flowchart LR
    Boot(["Startup"]) -->|"periksa skema"| Running["StateRunning<br/>(ActiveCalls > 0 memperbarui LastUsed)"]
    Running -->|"stopIfIdle (lazy_load: true)<br/>atau Reaper (idle >= timeout)"| Stopped["StateStopped<br/>(0 B RAM child)"]
    Stopped -->|"tools/call, resources/read,<br/>prompts/get"| Starting["StateStarting<br/>(singleflight startDone)"]
    Starting -->|"proses siap"| Running
```

```yaml
gateway:
  optimization:
    idle_timeout_seconds: 120 # hentikan child lazy setelah 2 menit tidak aktif
```
