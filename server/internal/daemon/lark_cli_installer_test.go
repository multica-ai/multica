package daemon

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func buildTestTarGz(t *testing.T, entries map[string][]byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range entries {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func buildTestZip(t *testing.T, entries map[string][]byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestLarkCLIInstaller_FallbackMirrorAndSingleflight(t *testing.T) {
	archiveBytes, archiveSHA := buildTestTarGz(t, map[string][]byte{
		"lark-cli": []byte("#!/bin/sh\necho lark-cli 1.0.101\n"),
	})

	var mirrorHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream timeout", http.StatusBadGateway)
	}))
	defer primary.Close()

	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorHits.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(archiveBytes)
	}))
	defer mirror.Close()

	cacheDir := t.TempDir()
	ins := &larkCLIInstaller{
		goos:   "linux",
		goarch: "amd64",
		manifest: larkCLIManifest{
			Version:       "1.0.101",
			MinVersion:    "1.0.0",
			NPMMirrorBase: mirror.URL,
			Artifacts: map[string]larkCLIManifestArtifact{
				"linux/amd64": {
					Archive: "lark-cli-1.0.101-linux-amd64.tar.gz",
					SHA256:  archiveSHA,
				},
			},
		},
		cacheDir:    func() (string, error) { return cacheDir, nil },
		httpClient:  mirror.Client(),
		probeBinary: func(context.Context, string) (string, error) { return "v1.0.101", nil },
		lookPath:    func(string) (string, error) { return "", errors.New("not found") },
		getenv: func(k string) string {
			if k == larkCLIDownloadBaseURLEnv {
				return primary.URL
			}
			return ""
		},
		now: time.Now,
	}

	var mu sync.Mutex
	var statuses []string
	var wg sync.WaitGroup
	errs := make([]error, 4)
	paths := make([]string, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := ins.Ensure(context.Background(), func(st protocol.CLIToolStatus) {
				mu.Lock()
				statuses = append(statuses, st.Status+":"+st.Step)
				mu.Unlock()
			}, nil)
			errs[idx] = err
			paths[idx] = res.Path
		}(i)
	}
	wg.Wait()

	wantPath := filepath.Join(cacheDir, "lark-cli")
	for i := 0; i < 4; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d failed: %v", i, errs[i])
		}
		if paths[i] != wantPath {
			t.Fatalf("caller %d path = %q, want %q", i, paths[i], wantPath)
		}
	}
	if got := mirrorHits.Load(); got != 1 {
		t.Fatalf("expected singleflight dedup (1 mirror download), got %d", got)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("installed binary missing: %v", err)
	}
	joined := strings.Join(statuses, ",")
	if !strings.Contains(joined, "downloading:npmmirror") || !strings.Contains(joined, "verifying:sha256") || !strings.Contains(joined, "ready:npmmirror") {
		t.Fatalf("unexpected progress sequence: %s", joined)
	}
}

func TestLarkCLIInstaller_RejectsChecksumMismatch(t *testing.T) {
	badBytes, _ := buildTestTarGz(t, map[string][]byte{
		"lark-cli": []byte("tampered"),
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(badBytes)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	ins := &larkCLIInstaller{
		goos:   "linux",
		goarch: "amd64",
		manifest: larkCLIManifest{
			Version:       "1.0.101",
			MinVersion:    "1.0.0",
			NPMMirrorBase: srv.URL,
			Artifacts: map[string]larkCLIManifestArtifact{
				"linux/amd64": {
					Archive: "lark-cli-1.0.101-linux-amd64.tar.gz",
					SHA256:  strings.Repeat("a", 64),
				},
			},
		},
		cacheDir:    func() (string, error) { return cacheDir, nil },
		httpClient:  srv.Client(),
		probeBinary: func(context.Context, string) (string, error) { return "v1.0.101", nil },
		lookPath:    func(string) (string, error) { return "", errors.New("not found") },
		getenv:      func(string) string { return "" },
		now:         time.Now,
	}

	_, err := ins.Ensure(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch error, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(cacheDir, "lark-cli")); !os.IsNotExist(statErr) {
		t.Fatalf("checksum mismatch must not leave installed binary behind")
	}
}

func TestLarkCLIInstaller_SkipsOutdatedHostAndReusesCompatibleHost(t *testing.T) {
	hostBin := filepath.Join(t.TempDir(), "lark-cli")
	if err := os.WriteFile(hostBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Outdated host binary (0.9.5 < 1.0.0) must be skipped.
	outdatedIns := &larkCLIInstaller{
		goos:        "darwin",
		goarch:      "arm64",
		manifest:    larkCLIManifest{Version: "1.0.101", MinVersion: "1.0.0"},
		cacheDir:    func() (string, error) { return t.TempDir(), nil },
		probeBinary: func(context.Context, string) (string, error) { return "v0.9.5", nil },
		lookPath:    func(string) (string, error) { return hostBin, nil },
		getenv:      func(string) string { return "" },
		now:         time.Now,
	}
	if _, ok := outdatedIns.ResolveExisting(context.Background()); ok {
		t.Fatal("expected outdated host lark-cli (< min_version) to be skipped")
	}

	// Compatible official host binary (1.0.101 >= 1.0.0) is reused directly.
	okIns := &larkCLIInstaller{
		goos:        "darwin",
		goarch:      "arm64",
		manifest:    larkCLIManifest{Version: "1.0.101", MinVersion: "1.0.0"},
		cacheDir:    func() (string, error) { return t.TempDir(), nil },
		probeBinary: func(context.Context, string) (string, error) { return "v1.0.101", nil },
		lookPath:    func(string) (string, error) { return hostBin, nil },
		getenv:      func(string) string { return "" },
		now:         time.Now,
	}
	res, ok := okIns.ResolveExisting(context.Background())
	if !ok || res.Path != hostBin || res.Source != protocol.CLIToolSourceHostPath {
		t.Fatalf("expected host binary reuse, got ok=%v res=%+v", ok, res)
	}
}

func TestExtractLarkCLIBinary_ZipAndTraversalGuard(t *testing.T) {
	zipData, _ := buildTestZip(t, map[string][]byte{
		"../lark-cli.exe":     []byte("evil"),
		"bin/lark-cli.exe":    []byte("MZ-valid"),
		"nested/../readme.md": []byte("skip"),
	})
	got, err := extractLarkCLIBinary("lark-cli-1.0.101-windows-amd64.zip", zipData, "lark-cli.exe")
	if err != nil {
		t.Fatalf("extract zip failed: %v", err)
	}
	if string(got) != "MZ-valid" {
		t.Fatalf("extracted = %q, want %q", got, "MZ-valid")
	}
}

func TestEmbeddedLarkCLIManifestIsComplete(t *testing.T) {
	m, err := loadLarkCLIManifest()
	if err != nil {
		t.Fatalf("loadLarkCLIManifest failed: %v", err)
	}
	for _, plat := range []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64"} {
		art, ok := m.Artifacts[plat]
		if !ok || art.Archive == "" || len(art.SHA256) != 64 {
			t.Fatalf("manifest missing valid artifact for %s: %+v", plat, art)
		}
	}
}
