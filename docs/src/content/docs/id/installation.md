---
title: Panduan Instalasi
description: Kebutuhan sistem, build dari source, dan daftar target Make.
---

NanoGate menyediakan berbagai metode instalasi; pilih yang paling sesuai dengan perangkat yang kamu gunakan.

## Kebutuhan sistem

- **Binary siap pakai / script instalasi**: tidak memerlukan dependensi runtime tambahan
- **Build dari source**: Go `1.27.1` atau lebih baru (lihat `go.mod`) dan opsional `Make`
- **Runtime server child**: tergantung kebutuhan server MCP `stdio` yang kamu pakai (misalnya Node.js/`npx`, `uvx`, `python3`, atau Docker)

## Instalasi cepat

### Script instalasi (Linux, macOS, dan Windows Git Bash)

```sh
curl -fsSL https://nanogate.fiandev.com/install | sh
```

Script ini mengunduh binary siap pakai yang cocok dengan OS dan CPU kamu dari GitHub Release terbaru, memverifikasi checksum SHA-256, lalu memasangnya ke `/usr/local/bin` (atau `~/.local/bin` jika direktori tersebut tidak bisa ditulis).

Untuk menentukan versi tertentu atau mengubah folder instalasi (catatan: variabel diletakkan pada `sh`, bukan pada `curl`):

```sh
curl -fsSL https://nanogate.fiandev.com/install | NANOGATE_VERSION=0.1.0 sh
curl -fsSL https://nanogate.fiandev.com/install | NANOGATE_BIN_DIR=~/.local/bin sh
```

### Installer PowerShell (Windows)

```powershell
irm https://nanogate.fiandev.com/install.ps1 | iex
```

Perintah ini mengunduh rilis `.zip` Windows (`amd64` atau `arm64`), memverifikasi checksum SHA-256 terhadap `checksums.txt`, memasang `nanogate.exe` ke `%LOCALAPPDATA%\Programs\nanogate\bin`, dan menambahkannya ke `PATH` pengguna kamu.

### Distribusi lainnya (Windows, RPM, Android, arsip)

Setiap rilis di [halaman GitHub Releases](https://github.com/fiandev/nanogate/releases) menyertakan `checksums.txt` (SHA-256) dan aset berikut:

- **Windows (`amd64`, `arm64`)**: executable mandiri `nanogate-<version>-windows-<arch>.exe` dan arsip `.zip`
- **RPM (`x86_64`, `aarch64`)**: paket `.rpm` untuk Fedora, RHEL, dan openSUSE
- **Linux (`amd64`, `arm64`) & macOS (`amd64`, `arm64`)**: arsip `.tar.gz`
- **Android (`arm64`)**: `nanogate_<version>_android_arm64.tar.gz`

## Instalasi manual

### Build dari source

```sh
git clone https://github.com/fiandev/nanogate
cd nanogate
make build
```

`make build` menjalankan `go build -o bin/nanogate ./cmd/nanogate`. Kamu juga bisa langsung memasangnya ke `$GOBIN`:

```sh
go install github.com/fiandev/nanogate/cmd/nanogate@latest
```

### Target Makefile

| Target | Perintah | Deskripsi |
| --- | --- | --- |
| `make build` | `go build -o bin/nanogate ./cmd/nanogate` | Mengompilasi binary `nanogate` |
| `make run` | `go run ./cmd/nanogate -config nanogate.yaml` | Menjalankan langsung dengan `nanogate.yaml` |
| `make test` | `go test -race ./...` | Menjalankan semua unit test dan e2e test dengan race detector |
| `make lint` | `go vet ./...` | Menjalankan pemeriksaan analisis statis |
| `make fmt` | `gofmt -w .` | Memformat semua file sumber Go |
| `make tidy` | `go mod tidy` | Menyelaraskan `go.mod` dan `go.sum` |
| `make clean` | `rm -rf bin` | Menghapus hasil kompilasi binary |

Untuk cara memuat file `.env` dan lokasi output log, lihat [Variabel lingkungan](/id/guides/environments/) dan [Log](/id/reference/logs/).
