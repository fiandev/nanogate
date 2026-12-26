// Package updater checks GitHub Releases for new NanoGate versions and
// performs verified, atomic self-updates of the running binary.
package updater

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultAPIBaseURL is the GitHub REST API base URL.
	DefaultAPIBaseURL = "https://api.github.com"
	// DefaultRepo is the upstream NanoGate repository on GitHub.
	DefaultRepo = "fiandev/nanogate"

	maxAPIBytes      = 4 << 20   // 4 MiB for release metadata JSON
	maxChecksumBytes = 1 << 20   // 1 MiB for checksums.txt
	maxArchiveBytes  = 150 << 20 // 150 MiB safety cap for release archives
	maxBinaryBytes   = 150 << 20 // 150 MiB safety cap for extracted binary
)

// Release represents the subset of GitHub Releases API fields used by the updater.
type Release struct {
	TagName     string  `json:"tag_name"`
	Name        string  `json:"name"`
	HTMLURL     string  `json:"html_url"`
	PublishedAt string  `json:"published_at"`
	Prerelease  bool    `json:"prerelease"`
	Assets      []Asset `json:"assets"`
}

// Asset represents a downloadable file attached to a GitHub release.
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

// Options configures an update check or installation run.
type Options struct {
	CurrentVersion string
	TargetVersion  string // empty or "latest" for latest release, or e.g. "0.2.0" / "v0.2.0"
	CheckOnly      bool
	Force          bool
	ExecutablePath string // defaults to os.Executable()
	GOOS           string // defaults to runtime.GOOS (with Termux/Android detection)
	GOARCH         string // defaults to runtime.GOARCH
	Out            io.Writer
}

// Result summarizes the outcome of an update check or installation.
type Result struct {
	CurrentVersion string
	LatestVersion  string
	ReleaseURL     string
	AssetName      string
	ExecutablePath string
	UpToDate       bool
	Updated        bool
}

// Updater checks and installs NanoGate updates from GitHub Releases.
type Updater struct {
	HTTPClient *http.Client
	APIBaseURL string
	Repo       string
	UserAgent  string
}

// New creates an Updater with sensible defaults.
func New() *Updater {
	return &Updater{
		HTTPClient: &http.Client{Timeout: 60 * time.Second},
		APIBaseURL: DefaultAPIBaseURL,
		Repo:       DefaultRepo,
		UserAgent:  "nanogate-updater",
	}
}

// Check queries GitHub Releases for the target (or latest) release without
// modifying the local binary.
func (u *Updater) Check(ctx context.Context, currentVersion, targetVersion string) (*Release, bool, error) {
	rel, err := u.FetchRelease(ctx, targetVersion)
	if err != nil {
		return nil, false, err
	}
	upToDate := IsUpToDate(currentVersion, rel.TagName)
	return rel, upToDate, nil
}

// Update checks for a release and, unless CheckOnly is true or already up to date
// (without Force), downloads, verifies SHA-256 checksums, extracts, and
// atomically replaces the running NanoGate binary.
func (u *Updater) Update(ctx context.Context, opts Options) (*Result, error) {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}

	goos, goarch := DetectPlatform(opts.GOOS, opts.GOARCH)
	assetName, binName, isZip, err := ResolveAssetName(goos, goarch, opts.TargetVersion)
	if err != nil {
		return nil, err
	}

	rel, err := u.FetchRelease(ctx, opts.TargetVersion)
	if err != nil {
		return nil, err
	}

	// Recompute asset name with the resolved release tag so "latest" gets the
	// exact version number used in GoReleaser's archive filename.
	assetName, binName, isZip, err = ResolveAssetName(goos, goarch, rel.TagName)
	if err != nil {
		return nil, err
	}

	upToDate := IsUpToDate(opts.CurrentVersion, rel.TagName)
	res := &Result{
		CurrentVersion: opts.CurrentVersion,
		LatestVersion:  rel.TagName,
		ReleaseURL:     rel.HTMLURL,
		AssetName:      assetName,
		UpToDate:       upToDate,
	}

	if opts.CheckOnly {
		return res, nil
	}

	if upToDate && !opts.Force {
		return res, nil
	}

	exePath := opts.ExecutablePath
	if exePath == "" {
		exePath, err = os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolve executable path: %w", err)
		}
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	res.ExecutablePath = exePath

	var assetURL, checksumURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case assetName:
			assetURL = a.BrowserDownloadURL
		case "checksums.txt":
			checksumURL = a.BrowserDownloadURL
		}
	}
	if assetURL == "" {
		if goos == "android" {
			return nil, fmt.Errorf("release %s does not include Android asset %q (see %s)", rel.TagName, assetName, rel.HTMLURL)
		}
		return nil, fmt.Errorf("release %s does not contain asset %q (see %s)", rel.TagName, assetName, rel.HTMLURL)
	}

	fmt.Fprintf(out, "Downloading %s (%s/%s)...\n", rel.TagName, goos, goarch)
	archiveData, err := u.downloadBytes(ctx, assetURL, maxArchiveBytes)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", assetName, err)
	}

	if checksumURL != "" {
		fmt.Fprintln(out, "Verifying SHA-256 checksum...")
		checksumData, err := u.downloadBytes(ctx, checksumURL, maxChecksumBytes)
		if err != nil {
			return nil, fmt.Errorf("download checksums.txt: %w", err)
		}
		if err := VerifyChecksum(archiveData, assetName, checksumData); err != nil {
			return nil, err
		}
		fmt.Fprintln(out, "Checksum verified.")
	} else {
		fmt.Fprintln(out, "Warning: checksums.txt not found in release; skipping verification.")
	}

	var binData []byte
	if isZip {
		binData, err = extractFromZip(archiveData, binName)
	} else {
		binData, err = extractFromTarGz(archiveData, binName)
	}
	if err != nil {
		return nil, fmt.Errorf("extract %s from %s: %w", binName, assetName, err)
	}

	fmt.Fprintf(out, "Installing to %s...\n", exePath)
	if err := replaceBinary(exePath, binData, goos); err != nil {
		return nil, err
	}

	res.Updated = true
	return res, nil
}

