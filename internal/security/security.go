// Package security enforces path-based access control (allow, ask, always-ask, deny)
// for MCP tool calls and resource reads.
package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fiandev/nanogate/internal/config"
)

// Permit represents the security decision for a tool call.
type Permit string

const (
	PermitAllow     Permit = config.PermitAllow
	PermitAsk       Permit = config.PermitAsk
	PermitAlwaysAsk Permit = config.PermitAlwaysAsk
	PermitDeny      Permit = config.PermitDeny
)

// ErrDenied is returned when a tool call is blocked by security policy.
var ErrDenied = errors.New("tool call denied by security policy")

// AskRequest describes a confirmation prompt sent to the northbound client
// when a tool call matches an "ask" or "always-ask" rule.
type AskRequest struct {
	SessionID string
	Server    string
	Tool      string
	Paths     []string
	Permit    Permit
	RulePath  string
}

// Asker requests interactive user confirmation (e.g. via MCP elicitation/create).
// Returning (true, nil) approves the call; (false, nil) or any error denies it.
type Asker interface {
	Ask(ctx context.Context, req AskRequest) (bool, error)
}

type compiledRule struct {
	rawPath   string
	normPath  string
	hasGlob   bool
	regex     *regexp.Regexp
	permit    Permit
	toolGlobs []string
}

type serverPolicy struct {
	enabled       *bool
	defaultPermit Permit
	rules         []compiledRule
}

// Engine evaluates path-based security policies and tracks per-session "ask" approvals.
type Engine struct {
	mu            sync.RWMutex
	globalEnabled bool
	defaultPermit Permit
	askTimeout    time.Duration
	globalRules   []compiledRule
	servers       map[string]serverPolicy
	homeDir       string
	cwd           string

	approvalsMu sync.RWMutex
	approvals   map[string]struct{} // key: sessionID + "\x00" + server + "\x00" + path
}

// NewEngine builds a security Engine from the gateway and per-server configs.
func NewEngine(cfg *config.Config) *Engine {
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	e := &Engine{
		homeDir:   filepath.ToSlash(filepath.Clean(home)),
		cwd:       filepath.ToSlash(filepath.Clean(cwd)),
		servers:   make(map[string]serverPolicy),
		approvals: make(map[string]struct{}),
	}
	e.UpdateConfig(cfg)
	return e
}

