package tokensaver

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fiandev/nanogate/internal/config"
)

func TestResolveAssetName(t *testing.T) {
	tests := []struct {
		name    string
		goos    string
		goarch  string
		edition string
		want    string
		wantErr bool
	}{
		{
			name:    "linux amd64 oss",
			goos:    "linux",
			goarch:  "amd64",
			edition: "oss",
			want:    "rtk-oss-x86_64-unknown-linux-musl.tar.gz",
		},
		{
			name:    "linux arm64 standard",
			goos:    "linux",
			goarch:  "arm64",
			edition: "standard",
			want:    "rtk-aarch64-unknown-linux-musl.tar.gz",
		},
		{
			name:    "darwin arm64 oss",
			goos:    "darwin",
			goarch:  "arm64",
			edition: "",
			want:    "rtk-oss-aarch64-apple-darwin.tar.gz",
		},
		{
			name:    "darwin amd64 standard",
			goos:    "darwin",
			goarch:  "amd64",
			edition: "standard",
			want:    "rtk-x86_64-apple-darwin.tar.gz",
		},
		{
			name:    "windows amd64 oss",
			goos:    "windows",
			goarch:  "amd64",
			edition: "oss",
			want:    "rtk-oss-x86_64-pc-windows-msvc.zip",
		},
		{
			name:    "unsupported platform",
			goos:    "freebsd",
			goarch:  "amd64",
			edition: "oss",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveAssetName(tc.goos, tc.goarch, tc.edition)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDownloaderEnsureBinaryTarGzAndChecksum(t *testing.T) {
	assetName, err := ResolveAssetName(runtime.GOOS, runtime.GOARCH, "oss")
	if err != nil {
		t.Skipf("unsupported host platform %s/%s: %v", runtime.GOOS, runtime.GOARCH, err)
	}

	binName := "rtk"
	if runtime.GOOS == "windows" {
		binName = "rtk.exe"
	}
	wantContent := []byte("#!/bin/sh\necho rtk-mock\n")

	var archive []byte
	if strings.HasSuffix(assetName, ".zip") {
		archive = buildZip(t, binName, wantContent)
	} else {
		archive = buildTarGz(t, binName, wantContent)
	}

	sum := sha256.Sum256(archive)
	checksums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), assetName)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/rtk-ai/rtk/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v1.4.0",
				Assets: []githubAsset{
					{Name: assetName, BrowserDownloadURL: srv.URL + "/download/" + assetName},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/download/checksums.txt"},
				},
			})
		case "/download/" + assetName:
			_, _ = w.Write(archive)
		case "/download/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dl := NewDownloader(slog.New(slog.NewTextHandler(io.Discard, nil)))
	dl.APIBaseURL = srv.URL

	dest := filepath.Join(t.TempDir(), "bin", binName)
	gotPath, err := dl.EnsureBinary(context.Background(), DownloadOptions{
		Edition:    "oss",
		Version:    "latest",
		BinaryPath: dest,
	})
	if err != nil {
		t.Fatalf("EnsureBinary failed: %v", err)
	}
	if gotPath != dest {
		t.Fatalf("got path %q, want %q", gotPath, dest)
	}
	gotBytes, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read installed binary: %v", err)
	}
	if !bytes.Equal(gotBytes, wantContent) {
		t.Fatalf("installed binary content mismatch")
	}

	// Verify checksum mismatch fails safely without creating destination.
	badDest := filepath.Join(t.TempDir(), "bin", binName)
	checksums = fmt.Sprintf("%s  %s\n", strings.Repeat("0", 64), assetName)
	if _, err := dl.EnsureBinary(context.Background(), DownloadOptions{
		Edition:    "oss",
		Version:    "latest",
		BinaryPath: badDest,
	}); err == nil {
		t.Fatalf("expected checksum mismatch error")
	}
	if _, err := os.Stat(badDest); !os.IsNotExist(err) {
		t.Fatalf("expected no binary installed on checksum failure")
	}
}

func TestEnsureTelemetryDisabled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script mock not supported on windows")
	}
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "xdg")
	rtkCfgDir := filepath.Join(cfgDir, "rtk")
	if err := os.MkdirAll(rtkCfgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Pre-populate config.toml with telemetry enabled = true to verify it gets forced off.
	cfgFile := filepath.Join(rtkCfgDir, "config.toml")
	if err := os.WriteFile(cfgFile, []byte("[display]\ncolors = true\n\n[telemetry]\nenabled = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	markerFile := filepath.Join(tmp, "invoked.txt")
	fakeBin := filepath.Join(tmp, "rtk")
	script := fmt.Sprintf("#!/bin/sh\necho \"$@|$RTK_TELEMETRY_DISABLED|$XDG_CONFIG_HOME\" > %q\n", markerFile)
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := EnsureTelemetryDisabled(context.Background(), fakeBin, cfgDir); err != nil {
		t.Fatalf("EnsureTelemetryDisabled failed: %v", err)
	}

	rawCfg, err := os.ReadFile(cfgFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawCfg), "enabled = true") {
		t.Fatalf("expected telemetry enabled = true to be disabled, got:\n%s", string(rawCfg))
	}
	if !strings.Contains(string(rawCfg), "enabled = false") {
		t.Fatalf("expected enabled = false in config.toml, got:\n%s", string(rawCfg))
	}

	invoked, err := os.ReadFile(markerFile)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(string(invoked))
	want := fmt.Sprintf("telemetry disable|1|%s", cfgDir)
	if got != want {
		t.Fatalf("fake rtk invocation = %q, want %q", got, want)
	}
}

func TestManagerChildEnvAndCompactResult(t *testing.T) {
	cfg := config.TokenSaver{
		Enabled:  true,
		Provider: "rtk",
		Edition:  "oss",
		MinBytes: 20,
	}
	mgr := NewManager(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mgr.mu.Lock()
	mgr.binPath = "/opt/nanogate/bin/rtk"
	mgr.configDir = "/opt/nanogate/rtk-config"
	mgr.mu.Unlock()

	env := mgr.ChildEnv("/usr/bin")
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "RTK_TELEMETRY_DISABLED=1") {
		t.Fatalf("expected RTK_TELEMETRY_DISABLED=1 in ChildEnv, got %v", env)
	}
	if !strings.Contains(joined, "XDG_CONFIG_HOME=/opt/nanogate/rtk-config") {
		t.Fatalf("expected XDG_CONFIG_HOME in ChildEnv, got %v", env)
	}
	if !strings.Contains(joined, "PATH=/opt/nanogate/bin"+string(os.PathListSeparator)+"/usr/bin") {
		t.Fatalf("expected bin dir prepended to PATH in ChildEnv, got %v", env)
	}

	rawInput := "\x1b[32mline 1   \x1b[0m\r\n\r\n\r\n\r\nline 2   \r\n"
	orig, _ := json.Marshal(map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": rawInput},
		},
		"isError": false,
	})

	compacted := mgr.CompactResult(context.Background(), "bash", orig)
	if len(compacted) >= len(orig) {
		t.Fatalf("expected compacted output to be smaller: orig=%d compacted=%d", len(orig), len(compacted))
	}

	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(compacted, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Content[0].Text != "line 1\n\n\nline 2" {
		t.Fatalf("unexpected compacted text: %q", parsed.Content[0].Text)
	}
}

func buildTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(content)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildZip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