// FetchRelease fetches release metadata from the GitHub Releases API.
func (u *Updater) FetchRelease(ctx context.Context, version string) (*Release, error) {
	base := strings.TrimRight(u.APIBaseURL, "/")
	if base == "" {
		base = DefaultAPIBaseURL
	}
	repo := strings.Trim(u.Repo, "/")
	if repo == "" {
		repo = DefaultRepo
	}

	ver := strings.TrimSpace(version)
	var apiURL string
	if ver == "" || strings.EqualFold(ver, "latest") {
		apiURL = fmt.Sprintf("%s/repos/%s/releases/latest", base, repo)
	} else {
		tag := "v" + strings.TrimPrefix(ver, "v")
		apiURL = fmt.Sprintf("%s/repos/%s/releases/tags/%s", base, repo, tag)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build release request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if u.UserAgent != "" {
		req.Header.Set("User-Agent", u.UserAgent)
	}

	client := u.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request GitHub release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("no release found at %s (HTTP 404)", apiURL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("GitHub API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var rel Release
	dec := json.NewDecoder(io.LimitReader(resp.Body, maxAPIBytes))
	if err := dec.Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode GitHub release JSON: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, errors.New("GitHub release response missing tag_name")
	}
	return &rel, nil
}

func (u *Updater) downloadBytes(ctx context.Context, url string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if u.UserAgent != "" {
		req.Header.Set("User-Agent", u.UserAgent)
	}

	client := u.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download exceeded safety limit of %d bytes", maxBytes)
	}
	return data, nil
}

// DetectPlatform normalizes GOOS and GOARCH, including Termux/Android detection
// when a Linux binary is executed inside Termux.
func DetectPlatform(goos, goarch string) (string, string) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if goos == "linux" {
		if strings.Contains(os.Getenv("PREFIX"), "com.termux") || os.Getenv("TERMUX_VERSION") != "" {
			goos = "android"
		}
	}
	return goos, goarch
}

// ResolveAssetName returns the GoReleaser archive filename, inner binary name,
// and whether the archive is a zip file.
func ResolveAssetName(goos, goarch, versionTag string) (assetName, binName string, isZip bool, err error) {
	switch goos {
	case "linux", "darwin", "android", "windows":
	default:
		return "", "", false, fmt.Errorf("unsupported OS: %s", goos)
	}

	switch goarch {
	case "amd64", "arm64":
	default:
		return "", "", false, fmt.Errorf("unsupported architecture: %s", goarch)
	}

	if goos == "android" && goarch != "arm64" {
		return "", "", false, fmt.Errorf("unsupported Android architecture: %s (only arm64 is published)", goarch)
	}

	ver := strings.TrimPrefix(strings.TrimSpace(versionTag), "v")
	if ver == "" {
		ver = "latest"
	}

	if goos == "windows" {
		return fmt.Sprintf("nanogate_%s_%s_%s.zip", ver, goos, goarch), "nanogate.exe", true, nil
	}
	return fmt.Sprintf("nanogate_%s_%s_%s.tar.gz", ver, goos, goarch), "nanogate", false, nil
}

