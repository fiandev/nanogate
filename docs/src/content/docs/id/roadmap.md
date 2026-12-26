---
title: Peta Jalan
description: Status terkini dan rencana fase pengembangan NanoGate ke depan.
---

NanoGate dikembangkan secara bertahap. Fase 1 (gateway inti) sudah selesai dan siap dipakai di produksi; fase-fase berikutnya dibangun di atas fondasi tersebut secara berurutan. Halaman ini mencatat apa yang sudah dirilis, yang sedang dikerjakan, dan yang direncanakan berikutnya.

## Ringkasan status

| Fase | Judul | Status | Bergantung pada |
| --- | --- | --- | --- |
| 1 | Gateway MCP Inti | **Selesai** | — |
| 2 | Hot-Reload Konfigurasi Dinamis | **Selesai** | Fase 1 |
| 3 | Load Balancing Backend | **Selesai** | Fase 1, Fase 2 |
| 4 | Dashboard Web GUI | Direncanakan | Fase 1–3 |

Setiap fase bersifat aditif: NanoGate tetap mempertahankan perilaku lazy-loading, isolasi error, dan autentikasi sebagai default, sementara fase berikutnya menambahkan fitur baru tanpa mengubah kontrak MCP di sisi klien.

```mermaid
flowchart LR
    P1["Fase 1 — Gateway Inti<br/>Selesai"]
    P2["Fase 2 — Hot-Reload<br/>Selesai"]
    P3["Fase 3 — Load Balancing<br/>Selesai"]
    P4["Fase 4 — Web Dashboard<br/>Direncanakan"]

    P1 -->|"fondasi stabil"| P2
    P2 -->|"perubahan pool langsung aktif"| P3
    P3 -->|"telemetri dari pool"| P4

    classDef done fill:#dcfce7,stroke:#16a34a,color:#14532d;
    classDef next fill:#fef3c7,stroke:#d97706,color:#451a03;
    classDef later fill:#f1f5f9,stroke:#64748b,color:#0f172a;
    class P1,P2,P3 done;
    class P4 next;
```

## Fase 1 — Gateway MCP Inti (Selesai)

Gateway inti sudah selesai diimplementasikan dan diuji. Ini mencakup semua yang dibutuhkan untuk memasang NanoGate di depan sekumpulan server MCP hari ini:

**Transport**
- Northbound `stdio` (NDJSON) dan `http` (Streamable HTTP `POST /mcp`, legacy `GET /sse` + `POST /message`, `GET /health`)
- Southbound `stdio` (manajemen proses, allowlist env ketat, pembacaan stderr) dan `http` (streaming JSON/SSE, `Mcp-Session-Id`)

**Routing & optimasi**
- Pemeriksaan paralel saat startup, cache registry kemampuan, dan resolusi bentrok namespace yang deterministik
- Singleflight lazy spawning, pemangkasan proses saat idle, dan isolasi error per child

**Keamanan & konfigurasi**
- Autentikasi Bearer / `X-API-Key` constant-time serta ekspansi secret dari `.env` + `${ENV}`

Untuk desain di balik fitur-fitur ini, lihat [Arsitektur](/id/concepts/architecture/), [Optimasi RAM](/id/concepts/ram-optimization/), [Namespacing](/id/concepts/namespacing/), dan [Keamanan](/id/guides/security/).

## Fase 2 — Hot-Reload Konfigurasi Dinamis (Selesai)

**Tujuan:** menerapkan perubahan pada `nanogate.yaml` — menambah, menghapus, atau memperbarui server hilir — saat berjalan tanpa memutus koneksi klien LLM yang sedang aktif.

