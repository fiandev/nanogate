"use strict";

// Repo-only check that the npm-bundled config example stays identical to
// the repo's example config (also run in CI). Not published to npm.
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");

const bundled = fs.readFileSync(path.join(__dirname, "nanogate.yaml.example"));
const repo = fs.readFileSync(path.join(__dirname, "..", "configs", "default.yaml.example"));

assert.deepStrictEqual(
  bundled,
  repo,
  "npm/nanogate.yaml.example differs from configs/default.yaml.example -- copy it over",
);

console.log("config example in sync: npm/nanogate.yaml.example == configs/default.yaml.example");