// VerifyChecksum checks that the SHA-256 digest of archiveData matches the
// entry for assetName inside checksums.txt.
func VerifyChecksum(archiveData []byte, assetName string, checksums []byte) error {
	expected := ""
	sc := bufio.NewScanner(bytes.NewReader(checksums))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 {
			name := strings.TrimPrefix(fields[1], "*")
			if name == assetName {
				expected = strings.ToLower(fields[0])
				break
			}
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("parse checksums.txt: %w", err)
	}
	if expected == "" {
		return fmt.Errorf("no checksum entry for %q in checksums.txt", assetName)
	}

	sum := sha256.Sum256(archiveData)
	actual := hex.EncodeToString(sum[:])
	if actual != expected {
		return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", assetName, expected, actual)
	}
	return nil
}

func extractFromTarGz(data []byte, targetName string) ([]byte, error) {
	gzr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(hdr.Name) == targetName {
			out, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
			if err != nil {
				return nil, err
			}
			if int64(len(out)) > maxBinaryBytes {
				return nil, fmt.Errorf("binary %s exceeds size limit", targetName)
			}
			return out, nil
		}
	}
	return nil, fmt.Errorf("binary %q not found in tar.gz archive", targetName)
}

func extractFromZip(data []byte, targetName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if filepath.Base(f.Name) == targetName {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			out, readErr := io.ReadAll(io.LimitReader(rc, maxBinaryBytes+1))
			_ = rc.Close()
			if readErr != nil {
				return nil, readErr
			}
			if int64(len(out)) > maxBinaryBytes {
				return nil, fmt.Errorf("binary %s exceeds size limit", targetName)
			}
			return out, nil
		}
	}
	return nil, fmt.Errorf("binary %q not found in zip archive", targetName)
}

func replaceBinary(exePath string, binData []byte, goos string) error {
	dir := filepath.Dir(exePath)
	mode := os.FileMode(0o755)
	if st, err := os.Stat(exePath); err == nil {
		mode = st.Mode().Perm()
		if mode == 0 {
			mode = 0o755
		}
	}

	tmp, err := os.CreateTemp(dir, ".nanogate-update-*")
	if err != nil {
		if os.IsPermission(err) {
			return fmt.Errorf("permission denied writing to %s (try running with sudo or moving nanogate to ~/.local/bin): %w", dir, err)
		}
		return fmt.Errorf("create temp binary in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(binData); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp binary: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp binary: %w", err)
	}

	if goos == "windows" {
		backup := exePath + ".old"
		_ = os.Remove(backup)
		if err := os.Rename(exePath, backup); err != nil {
			return fmt.Errorf("move current executable aside: %w", err)
		}
		if err := os.Rename(tmpPath, exePath); err != nil {
			_ = os.Rename(backup, exePath)
			return fmt.Errorf("install new executable: %w", err)
		}
		cleanup = false
		_ = os.Remove(backup)
		return nil
	}

	if err := os.Rename(tmpPath, exePath); err != nil {
		return fmt.Errorf("replace executable %s: %w", exePath, err)
	}
	cleanup = false
	return nil
}

// IsUpToDate reports whether currentVersion is at or newer than latestTag.
// Dev or dirty builds (e.g. "dev", "(devel)") always return false.
func IsUpToDate(currentVersion, latestTag string) bool {
	curMaj, curMin, curPat, curPre, okCur := parseSemver(currentVersion)
	latMaj, latMin, latPat, latPre, okLat := parseSemver(latestTag)
	if !okCur || !okLat {
		return false
	}
	if curMaj != latMaj {
		return curMaj > latMaj
	}
	if curMin != latMin {
		return curMin > latMin
	}
	if curPat != latPat {
		return curPat > latPat
	}
	// Equal core versions: release > prerelease.
	if curPre == "" && latPre != "" {
		return true
	}
	if curPre != "" && latPre == "" {
		return false
	}
	return curPre >= latPre
}

func parseSemver(v string) (major, minor, patch int, pre string, ok bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if v == "" || v == "dev" || v == "(devel)" {
		return 0, 0, 0, "", false
	}
	// Strip build metadata (+...)
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		v = v[:idx]
	}
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		pre = v[idx+1:]
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return 0, 0, 0, "", false
	}
	var err error
	if major, err = strconv.Atoi(parts[0]); err != nil {
		return 0, 0, 0, "", false
	}
	if minor, err = strconv.Atoi(parts[1]); err != nil {
		return 0, 0, 0, "", false
	}
	if patch, err = strconv.Atoi(parts[2]); err != nil {
		return 0, 0, 0, "", false
	}
	return major, minor, patch, pre, true
}
