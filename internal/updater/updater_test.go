package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsUpToDate(t *testing.T) {
	tests := []struct {
		name    string
		current string
		latest  string
		want    bool
	}{
		{"equal versions", "v0.1.0", "v0.1.0", true},
		{"equal without v", "0.1.0", "v0.1.0", true},
		{"newer patch available", "v0.1.0", "v0.1.1", false},
		{"newer minor available", "v0.1.9", "v0.2.0", false},
		{"newer major available", "v0.9.9", "v1.0.0", false},
		{"current is ahead", "v0.3.0", "v0.2.5", true},
		{"dev build always updates", "dev", "v0.1.0", false},
		{"devel build always updates", "(devel)", "v0.1.0", false},
		{"prerelease older than release", "v0.2.0-rc1", "v0.2.0", false},
		{"release newer than prerelease", "v0.2.0", "v0.2.0-rc1", true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsUpToDate(tc.current, tc.latest); got != tc.want {
				t.Fatalf("IsUpToDate(%q, %q) = %v, want %v", tc.current, tc.latest, got, tc.want)
			}
		})
	}
}

func TestResolveAssetName(t *testing.T) {
	tests := []struct {
		goos    string
		goarch  string
		ver     string
		want    string
		wantBin string
		wantZip bool
		wantErr bool
	}{
		{"linux", "amd64", "v0.2.0", "nanogate_0.2.0_linux_amd64.tar.gz", "nanogate", false, false},
		{"darwin", "arm64", "0.2.0", "nanogate_0.2.0_darwin_arm64.tar.gz", "nanogate", false, false},
		{"android", "arm64", "v0.2.0", "nanogate_0.2.0_android_arm64.tar.gz", "nanogate", false, false},
		{"windows", "amd64", "v0.2.0", "nanogate_0.2.0_windows_amd64.zip", "nanogate.exe", true, false},
		{"android", "amd64", "v0.2.0", "", "", false, true},
		{"freebsd", "amd64", "v0.2.0", "", "", false, true},
	}

	for _, tc := range tests {
		t.Run(tc.goos+"_"+tc.goarch, func(t *testing.T) {
			got, bin, isZip, err := ResolveAssetName(tc.goos, tc.goarch, tc.ver)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want || bin != tc.wantBin || isZip != tc.wantZip {
				t.Fatalf("got (%q, %q, %v), want (%q, %q, %v)", got, bin, isZip, tc.want, tc.wantBin, tc.wantZip)
			}
		})
	}
}

func TestUpdate_TarGz_VerifiedAndReplaced(t *testing.T) {
	newBin := []byte("#!/bin/sh\necho nanogate-v0.2.0\n")
	archive := buildTarGz(t, "nanogate", newBin)
	sum := sha256.Sum256(archive)
	checksums := []byte(hex.EncodeToString(sum[:]) + "  nanogate_0.2.0_linux_amd64.tar.gz\n")

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/fiandev/nanogate/releases/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v0.2.0",
				HTMLURL: "https://github.com/fiandev/nanogate/releases/tag/v0.2.0",
				Assets: []Asset{
					{Name: "nanogate_0.2.0_linux_amd64.tar.gz", BrowserDownloadURL: srvURL + "/dl/archive.tar.gz"},
					{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/dl/checksums.txt"},
				},
			})
		case "/dl/archive.tar.gz":
			_, _ = w.Write(archive)
		case "/dl/checksums.txt":
			_, _ = w.Write(checksums)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	tmpDir := t.TempDir()
	exePath := filepath.Join(tmpDir, "nanogate")
	if err := os.WriteFile(exePath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	u := New()
	u.APIBaseURL = srv.URL
	u.HTTPClient = srv.Client()

	var out bytes.Buffer
	res, err := u.Update(context.Background(), Options{
		CurrentVersion: "v0.1.0",
		ExecutablePath: exePath,
		GOOS:           "linux",
		GOARCH:         "amd64",
		Out:            &out,
	})
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if !res.Updated || res.LatestVersion != "v0.2.0" {
		t.Fatalf("unexpected result: %+v", res)
	}

	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newBin) {
		t.Fatalf("binary content mismatch: got %q, want %q", got, newBin)
	}
}

func TestUpdate_ChecksumMismatchFailsWithoutReplacing(t *testing.T) {
	archive := buildTarGz(t, "nanogate", []byte("corrupted"))
	checksums := []byte(strings.Repeat("0", 64) + "  nanogate_0.2.0_linux_amd64.tar.gz\n")

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/fiandev/nanogate/releases/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v0.2.0",
				Assets: []Asset{
					{Name: "nanogate_0.2.0_linux_amd64.tar.gz", BrowserDownloadURL: srvURL + "/dl/archive.tar.gz"},
					{Name: "checksums.txt", BrowserDownloadURL: srvURL + "/dl/checksums.txt"},
				},
			})
		case "/dl/archive.tar.gz":
			_, _ = w.Write(archive)
		case "/dl/checksums.txt":
			_, _ = w.Write(checksums)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	tmpDir := t.TempDir()
	exePath := filepath.Join(tmpDir, "nanogate")
	if err := os.WriteFile(exePath, []byte("original-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	u := New()
	u.APIBaseURL = srv.URL
	u.HTTPClient = srv.Client()

	_, err := u.Update(context.Background(), Options{
		CurrentVersion: "v0.1.0",
		ExecutablePath: exePath,
		GOOS:           "linux",
		GOARCH:         "amd64",
	})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got: %v", err)
	}

	got, _ := os.ReadFile(exePath)
	if string(got) != "original-binary" {
		t.Fatalf("original binary was modified on checksum failure: %q", got)
	}
}

func TestExtractFromZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, err := zw.Create("nanogate.exe")
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("MZ-windows-binary")
	if _, err := fw.Write(want); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := extractFromZip(buf.Bytes(), "nanogate.exe")
	if err != nil {
		t.Fatalf("extractFromZip failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func buildTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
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
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
