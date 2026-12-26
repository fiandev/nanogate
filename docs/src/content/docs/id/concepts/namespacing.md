---
title: Namespacing
description: Bagaimana NanoGate mencegah dan menyelesaikan bentrok nama tool, resource, dan prompt.
---

Saat menggabungkan banyak server MCP di balik satu endpoint, dua server berbeda bisa saja punya tool, resource, atau prompt dengan nama yang sama (misalnya `search_database`, `query`, atau `read_file`). `registry.Registry` milik NanoGate menjamin setiap kemampuan yang diekspos memiliki nama unik dan mengembalikan nama aslinya secara transparan sebelum permintaan diteruskan.

## Cara Kerja Penamaan

NanoGate menerapkan dua aturan saat membangun indeks kemampuan gabungan (diproses secara deterministik berdasarkan urutan `name` server):

### 1. `namespace_prefix` Eksplisit

Jika `namespace_prefix` diatur pada sebuah server, NanoGate menambahkan awalan tersebut ke semua tool, URI resource, dan nama prompt dari server itu. Jika awalan belum diakhiri `_`, NanoGate menambahkannya secara otomatis (`fs` menjadi `fs_`; `fs_` tetap `fs_`).

```yaml
mcp_servers:
  - name: local_filesystem
    protocol: stdio
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"]
    namespace_prefix: "fs_"
```

Tool bernama `read_file` di `local_filesystem` akan terlihat oleh klien LLM sebagai `fs_read_file`.

### 2. Resolusi Bentrok Otomatis

Jika `namespace_prefix` **tidak diisi**, NanoGate mengekspos nama aslinya (misalnya `search_database`) **selama tidak ada server lain yang punya nama sama**.

Jika dua server atau lebih menghasilkan nama kandidat yang sama (misalnya `sales_mcp` dan `hr_mcp` sama-sama mengekspos `search_database`), NanoGate otomatis menambahkan `<server_name>_<original_name>` hanya pada item yang bentrok:

- `sales_mcp` → `sales_mcp_search_database`
- `hr_mcp` → `hr_mcp_search_database`

Tool lain yang tidak bentrok tetap memakai nama aslinya.

## Penghapusan Awalan Secara Transparan

Saat klien LLM memanggil `tools/call`, `resources/read`, atau `prompts/get`:

1. `router.Router` mencari nama/URI yang diekspos di `registry.Registry`.
2. Menemukan server child pemiliknya serta nama/URI asli tanpa awalan.
3. Mengubah kembali field `name` (untuk tool/prompt) atau `uri` (untuk resource) pada `params` JSON-RPC ke nilai aslinya.
4. Meneruskan permintaan ke server child tersebut.

Server child tidak pernah melihat awalan gateway dan tidak perlu tahu tentang NanoGate.

## Praktik Terbaik

- **Gunakan `namespace_prefix` yang singkat dan jelas** (seperti `fs_`, `gh_`, `db_`) supaya nama tool tetap mudah dibaca oleh LLM saat kamu menambah lebih banyak server nanti.
- **Hindari terlalu sering mengganti `namespace_prefix`** jika kamu sudah punya prompt atau workflow agen yang menyebut nama tool tertentu.
