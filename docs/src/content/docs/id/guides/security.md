---
title: Keamanan
description: Autentikasi, manajemen secret, dan isolasi environment proses child.
---

NanoGate dirancang untuk menjembatani tool lokal dan API remote dengan aman tanpa membocorkan kredensial antar proses child atau mengekspos endpoint HTTP tanpa autentikasi.

### 1. Autentikasi HTTP

Saat `gateway.protocol` bernilai `http`, lindungi gateway dengan mengatur `gateway.auth_token`:

```yaml
gateway:
  protocol: http
  listen: "127.0.0.1:8080"
  auth_token: "${GATEWAY_TOKEN}"
```

- Klien wajib mengirim `Authorization: Bearer <token>` (prefiks `Bearer` tidak peka huruf besar/kecil) atau `X-API-Key: <token>`.
- Verifikasi token melakukan hash SHA-256 pada kedua nilai lalu membandingkannya dengan `crypto/subtle.ConstantTimeCompare` untuk mencegah timing attack.
- `GET /health` tetap tidak memerlukan autentikasi agar load balancer dan process supervisor bisa mengecek kondisi server.
- Jika `gateway.auth_token` kosong, autentikasi HTTP dimatikan — lakukan ini hanya pada interface loopback tepercaya.

:::caution
NanoGate menyajikan HTTP biasa. Saat mengekspos mode `http` di luar `127.0.0.1`, letakkan di belakang reverse proxy dengan TLS (Caddy, Nginx, Traefik) atau tunnel privat.
:::

```yaml
  - name: github
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-github"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"
```

### 2. Logging & Redaksi

- NanoGate tidak pernah mencatat `gateway.auth_token`, `auth_token` milik child, `headers`, atau `cookies` ke dalam log.
- Pada mode `stdio`, seluruh log dan banner startup ditulis ke `stderr` (serta `~/.nanogate/logs/app.log` jika `-verbose` aktif), tidak pernah ke `stdout`.

Lihat [Log](/id/reference/logs/) untuk detail lebih lanjut mengenai output log.

### 3. Isolasi Environment Proses Child

Ketika NanoGate menjalankan proses child `stdio`, **tidak seluruh environment shell kamu diteruskan**. Ini mencegah server MCP pihak ketiga membaca `GATEWAY_TOKEN`, kredensial cloud, atau token milik server MCP lain.

```mermaid
flowchart LR
    subgraph Host["Environment Host / Shell"]
        Allow["Variabel Sistem Allowlist<br/>(PATH, HOME, TMPDIR, DISPLAY, ...)"]
        Secrets["Secret Host Lainnya<br/>(GATEWAY_TOKEN, AWS_*, token lain)"]
    end

    subgraph Config["nanogate.yaml (env: per server)"]
        Explicit["Env Server Eksplisit<br/>(mis. GITHUB_PERSONAL_ACCESS_TOKEN)"]
    end

    Filter["NanoGate Child Env Builder"]

    subgraph Child["Proses Child stdio Terisolasi"]
        ChildEnv["Env Proses Child<br/>Variabel Allowlist + Env Eksplisit"]
    end

    Allow -->|"diteruskan"| Filter
    Secrets -.->|"diblokir"| Filter
    Explicit -->|"disuntikkan"| Filter
    Filter --> ChildEnv
```

Hanya daftar allowlist variabel sistem/desktop tertentu yang diwariskan otomatis:
- `PATH`, `HOME`, `TMPDIR`, `USER`, `LANG`, `LC_ALL`
- `SSL_CERT_FILE`, `SSL_CERT_DIR`, `NODE_EXTRA_CA_CERTS`
- `DISPLAY`, `WAYLAND_DISPLAY`, `XAUTHORITY`, `DBUS_SESSION_BUS_ADDRESS`
- `XDG_RUNTIME_DIR`, `XDG_CACHE_HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`
- `PLAYWRIGHT_BROWSERS_PATH`

Setiap secret yang dibutuhkan server `stdio` tertentu wajib dicantumkan secara eksplisit pada blok `env:` server tersebut.

### 4. Keamanan Path pada Tool Call (`allow`, `ask`, `always-ask`, `deny`)

NanoGate dapat menerapkan kontrol akses berbasis path pada `tools/call` dan `resources/read` sebelum permintaan mencapai server hilir. Ini mencegah tool membaca atau mengubah file/folder sensitif.

#### Mode Izin

