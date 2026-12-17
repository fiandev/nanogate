// Package tokensaver manages token-saving response compaction and external
// CLI tools such as rtk (Rust Token Killer) with opt-in telemetry disabled.
package tokensaver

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
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	defaultAPIBaseURL = "https://api.github.com"
	defaultRepo       = "rtk-ai/rtk"
	maxArchiveBytes   = 100 << 20 // 100 MiB safety cap
	maxBinaryBytes    = 100 << 20 // 100 MiB safety cap
)

// DownloadOptions configures how the rtk release binary is resolved and installed.
type DownloadOptions struct {
	Edition    string // "oss" (default) | "standard"
	Version    string // "latest" (default) or tag e.g. "v1.4.0"
	BinaryPath string // destination file path
	GOOS       string // defaults to runtime.GOOS
	GOARCH     string // defaults to runtime.GOARCH
}

// Downloader fetches and verifies rtk release binaries from GitHub Releases.
type Downloader struct {
	HTTPClient *http.Client
	APIBaseURL string
	Repo       string
	Logger     *slog.Logger
}

// NewDownloader creates a Downloader with sensible defaults.
func NewDownloader(logger *slog.Logger) *Downloader {
	if logger == nil {
		logger = slog.Default()
	}
	return &Downloader{
		HTTPClient: &http.Client{Timeout: 60 * time.Second},
		APIBaseURL: defaultAPIBaseURL,
		Repo:       defaultRepo,
		Logger:     logger,
	}
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// ResolveAssetName returns the GitHub release asset filename for the given OS,
// architecture, and rtk edition ("oss" or "standard").
func ResolveAssetName(goos, goarch, edition string) (string, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	prefix := "rtk-oss"
	if strings.EqualFold(strings.TrimSpace(edition), "standard") {
		prefix = "rtk"
	}

	switch goos {
	case "linux":
		switch goarch {
		case "amd64":
			return prefix + "-x86_64-unknown-linux-musl.tar.gz", nil
		case "arm64":
			return prefix + "-aarch64-unknown-linux-musl.tar.gz", nil
		}
	case "darwin":
		switch goarch {
		case "amd64":
			return prefix + "-x86_64-apple-darwin.tar.gz", nil
		case "arm64":
			return prefix + "-aarch64-apple-darwin.tar.gz", nil
		}
	case "windows":
		if goarch == "amd64" {
			return prefix + "-x86_64-pc-windows-msvc.zip", nil
		}
	}
	return "", fmt.Errorf("unsupported platform for rtk: %s/%s", goos, goarch)
}

// EnsureBinary checks whether opts.BinaryPath already exists and is executable;
// if not, it downloads, verifies (when checksums.txt is present), and extracts
// the matching rtk release binary.
func (d *Downloader) EnsureBinary(ctx context.Context, opts DownloadOptions) (string, error) {
	if opts.BinaryPath == "" {
		return "", errors.New("binary path must not be empty")
	}
	if info, err := os.Stat(opts.BinaryPath); err == nil && !info.IsDir() && info.Size() > 0 {
		return opts.BinaryPath, nil
	}

	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	assetName, err := ResolveAssetName(goos, opts.GOARCH, opts.Edition)
	if err != nil {
		return "", err
	}

	rel, err := d.fetchRelease(ctx, opts.Version)
	if err != nil {
		return "", err
	}

	var targetURL, checksumURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case assetName:
			targetURL = a.BrowserDownloadURL
		case "checksums.txt":
			checksumURL = a.BrowserDownloadURL
		}
	}
	if targetURL == "" {
		return "", fmt.Errorf("release %s does not contain asset %q", rel.TagName, assetName)
	}

	d.Logger.Info("downloading rtk release binary", "version", rel.TagName, "asset", assetName, "dest", opts.BinaryPath)

	archiveBytes, err := d.downloadBytes(ctx, targetURL, maxArchiveBytes)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", assetName, err)
	}

	if checksumURL != "" {
		checksumData, err := d.downloadBytes(ctx, checksumURL, 1<<20)
		if err != nil {
			return "", fmt.Errorf("download checksums.txt: %w", err)
		}
		if err := verifyChecksum(assetName, archiveBytes, checksumData); err != nil {
			return "", err
		}
	}

	binName := "rtk"
	if goos == "windows" {
		binName = "rtk.exe"
	}

	var binBytes []byte
	if strings.HasSuffix(assetName, ".zip") {
		binBytes, err = extractFromZip(archiveBytes, binName)
	} else {
		binBytes, err = extractFromTarGz(archiveBytes, binName)
	}
	if err != nil {
		return "", fmt.Errorf("extract %s from %s: %w", binName, assetName, err)
	}

	if err := writeExecutableAtomic(opts.BinaryPath, binBytes); err != nil {
		return "", err
	}

	d.Logger.Info("installed rtk binary", "version", rel.TagName, "path", opts.BinaryPath)
	return opts.BinaryPath, nil
}

func (d *Downloader) fetchRelease(ctx context.Context, version string) (*githubRelease, error) {
	base := strings.TrimRight(d.APIBaseURL, "/")
	if base == "" {
		base = defaultAPIBaseURL
	}
	repo := d.Repo
	if repo == "" {
		repo = defaultRepo
	}

	v := strings.TrimSpace(version)
	var url string
	if v == "" || strings.EqualFold(v, "latest") {
		url = fmt.Sprintf("%s/repos/%s/releases/latest", base, repo)
	} else {
		url = fmt.Sprintf("%s/repos/%s/releases/tags/%s", base, repo, v)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build release request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "nanogate")

	client := d.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch release metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("github release API %s returned %d: %s", url, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode release metadata: %w", err)
	}
	return &rel, nil
}

func (d *Downloader) downloadBytes(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "nanogate")

	client := d.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("download exceeded %d byte limit", limit)
	}
	return data, nil
}

func verifyChecksum(assetName string, data, checksumTxt []byte) error {
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])

	scanner := bufio.NewScanner(bytes.NewReader(checksumTxt))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		file := strings.TrimPrefix(fields[1], "*")
		if file == assetName || filepath.Base(file) == assetName {
			want := strings.ToLower(fields[0])
			if got != want {
				return fmt.Errorf("checksum mismatch for %s: got %s, want %s", assetName, got, want)
			}
			return nil
		}
	}
	return fmt.Errorf("checksums.txt missing entry for %s", assetName)
}

func extractFromTarGz(archive []byte, targetName string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(hdr.Name) == targetName {
			data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
			if err != nil {
				return nil, err
			}
			if int64(len(data)) > maxBinaryBytes {
				return nil, fmt.Errorf("binary %s exceeds %d byte limit", targetName, maxBinaryBytes)
			}
			return data, nil
		}
	}
	return nil, fmt.Errorf("binary %q not found in tar.gz archive", targetName)
}

func extractFromZip(archive []byte, targetName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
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
			defer rc.Close()
			data, err := io.ReadAll(io.LimitReader(rc, maxBinaryBytes+1))
			if err != nil {
				return nil, err
			}
			if int64(len(data)) > maxBinaryBytes {
				return nil, fmt.Errorf("binary %s exceeds %d byte limit", targetName, maxBinaryBytes)
			}
			return data, nil
		}
	}
	return nil, fmt.Errorf("binary %q not found in zip archive", targetName)
}

func writeExecutableAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create bin dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".rtk-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp binary: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp binary: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp binary: %w", err)
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return fmt.Errorf("install binary %s: %w", dest, err)
	}
	cleanup = false
	return nil
}
