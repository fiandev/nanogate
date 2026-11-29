#!/usr/bin/env node
"use strict";

/**
 * `nanogate` command shim for @fiandev/nanogate.
 * Forwards all arguments to the prebuilt binary downloaded by install.js.
 */

const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");

function binaryPath() {
  if (process.env.NANOGATE_BINARY) return process.env.NANOGATE_BINARY;
  const name = process.platform === "win32" ? "nanogate.exe" : "nanogate";
  return path.join(__dirname, name);
}

function main() {
  const bin = binaryPath();
  if (!fs.existsSync(bin)) {
    console.error(`nanogate binary not found at ${bin}`);
    console.error("Reinstall the package (npm install -g @fiandev/nanogate) or download a binary from:");
    console.error("https://github.com/fiandev/nanogate/releases");
    process.exit(1);
  }
  const result = spawnSync(bin, process.argv.slice(2), { stdio: "inherit" });
  if (result.error) {
    console.error(`failed to run nanogate: ${result.error.message}`);
    process.exit(1);
  }
  process.exit(result.status ?? 1);
}

main();
