# NanoGate installer for Windows — served at https://nanogate.fiandev.com/install.ps1
#
#   irm https://nanogate.fiandev.com/install.ps1 | iex
#
# Environment:
#   $env:NANOGATE_VERSION    release to install, e.g. 0.0.5 (default: latest)
#   $env:NANOGATE_BIN_DIR    install directory (default: $env:LOCALAPPDATA\Programs\nanogate\bin)
#   $env:NANOGATE_NO_VERIFY  set to "1" to skip SHA-256 verification (not recommended)

$ErrorActionPreference = "Stop"

$Repo = "fiandev/nanogate"
$ReleaseBase = "https://github.com/$Repo/releases/download"
$ApiLatest = "https://api.github.com/repos/$Repo/releases/latest"

function Write-Info($msg) {
  Write-Host "nanogate: $msg"
}

function Fail($msg) {
  Write-Error "nanogate: error: $msg"
  exit 1
}

# Detect architecture (amd64 / arm64)
$ArchRaw = $env:PROCESSOR_ARCHITECTURE
try {
  $OsArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
  if ($OsArch) { $ArchRaw = $OsArch }
} catch {}

switch ($ArchRaw.ToUpperInvariant()) {
  "AMD64" { $Arch = "amd64" }
  "X64"   { $Arch = "amd64" }
  "ARM64" { $Arch = "arm64" }
  default { Fail "unsupported architecture: $ArchRaw (amd64 and arm64 only)" }
}

# Resolve version
$Version = if ($env:NANOGATE_VERSION) { $env:NANOGATE_VERSION } else { "latest" }
if ($Version -eq "latest") {
  try {
    $Latest = Invoke-RestMethod -Uri $ApiLatest -Headers @{
      "Accept"               = "application/vnd.github+json"
      "X-GitHub-Api-Version" = "2022-11-28"
      "User-Agent"           = "nanogate-installer"
    }
    $Tag = $Latest.tag_name
  } catch {
    Fail "could not fetch the latest release from GitHub API (see https://github.com/$Repo/releases)"
  }
  if (-not $Tag) {
    Fail "could not find a release (see https://github.com/$Repo/releases)"
  }
} else {
  $Tag = "v" + ($Version -replace "^v", "")
}
$Ver = $Tag -replace "^v", ""

# Prepare temp directory
$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("nanogate-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TmpDir -Force | Out-Null

try {
  $File = "nanogate_${Ver}_windows_${Arch}.zip"
  $Url = "$ReleaseBase/$Tag/$File"
  $ZipPath = Join-Path $TmpDir $File

  Write-Info "installing NanoGate $Tag for windows/$Arch ..."
  try {
    Invoke-WebRequest -Uri $Url -OutFile $ZipPath -UseBasicParsing
  } catch {
    Fail "download failed ($Url) - check that release $Tag exists: https://github.com/$Repo/releases"
  }

  # Verify SHA-256 checksum
  if ($env:NANOGATE_NO_VERIFY -ne "1") {
    $ChecksumsPath = Join-Path $TmpDir "checksums.txt"
    try {
      Invoke-WebRequest -Uri "$ReleaseBase/$Tag/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing
    } catch {
      Fail "could not download checksums.txt for $Tag"
    }

    $Match = Get-Content $ChecksumsPath | Where-Object { $_ -match "\s+$([regex]::Escape($File))$" } | Select-Object -First 1
    if (-not $Match) {
      Fail "no checksum entry for $File in checksums.txt"
    }
    $Expected = ($Match -split "\s+")[0].ToLowerInvariant()
    $Actual = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($Expected -ne $Actual) {
      Fail "checksum mismatch for $File (expected $Expected, got $Actual)"
    }
    Write-Info "checksum OK"
  }

  $ExtractDir = Join-Path $TmpDir "extract"
  Expand-Archive -Path $ZipPath -DestinationPath $ExtractDir -Force

  $BinDir = if ($env:NANOGATE_BIN_DIR) {
    $env:NANOGATE_BIN_DIR
  } else {
    Join-Path $env:LOCALAPPDATA "Programs\nanogate\bin"
  }
  New-Item -ItemType Directory -Path $BinDir -Force | Out-Null

  $SrcExe = Join-Path $ExtractDir "nanogate.exe"
  $DstExe = Join-Path $BinDir "nanogate.exe"
  Copy-Item -Path $SrcExe -Destination $DstExe -Force

  # Ship default config without overwriting an existing one
  if (Test-Path ".\nanogate.yaml") {
    Write-Info "existing .\nanogate.yaml kept"
  } elseif (Test-Path (Join-Path $ExtractDir "nanogate.yaml.example")) {
    try {
      Copy-Item -Path (Join-Path $ExtractDir "nanogate.yaml.example") -Destination ".\nanogate.yaml"
      Write-Info "installed default config .\nanogate.yaml (edit it to add your servers)"
    } catch {
      Write-Info "note: could not write .\nanogate.yaml -- copy nanogate.yaml.example from the release archive manually"
    }
  }

  # Smoke test
  & $DstExe --help *> $null
  if ($LASTEXITCODE -ne 0) {
    Fail "installed binary failed to run -- try downloading manually from https://github.com/$Repo/releases"
  }

  # Add to user PATH if missing
  $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
  $PathEntries = if ($UserPath) { $UserPath -split ";" } else { @() }
  if ($PathEntries -notcontains $BinDir) {
    $NewUserPath = if ($UserPath) { "$UserPath;$BinDir" } else { $BinDir }
    [Environment]::SetEnvironmentVariable("Path", $NewUserPath, "User")
    $env:Path = "$env:Path;$BinDir"
    Write-Info "added $BinDir to user PATH (restart your terminal if 'nanogate' is not found)"
  }

  Write-Info "installed $DstExe ($Tag)"
  Write-Info "next: run: nanogate --version"
} finally {
  Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
