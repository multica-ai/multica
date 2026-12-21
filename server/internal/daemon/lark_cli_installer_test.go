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
	perCallerTerminal := make([]string, 4)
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
				if st.Status == protocol.CLIToolStatusReady || st.Status == protocol.CLIToolStatusFailed {
					perCallerTerminal[idx] = st.Status
				}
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
		if perCallerTerminal[i] != protocol.CLIToolStatusReady {
			t.Fatalf("caller %d did not receive terminal ready progress, got %q", i, perCallerTerminal[i])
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

func TestLarkCLIInstaller_SlowWaiterReplayEndsWithTerminalStatus(t *testing.T) {
	archiveBytes, archiveSHA := buildTestTarGz(t, map[string][]byte{
		"lark-cli": []byte("#!/bin/sh\necho lark-cli 1.0.101\n"),
	})

	downloadStarted := make(chan struct{})
	allowFinishDownload := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(downloadStarted)
		<-allowFinishDownload
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(archiveBytes)
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	ins := &larkCLIInstaller{
		goos:   "linux",
		goarch: "amd64",
		manifest: larkCLIManifest{
			Version:       "1.0.101",
			MinVersion:    "1.0.46",
			NPMMirrorBase: srv.URL,
			Artifacts: map[string]larkCLIManifestArtifact{
				"linux/amd64": {
					Archive: "lark-cli-1.0.101-linux-amd64.tar.gz",
					SHA256:  archiveSHA,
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

	leaderDone := make(chan error, 1)
	go func() {
		_, err := ins.Ensure(context.Background(), nil, nil)
		leaderDone <- err
	}()

	<-downloadStarted

	// Waiter joins mid-download. Its first callback (replaying "downloading")
	// deliberately blocks until after the leader has already finished and
	// emitted "ready". Using an unsynchronized lastKey mirrors
	// ensureLarkCLIAndReport so `go test -race` catches any concurrent invoke.
	waiterFirstStarted := make(chan struct{})
	releaseWaiterFirst := make(chan struct{})
	var waiterSeq []string
	var lastKey string
	firstCall := true

	waiterDone := make(chan error, 1)
	go func() {
		_, err := ins.Ensure(context.Background(), func(st protocol.CLIToolStatus) {
			key := st.Status + "|" + st.Step + "|" + st.Version + "|" + st.Error
			if key == lastKey {
				return
			}
			lastKey = key
			if firstCall {
				firstCall = false
				close(waiterFirstStarted)
				<-releaseWaiterFirst
			}
			waiterSeq = append(waiterSeq, st.Status)
		}, nil)
		waiterDone <- err
	}()

	<-waiterFirstStarted
	// Let the leader finish completely while the waiter is still blocked inside
	// its slow first report. A slow waiter must not block the leader.
	close(allowFinishDownload)
	select {
	case err := <-leaderDone:
		if err != nil {
			t.Fatalf("leader failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slow waiter blocked leader from finishing")
	}

	// Now unblock the waiter's slow first report and verify the final status is
	// strictly "ready" (never overwritten by a late "downloading").
	close(releaseWaiterFirst)
	if err := <-waiterDone; err != nil {
		t.Fatalf("waiter failed: %v", err)
	}
	if len(waiterSeq) == 0 || waiterSeq[len(waiterSeq)-1] != protocol.CLIToolStatusReady {
		t.Fatalf("waiter status sequence = %v, want final status %q", waiterSeq, protocol.CLIToolStatusReady)
	}
	for i := 0; i < len(waiterSeq)-1; i++ {
		if waiterSeq[i] == protocol.CLIToolStatusReady {
			t.Fatalf("waiter saw status after ready: %v", waiterSeq)
		}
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

	// Outdated host binary (1.0.45 < 1.0.46, pre-Proxy-Plugin) must be skipped.
	outdatedIns := &larkCLIInstaller{
		goos:        "darwin",
		goarch:      "arm64",
		manifest:    larkCLIManifest{Version: "1.0.101", MinVersion: "1.0.46"},
		cacheDir:    func() (string, error) { return t.TempDir(), nil },
		probeBinary: func(context.Context, string) (string, error) { return "v1.0.45", nil },
		lookPath:    func(string) (string, error) { return hostBin, nil },
		getenv:      func(string) string { return "" },
		now:         time.Now,
	}
	if _, ok := outdatedIns.ResolveExisting(context.Background()); ok {
		t.Fatal("expected outdated host lark-cli (< 1.0.46) to be skipped")
	}

	// Minimum compatible official host binary (1.0.46 >= 1.0.46) is reused directly.
	okIns := &larkCLIInstaller{
		goos:        "darwin",
		goarch:      "arm64",
		manifest:    larkCLIManifest{Version: "1.0.101", MinVersion: "1.0.46"},
		cacheDir:    func() (string, error) { return t.TempDir(), nil },
		probeBinary: func(context.Context, string) (string, error) { return "v1.0.46", nil },
		lookPath:    func(string) (string, error) { return hostBin, nil },
		getenv:      func(string) string { return "" },
		now:         time.Now,
	}
	res, ok := okIns.ResolveExisting(context.Background())
	if !ok || res.Path != hostBin || res.Source != protocol.CLIToolSourceHostPath {
		t.Fatalf("expected host binary reuse, got ok=%v res=%+v", ok, res)
	}
}

// A compatible lark-cli the user installed on PATH must win over the managed
// copy that was auto-downloaded into ~/.multica/bin earlier; the managed copy
// is only a fallback when PATH has nothing usable (GitHub #13311).
func TestLarkCLIInstaller_PrefersCompatibleHostPathOverManagedCopy(t *testing.T) {
	cacheDir := t.TempDir()
	managedBin := filepath.Join(cacheDir, "lark-cli")
	if err := os.WriteFile(managedBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	hostBin := filepath.Join(t.TempDir(), "lark-cli")
	if err := os.WriteFile(hostBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	newIns := func(hostVersion string, hostFound bool) *larkCLIInstaller {
		return &larkCLIInstaller{
			goos:     "darwin",
			goarch:   "arm64",
			manifest: larkCLIManifest{Version: "1.0.101", MinVersion: "1.0.46"},
			cacheDir: func() (string, error) { return cacheDir, nil },
			probeBinary: func(_ context.Context, path string) (string, error) {
				if path == hostBin {
					return hostVersion, nil
				}
				return "v1.0.101", nil
			},
			lookPath: func(string) (string, error) {
				if !hostFound {
					return "", errors.New("not found")
				}
				return hostBin, nil
			},
			getenv: func(string) string { return "" },
			now:    time.Now,
		}
	}

	// Both present and compatible: PATH wins and is reported as host_path.
	ins := newIns("v1.0.101", true)
	res, ok := ins.ResolveExisting(context.Background())
	if !ok || res.Path != hostBin || res.Source != protocol.CLIToolSourceHostPath {
		t.Fatalf("expected PATH lark-cli to win over managed copy, got ok=%v res=%+v", ok, res)
	}
	if st := ins.InspectStatus(context.Background()); st.Status != protocol.CLIToolStatusReady || st.Source != protocol.CLIToolSourceHostPath {
		t.Fatalf("InspectStatus = %+v, want ready from host_path", st)
	}

	// PATH copy is below the minimum version: fall back to the managed copy.
	res, ok = newIns("v1.0.45", true).ResolveExisting(context.Background())
	if !ok || res.Path != managedBin || res.Source != protocol.CLIToolSourceManaged {
		t.Fatalf("expected managed fallback when PATH copy is outdated, got ok=%v res=%+v", ok, res)
	}

	// ~/.multica/bin itself is on PATH: the hit is the managed copy, so it
	// must still be reported as managed rather than host_path.
	onPathIns := newIns("v1.0.101", true)
	onPathIns.lookPath = func(string) (string, error) { return managedBin, nil }
	res, ok = onPathIns.ResolveExisting(context.Background())
	if !ok || res.Path != managedBin || res.Source != protocol.CLIToolSourceManaged {
		t.Fatalf("expected managed source when ~/.multica/bin is on PATH, got ok=%v res=%+v", ok, res)
	}

	// Nothing on PATH: the managed copy is still used.
	res, ok = newIns("", false).ResolveExisting(context.Background())
	if !ok || res.Path != managedBin || res.Source != protocol.CLIToolSourceManaged {
		t.Fatalf("expected managed copy when PATH has no lark-cli, got ok=%v res=%+v", ok, res)
	}
}

// Without a usable PATH binary, the managed copy keeps priority over a
// lark-cli next to the multica binary, so the readiness source "managed"
// always matches the binary that runs.
func TestLarkCLIInstaller_ManagedCopyStaysAheadOfSibling(t *testing.T) {
	cacheDir := t.TempDir()
	managedBin := filepath.Join(cacheDir, "lark-cli")
	if err := os.WriteFile(managedBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	selfDir := t.TempDir()
	siblingBin := filepath.Join(selfDir, "lark-cli")
	if err := os.WriteFile(siblingBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	origResolve := resolveSelfExecutable
	t.Cleanup(func() { resolveSelfExecutable = origResolve })
	resolveSelfExecutable = func() (string, error) { return filepath.Join(selfDir, "multica"), nil }

	ins := &larkCLIInstaller{
		goos:        "darwin",
		goarch:      "arm64",
		manifest:    larkCLIManifest{Version: "1.0.101", MinVersion: "1.0.46"},
		cacheDir:    func() (string, error) { return cacheDir, nil },
		probeBinary: func(context.Context, string) (string, error) { return "v1.0.101", nil },
		lookPath:    func(string) (string, error) { return "", errors.New("not found") },
		getenv:      func(string) string { return "" },
		now:         time.Now,
	}
	res, ok := ins.ResolveExisting(context.Background())
	if !ok || res.Path != managedBin || res.Source != protocol.CLIToolSourceManaged {
		t.Fatalf("expected managed copy ahead of sibling, got ok=%v res=%+v", ok, res)
	}

	// Without a managed copy the sibling is still used.
	if err := os.Remove(managedBin); err != nil {
		t.Fatal(err)
	}
	res, ok = ins.ResolveExisting(context.Background())
	if !ok || res.Path != siblingBin {
		t.Fatalf("expected sibling when no managed copy exists, got ok=%v res=%+v", ok, res)
	}
}

func TestLarkCLIInstaller_ExplicitEnvValidatedAndNeverFalselyReady(t *testing.T) {
	badBin := filepath.Join(t.TempDir(), "not-exec-lark-cli")
	if err := os.WriteFile(badBin, []byte("not executable"), 0o644); err != nil {
		t.Fatal(err)
	}
	hostFallback := filepath.Join(t.TempDir(), "host-lark-cli")
	if err := os.WriteFile(hostFallback, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Non-executable / failing probe on MULTICA_LARK_CLI_PATH must report failed, never ready.
	failProbeIns := &larkCLIInstaller{
		goos:        "darwin",
		goarch:      "arm64",
		manifest:    larkCLIManifest{Version: "1.0.101", MinVersion: "1.0.46"},
		cacheDir:    func() (string, error) { return t.TempDir(), nil },
		probeBinary: func(context.Context, string) (string, error) { return "", errors.New("permission denied") },
		lookPath:    func(string) (string, error) { return hostFallback, nil },
		getenv: func(k string) string {
			if k == "MULTICA_LARK_CLI_PATH" {
				return badBin
			}
			return ""
		},
		now: time.Now,
	}
	st := failProbeIns.InspectStatus(context.Background())
	if st.Status != protocol.CLIToolStatusFailed {
		t.Fatalf("InspectStatus on unexecutable explicit path = %+v, want failed", st)
	}
	if strings.Contains(st.Error, badBin) {
		t.Fatalf("status error must not leak local path %q: %q", badBin, st.Error)
	}
	if _, err := failProbeIns.Ensure(context.Background(), nil, nil); err == nil {
		t.Fatal("Ensure must fail when explicit MULTICA_LARK_CLI_PATH fails probe")
	}

	// 2. Explicit MULTICA_LARK_CLI_PATH with version < 1.0.46 must report failed, never ready.
	oldExplicitIns := &larkCLIInstaller{
		goos:        "darwin",
		goarch:      "arm64",
		manifest:    larkCLIManifest{Version: "1.0.101", MinVersion: "1.0.46"},
		cacheDir:    func() (string, error) { return t.TempDir(), nil },
		probeBinary: func(context.Context, string) (string, error) { return "v1.0.45", nil },
		lookPath:    func(string) (string, error) { return hostFallback, nil },
		getenv: func(k string) string {
			if k == "MULTICA_LARK_CLI_PATH" {
				return badBin
			}
			return ""
		},
		now: time.Now,
	}
	stOld := oldExplicitIns.InspectStatus(context.Background())
	if stOld.Status != protocol.CLIToolStatusFailed || !strings.Contains(stOld.Error, "1.0.46") {
		t.Fatalf("InspectStatus on outdated explicit path = %+v, want failed citing 1.0.46", stOld)
	}
}

func TestLarkCLIInstaller_SanitizesReportedMirrorAndPathErrors(t *testing.T) {
	var reported []protocol.CLIToolStatus
	ins := &larkCLIInstaller{
		goos:   "linux",
		goarch: "amd64",
		manifest: larkCLIManifest{
			Version:    "1.0.101",
			MinVersion: "1.0.46",
			Artifacts: map[string]larkCLIManifestArtifact{
				"linux/amd64": {
					Archive: "lark-cli-1.0.101-linux-amd64.tar.gz",
					SHA256:  strings.Repeat("b", 64),
				},
			},
		},
		cacheDir:    func() (string, error) { return t.TempDir(), nil },
		httpClient:  &http.Client{Timeout: 500 * time.Millisecond},
		probeBinary: func(context.Context, string) (string, error) { return "", errors.New("nope") },
		lookPath:    func(string) (string, error) { return "", errors.New("not found") },
		getenv: func(k string) string {
			if k == larkCLIDownloadBaseURLEnv {
				return "https://secret-user:secret-pass@internal-mirror.corp.invalid:9443/private"
			}
			return ""
		},
		now: time.Now,
	}
	_, err := ins.Ensure(context.Background(), func(st protocol.CLIToolStatus) {
		reported = append(reported, st)
	}, nil)
	if err == nil {
		t.Fatal("expected download failure")
	}
	if len(reported) == 0 || reported[len(reported)-1].Status != protocol.CLIToolStatusFailed {
		t.Fatalf("expected final failed status, got %+v", reported)
	}
	errText := reported[len(reported)-1].Error
	for _, forbidden := range []string{"secret-user", "secret-pass", "internal-mirror.corp.invalid", "https://", "/private"} {
		if strings.Contains(errText, forbidden) {
			t.Fatalf("reported error leaked %q: %q", forbidden, errText)
		}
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
	if m.MinVersion != "1.0.46" {
		t.Fatalf("manifest min_version = %q, want 1.0.46", m.MinVersion)
	}
	for _, plat := range []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64"} {
		art, ok := m.Artifacts[plat]
		if !ok || art.Archive == "" || len(art.SHA256) != 64 {
			t.Fatalf("manifest missing valid artifact for %s: %+v", plat, art)
		}
	}
}
