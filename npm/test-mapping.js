"use strict";

// Repo-only check for install.js platform mapping (also run in CI).
// Not published to npm (see package.json "files").
const assert = require("node:assert");
const { getAssetInfo } = require("./install.js");

const cases = [
  [{ platform: "linux", arch: "x64", version: "0.1.0" }, "nanogate_0.1.0_linux_amd64.tar.gz", "nanogate"],
  [{ platform: "linux", arch: "arm64", version: "0.1.0" }, "nanogate_0.1.0_linux_arm64.tar.gz", "nanogate"],
  [{ platform: "darwin", arch: "x64", version: "0.1.0" }, "nanogate_0.1.0_darwin_amd64.tar.gz", "nanogate"],
  [{ platform: "darwin", arch: "arm64", version: "0.1.0" }, "nanogate_0.1.0_darwin_arm64.tar.gz", "nanogate"],
  [{ platform: "win32", arch: "x64", version: "0.1.0" }, "nanogate_0.1.0_windows_amd64.zip", "nanogate.exe"],
  [{ platform: "win32", arch: "arm64", version: "0.1.0" }, "nanogate_0.1.0_windows_arm64.zip", "nanogate.exe"],
];

for (const [input, file, binaryName] of cases) {
  const info = getAssetInfo(input);
  assert.strictEqual(info.file, file, JSON.stringify(input));
  assert.strictEqual(info.binaryName, binaryName, JSON.stringify(input));
  assert.strictEqual(
    info.url,
    `https://github.com/fiandev/nanogate/releases/download/v0.1.0/${file}`,
    JSON.stringify(input),
  );
}

assert.throws(() => getAssetInfo({ platform: "freebsd", arch: "x64", version: "0.1.0" }), /Unsupported platform/);
assert.throws(() => getAssetInfo({ platform: "linux", arch: "ia32", version: "0.1.0" }), /Unsupported architecture/);

console.log(`platform mapping OK (${cases.length} combos)`);
