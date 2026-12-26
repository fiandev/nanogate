---
title: Arsitektur
description: Bagaimana NanoGate menggabungkan klien northbound dan server MCP child southbound.
---

NanoGate dibangun sebagai gateway Go yang modular (`internal/`) dengan entrypoint CLI yang tipis (`cmd/nanogate/`). Ia memisahkan cara klien LLM berkomunikasi dengan gateway (**northbound**) dari cara gateway berkomunikasi dengan server MCP hilir (**southbound**).

```mermaid
graph TD
    subgraph Northbound ["Antarmuka Northbound (Lapisan Klien LLM)"]
        LLM["Klien LLM / Orchestrator<br/>(mis. Claude Desktop, Agen Kustom)"]
    end

    subgraph Gateway ["Mesin Inti MCP Gateway"]
        NB_Adapter["Adaptor Protokol Northbound<br/>(Server stdio / HTTP-SSE)"]
        Auth["Lapisan Auth & Keamanan<br/>(Validasi Bearer Token / API Key)"]
        
        subgraph ControlPlane ["Control & Routing Plane"]
            ConfigLoader["Config Manager<br/>(Membaca nanogate.yaml)"]
            Aggregator["Registry Aggregator & Namespacer<br/>(ListTools, Resolusi Bentrok)"]
            Cache["Cache Skema Kemampuan<br/>(Tools, Resources, Prompts)"]
            Router["Router & Dispatcher Permintaan"]
            Security["Path Security Engine<br/>(allow / ask / always-ask / deny)"]
            TokenSaver["Token Saver & RTK Manager<br/>(Kompresi Respons)"]
        end

        subgraph OptimizationEngine ["Mesin Optimasi RAM"]
            ProcessPool["Child Process Manager & Pool"]
            LazyLoader["Lazy Loader Spawner"]
            IdlePruner["Idle Timeout Pruner & Monitor"]
        end

        SB_Adapter["Adaptor Protokol Southbound<br/>(stdio Executor / SSE Client)"]
    end

    subgraph Southbound ["Antarmuka Southbound (Server MCP Child)"]
        Child1["Child MCP 1 (stdio)<br/>mis. File System<br/><i>(Lazy-loaded / Idle pruned)</i>"]
        Child2["Child MCP 2 (HTTP/SSE)<br/>mis. Remote DB Server"]
        Child3["Child MCP N (stdio)<br/>mis. Heavy ML Tool<br/><i>(Lazy-loaded / Idle pruned)</i>"]
    end

    LLM -->|"Permintaan stdio / HTTP-SSE"| NB_Adapter
    NB_Adapter --> Auth
    Auth --> ConfigLoader
    ConfigLoader --> Aggregator
    Aggregator <--> Cache
    
    NB_Adapter -->|"Tool Call / Eksekusi"| Router
    Router <-->|"Kebijakan Path / Elicitation"| Security
    Router <--> TokenSaver
    Router --> ProcessPool
    ProcessPool <--> LazyLoader
    ProcessPool <--> IdlePruner
    
    ProcessPool --> SB_Adapter
    SB_Adapter -->|"Proses stdio"| Child1
    SB_Adapter -->|"Panggilan HTTP / SSE"| Child2
    SB_Adapter -->|"Proses stdio"| Child3
```

## Alur Eksekusi Lazy Loading & Routing

```mermaid
sequenceDiagram
    autonumber
    actor LLM as Klien LLM
    participant GW as MCP Gateway
    participant Cache as Cache Kemampuan
    participant PM as Process Manager
    participant Child as Child MCP (stdio)

    Note over LLM, Child: 1. Fase Bootstrapping
    GW->>Cache: Muat skema hasil cache dari nanogate.yaml
    LLM->>GW: ListTools()
    GW-->>LLM: Kembalikan daftar tool tergabung (child tetap offline)

    Note over LLM, Child: 2. Fase Eksekusi Tool (Memicu Lazy Load)
    LLM->>GW: CallTool("fs_read_file")
    GW->>GW: Hapus namespace ("fs_") -> "read_file"
    GW->>PM: Cek status proses child ("local_filesystem")
    
    alt Proses sedang Offline
        PM->>Child: Jalankan proses stdio (npx ...)
        Child-->>PM: Siap
    end

    PM->>Child: Teruskan permintaan "read_file"
    Child-->>PM: Kembalikan hasil eksekusi
    PM->>GW: Reset timer idle untuk "local_filesystem"
    GW-->>LLM: Kirim hasil ke Klien LLM

    Note over LLM, Child: 3. Fase Idle Pruning
    loop Pemantauan Ketidakaktifan
        PM->>PM: Cek durasi idle > idle_timeout_seconds
        PM->>Child: Kirim SIGTERM (Hentikan proses idle)
        Child-->>PM: Proses berhenti (RAM dibebaskan)
    end
```

## Northbound vs. Southbound

| Sisi | Protokol yang Didukung | Peran |
| --- | --- | --- |
| **Northbound** (Klien → Gateway) | `stdio`, HTTP/SSE (`POST /mcp`, `GET /sse` + `POST /message`) | Menerima permintaan MCP JSON-RPC 2.0 dari klien LLM atau orchestrator. |
| **Southbound** (Gateway → Child) | `stdio`, Streamable HTTP/SSE | Menjalankan proses child lokal (`exec.CommandContext`) atau mengirim HTTP POST ke server MCP remote. |

Karena kedua sisi saling independen, NanoGate melakukan **translasi protokol otomatis**: klien LLM yang terhubung lewat `stdio` lokal bisa memanggil tool di server HTTP/SSE remote, dan klien HTTP bisa memanggil script `stdio` lokal.

