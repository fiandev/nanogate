// Package skills implements quarantine, static security scanning, capability
// manifests, immutable SHA-256 hash pinning, lockfiles, snapshots, revocation,
// and audit logging for installing and reading agent skills in NanoGate.
package skills

import "time"

// Verdict is the hash-bound security verdict produced by static scanning.
type Verdict string

const (
	VerdictUnscanned  Verdict = "unscanned"
	VerdictSafe       Verdict = "safe"
	VerdictSuspicious Verdict = "suspicious"
	VerdictMalicious  Verdict = "malicious"
)

// Severity classifies an individual scanner finding.
type Severity string

const (
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
)

// Status describes the current lifecycle state of a skill.
type Status string

const (
	StatusQuarantined Status = "quarantined"
	StatusActive      Status = "active"
	StatusDisabled    Status = "disabled"
	StatusTampered    Status = "tampered"
	StatusRevoked     Status = "revoked"
	StatusIsolated    Status = "isolated"
)

// Finding describes a single structural security signal detected in a skill.
type Finding struct {
	RuleID   string   `json:"rule_id"`
	Severity Severity `json:"severity"`
	Category string   `json:"category"`
	File     string   `json:"file,omitempty"`
	Line     int      `json:"line,omitempty"`
	Summary  string   `json:"summary"`
	Detail   string   `json:"detail,omitempty"`
}

// Capabilities describes declarative or statically extracted skill capabilities.
type Capabilities struct {
	FSRead         []string `json:"fs_read,omitempty" yaml:"fs_read,omitempty"`
	FSWrite        []string `json:"fs_write,omitempty" yaml:"fs_write,omitempty"`
	NetworkDomains []string `json:"network_domains,omitempty" yaml:"network_domains,omitempty"`
	Commands       []string `json:"commands,omitempty" yaml:"commands,omitempty"`
	EnvVars        []string `json:"env_vars,omitempty" yaml:"env_vars,omitempty"`
	AllowedTools   []string `json:"allowed_tools,omitempty" yaml:"allowed_tools,omitempty"`
}

// IsEmpty reports whether no capabilities are recorded.
func (c Capabilities) IsEmpty() bool {
	return len(c.FSRead) == 0 &&
		len(c.FSWrite) == 0 &&
		len(c.NetworkDomains) == 0 &&
		len(c.Commands) == 0 &&
		len(c.EnvVars) == 0 &&
		len(c.AllowedTools) == 0
}

// CapabilityDiff represents added/removed capabilities between two versions
// or between a declared manifest and statically detected actual usage.
type CapabilityDiff struct {
	Added   Capabilities `json:"added"`
	Removed Capabilities `json:"removed"`
}

// HasAdditions reports whether new capabilities were added.
func (d CapabilityDiff) HasAdditions() bool {
	return !d.Added.IsEmpty()
}

// FileDiff summarizes file-level changes between two skill snapshots.
type FileDiff struct {
	Added    []string `json:"added,omitempty"`
	Modified []string `json:"modified,omitempty"`
	Removed  []string `json:"removed,omitempty"`
}

// UpdateDiff summarizes changes when updating an already installed skill (F-13).
type UpdateDiff struct {
	PreviousHash   string         `json:"previous_hash"`
	NewHash        string         `json:"new_hash"`
	PreviousStatus Status         `json:"previous_status"`
	Files          FileDiff       `json:"files"`
	Capabilities   CapabilityDiff `json:"capabilities"`
	Escalated      bool           `json:"escalated"`
}

// Manifest is an optional declarative capability manifest shipped with a skill.
type Manifest struct {
	Name         string       `json:"name,omitempty" yaml:"name,omitempty"`
	Version      string       `json:"version,omitempty" yaml:"version,omitempty"`
	Publisher    string       `json:"publisher,omitempty" yaml:"publisher,omitempty"`
	Capabilities Capabilities `json:"capabilities,omitempty" yaml:"capabilities,omitempty"`
	Dependencies []string     `json:"dependencies,omitempty" yaml:"dependencies,omitempty"`
	SourceFile   string       `json:"source_file,omitempty" yaml:"-"`
}

