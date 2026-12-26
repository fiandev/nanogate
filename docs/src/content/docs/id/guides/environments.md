---
title: Variabel lingkungan
description: Bagaimana NanoGate memuat file `.env` dan mengekspansi variabel lingkungan.
---

NanoGate secara otomatis memuat file `.env` sebelum membaca `nanogate.yaml` dan mengekspansi referensi `${VAR}` di dalam konfigurasi YAML.

### Manajemen Secret

Jangan pernah menulis token langsung di `nanogate.yaml`. Gunakan sintaks referensi variabel lingkungan `${VAR}`:

```yaml
gateway:
  protocol: stdio
  auth_token: "${GATEWAY_TOKEN}"
```

Lalu buat token menggunakan `openssl rand -hex 32` atau string acak pilihanmu:

```sh
sed -i "s/^GATEWAY_TOKEN=.*/GATEWAY_TOKEN=$(openssl rand -hex 32)/" .env
cat .env
GATEWAY_TOKEN=bb1096b9579........cd6b6793c0b55
```

Variabel yang sudah terpasang di environment proses selalu diprioritaskan di atas file `.env`. Baik `nanogate.yaml` maupun `.env*` (kecuali `.env.example`) sudah terdaftar di `.gitignore`.

### Urutan Pemuatan

File diperiksa dengan urutan berikut (variabel yang sudah ada di shell selalu memiliki prioritas tertinggi):

```mermaid
flowchart TD
    Shell["1. Env Shell / Proses yang Sudah Ada<br/>(Prioritas tertinggi — tidak pernah ditimpa)"]
    CfgEnv["2. (direktori config)/.env<br/>(Di sebelah nanogate.yaml aktif)"]
    CwdEnv["3. ./.env<br/>(Direktori kerja saat ini)"]
    HomeEnv["4. ~/.nanogate/.env<br/>(Direktori config global pengguna)"]
    Expand["Ekspansi ${VAR} di nanogate.yaml"]

    Shell -->|"jika belum diatur, cek"| CfgEnv
    CfgEnv -->|"jika belum diatur, cek"| CwdEnv
    CwdEnv -->|"jika belum diatur, cek"| HomeEnv
    Shell -->|"terbaca"| Expand
    CfgEnv -->|"terbaca"| Expand
    CwdEnv -->|"terbaca"| Expand
    HomeEnv -->|"terbaca"| Expand
```

1. `<config-dir>/.env` (di sebelah file konfigurasi aktif)
2. `./.env` (direktori kerja saat ini)
3. `~/.nanogate/.env` (direktori konfigurasi global pengguna)

Lihat [Keamanan](/id/guides/security/) untuk praktik terbaik manajemen secret dan detail isolasi environment child.