// UpdateConfig hot-reloads the security policy from cfg.
// Existing session approvals for "ask" rules are preserved across reloads.
func (e *Engine) UpdateConfig(cfg *config.Config) {
	if e == nil || cfg == nil {
		return
	}
	gw := cfg.Gateway.Security
	dp := normalizePermit(gw.DefaultPermit, PermitAllow)
	timeout := time.Duration(gw.AskTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	globalRules := compileRules(gw.Rules, e.homeDir)
	servers := make(map[string]serverPolicy, len(cfg.MCPServers))
	for _, s := range cfg.MCPServers {
		if s.Security.Enabled == nil && s.Security.DefaultPermit == "" && len(s.Security.Rules) == 0 {
			continue
		}
		servers[s.Name] = serverPolicy{
			enabled:       s.Security.Enabled,
			defaultPermit: Permit(strings.ToLower(strings.TrimSpace(s.Security.DefaultPermit))),
			rules:         compileRules(s.Security.Rules, e.homeDir),
		}
	}

	e.mu.Lock()
	e.globalEnabled = gw.IsEnabled()
	e.defaultPermit = dp
	e.askTimeout = timeout
	e.globalRules = globalRules
	e.servers = servers
	e.mu.Unlock()
}

// Check evaluates whether a call to (server, tool) with rawParams is permitted.
// If permit is "ask" or "always-ask", it uses asker (if non-nil) to obtain
// confirmation; if asker is nil or rejects/errors, it denies the call.
func (e *Engine) Check(ctx context.Context, sessionID, server, tool string, rawParams json.RawMessage, asker Asker) error {
	if e == nil {
		return nil
	}

	e.mu.RLock()
	enabled := e.globalEnabled
	dp := e.defaultPermit
	askTimeout := e.askTimeout
	globalRules := e.globalRules
	sp, hasServer := e.servers[server]
	if hasServer {
		if sp.enabled != nil {
			enabled = *sp.enabled
		}
		if sp.defaultPermit != "" {
			dp = sp.defaultPermit
		}
	}
	e.mu.RUnlock()

	if !enabled {
		return nil
	}

	paths := e.extractAndNormalizePaths(rawParams)
	if len(paths) == 0 {
		// No file/folder/path found in arguments; only apply wildcard tool rules if any.
		permit, rulePath := matchWildcardOnly(tool, sp.rules, globalRules)
		if permit == "" {
			return nil
		}
		return e.enforcePermit(ctx, sessionID, server, tool, nil, permit, rulePath, askTimeout, asker)
	}

	// Evaluate every extracted path and take the most restrictive permit.
	var (
		worstPermit = PermitAllow
		worstRule   string
		askPaths    []string
	)
	for _, p := range paths {
		permit, rulePath := evalPath(p, tool, sp.rules, globalRules, dp)
		if permitRank(permit) > permitRank(worstPermit) {
			worstPermit = permit
			worstRule = rulePath
		}
		if permit == PermitAsk || permit == PermitAlwaysAsk || permit == PermitDeny {
			askPaths = append(askPaths, p)
		}
	}
	if len(askPaths) == 0 {
		askPaths = paths
	}

	return e.enforcePermit(ctx, sessionID, server, tool, askPaths, worstPermit, worstRule, askTimeout, asker)
}

func (e *Engine) enforcePermit(
	ctx context.Context,
	sessionID, server, tool string,
	paths []string,
	permit Permit,
	rulePath string,
	askTimeout time.Duration,
	asker Asker,
) error {
	switch permit {
	case PermitAllow, "":
		return nil
	case PermitDeny:
		return fmt.Errorf("%w: tool %q on server %q blocked for path(s) %v (rule: %s)", ErrDenied, tool, server, paths, ruleLabel(rulePath))
	case PermitAsk:
		if e.isSessionApproved(sessionID, server, paths) {
			return nil
		}
		approved, err := e.promptAsk(ctx, sessionID, server, tool, paths, permit, rulePath, askTimeout, asker)
		if err != nil || !approved {
			if err != nil {
				return fmt.Errorf("%w: confirmation failed for tool %q on %v: %v", ErrDenied, tool, paths, err)
			}
			return fmt.Errorf("%w: user declined tool %q on %v", ErrDenied, tool, paths)
		}
		e.recordSessionApproval(sessionID, server, paths)
		return nil
	case PermitAlwaysAsk:
		approved, err := e.promptAsk(ctx, sessionID, server, tool, paths, permit, rulePath, askTimeout, asker)
		if err != nil || !approved {
			if err != nil {
				return fmt.Errorf("%w: confirmation failed for tool %q on %v: %v", ErrDenied, tool, paths, err)
			}
			return fmt.Errorf("%w: user declined tool %q on %v", ErrDenied, tool, paths)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown permit %q", ErrDenied, permit)
	}
}

func (e *Engine) promptAsk(
	ctx context.Context,
	sessionID, server, tool string,
	paths []string,
	permit Permit,
	rulePath string,
	askTimeout time.Duration,
	asker Asker,
) (bool, error) {
	if asker == nil {
		return false, errors.New("elicitation not supported by client")
	}
	askCtx := ctx
	if askTimeout > 0 {
		var cancel context.CancelFunc
		askCtx, cancel = context.WithTimeout(ctx, askTimeout)
		defer cancel()
	}
	return asker.Ask(askCtx, AskRequest{
		SessionID: sessionID,
		Server:    server,
		Tool:      tool,
		Paths:     paths,
		Permit:    permit,
		RulePath:  rulePath,
	})
}

func (e *Engine) isSessionApproved(sessionID, server string, paths []string) bool {
	if len(paths) == 0 {
		return e.hasApprovalKey(approvalKey(sessionID, server, "*"))
	}
	for _, p := range paths {
		if !e.hasApprovalKey(approvalKey(sessionID, server, p)) {
			return false
		}
	}
	return true
}

func (e *Engine) hasApprovalKey(k string) bool {
	e.approvalsMu.RLock()
	_, ok := e.approvals[k]
	e.approvalsMu.RUnlock()
	return ok
}

func (e *Engine) recordSessionApproval(sessionID, server string, paths []string) {
	e.approvalsMu.Lock()
	defer e.approvalsMu.Unlock()
	if len(paths) == 0 {
		e.approvals[approvalKey(sessionID, server, "*")] = struct{}{}
		return
	}
	for _, p := range paths {
		e.approvals[approvalKey(sessionID, server, p)] = struct{}{}
	}
}

// ClearSession removes cached "ask" approvals for sessionID.
func (e *Engine) ClearSession(sessionID string) {
	if e == nil {
		return
	}
	prefix := sessionID + "\x00"
	e.approvalsMu.Lock()
	for k := range e.approvals {
		if strings.HasPrefix(k, prefix) {
			delete(e.approvals, k)
		}
	}
	e.approvalsMu.Unlock()
}

func approvalKey(sessionID, server, p string) string {
	return sessionID + "\x00" + server + "\x00" + p
}

func ruleLabel(r string) string {
	if r == "" {
		return "default_permit"
	}
	return r
}

func normalizePermit(p string, fallback Permit) Permit {
	switch Permit(strings.ToLower(strings.TrimSpace(p))) {
	case PermitAllow:
		return PermitAllow
	case PermitAsk:
		return PermitAsk
	case PermitAlwaysAsk:
		return PermitAlwaysAsk
	case PermitDeny:
		return PermitDeny
	default:
		return fallback
	}
}

func permitRank(p Permit) int {
	switch p {
	case PermitAllow, "":
		return 0
	case PermitAsk:
		return 1
	case PermitAlwaysAsk:
		return 2
	case PermitDeny:
		return 3
	default:
		return 3
	}
}

func evalPath(target, tool string, serverRules, globalRules []compiledRule, defaultPermit Permit) (Permit, string) {
	for _, r := range serverRules {
		if r.matchesTool(tool) && r.matchesPath(target) {
			return r.permit, r.rawPath
		}
	}
	for _, r := range globalRules {
		if r.matchesTool(tool) && r.matchesPath(target) {
			return r.permit, r.rawPath
		}
	}
	return defaultPermit, ""
}

func matchWildcardOnly(tool string, serverRules, globalRules []compiledRule) (Permit, string) {
	for _, r := range serverRules {
		if (r.rawPath == "*" || r.rawPath == "**") && r.matchesTool(tool) {
			return r.permit, r.rawPath
		}
	}
	for _, r := range globalRules {
		if (r.rawPath == "*" || r.rawPath == "**") && r.matchesTool(tool) {
			return r.permit, r.rawPath
		}
	}
	return "", ""
}

func compileRules(rules []config.SecurityRule, homeDir string) []compiledRule {
	out := make([]compiledRule, 0, len(rules))
	for _, r := range rules {
		norm := normalizeRulePattern(r.Path, homeDir)
		hasGlob := strings.ContainsAny(norm, "*?[")
		var re *regexp.Regexp
		if hasGlob {
			re = globToRegex(norm)
		}
		out = append(out, compiledRule{
			rawPath:   r.Path,
			normPath:  norm,
			hasGlob:   hasGlob,
			regex:     re,
			permit:    normalizePermit(r.Permit, PermitDeny),
			toolGlobs: r.Tools,
		})
	}
	return out
}

func (r compiledRule) matchesTool(tool string) bool {
	if len(r.toolGlobs) == 0 {
		return true
	}
	for _, g := range r.toolGlobs {
		if ok, err := path.Match(g, tool); err == nil && ok {
			return true
		}
		if g == tool {
			return true
		}
	}
	return false
}

func (r compiledRule) matchesPath(target string) bool {
	if r.hasGlob {
		return r.regex != nil && r.regex.MatchString(target)
	}
	cleanRule := strings.TrimSuffix(r.normPath, "/")
	if target == cleanRule {
		return true
	}
	return strings.HasPrefix(target, cleanRule+"/")
}

func normalizeRulePattern(p, homeDir string) string {
	p = strings.TrimSpace(p)
	p = expandHome(p, homeDir)
	p = filepath.ToSlash(p)
	// Preserve trailing slash for directory prefix intent if it's not root "/"
	trailingSlash := len(p) > 1 && strings.HasSuffix(p, "/")
	p = path.Clean(p)
	if trailingSlash && !strings.HasSuffix(p, "/**") {
		p = p + "/**"
	}
	return p
}

func expandHome(p, homeDir string) string {
	if homeDir == "" {
		return p
	}
	if p == "~" {
		return homeDir
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return homeDir + "/" + p[2:]
	}
	return p
}

// globToRegex converts a slash-separated glob supporting **, *, ?, and [...] into a regexp.
func globToRegex(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	i := 0
	for i < len(pattern) {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				// "**/" matches zero or more directories; "**" matches anything
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 3
					continue
				}
				b.WriteString(".*")
				i += 2
				continue
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
		i++
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	return re
}

// extractAndNormalizePaths inspects MCP params JSON (tools/call arguments or resources/read uri)
// and returns deduplicated, normalized filesystem paths.
func (e *Engine) extractAndNormalizePaths(rawParams json.RawMessage) []string {
	if len(rawParams) == 0 {
		return nil
	}
	var root map[string]any
	if err := json.Unmarshal(rawParams, &root); err != nil {
		return nil
	}

	var candidates []string
	if uri, ok := root["uri"].(string); ok && uri != "" {
		candidates = append(candidates, uri)
	}
	if args, ok := root["arguments"]; ok {
		collectPaths("", args, &candidates)
	}

	if len(candidates) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		norm := e.normalizeTargetPath(c)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func (e *Engine) normalizeTargetPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// Ignore web/network URLs
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "ws://") || strings.HasPrefix(lower, "wss://") {
		return ""
	}
	if strings.HasPrefix(lower, "file://") {
		if u, err := url.Parse(raw); err == nil && u.Path != "" {
			raw = u.Path
		} else {
			raw = strings.TrimPrefix(raw, "file://")
		}
	}

	raw = expandHome(raw, e.homeDir)
	p := filepath.FromSlash(raw)
	if !filepath.IsAbs(p) && e.cwd != "" {
		p = filepath.Join(filepath.FromSlash(e.cwd), p)
	}
	p = filepath.Clean(p)
	p = resolveExistingSymlinks(p)
	return filepath.ToSlash(p)
}

// resolveExistingSymlinks resolves symlinks on the longest existing prefix of p
// so non-existent target files (e.g. write_file) still resolve parent symlinks.
func resolveExistingSymlinks(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	var suffix []string
	cur := p
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved
		}
	}
	return p
}