Hot-reload memantau file konfigurasi, memvalidasi dan membandingkan definisi baru, lalu hanya memperbarui bagian yang berubah. Child yang tidak berubah tetap berjalan dan panggilan yang sedang berlangsung tidak terganggu. Fitur ini aktif secara default dan bisa dimatikan dengan `-no-reload`; lihat [CLI](/id/reference/cli/#hot-reload) dan [Konfigurasi](/id/reference/configuration/#hot-reload). Hanya `mcp_servers[]` yang bisa di-reload langsung — perubahan pada pengaturan gateway akan mencatat log `restart required`.

```mermaid
sequenceDiagram
    autonumber
    actor Op as Operator
    participant File as nanogate.yaml
    participant GW as Gateway
    participant Reg as Registry
    participant CM as Child Manager
    participant LLM as Klien LLM (northbound)

    Op->>File: Tambah / hapus / ubah server
    File-->>GW: Perubahan terdeteksi
    GW->>GW: Parse dan validasi config baru
    GW->>Reg: Diff kemampuan / terapkan perubahan
    GW->>CM: Sinkronkan child (stop yang dihapus + pertahankan lainnya)
    Note over GW,CM: Child lain dan panggilan aktif tetap berjalan
    GW-->>LLM: ListTools / ListResources / ListPrompts diperbarui
    LLM->>GW: CallTool ke server yang baru ditambahkan
    GW->>CM: Lazy-spawn pada panggilan pertama
    CM-->>GW: Hasil
    GW-->>LLM: Hasil — sesi tidak pernah terputus
```

**Perilaku utama**
- Watcher melakukan polling dengan hash `SHA-256` dan jendela debounce (`500ms` interval dan `150ms` debounce secara default), sehingga penulisan setengah jadi atau editor yang melakukan rename atomik tidak memicu reload palsu.
- Konfigurasi tidak valid ditolak secara atomik: konfigurasi valid terakhir tetap aktif dan error dicatat di log. Nama server dicatat; secret tidak pernah dicatat.
- Server yang ditambahkan atau diubah mengikuti siklus lazy-load dan baru dijalankan pada panggilan pertama. Server yang diperbarui di-drain terlebih dahulu (tidak menerima panggilan baru, panggilan yang berjalan diselesaikan) sebelum diperiksa ulang, tidak pernah di-force-kill; jika probe gagal, server tersebut dikembalikan ke definisi valid terakhir.
- Menghapus server menghentikan child-nya dengan aman dan mencabut kemampuannya dari registry.
- Sesi northbound aktif tetap terhubung. Klien menerima notifikasi MCP `notifications/{tools,resources,prompts}/list_changed` dan `initialize` mengiklankan `listChanged: true`.
- Counter reload tersedia pada snapshot metrik di bawah `reload`.
- Perubahan `.env` tidak memicu reload; `${ENV}` diekspansi ulang dari environment proses saat reload. `Gateway.ReloadNow(ctx)` tersedia sebagai hook manual — belum ada trigger SIGHUP pada fase ini.

## Fase 3 — Load Balancing Backend (Selesai)

**Tujuan:** membagi panggilan tool ke beberapa instance server MCP backend yang identik untuk throughput dan redundansi lebih tinggi.

Satu definisi server logis pada `mcp_servers[]` dapat memetakan ke beberapa `instances[]` (mendukung endpoint `stdio` maupun `http` dengan pewarisan pengaturan dari level server). Registry mengekspos satu set kemampuan bersama, sementara `pool.Balancer` memilih instance yang sehat untuk setiap panggilan.

```mermaid
flowchart TD
    LLM["Klien LLM"] --> NB["Transport Northbound<br/>(stdio / HTTP-SSE)"]
    NB --> Router["Auth + Router<br/>(namespace dihapus)"]
    Router --> Pool{"Server logis:<br/>selektor pool"}

    Pool -->|"panggilan 1"| A["Instance A<br/>(stdio)"]
    Pool -->|"panggilan 2"| B["Instance B<br/>(stdio)"]
    Pool -->|"panggilan 3"| C["Instance C<br/>(HTTP/SSE)"]

    A --> Health["Health check / pengeluaran gagal"]
    B --> Health
    C --> Health
    Health -.->|"perbarui daftar sehat"| Pool

    A & B & C --> Result["Hasil dikirim ke klien"]
```

**Perilaku utama**
- Strategi pemilihan dapat dikonfigurasi per server melalui `strategy` (`round_robin` default, `least_latency` menggunakan EWMA latency, atau strategi kustom lewat `pool.RegisterStrategy`).
- Passive failure ejection (`health_check.failure_threshold`, default `1`) mengisolasi kegagalan ke instance yang bermasalah dan mengeluarkannya sementara selama `health_check.cooldown_seconds` (default `30s`) sebelum dicoba lagi.
- Health check aktif `ping` opsional (`health_check.interval_seconds > 0`) memeriksa instance yang berjalan atau selesai cooldown sambil membiarkan instance `lazy_load` yang berhenti tetap tidur.
- Kemampuan diperiksa sekali per server logis sehingga ukuran cache registry tidak membengkak seiring jumlah instance.
- Lazy loading dan idle pruning berlaku independen untuk setiap instance dalam pool (`<server>/<instance>`).

## Fase 4 — Dashboard Web GUI (Direncanakan)

**Tujuan:** menyediakan antarmuka web real-time untuk memantau child process yang aktif vs. berhenti, estimasi hemat RAM, latensi per child, dan statistik pemanggilan tool.

Dashboard bersifat read-only: menggunakan state dan metrik internal yang sama yang sudah dilacak NanoGate melalui API lokal yang terautentikasi.

```mermaid
flowchart LR
    subgraph Internal["Internal NanoGate"]
        CM["Child Manager<br/>status & uptime"]
        Opt["Optimizer<br/>RAM dihemat"]
        Obs["Observability<br/>latensi & error"]
        Reg["Registry<br/>jumlah tool"]
    end

    subgraph API["API Metrik Lokal"]
        Snap["Endpoint Snapshot + metrik<br/>(Dilindungi Bearer / API-key)"]
    end

    subgraph UI["Web GUI"]
        View["Dashboard<br/>proses · RAM · latensi · tool"]
    end

    CM --> Snap
    Opt --> Snap
    Obs --> Snap
    Reg --> Snap
    Snap --> View
```

**Perilaku utama**
- Tampilan langsung status setiap child (`stopped`, `starting`, `running`, `failed`) dan waktu terakhir digunakan.
- Estimasi RAM yang dihemat dari idle pruning.
- Jumlah permintaan, latensi, dan tingkat error per child serta statistik pemanggilan tool.
- Akses dilindungi oleh lapisan autentikasi yang sudah ada; dashboard tidak pernah menampilkan secret dari konfigurasi.

## Di luar cakupan

Hal-hal berikut sengaja tidak termasuk dalam peta jalan jangka dekat:

- Membuat server MCP baru — NanoGate hanya menggabungkan server yang sudah ada.
- Menyimpan hasil panggilan tool atau bertindak sebagai cache data hilir.
- Melakukan hot-reload secret store di luar pembacaan ulang `${ENV}` saat config di-reload.

Urutan peta jalan didasarkan pada dependensi dan dapat berubah seiring perkembangan proyek. Untuk flag dan konfigurasi yang tersedia saat ini, lihat [CLI](/id/reference/cli/) dan [Konfigurasi](/id/reference/configuration/).