## Ringkasan Paket

| Paket | Tanggung Jawab |
| --- | --- |
| `cmd/nanogate` | Mem-parse flag CLI, menentukan path config dan `.env`, serta mengatur signal (`SIGINT`/`SIGTERM`). |
| `internal/cli` | Menampilkan tabel ringkasan startup dan potongan JSON konfigurasi klien ke `stderr`. |
| `internal/config` | Memuat file `.env`, mengekspansi variabel `${ENV}`, serta memvalidasi `nanogate.yaml`. |
| `internal/gateway` | Orchestrator utama: memeriksa server hilir saat boot, mengisi registry, menjalankan child manager dan transport northbound. |
| `internal/registry` | Cache kemampuan thread-safe untuk tools, resources, dan prompts; mengatur prefix namespace dan pencarian balik. |
| `internal/router` | Menangani `initialize`, `notifications/initialized`, `ping`, dan `*/list` secara lokal; memeriksa keamanan path, menulis ulang parameter namespace, lalu meneruskan `tools/call`, `resources/read`, dan `prompts/get`. |
| `internal/security` | Mengevaluasi aturan akses path (`allow`, `ask`, `always-ask`, `deny`), menormalisasi path/symlink, dan menyimpan cache persetujuan `ask` per sesi. |
| `internal/child` | Mengelola siklus hidup child (`stopped`, `starting`, `running`, `failed`), singleflight lazy spawning, isolasi error, dan penghentian saat idle. |
| `internal/optimize` | Menjalankan `Reaper` latar belakang dan menghitung estimasi RAM yang dihemat. |
| `internal/tokensaver` | Mengelola auto-download binary `rtk` (terverifikasi SHA-256), mematikan telemetri (`RTK_TELEMETRY_DISABLED=1`), dan memadatkan respons teks `tools/call`. |
| `internal/transport/northbound` | Mengimplementasikan `StdioServer` dan `HTTPServer` untuk klien. |
| `internal/transport/southbound` | Mengimplementasikan `StdioClient` (NDJSON melalui pipe + allowlist env) dan `HTTPClient` (JSON/SSE + `Mcp-Session-Id`). |
| `internal/auth` | Middleware HTTP Bearer token / `X-API-Key` constant-time. |
| `internal/observability` | Logging JSON terstruktur dengan `log/slog` serta metrik latensi/error/RAM per child. |

## Siklus Startup & Pemeriksaan

1. **Muat Config & Env**: NanoGate memuat file `.env` (tanpa menimpa variabel environment yang sudah ada), mengekspansi `${VAR}` di `nanogate.yaml`, dan memvalidasi semua definisi server.
2. **Inisialisasi Token Saver (Opsional)**: Jika `gateway.optimization.token_saver.enabled` bernilai `true`, `tokensaver.Manager.Init` menyiapkan binary `rtk` (verifikasi SHA-256), mematikan telemetri, dan menyiapkan `RTK_TELEMETRY_DISABLED=1`.
3. **Pemeriksaan Paralel**: `Gateway.Run` memeriksa semua `mcp_servers` secara bersamaan, melakukan handshake `initialize` + `notifications/initialized`, mengambil daftar `tools/list`, `resources/list`, dan `prompts/list`, menyimpannya ke `registry.Registry`, lalu langsung menghentikan child `stdio` yang `lazy_load: true`.
4. **Child Eager & Reaper**: `child.Manager.Start` menyalakan `optimize.Reaper` dan menjalankan server yang dikonfigurasi dengan `lazy_load: false`.
5. **Melayani Permintaan**: Server northbound mulai menerima permintaan klien sampai menerima `SIGINT`, `SIGTERM`, atau EOF.

## Alur Permintaan

Ketika klien LLM memanggil sebuah tool (misalnya `fs_read_file`):

1. **Decode Northbound**: `StdioServer` atau `HTTPServer` membaca permintaan JSON-RPC 2.0.
2. **Route & Hapus Namespace**: `router.Router` mencari `fs_read_file` di `registry.Registry`, lalu mengubah `params.name` kembali ke `read_file` untuk server `local_filesystem`.
3. **Pemeriksaan Keamanan Path**: Jika `security` aktif, aturan dievaluasi (`allow`, `deny`, `ask`, `always-ask`).
4. **Singleflight Acquire**: Jika child berstatus `stopped` atau `failed`, hanya satu goroutine yang menyalakannya sementara pemanggil lain menunggu `startDone`.
5. **Teruskan & Stream**: Permintaan dikirim ke klien southbound; chunk SSE di-flush tanpa buffering.
6. **Token Saving (Opsional)**: Konten teks `tools/call` di atas `min_bytes` dipadatkan sebelum dikirim kembali.
7. **Selesai & Metrik**: `activeCalls` dikurangi, `lastUsed` diperbarui, dan metrik latensi/jumlah permintaan dicatat.

## Isolasi Error

- **Gagal saat startup**: Jika satu child gagal berjalan saat boot, NanoGate mencatat peringatan, menandai server tersebut gagal pada ringkasan startup, dan tetap berjalan bersama server lain yang sehat.
- **Crash saat runtime**: Jika child `stdio` keluar mendadak atau child `http` gagal terhubung, `child.Manager` menandainya `StateFailed`, menutup kliennya, dan mengembalikan error hanya untuk permintaan terkait (beserta hingga 10 baris terakhir `stderr`).
- **Pemulihan otomatis**: Pada permintaan berikutnya, `child.Manager` otomatis menyalakan instance child baru.