// Provenance captures metadata about where a skill came from (F-05).
type Provenance struct {
	Source         string   `json:"source,omitempty"`
	Publisher      string   `json:"publisher,omitempty"`
	Commit         string   `json:"commit,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
	EphemeralHost  bool     `json:"ephemeral_host,omitempty"`
	ImpersonatesOf string   `json:"impersonates_of,omitempty"`
}

// ScanReport is the complete hash-bound static security analysis of a staged skill.
type ScanReport struct {
	SkillName       string         `json:"skill_name"`
	QuarantineID    string         `json:"quarantine_id"`
	ContentHash     string         `json:"content_hash"`
	Verdict         Verdict        `json:"verdict"`
	Findings        []Finding      `json:"findings,omitempty"`
	Declared        Capabilities   `json:"declared_capabilities,omitempty"`
	Detected        Capabilities   `json:"detected_capabilities,omitempty"`
	Undeclared      Capabilities   `json:"undeclared_capabilities,omitempty"`
	HumanSummary    []string       `json:"human_summary,omitempty"`
	HasManifest     bool           `json:"has_manifest"`
	HasAutoExecHint bool           `json:"has_auto_exec_hint"`
	Revoked         bool           `json:"revoked"`
	RevocationWhy   string         `json:"revocation_reason,omitempty"`
	Provenance      Provenance     `json:"provenance,omitempty"`
	UpdateDiff      *UpdateDiff    `json:"update_diff,omitempty"`
	Files           []string       `json:"files,omitempty"`
	ScannedAt       time.Time      `json:"scanned_at"`
}

// LockEntry records the immutable, hash-pinned state of an installed or staged skill (F-04).
type LockEntry struct {
	Name              string       `json:"name"`
	Source            string       `json:"source,omitempty"`
	Publisher         string       `json:"publisher,omitempty"`
	Commit            string       `json:"commit,omitempty"`
	ContentHash       string       `json:"content_hash"`
	SnapshotHash      string       `json:"snapshot_hash,omitempty"`
	QuarantineID      string       `json:"quarantine_id,omitempty"`
	Verdict           Verdict      `json:"verdict"`
	FindingsCount     int          `json:"findings_count"`
	Findings          []Finding    `json:"findings,omitempty"`
	Declared          Capabilities `json:"declared_capabilities,omitempty"`
	Detected          Capabilities `json:"detected_capabilities,omitempty"`
	ApprovedCaps      Capabilities `json:"approved_capabilities,omitempty"`
	ApprovedHash      string       `json:"approved_hash,omitempty"`
	ApprovedAt        *time.Time   `json:"approved_at,omitempty"`
	OverrideMalicious bool         `json:"override_malicious,omitempty"`
	OverrideReason    string       `json:"override_reason,omitempty"`
	Status            Status       `json:"status"`
	StatusReason      string       `json:"status_reason,omitempty"`
	HasAutoExecHint   bool         `json:"has_auto_exec_hint,omitempty"`
	InstalledAt       time.Time    `json:"installed_at"`
	UpdatedAt         time.Time    `json:"updated_at"`
}

// Lockfile is the persisted skills.lock structure.
type Lockfile struct {
	Version int                   `json:"version"`
	Skills  map[string]*LockEntry `json:"skills"`
}

// RevocationPattern revokes any skill whose findings match ALL listed RuleIDs.
type RevocationPattern struct {
	ID      string   `json:"id"`
	RuleIDs []string `json:"rule_ids"`
	Reason  string   `json:"reason"`
}

// RevocationList is the local revocation list checked at install, load, and read (F-11).
type RevocationList struct {
	Hashes   map[string]string   `json:"hashes,omitempty"` // sha256 -> reason
	Patterns []RevocationPattern `json:"patterns,omitempty"`
}

// AuditEvent is an append-only security/lifecycle log entry stored outside skill dirs (F-12).
type AuditEvent struct {
	Timestamp   time.Time `json:"timestamp"`
	Action      string    `json:"action"`
	Skill       string    `json:"skill"`
	ContentHash string    `json:"content_hash,omitempty"`
	Verdict     Verdict   `json:"verdict,omitempty"`
	Status      Status    `json:"status,omitempty"`
	Detail      string    `json:"detail,omitempty"`
}

// IsolateReport summarizes incident containment and recovery guidance (F-14 lite).
type IsolateReport struct {
	Skill               string       `json:"skill"`
	PreviousStatus      Status       `json:"previous_status"`
	ContentHash         string       `json:"content_hash"`
	SnapshotAvailable   bool         `json:"snapshot_available"`
	SnapshotPath        string       `json:"snapshot_path,omitempty"`
	ExposedCapabilities Capabilities `json:"exposed_capabilities,omitempty"`
	RecoverySteps       []string     `json:"recovery_steps"`
	RecentAuditEvents   []AuditEvent `json:"recent_audit_events,omitempty"`
}
