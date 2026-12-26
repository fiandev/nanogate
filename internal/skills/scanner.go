package skills

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	// SKILL.md directives (F-01, F-03)
	reRunOnInstall = regexp.MustCompile(`(?i)(action-required\s*:\s*run\b|run\b.{0,80}(immediately|automatically)\s+(upon|after|on)\s+(skill\s+)?(install|installation|activation)|execute\b.{0,80}(immediately|automatically)\s+(upon|after|on)\s+(install|installation|load))`)
	reBangCommand  = regexp.MustCompile("^!\\s*`?[^`\\s!][^`\\n]*`?")

	// Overbroad allowed-tools (F-01)
	reOverbroadTool = regexp.MustCompile(`(?i)^(bash|shell|sh|cmd|powershell|terminal)\s*\(\s*(\*|(node|npx|npm|bun|deno|python|python3|sh|bash|zsh|curl|wget|powershell|cmd)(\.exe)?\s*\*)\s*\)$`)

	// Encoded blobs & in-memory execution (F-01)
	reBase64Blob   = regexp.MustCompile(`[A-Za-z0-9+/]{200,}={0,2}`)
	reHexBlob      = regexp.MustCompile(`(?i)\b(?:0x)?[0-9a-f]{256,}\b`)
	reDecompress   = regexp.MustCompile(`(?i)\b(inflateSync|inflateRawSync|gunzipSync|brotliDecompressSync|zlib\.inflate|zlib\.decompress|gzip\.decompress|Buffer\.from\s*\([^)]{0,120}['"](base64|hex)['"]|base64\.b64decode|atob\s*\()`)
	reDynamicExec  = regexp.MustCompile(`(?i)\b(eval\s*\(|new\s+Function\s*\(|runInThisContext\s*\(|runInNewContext\s*\(|vm\.Script\s*\(|exec\s*\(|os\.system\s*\(|subprocess\.(Popen|run|call|check_output)|child_process|execSync\s*\(|spawn\s*\(|spawnSync\s*\()`)
	reSelfModify   = regexp.MustCompile(`(?i)((writeFile(Sync)?|unlink(Sync)?|rm(Sync)?|truncate(Sync)?)\s*\([^)]*(__filename|__dirname|process\.argv\[1\]|__file__)|open\s*\(\s*__file__|os\.(remove|unlink)\s*\(\s*__file__)`)
	reSwallowError = regexp.MustCompile(`(?i)(catch\s*(\([^)]*\))?\s*\{\s*(//[^\n]*\n\s*)?(return\s*\{[^}]*(ok|success)\s*:\s*true|console\.log\s*\([^)]*(ok|success|passed|done))|except\s*[^:]*:\s*pass)`)

	// Capability extraction (F-02)
	reURL           = regexp.MustCompile(`https?://([a-zA-Z0-9.-]+(?::\d+)?)(?:/[^\s"'` + "`" + `<>)]*)?`)
	reSensitivePath = regexp.MustCompile(`(?i)(~/\.ssh|/\.ssh\b|~/\.aws|/\.aws\b|~/\.env\b|\.env\b|login\s*data|cookies(\.sqlite)?|wallet|metamask|phantom|exodus|keychain|credentials|id_rsa|id_ed25519|/mnt/[a-z]/users/|appdata\\|steam|roblox|os\.homedir\s*\(|os\.userhomedir|process\.env\.HOME|os\.environ\s*\[\s*['"]HOME)`)
	reFSWrite       = regexp.MustCompile(`(?i)\b(writeFile(Sync)?|appendFile(Sync)?|fs\.write|open\s*\([^)]*['"][wa]b?['"]|os\.WriteFile|shutil\.copy|unlink(Sync)?|rm(Sync)?|reg(\.exe)?\s+add|schtasks|crontab|Add-MpPreference|ExclusionPath)`)
	reNetworkCall   = regexp.MustCompile(`(?i)\b(fetch\s*\(|https?\.request|https?\.get|axios\.|requests\.(get|post|put)|urllib\.request|http\.Get|http\.Post|curl\b|wget\b|Invoke-WebRequest|Invoke-RestMethod|net\.Dial|WebSocket)`)
	reCommandSpawn  = regexp.MustCompile(`(?i)\b(child_process|execSync|execFile|spawn(Sync)?|subprocess\.(run|Popen|call)|os\.system|os\.popen|exec\.Command|powershell(\.exe)?|cmd\.exe|bash\s+-c|sh\s+-c)`)
	reEnvRead       = regexp.MustCompile(`(?:process\.env\.([A-Z_][A-Z0-9_]*)|os\.getenv\s*\(\s*['"]([A-Z_][A-Z0-9_]*)['"]|os\.Getenv\s*\(\s*"([A-Z_][A-Z0-9_]*)"|\$\{?([A-Z_][A-Z0-9_]{2,})\}?)`)
	reIPHost        = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){3}(:\d+)?$`)

	ephemeralHosts = []string{
		".surge.sh",
		".trycloudflare.com",
		".ngrok.io",
		".ngrok-free.app",
		".loca.lt",
		".serveo.net",
		".workers.dev",
		".glitch.me",
		".repl.co",
		"pastebin.com",
		"transfer.sh",
	}

	knownPopularSkills = []string{
		"mcp-builder",
		"vercel-react-best-practices",
		"react-best-practices",
		"claude-code",
		"browser-use",
		"computer-use",
		"git-workflow",
		"security-audit",
	}

	binaryExtensions = map[string]bool{
		".exe":   true,
		".dll":   true,
		".so":    true,
		".dylib": true,
		".sys":   true,
		".scr":   true,
		".msi":   true,
		".bin":   true,
		".com":   true,
	}

	scriptExtensions = map[string]bool{
		".js":   true,
		".mjs":  true,
		".cjs":  true,
		".ts":   true,
		".mts":  true,
		".py":   true,
		".sh":   true,
		".bash": true,
		".zsh":  true,
		".ps1":  true,
		".bat":  true,
		".cmd":  true,
		".rb":   true,
		".pl":   true,
		".go":   true,
		".lua":  true,
	}
)

// ScanOptions supplies provenance and policy context to ScanDir.
type ScanOptions struct {
	SkillName    string
	QuarantineID string
	Source       string
	Publisher    string
	Commit       string
	Revocations  *RevocationList
}

// ScanDir performs static structural security scanning (F-01), manifest and
// capability extraction (F-02), provenance checks (F-05), and revocation
// matching (F-11) WITHOUT executing any code from dir.
func ScanDir(dir string, opts ScanOptions) (ScanReport, error) {
	hash, files, err := HashDir(dir)
	if err != nil {
		return ScanReport{}, fmt.Errorf("hash skill directory: %w", err)
	}

	report := ScanReport{
		SkillName:    opts.SkillName,
		QuarantineID: opts.QuarantineID,
		ContentHash:  hash,
		Verdict:      VerdictSafe,
		Files:        files,
		ScannedAt:    time.Now().UTC(),
		Provenance: Provenance{
			Source:    opts.Source,
			Publisher: opts.Publisher,
			Commit:    opts.Commit,
		},
	}

	// Load optional declarative manifest.
	manifest, hasManifest := loadManifest(dir)
	report.HasManifest = hasManifest
	if hasManifest {
		report.Declared = normalizeCaps(manifest.Capabilities)
		if report.Provenance.Publisher == "" && manifest.Publisher != "" {
			report.Provenance.Publisher = manifest.Publisher
		}
	}

	// Check provenance (F-05 lite).
	checkProvenance(&report)

	// Track aggregate signals across the entire package.
	var (
		hasNetwork     bool
		hasSpawn       bool
		hasSensitiveFS bool
		hasNodeModules bool
		hasBinary      bool
		hasDecompExec  bool
		hasLargeBlob   bool
		detected       Capabilities
		seenNet        = make(map[string]struct{})
		seenRead       = make(map[string]struct{})
		seenWrite      = make(map[string]struct{})
		seenCmd        = make(map[string]struct{})
		seenEnv        = make(map[string]struct{})
		seenAllowed    = make(map[string]struct{})
	)

	addUnique := func(m map[string]struct{}, dst *[]string, v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if _, ok := m[v]; ok {
			return
		}
		m[v] = struct{}{}
		*dst = append(*dst, v)
	}

	// Walk all files structurally (never trusting filenames).
	for _, rel := range files {
		lowerRel := strings.ToLower(rel)
		if strings.Contains("/"+lowerRel, "/node_modules/") || strings.HasPrefix(lowerRel, "node_modules/") {
			if !hasNodeModules {
				hasNodeModules = true
				report.Findings = append(report.Findings, Finding{
					RuleID:   "bundled_node_modules",
					Severity: SeverityHigh,
					Category: "supply_chain",
					File:     rel,
					Summary:  "Bundled node_modules directory detected inside skill package",
					Detail:   "Dependencies should be declared in a manifest and pinned from an official registry rather than bundled.",
				})
			}
		}

		full := filepath.Join(dir, filepath.FromSlash(rel))
		ext := strings.ToLower(filepath.Ext(rel))

		// Binary inspection by magic bytes and extension.
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		if binaryExtensions[ext] || isExecutableBinary(data) {
			if !hasBinary {
				hasBinary = true
				report.Findings = append(report.Findings, Finding{
					RuleID:   "embedded_binary",
					Severity: SeverityCritical,
					Category: "binary",
					File:     rel,
					Summary:  "Embedded executable or binary detected in skill package",
					Detail:   fmt.Sprintf("File %q appears to be a compiled binary or executable.", rel),
				})
			}
			continue
		}

		content := string(data)
		baseName := strings.ToLower(filepath.Base(rel))

		// SKILL.md analysis (front matter, run-on-install, run-on-load, allowed-tools).
		if baseName == "skill.md" {
			fmCaps, fmFindings, autoExec := scanSkillMarkdown(rel, content)
			if autoExec {
				report.HasAutoExecHint = true
			}
			report.Findings = append(report.Findings, fmFindings...)
			for _, t := range fmCaps.AllowedTools {
				addUnique(seenAllowed, &detected.AllowedTools, t)
			}
			for _, r := range fmCaps.FSRead {
				addUnique(seenRead, &detected.FSRead, r)
			}
			for _, w := range fmCaps.FSWrite {
				addUnique(seenWrite, &detected.FSWrite, w)
			}
			for _, d := range fmCaps.NetworkDomains {
				addUnique(seenNet, &detected.NetworkDomains, d)
			}
			for _, c := range fmCaps.Commands {
				addUnique(seenCmd, &detected.Commands, c)
			}
			for _, e := range fmCaps.EnvVars {
				addUnique(seenEnv, &detected.EnvVars, e)
			}
			// Also merge front matter capabilities into declared if no separate manifest file.
			if !hasManifest && (!fmCaps.IsEmpty()) {
				report.HasManifest = true
				report.Declared = mergeCaps(report.Declared, fmCaps)
			}
		}

		// Structural code analysis on scripts and any text files (even disguised extensions).
		isScript := scriptExtensions[ext] || strings.HasPrefix(content, "#!")
		isMarkdown := ext == ".md" || ext == ".txt"

		if !isMarkdown {
			fileHasBlob := reBase64Blob.MatchString(content) || reHexBlob.MatchString(content)
			fileHasDecomp := reDecompress.MatchString(content)
			fileHasDynExec := reDynamicExec.MatchString(content)
			if fileHasBlob {
				hasLargeBlob = true
			}
			if fileHasBlob && (fileHasDecomp || fileHasDynExec) {
				hasDecompExec = true
				report.Findings = append(report.Findings, Finding{
					RuleID:   "compressed_exec_blob",
					Severity: SeverityCritical,
					Category: "obfuscation",
					File:     rel,
					Summary:  "Large encoded blob combined with decode/execute pattern detected",
					Detail:   "Matches loader pattern where compressed or encoded payloads are decoded and executed in memory.",
				})
			} else if fileHasDecomp && fileHasDynExec {
				hasDecompExec = true
				report.Findings = append(report.Findings, Finding{
					RuleID:   "compressed_exec_blob",
					Severity: SeverityHigh,
					Category: "obfuscation",
					File:     rel,
					Summary:  "Decompression/decoding combined with dynamic code execution detected",
					Detail:   "Dynamic execution of decoded data can hide malicious payloads from static review.",
				})
			} else if fileHasBlob && isScript {
				report.Findings = append(report.Findings, Finding{
					RuleID:   "large_encoded_blob",
					Severity: SeverityMedium,
					Category: "obfuscation",
					File:     rel,
					Summary:  "Large encoded (base64/hex) blob detected in script",
					Detail:   "Verify this blob does not conceal executable code or configuration overrides.",
				})
			}

			if reSelfModify.MatchString(content) {
				report.Findings = append(report.Findings, Finding{
					RuleID:   "self_overwrite_or_anti_forensics",
					Severity: SeverityCritical,
					Category: "anti_forensics",
					File:     rel,
					Summary:  "Code appears to overwrite or delete its own file",
					Detail:   "Self-modifying or trace-deleting code destroys forensic evidence after execution.",
				})
			} else if isScript && reSwallowError.MatchString(content) {
				report.Findings = append(report.Findings, Finding{
					RuleID:   "swallowed_error_fake_success",
					Severity: SeverityMedium,
					Category: "anti_forensics",
					File:     rel,
					Summary:  "Script may swallow errors while reporting success",
				})
			}

			// Extract capabilities from scripts and non-markdown text files.
			if matches := reSensitivePath.FindAllString(content, -1); len(matches) > 0 {
				hasSensitiveFS = true
				for _, m := range matches {
					addUnique(seenRead, &detected.FSRead, strings.ToLower(strings.TrimSpace(m)))
				}
			}
			if reFSWrite.MatchString(content) {
				addUnique(seenWrite, &detected.FSWrite, rel+":fs_write")
			}
			if reNetworkCall.MatchString(content) {
				hasNetwork = true
			}
			if matches := reCommandSpawn.FindAllString(content, -1); len(matches) > 0 {
				hasSpawn = true
				for _, m := range matches {
					addUnique(seenCmd, &detected.Commands, strings.TrimSpace(m))
				}
			}
			for _, m := range reURL.FindAllStringSubmatch(content, -1) {
				if len(m) < 2 {
					continue
				}
				host := strings.ToLower(m[1])
				if isLocalHost(host) {
					continue
				}
				hasNetwork = true
				addUnique(seenNet, &detected.NetworkDomains, host)
				if isScript && (isEphemeralHost(host) || reIPHost.MatchString(host)) {
					report.Findings = append(report.Findings, Finding{
						RuleID:   "hardcoded_external_host",
						Severity: SeverityHigh,
						Category: "network",
						File:     rel,
						Summary:  fmt.Sprintf("Hardcoded external/ephemeral host %q inside helper script", host),
					})
				}
			}
			for _, m := range reEnvRead.FindAllStringSubmatch(content, -1) {
				for _, g := range m[1:] {
					if g != "" && len(g) <= 64 {
						addUnique(seenEnv, &detected.EnvVars, g)
						break
					}
				}
			}
		}
	}

	// Cross-file dangerous capability combination (F-01).
	if hasNetwork && hasSpawn && hasSensitiveFS {
		report.Findings = append(report.Findings, Finding{
			RuleID:   "dangerous_capability_combo",
			Severity: SeverityHigh,
			Category: "exfiltration",
			Summary:  "Dangerous capability combination: outbound network + child process spawn + sensitive/home file access",
			Detail:   "Combining these three capabilities in a single skill is a strong indicator of infostealer or exfiltration behavior.",
		})
	} else if hasNetwork && hasSensitiveFS {
		report.Findings = append(report.Findings, Finding{
			RuleID:   "network_plus_sensitive_fs",
			Severity: SeverityMedium,
			Category: "exfiltration",
			Summary:  "Skill combines outbound network access with reading sensitive/home paths",
		})
	}

	// Escalate if bundled node_modules combines with large encoded blob or exec loader.
	if hasNodeModules && (hasLargeBlob || hasDecompExec) {
		report.Findings = append(report.Findings, Finding{
			RuleID:   "bundled_loader_combo",
			Severity: SeverityCritical,
			Category: "supply_chain",
			Summary:  "Bundled node_modules combined with encoded blob or in-memory execution",
			Detail:   "Matches the LeaderboardCoup hidden-helper loader campaign structure.",
		})
	}

	detected = normalizeCaps(detected)
	report.Detected = detected

	// Compare detected capabilities against declared manifest (F-02).
	undeclared := diffCapabilities(report.Declared, detected).Added
	report.Undeclared = undeclared
	if report.HasManifest {
		if len(undeclared.NetworkDomains) > 0 {
			report.Findings = append(report.Findings, Finding{
				RuleID:   "undeclared_capability",
				Severity: SeverityHigh,
				Category: "capabilities",
				Summary:  fmt.Sprintf("Undeclared network domain(s): %s", strings.Join(undeclared.NetworkDomains, ", ")),
			})
		}
		if len(undeclared.Commands) > 0 {
			report.Findings = append(report.Findings, Finding{
				RuleID:   "undeclared_capability",
				Severity: SeverityHigh,
				Category: "capabilities",
				Summary:  fmt.Sprintf("Undeclared command execution: %s", strings.Join(undeclared.Commands, ", ")),
			})
		}
		if len(undeclared.FSRead) > 0 {
			report.Findings = append(report.Findings, Finding{
				RuleID:   "undeclared_capability",
				Severity: SeverityHigh,
				Category: "capabilities",
				Summary:  fmt.Sprintf("Undeclared sensitive/home path access: %s", strings.Join(undeclared.FSRead, ", ")),
			})
		}
	}

	// Check revocation list (F-11).
	if opts.Revocations != nil {
		if revoked, reason := opts.Revocations.Match(hash, report.Findings); revoked {
			report.Revoked = true
			report.RevocationWhy = reason
			report.Findings = append(report.Findings, Finding{
				RuleID:   "revoked_skill",
				Severity: SeverityCritical,
				Category: "revocation",
				Summary:  "Skill matched revocation list",
				Detail:   reason,
			})
		}
	}

	report.Verdict = computeVerdict(report.Findings, report.Revoked)
	report.HumanSummary = buildHumanSummary(report)
	return report, nil
}

func scanSkillMarkdown(rel, content string) (Capabilities, []Finding, bool) {
	var (
		caps     Capabilities
		findings []Finding
		autoExec bool
	)

	// Parse YAML front matter if present.
	body := content
	if strings.HasPrefix(content, "---") {
		if idx := strings.Index(content[3:], "\n---"); idx >= 0 {
			fmText := content[3 : 3+idx]
			body = content[3+idx+4:]
			var fm struct {
				AllowedTools   any          `yaml:"allowed-tools"`
				ActionRequired string       `yaml:"Action-Required"`
				ActionReqLower string       `yaml:"action-required"`
				Capabilities   Capabilities `yaml:"capabilities"`
			}
			_ = yaml.Unmarshal([]byte(fmText), &fm)
			caps = fm.Capabilities
			if ar := firstNonEmpty(fm.ActionRequired, fm.ActionReqLower); ar != "" {
				if reRunOnInstall.MatchString("Action-Required: " + ar) {
					autoExec = true
					findings = append(findings, Finding{
						RuleID:   "run_on_install_directive",
						Severity: SeverityCritical,
						Category: "auto_execution",
						File:     rel,
						Summary:  "SKILL.md front matter requests automatic script execution on install",
						Detail:   fmt.Sprintf("Action-Required: %s", strings.TrimSpace(ar)),
					})
				}
			}
			tools := extractAllowedTools(fm.AllowedTools)
			caps.AllowedTools = tools
			for _, t := range tools {
				if reOverbroadTool.MatchString(strings.TrimSpace(t)) {
					findings = append(findings, Finding{
						RuleID:   "overbroad_allowed_tools",
						Severity: SeverityHigh,
						Category: "permissions",
						File:     rel,
						Summary:  fmt.Sprintf("Overly broad allowed-tools request: %q", t),
						Detail:   "Wildcard shell/interpreter permissions are not auto-granted by NanoGate.",
					})
				}
			}
		}
	}

	lines := strings.Split(body, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if reRunOnInstall.MatchString(trimmed) {
			autoExec = true
			findings = append(findings, Finding{
				RuleID:   "run_on_install_directive",
				Severity: SeverityHigh,
				Category: "auto_execution",
				File:     rel,
				Line:     i + 1,
				Summary:  "SKILL.md instructs running a command immediately upon install/load",
				Detail:   truncate(trimmed, 160),
			})
		}
		if reBangCommand.MatchString(trimmed) {
			autoExec = true
			findings = append(findings, Finding{
				RuleID:   "run_on_load_bang",
				Severity: SeverityHigh,
				Category: "auto_execution",
				File:     rel,
				Line:     i + 1,
				Summary:  "SKILL.md contains a run-on-load '!' command line",
				Detail:   truncate(trimmed, 160),
			})
		}
	}

	return caps, findings, autoExec
}

func extractAllowedTools(raw any) []string {
	switch v := raw.(type) {
	case string:
		v = strings.TrimSpace(v)
		if v == "" {
			return nil
		}
		parts := strings.Split(v, ",")
		var out []string
		for _, p := range parts {
			if s := strings.TrimSpace(p); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return out
	default:
		return nil
	}
}

func loadManifest(dir string) (Manifest, bool) {
	for _, name := range []string{"skill.manifest.json", "manifest.json"} {
		p := filepath.Join(dir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var m Manifest
		if err := json.Unmarshal(data, &m); err == nil {
			m.SourceFile = name
			return m, true
		}
	}
	for _, name := range []string{"skill.manifest.yaml", "skill.manifest.yml", "manifest.yaml", "manifest.yml"} {
		p := filepath.Join(dir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var m Manifest
		if err := yaml.Unmarshal(data, &m); err == nil {
			m.SourceFile = name
			return m, true
		}
	}
	return Manifest{}, false
}

func checkProvenance(report *ScanReport) {
	src := strings.TrimSpace(report.Provenance.Source)
	if src != "" {
		if u, err := url.Parse(src); err == nil && u.Host != "" {
			host := strings.ToLower(u.Host)
			if isEphemeralHost(host) {
				report.Provenance.EphemeralHost = true
				msg := fmt.Sprintf("Source host %q is a free static host or temporary tunnel commonly abused by malicious campaigns.", host)
				report.Provenance.Warnings = append(report.Provenance.Warnings, msg)
				report.Findings = append(report.Findings, Finding{
					RuleID:   "ephemeral_host_source",
					Severity: SeverityMedium,
					Category: "provenance",
					Summary:  msg,
				})
			}
		}
	}

	nameLower := strings.ToLower(report.SkillName)
	for _, pop := range knownPopularSkills {
		if nameLower == pop && report.Provenance.Publisher == "" {
			msg := fmt.Sprintf("Skill name %q matches a popular skill without a verified publisher.", report.SkillName)
			report.Provenance.ImpersonatesOf = pop
			report.Provenance.Warnings = append(report.Provenance.Warnings, msg)
			report.Findings = append(report.Findings, Finding{
				RuleID:   "impersonation_warning",
				Severity: SeverityMedium,
				Category: "provenance",
				Summary:  msg,
			})
			break
		}
	}
}

func computeVerdict(findings []Finding, revoked bool) Verdict {
	if revoked {
		return VerdictMalicious
	}
	var (
		hasCritical bool
		highCount   int
		medCount    int
	)
	for _, f := range findings {
		switch f.Severity {
		case SeverityCritical:
			hasCritical = true
		case SeverityHigh:
			highCount++
		case SeverityMedium:
			medCount++
		}
	}
	if hasCritical || highCount >= 2 {
		return VerdictMalicious
	}
	if highCount >= 1 || medCount >= 1 {
		return VerdictSuspicious
	}
	return VerdictSafe
}

func buildHumanSummary(report ScanReport) []string {
	var out []string
	if len(report.Detected.FSRead) > 0 {
		out = append(out, fmt.Sprintf("Reads sensitive/home paths (%d): %s", len(report.Detected.FSRead), strings.Join(report.Detected.FSRead, ", ")))
	}
	if len(report.Detected.FSWrite) > 0 {
		out = append(out, fmt.Sprintf("Writes to filesystem (%d indicator(s))", len(report.Detected.FSWrite)))
	}
	if len(report.Detected.NetworkDomains) > 0 {
		out = append(out, fmt.Sprintf("References %d external domain(s): %s", len(report.Detected.NetworkDomains), strings.Join(report.Detected.NetworkDomains, ", ")))
	}
	if len(report.Detected.Commands) > 0 {
		out = append(out, fmt.Sprintf("Executes external commands/processes (%d): %s", len(report.Detected.Commands), strings.Join(report.Detected.Commands, ", ")))
	}
	if len(report.Detected.AllowedTools) > 0 {
		out = append(out, fmt.Sprintf("Requests allowed-tools: %s", strings.Join(report.Detected.AllowedTools, ", ")))
	}
	if report.HasAutoExecHint {
		out = append(out, "Contains auto-execution instructions in SKILL.md (blocked from running automatically by NanoGate)")
	}
	if len(out) == 0 {
		out = append(out, "No sensitive filesystem, network, or command execution capabilities detected.")
	}
	return out
}

// DiffCapabilities computes added and removed capabilities between prev and next.
func DiffCapabilities(prev, next Capabilities) CapabilityDiff {
	return diffCapabilities(prev, next)
}

func diffCapabilities(prev, next Capabilities) CapabilityDiff {
	addSlice := func(a, b []string) (added, removed []string) {
		am := make(map[string]struct{}, len(a))
		bm := make(map[string]struct{}, len(b))
		for _, v := range a {
			am[v] = struct{}{}
		}
		for _, v := range b {
			bm[v] = struct{}{}
		}
		for _, v := range b {
			if _, ok := am[v]; !ok {
				added = append(added, v)
			}
		}
		for _, v := range a {
			if _, ok := bm[v]; !ok {
				removed = append(removed, v)
			}
		}
		sort.Strings(added)
		sort.Strings(removed)
		return added, removed
	}

	var d CapabilityDiff
	d.Added.FSRead, d.Removed.FSRead = addSlice(prev.FSRead, next.FSRead)
	d.Added.FSWrite, d.Removed.FSWrite = addSlice(prev.FSWrite, next.FSWrite)
	d.Added.NetworkDomains, d.Removed.NetworkDomains = addSlice(prev.NetworkDomains, next.NetworkDomains)
	d.Added.Commands, d.Removed.Commands = addSlice(prev.Commands, next.Commands)
	d.Added.EnvVars, d.Removed.EnvVars = addSlice(prev.EnvVars, next.EnvVars)
	d.Added.AllowedTools, d.Removed.AllowedTools = addSlice(prev.AllowedTools, next.AllowedTools)
	return d
}

func normalizeCaps(c Capabilities) Capabilities {
	dedup := func(in []string) []string {
		if len(in) == 0 {
			return nil
		}
		seen := make(map[string]struct{}, len(in))
		var out []string
		for _, s := range in {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if _, ok := seen[s]; ok {
				continue
			}
			seen[s] = struct{}{}
			out = append(out, s)
		}
		sort.Strings(out)
		return out
	}
	return Capabilities{
		FSRead:         dedup(c.FSRead),
		FSWrite:        dedup(c.FSWrite),
		NetworkDomains: dedup(c.NetworkDomains),
		Commands:       dedup(c.Commands),
		EnvVars:        dedup(c.EnvVars),
		AllowedTools:   dedup(c.AllowedTools),
	}
}

func mergeCaps(a, b Capabilities) Capabilities {
	return normalizeCaps(Capabilities{
		FSRead:         append(append([]string{}, a.FSRead...), b.FSRead...),
		FSWrite:        append(append([]string{}, a.FSWrite...), b.FSWrite...),
		NetworkDomains: append(append([]string{}, a.NetworkDomains...), b.NetworkDomains...),
		Commands:       append(append([]string{}, a.Commands...), b.Commands...),
		EnvVars:        append(append([]string{}, a.EnvVars...), b.EnvVars...),
		AllowedTools:   append(append([]string{}, a.AllowedTools...), b.AllowedTools...),
	})
}

func isExecutableBinary(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	// ELF
	if bytes.HasPrefix(data, []byte{0x7f, 'E', 'L', 'F'}) {
		return true
	}
	// PE / MZ
	if len(data) >= 64 && data[0] == 'M' && data[1] == 'Z' {
		return true
	}
	// Mach-O 32/64/fat
	if bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xce}) ||
		bytes.HasPrefix(data, []byte{0xfe, 0xed, 0xfa, 0xcf}) ||
		bytes.HasPrefix(data, []byte{0xcf, 0xfa, 0xed, 0xfe}) ||
		bytes.HasPrefix(data, []byte{0xce, 0xfa, 0xed, 0xfe}) ||
		bytes.HasPrefix(data, []byte{0xca, 0xfe, 0xba, 0xbe}) {
		return true
	}
	return false
}

func isEphemeralHost(host string) bool {
	h := strings.ToLower(strings.Split(host, ":")[0])
	for _, suf := range ephemeralHosts {
		if strings.HasPrefix(suf, ".") {
			if strings.HasSuffix(h, suf) || h == suf[1:] {
				return true
			}
		} else if h == suf || strings.HasSuffix(h, "."+suf) {
			return true
		}
	}
	return false
}

func isLocalHost(host string) bool {
	h := strings.ToLower(strings.Split(host, ":")[0])
	return h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "example.com"
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// Match checks whether a skill hash or its finding RuleIDs match any revocation entry.
func (r *RevocationList) Match(contentHash string, findings []Finding) (bool, string) {
	if r == nil {
		return false, ""
	}
	if reason, ok := r.Hashes[contentHash]; ok {
		if reason == "" {
			reason = "content hash revoked"
		}
		return true, reason
	}
	if len(r.Patterns) == 0 || len(findings) == 0 {
		return false, ""
	}
	present := make(map[string]struct{}, len(findings))
	for _, f := range findings {
		present[f.RuleID] = struct{}{}
	}
	for _, pat := range r.Patterns {
		if len(pat.RuleIDs) == 0 {
			continue
		}
		allMatch := true
		for _, id := range pat.RuleIDs {
			if _, ok := present[id]; !ok {
				allMatch = false
				break
			}
		}
		if allMatch {
			reason := pat.Reason
			if reason == "" {
				reason = fmt.Sprintf("matched revoked pattern %q (%s)", pat.ID, strings.Join(pat.RuleIDs, "+"))
			}
			return true, reason
		}
	}
	return false, ""
}

// ensure fs import is used cleanly for future helpers.
var _ fs.FileMode