| Izin | Perilaku |
| --- | --- |
| `allow` | Langsung meneruskan panggilan tanpa bertanya. |
| `ask` | Meminta konfirmasi pengguna lewat MCP `elicitation/create` pada akses pertama. Setelah disetujui, keputusan di-cache selama sesi aktif (`sessionID` + `server` + `path`). |
| `always-ask` | Meminta konfirmasi lewat MCP `elicitation/create` pada **setiap** panggilan yang cocok tanpa cache. |
| `deny` | Langsung memblokir panggilan dan mengembalikan error (`isError: true` untuk `tools/call`). |

:::note
Jika klien yang terhubung tidak mendukung kapabilitas MCP `elicitation` (atau menolak/timeout), baik `ask` maupun `always-ask` otomatis jatuh kembali ke `deny`.
:::

#### Konfigurasi (`nanogate.yaml`)

Definisikan aturan global di bawah `gateway.security` dan timpa per server bila perlu di bawah `mcp_servers[].security`:

```yaml
gateway:
  protocol: stdio
  security:
    enabled: true
    default_permit: allow       # allow | ask | always-ask | deny
    ask_timeout_seconds: 60     # timeout elicitation (default: 60)
    rules:
      - path: "/etc/**"
        permit: deny
      - path: "~/.ssh/**"
        permit: deny
      - path: "**/.env*"
        permit: ask
      - path: "/root/**"
        permit: always-ask
      - path: "/workspace/**"
        permit: ask
        tools: ["write_*", "delete_*"] # filter glob nama tool opsional

mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp", "./"]
    security:
      default_permit: deny      # mode allowlist untuk server ini
      rules:
        - path: "/tmp/**"
          permit: allow
```

#### Evaluasi & Normalisasi

- **Ekstraksi & normalisasi path**: NanoGate memeriksa argumen mirip path (`path`, `file_path`, `dir`, `source`, `dest`, `uri`, array, dan token path di perintah shell), mengekspansi `~`, menyelesaikan path relatif (`../`), dan menormalisasi symlink induk sebelum pencocokan.
- **Prioritas aturan**: Aturan spesifik server dievaluasi sebelum `gateway.security.rules` global, diikuti `default_permit`. Jika satu panggilan memuat banyak path, izin paling ketat yang menang (`deny` > `always-ask` > `ask` > `allow`).
- **Hot-reload**: Perubahan pada `gateway.security` atau `mcp_servers[].security` di file `nanogate.yaml` yang dipantau langsung berlaku tanpa restart.

### 5. Keamanan Instalasi Agent Skill

NanoGate memperlakukan setiap agent skill sebagai **kode yang tidak tepercaya**, bukan sekadar dokumentasi. Saat memasang skill melalui tool bawaan `nanogate_skill_*`, NanoGate menerapkan pertahanan berlapis:

- **Karantina & Pemindaian Statis Struktural**: Skill baru masuk ke `quarantine/` dan dipindai tanpa mengeksekusi kode apa pun. Deteksi memakai aturan struktural (bukan nama file) untuk instruksi run-on-install, perintah `!` run-on-load, `allowed-tools` terlalu luas, `node_modules/` bundelan, binary executable tertanam (ELF/PE/Mach-O), blob terkompresi/terenkode bersama eksekusi dinamis, kode yang menimpa/menghapus dirinya sendiri, host sementara hardcoded, dan kombinasi kapabilitas berbahaya.
- **Manifes Kapabilitas & Diff**: Kapabilitas aktual dibandingkan dengan manifes opsional (`skill.manifest.json/yaml` atau front matter `SKILL.md`).
- **Tanpa Eksekusi Otomatis**: Memasang, memuat, atau membaca skill tidak pernah menjalankan script di dalamnya.
- **Hash Pinning SHA-256 & `skills.lock`**: Persetujuan dikunci ke `content_hash` SHA-256 direktori yang persis. Pemindaian ulang dilakukan saat approval untuk mencegah serangan TOCTOU.
- **Snapshot Read-Only & Cek Integritas Langsung**: Skill yang disetujui disimpan sebagai snapshot read-only (`0500`/`0400`). Setiap `list` dan `read` memverifikasi hash direktori aktif.
- **Daftar Pencabutan & Log Audit Append-Only**: `revocations.json` lokal dapat mencabut skill berdasarkan hash atau pola aturan. Semua kejadian dicatat di `audit.jsonl`.
- **Isolasi Insiden**: `nanogate_skill_isolate` langsung menonaktifkan skill, menyimpan snapshot dan riwayat audit, serta menampilkan langkah pemulihan.

Lihat [Memasang Agent Skill](/id/guides/skills/) untuk alur kerja lengkap dan daftar tool.
