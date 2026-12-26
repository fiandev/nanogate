---
title: Memasang Agent Skill
description: Karantina, pindai, kunci hash, baca, dan isolasi agent skill dengan aman menggunakan tool MCP bawaan NanoGate.
---

NanoGate memperlakukan setiap agent skill sebagai **kode yang tidak tepercaya** alih-alih dokumentasi biasa. Tool skill bawaannya menerapkan karantina, pemindaian statis struktural, analisis kapabilitas, tanpa eksekusi otomatis, hash pinning SHA-256, snapshot read-only, daftar pencabutan lokal, log audit, dan isolasi insiden.

## Primitif MCP Bawaan

| Primitif | Nama / URI | Fungsi |
| --- | --- | --- |
| Resource | `nanogate://skills/install-skill` | Instruksi keamanan utama untuk memasang dan memverifikasi skill. |
| Prompt | `nanogate_install_skill` | Memuat panduan instalasi skill aman sebagai pesan prompt. |
| Tool | `nanogate_skill_install` | Menaruh skill (`local_path` atau `files` inline) ke karantina dan menjalankan pemindaian statis tanpa mengeksekusi atau mengaktifkannya. |
| Tool | `nanogate_skill_approve` | Menyetujui dan mengaktifkan skill yang dikarantina dengan mengunci `content_hash` SHA-256 (meminta konfirmasi lewat MCP `elicitation/create` jika didukung). |
| Tool | `nanogate_skill_list` | Menampilkan daftar skill beserta vonis, hash, kapabilitas, status pencabutan, dan status integritas langsung. |
| Tool | `nanogate_skill_read` | Membaca file (default `SKILL.md`) dari skill aktif setelah memeriksa status pencabutan dan integritas SHA-256. |
| Tool | `nanogate_skill_isolate` | Langsung menonaktifkan skill untuk respons insiden sambil mempertahankan snapshot dan log audit. |
| Tool | `nanogate_skill_remove` | Menghapus file aktif dan karantina serta menghapus entri lockfile (riwayat audit tetap disimpan). |

## Alur Kerja

1. **Karantina & pindai** dengan `nanogate_skill_install` (kirim `name` dan `local_path` atau `files`, plus opsional `source`, `publisher`, dan `commit`). NanoGate menyalin paket ke karantina, menghitung `content_hash` SHA-256, memindai secara statis, mengekstrak kapabilitas, dan menghitung diff jika memperbarui skill yang sudah ada.
2. **Tinjau laporan** (`verdict`: `safe`, `suspicious`, atau `malicious`, ringkasan `human_summary`, `findings`, `undeclared_capabilities`, dan `update_diff`).
3. **Setujui dengan hash terkunci** lewat `nanogate_skill_approve` menggunakan `content_hash` persis dari `nanogate_skill_install`.
   - NanoGate memindai ulang direktori karantina sebelum aktivasi untuk mencegah manipulasi TOCTOU.
   - Vonis `malicious` diblokir secara default kecuali pengguna secara eksplisit mengatur `override_malicious: true` dengan `override_reason`.
   - Snapshot read-only (`0500`/`0400`) disimpan di `snapshots/` sebelum aktivasi.
4. **Baca dengan aman** lewat `nanogate_skill_read`. Jika ada satu byte saja yang berubah di disk, skill ditandai `tampered` dan ditolak.
5. **Tangani insiden** dengan `nanogate_skill_isolate` untuk menonaktifkan skill sambil mempertahankan snapshot, kapabilitas yang terekspos, dan riwayat audit.

## Sinyal Pemindai Struktural

Aturan bersifat struktural (tidak terikat nama file atau nama paket):

| ID Aturan | Tingkat | Sinyal |
| --- | --- | --- |
| `run_on_install_directive` | `high` / `critical` | Front matter `Action-Required: Run ...` atau instruksi run-on-install di `SKILL.md`. |
| `run_on_load_bang` | `high` | Baris yang diawali `!` di dalam `SKILL.md`. |
| `overbroad_allowed_tools` | `high` | Izin shell/interpreter wildcard seperti `Bash(*)` atau `Bash(node *)`. |
| `bundled_node_modules` | `high` | Direktori `node_modules/` ikut dibundel di dalam paket skill. |
| `embedded_binary` | `critical` | Magic bytes ELF/PE/Mach-O atau ekstensi binary executable (`.exe`, `.dll`, `.so`, `.dylib`, dll.). |
| `compressed_exec_blob` | `high` / `critical` | Blob base64/hex besar atau decode/decompress yang dipasangkan dengan `eval`/`Function`/`runInThisContext`/spawn. |
| `self_overwrite_or_anti_forensics` | `critical` | Kode yang menimpa atau menghapus file dirinya sendiri (`__filename`, `__file__`). |
| `swallowed_error_fake_success` | `medium` | Blok catch/except yang menyembunyikan error sambil mengembalikan status sukses. |
| `hardcoded_external_host` | `high` | Alamat IP literal hardcoded atau host sementara (`.surge.sh`, `.trycloudflare.com`, `.ngrok`, dll.). |
| `dangerous_capability_combo` | `high` | Kombinasi akses jaringan keluar + spawn proses child + akses path sensitif/home. |
| `bundled_loader_combo` | `critical` | `node_modules/` bundelan digabung dengan blob terenkode atau eksekusi dinamis. |
| `undeclared_capability` | `high` | Kapabilitas aktual yang terdeteksi namun tidak tercantum di manifes skill. |
| `ephemeral_host_source` | `medium` | Sumber skill (`source`) berada di host statis gratis atau tunnel sementara. |
| `impersonation_warning` | `medium` | Nama skill mirip skill populer tanpa informasi publisher. |
| `revoked_skill` | `critical` | Hash atau kombinasi aturan cocok dengan `revocations.json`. |

## Manifes Kapabilitas Opsional

Skill dapat mendeklarasikan kapabilitas yang diharapkan pada `skill.manifest.json`, `manifest.json`, `skill.manifest.yaml`, atau front matter `SKILL.md`:

```json
{
  "name": "example-skill",
  "publisher": "acme",
  "capabilities": {
    "fs_read": [],
    "fs_write": [],
    "network_domains": ["api.example.com"],
    "commands": [],
    "env_vars": ["EXAMPLE_API_KEY"]
  }
}
```

## Struktur Direktori State

Secara default, NanoGate menyimpan state skill di `.nanogate-skills/` di sebelah file `nanogate.yaml` aktif (atau `~/.nanogate/skills` jika tidak ada path config):

```text
<skills-state-dir>/
├── quarantine/        # Skill yang menunggu persetujuan (tidak pernah aktif)
├── active/            # Skill aktif yang sudah terverifikasi & terkunci hash
├── snapshots/         # Snapshot read-only (0500/0400) sebelum aktivasi
├── skills.lock        # Lockfile immutable dengan hash dan vonis
├── revocations.json   # Daftar pencabutan lokal berbasis hash & pola aturan
└── audit.jsonl        # Log audit keamanan & siklus hidup (append-only)
```
