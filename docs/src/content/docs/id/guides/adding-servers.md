---
title: Menambahkan server MCP
description: Konfigurasi server MCP child lokal stdio dan remote HTTP/SSE di nanogate.yaml.
---

Semua server hilir dideklarasikan di bawah `mcp_servers:` pada `nanogate.yaml`. Setiap entri wajib memiliki `name` yang unik dan `protocol` berupa `stdio` atau `http`.

## Menambahkan server `stdio`

Gunakan `protocol: stdio` untuk tool CLI lokal, Node.js (`npx`), Python (`python3`, `uvx`), atau server MCP berbasis Docker:

```yaml
mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
    lazy_load: true # default untuk stdio

  - name: github
    protocol: stdio
    command: "npx"
    args: ["-y", "@modelcontextprotocol/server-github"]
    env:
      GITHUB_PERSONAL_ACCESS_TOKEN: "${GITHUB_TOKEN}"
    namespace_prefix: "gh_"
```

### Detail penting `stdio`

- **`command`** wajib diisi; **`args`** bersifat opsional.
- **`env`**: Kirim variabel environment per server secara eksplisit. Karena NanoGate menyaring environment induk melalui allowlist ketat demi keamanan, API key dan token **wajib** dicantumkan di bawah `env:` agar bisa dibaca oleh proses child. Nilai kosong akan diabaikan.
- **`lazy_load`**: Default `true` untuk `stdio`. Ubah ke `lazy_load: false` jika ingin child yang sensitif terhadap latensi terus menyala sejak startup.

## Menambahkan server `http`

Gunakan `protocol: http` untuk server MCP remote atau container yang mengekspos Streamable HTTP / SSE:

```yaml
mcp_servers:
  - name: remote_database
    protocol: http
    url: "https://api.internal.company.com/mcp"
    auth_token: "${DB_MCP_TOKEN}"
    headers:
      X-Tenant: "acme"
      X-API-Key: "${DB_API_KEY}"
    cookies:
      session: "${DB_SESSION_COOKIE}"
    namespace_prefix: "db_"
```

### Detail penting `http`

- **`url`** wajib diisi.
- **`auth_token`**: Opsional. Jika diatur, NanoGate mengirim `Authorization: Bearer <token>` di setiap permintaan (menimpa kunci `Authorization` di `headers`).
- **`headers`**: Opsional, peta header HTTP kustom. Nama header tidak boleh kosong. Jika kamu menulis `Authorization` manual di `headers`, NanoGate memastikan nilainya tidak kosong (agar `${VAR}` yang belum terisi langsung terdeteksi).
- **`cookies`**: Opsional, peta cookie yang dilampirkan di setiap permintaan (diurutkan deterministik berdasarkan nama cookie).
- **`Mcp-Session-Id`**: NanoGate otomatis menangkap `Mcp-Session-Id` dari respons server dan mengirimkannya pada permintaan berikutnya.
- **`lazy_load`**: Default `false` untuk server `http`.

## Aturan Validasi

NanoGate memvalidasi `mcp_servers` saat startup dan keluar dengan pesan error yang jelas jika:
- `name` kosong atau duplikat antar server
- `protocol` bukan `stdio` atau `http`
- Server `stdio` tidak memiliki `command`, atau memiliki kunci kosong di `env`
- Server `http` tidak memiliki `url`, atau memiliki kunci kosong di `headers` atau `cookies`

## Skill bawaan `add-mcp` & `nanogate_set_env`

NanoGate menyediakan primitif MCP bawaan agar agen yang terhubung bisa mendaftarkan server baru dan mengelola secret dengan aman tanpa menyentuh `.env` secara langsung:

| Primitif | Nama / URI | Fungsi |
| --- | --- | --- |
| Resource | `nanogate://skills/add-mcp` | Panduan Markdown yang menunjuk ke path `nanogate.yaml` aktif dan aturan pengaturan. |
| Prompt | `nanogate_add_mcp` | Memuat panduan yang sama sebagai pesan prompt. |
| Tool | `nanogate_set_env` | Memvalidasi dan menyimpan env var ke file `.env` NanoGate (tanpa membocorkan path-nya), memperbarui environment proses, dan memicu hot-reload bila aktif. |

- Jika klien mendukung MCP `elicitation/create`, agen boleh mengosongkan `value` di `nanogate_set_env` dan NanoGate akan meminta nilainya langsung dari pengguna secara interaktif.
- NanoGate juga mengumumkan instruksi ini pada respons MCP `initialize` (field `instructions`).
