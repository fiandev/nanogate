#!/usr/bin/env node
"use strict";

/**
 * postinstall for @fiandev/nanogate.
 *
 * Downloads the matching prebuilt NanoGate binary from the GitHub Release
 * of the same version (e.g. v0.1.0 -> nanogate_0.1.0_linux_amd64.tar.gz),
 * verifies its SHA-256 against checksums.txt, and extracts it to bin/.
 * It also installs the bundled default config to configs/default.yaml,
 * which the gateway uses when no --config flag or ./nanogate.yaml exists.
 *
 * No dependencies: only Node.js built-ins + the `tar` command
 * (ships with macOS, Linux, and Windows 10+).
 */

const { createHash } = require("node:crypto");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const https = require("node:https");
const os = require("node:os");
const path = require("node:path");

const REPO = "fiandev/nanogate";
const PKG_ROOT = path.join(__dirname);
const BIN_DIR = path.join(PKG_ROOT, "bin");
const EXAMPLE_CONFIG = path.join(PKG_ROOT, "nanogate.yaml.example");
const DEFAULT_CONFIG = path.join(PKG_ROOT, "configs", "default.yaml");

const OS_MAP = { linux: "linux", darwin: "darwin", win32: "windows" };
const ARCH_MAP = { x64: "amd64", arm64: "arm64" };

function getAssetInfo({ platform, arch, version }) {
  const osName = OS_MAP[platform];
  const archName = ARCH_MAP[arch];
  if (!osName) throw new Error(`Unsupported platform: ${platform}`);
  if (!archName) throw new Error(`Unsupported architecture: ${arch}`);
  const ext = osName === "windows" ? "zip" : "tar.gz";
  const file = `nanogate_${version}_${osName}_${archName}.${ext}`;
  return {
    os: osName,
    arch: archName,
    ext,
    file,
    url: `https://github.com/${REPO}/releases/download/v${version}/${file}`,
    binaryName: osName === "windows" ? "nanogate.exe" : "nanogate",
  };
}

function fetchText(url, redirectsLeft = 5) {
  return new Promise((resolve, reject) => {
    https
      .get(url, { headers: { "User-Agent": "@fiandev/nanogate-installer" } }, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          if (redirectsLeft === 0) return reject(new Error(`Too many redirects for ${url}`));
          res.resume();
          return resolve(fetchText(res.headers.location, redirectsLeft - 1));
        }
        if (res.statusCode !== 200) {
          res.resume();
          return reject(new Error(`GET ${url} failed with status ${res.statusCode}`));
        }
        const chunks = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")));
        res.on("error", reject);
      })
      .on("error", reject);
  });
}

function downloadFile(url, dest, redirectsLeft = 5) {
  return new Promise((resolve, reject) => {
    https
      .get(url, { headers: { "User-Agent": "@fiandev/nanogate-installer" } }, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          if (redirectsLeft === 0) return reject(new Error(`Too many redirects for ${url}`));
          res.resume();
          return resolve(downloadFile(res.headers.location, dest, redirectsLeft - 1));
        }
        if (res.statusCode !== 200) {
          res.resume();
          return reject(new Error(`GET ${url} failed with status ${res.statusCode}`));
        }
        const out = fs.createWriteStream(dest);
        res.pipe(out);
        out.on("finish", () => out.close(resolve));
        out.on("error", reject);
        res.on("error", reject);
      })
      .on("error", reject);
  });
}

function sha256File(filePath) {
  const hash = createHash("sha256");
  hash.update(fs.readFileSync(filePath));
  return hash.digest("hex");
}

function installDefaultConfig() {
  // The gateway falls back to configs/default.yaml next to the executable
  // (<package>/configs/default.yaml), so place the bundled example there.
  // This is package-managed space (reinstalls overwrite it); a
  // ./nanogate.yaml in the user's working directory is never touched.
  if (!fs.existsSync(EXAMPLE_CONFIG)) {
    console.log("[nanogate] no bundled config example found, skipping default config.");
    return;
  }
  fs.mkdirSync(path.dirname(DEFAULT_CONFIG), { recursive: true });
  fs.copyFileSync(EXAMPLE_CONFIG, DEFAULT_CONFIG);
  console.log(`[nanogate] installed default config -> ${DEFAULT_CONFIG}`);
}

async function main() {
  const pkg = JSON.parse(fs.readFileSync(path.join(PKG_ROOT, "package.json"), "utf8"));
  const version = pkg.version;
  const binaryName = process.platform === "win32" ? "nanogate.exe" : "nanogate";
  const binaryPath = path.join(BIN_DIR, binaryName);

  // Local override for testing / building from source:
  // NANOGATE_BINARY=/path/to/nanogate (checked before the dev-version skip).
  if (process.env.NANOGATE_BINARY) {
    fs.mkdirSync(BIN_DIR, { recursive: true });
    fs.copyFileSync(process.env.NANOGATE_BINARY, binaryPath);
    if (process.platform !== "win32") fs.chmodSync(binaryPath, 0o755);
    console.log(`[nanogate] installed binary from NANOGATE_BINARY -> ${binaryPath}`);
    installDefaultConfig();
    return;
  }

  // Dev checkout (version 0.0.0-dev): there is no release to download from.
  if (!version || version === "0.0.0-dev") {
    console.log("[nanogate] dev version, skipping binary download (build with `make build` instead).");
    return;
  }

  const info = getAssetInfo({ platform: process.platform, arch: process.arch, version });

  fs.mkdirSync(BIN_DIR, { recursive: true });
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "nanogate-"));
  const archivePath = path.join(tmpDir, info.file);

  try {
    console.log(`[nanogate] downloading ${info.file} ...`);
    await downloadFile(info.url, archivePath);

    console.log("[nanogate] verifying checksum ...");
    const sums = await fetchText(
      `https://github.com/${REPO}/releases/download/v${version}/checksums.txt`,
    );
    const line = sums.split("\n").find((l) => l.trim().endsWith(info.file));
    if (!line) throw new Error(`No checksum entry for ${info.file} in checksums.txt`);
    const expected = line.trim().split(/\s+/)[0];
    const actual = sha256File(archivePath);
    if (expected !== actual) {
      throw new Error(`Checksum mismatch for ${info.file}: expected ${expected}, got ${actual}`);
    }

    console.log(`[nanogate] extracting ${info.binaryName} ...`);
    execFileSync("tar", ["-xf", archivePath, "-C", BIN_DIR, info.binaryName], { stdio: "inherit" });
    if (info.os !== "windows") fs.chmodSync(binaryPath, 0o755);
    console.log(`[nanogate] installed ${binaryPath}`);
    installDefaultConfig();
  } finally {
    fs.rmSync(tmpDir, { recursive: true, force: true });
  }
}

if (require.main === module) {
  main().catch((err) => {
    console.error(`[nanogate] install failed: ${err.message}`);
    console.error("[nanogate] You can also download a binary manually from:");
    console.error(`[nanogate] https://github.com/${REPO}/releases`);
    process.exit(1);
  });
}

module.exports = { getAssetInfo };
