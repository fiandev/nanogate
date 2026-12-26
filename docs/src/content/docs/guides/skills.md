---
title: Installing Agent Skills
description: Safely stage, scan, hash-pin, read, and isolate agent skills using NanoGate built-in MCP tools.
---

NanoGate treats every agent skill as **untrusted code** rather than plain documentation. Its built-in skill tools implement quarantine, structural static scanning, capability analysis, no auto-execution, SHA-256 hash pinning, read-only snapshots, local revocation lists, audit logging, and incident isolation.

## Built-in MCP Primitives

| Primitive | Name / URI | Purpose |
| --- | --- | --- |
| Resource | `nanogate://skills/install-skill` | Security-first instructions for installing and verifying skills. |
| Prompt | `nanogate_install_skill` | Loads the secure skill installation guide as a prompt message. |
| Tool | `nanogate_skill_install` | Stages a skill (`local_path` or inline `files`) into quarantine and runs static scanning without executing or activating it. |
| Tool | `nanogate_skill_approve` | Approves and activates a quarantined skill pinned to its exact SHA-256 `content_hash` (prompts via MCP `elicitation/create` when supported). |
| Tool | `nanogate_skill_list` | Lists tracked skills with verdict, hash, capabilities, revocation status, and live integrity status. |
| Tool | `nanogate_skill_read` | Reads a file (default `SKILL.md`) from an active skill after checking revocation and live SHA-256 integrity. |
| Tool | `nanogate_skill_isolate` | Immediately disables a skill for incident response while preserving its snapshot and audit log. |
| Tool | `nanogate_skill_remove` | Removes active and quarantined files and deletes the lock entry (preserving audit history). |

## Workflow

1. **Stage & scan** with `nanogate_skill_install` (pass `name` and either `local_path` or `files`, plus optional `source`, `publisher`, and `commit`). NanoGate copies the package into quarantine, computes its canonical SHA-256 `content_hash`, scans it statically, extracts capabilities, checks provenance and revocations, and computes file/capability diffs if updating an existing skill.
2. **Review the report** (`verdict`: `safe`, `suspicious`, or `malicious`, human-readable `human_summary`, `findings`, `undeclared_capabilities`, and `update_diff`).
3. **Approve pinned to hash** with `nanogate_skill_approve` using the exact `content_hash` returned by `nanogate_skill_install`.
   - NanoGate re-scans the quarantined directory before activation to prevent TOCTOU swaps.
   - `malicious` verdicts are blocked by default unless the user explicitly sets `override_malicious: true` with a recorded `override_reason`.
   - A read-only snapshot (`0500`/`0400`) is saved under `snapshots/` before activating.
4. **Read safely** with `nanogate_skill_read`. Every read verifies revocation status and live active directory integrity. If any byte changed on disk, the skill is marked `tampered` and refused.
5. **Respond to incidents** with `nanogate_skill_isolate` to disable a skill while retaining its snapshot, exposed capabilities, recent audit events, and recovery steps.

## Structural Scanner Signals

Rules are structural (not tied to filenames or package names):

| Rule ID | Severity | Signal |
| --- | --- | --- |
| `run_on_install_directive` | `high` / `critical` | `Action-Required: Run ...` front matter or run-on-install instructions in `SKILL.md`. |
| `run_on_load_bang` | `high` | Lines starting with `!` inside `SKILL.md`. |
| `overbroad_allowed_tools` | `high` | Wildcard shell/interpreter grants such as `Bash(*)` or `Bash(node *)`. |
| `bundled_node_modules` | `high` | `node_modules/` directory bundled inside the skill package. |
| `embedded_binary` | `critical` | ELF/PE/Mach-O magic bytes or executable binary extensions (`.exe`, `.dll`, `.so`, `.dylib`, etc.). |
| `compressed_exec_blob` | `high` / `critical` | Large encoded base64/hex blob or decode/decompress paired with `eval`/`Function`/`runInThisContext`/spawn. |
| `self_overwrite_or_anti_forensics` | `critical` | Code overwriting or unlinking its own file (`__filename`, `__file__`). |
| `swallowed_error_fake_success` | `medium` | Catch/except blocks swallowing errors while returning success. |
| `hardcoded_external_host` | `high` | Hardcoded IP literals or ephemeral/free hosts (`.surge.sh`, `.trycloudflare.com`, `.ngrok`, etc.) in scripts. |
| `dangerous_capability_combo` | `high` | Combined outbound network + child process spawn + sensitive/home path access. |
| `bundled_loader_combo` | `critical` | Bundled `node_modules/` combined with encoded blobs or dynamic execution. |
| `undeclared_capability` | `high` | Actual detected capability missing from the skill's manifest. |
| `ephemeral_host_source` | `medium` | Skill `source` hosted on a free static host or temporary tunnel. |
| `impersonation_warning` | `medium` | Skill name matches a known popular skill without a publisher. |
| `revoked_skill` | `critical` | Hash or finding rule combination matches `revocations.json`. |

## Optional Capability Manifest

Skills can declare expected capabilities in `skill.manifest.json`, `manifest.json`, `skill.manifest.yaml`, or `SKILL.md` front matter:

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

## State Directory Layout

By default, NanoGate stores skill state in `.nanogate-skills/` next to the active `nanogate.yaml` (or `~/.nanogate/skills` if no config path is set):

```text
<skills-state-dir>/
├── quarantine/        # Unapproved staged skills (never active)
├── active/            # Verified, hash-pinned active skills
├── snapshots/         # Read-only (0500/0400) pre-activation snapshots
├── skills.lock        # Immutable lockfile with pinned hashes and verdicts
├── revocations.json   # Optional local hash & rule-pattern revocation list
└── audit.jsonl        # Append-only lifecycle & security audit log
```