func collectPaths(key string, val any, out *[]string) {
	switch v := val.(type) {
	case map[string]any:
		for k, child := range v {
			collectPaths(k, child, out)
		}
	case []any:
		for _, item := range v {
			collectPaths(key, item, out)
		}
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return
		}
		if isPathKey(key) {
			*out = append(*out, s)
			return
		}
		// Scan embedded path tokens (e.g. inside shell commands)
		for _, tok := range strings.Fields(s) {
			tok = strings.Trim(tok, "\"'`,;")
			if looksLikePath(tok) {
				*out = append(*out, tok)
			}
		}
	}
}

func isPathKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	switch k {
	case "path", "paths", "file", "files", "filepath", "file_path",
		"dir", "dirs", "directory", "directories", "folder", "folders",
		"target", "targets", "source", "src", "dest", "destination",
		"root", "cwd", "uri", "workdir":
		return true
	}
	return strings.HasSuffix(k, "_path") ||
		strings.HasSuffix(k, "_file") ||
		strings.HasSuffix(k, "_dir") ||
		strings.HasSuffix(k, "_folder")
}

func looksLikePath(s string) bool {
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "ws://") || strings.HasPrefix(lower, "wss://") {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~/") || s == "~" ||
		strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") ||
		strings.HasPrefix(lower, "file://") {
		return true
	}
	return false
}
