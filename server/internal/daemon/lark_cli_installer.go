package daemon

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

//go:embed lark_cli_manifest.json
var larkCLIManifestJSON []byte

const (
	larkCLIDownloadBaseURLEnv = "MULTICA_LARK_CLI_DOWNLOAD_BASE_URL"
	larkCLIMaxArchiveBytes    = 64 << 20  // 64 MiB archive cap
	larkCLIMaxBinaryBytes     = 128 << 20 // 128 MiB extracted binary cap
	larkCLIProbeTimeout       = 5 * time.Second
	larkCLIDownloadTimeout    = 90 * time.Second
)

type larkCLIManifest struct {
	Version       string                             `json:"version"`
	MinVersion    string                             `json:"min_version"`
	Repo          string                             `json:"repo"`
	NPMMirrorBase string                             `json:"npmmirror_base"`
	Artifacts     map[string]larkCLIManifestArtifact `json:"artifacts"`
}

type larkCLIManifestArtifact struct {
	Archive string `json:"archive"`
	SHA256  string `json:"sha256"`
}

var (
	parsedLarkManifestOnce sync.Once
	parsedLarkManifest     larkCLIManifest
	parsedLarkManifestErr  error
)

func loadLarkCLIManifest() (larkCLIManifest, error) {
	parsedLarkManifestOnce.Do(func() {
		parsedLarkManifestErr = json.Unmarshal(larkCLIManifestJSON, &parsedLarkManifest)
	})
	return parsedLarkManifest, parsedLarkManifestErr
}

type larkCLIResolution struct {
	Path    string
	Version string
	Source  string
}

var larkSemverRe = regexp.MustCompile(`v?(\d+)\.(\d+)\.(\d+)`)

func parseLarkSemver(raw string) ([3]int, bool) {
	m := larkSemverRe.FindStringSubmatch(raw)
	if len(m) != 4 {
		return [3]int{}, false
	}
	var out [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func larkSemverAtLeast(got, minimum string) bool {
	gv, gok := parseLarkSemver(got)
	mv, mok := parseLarkSemver(minimum)
	if !gok || !mok {
		return false
	}
	for i := 0; i < 3; i++ {
		if gv[i] != mv[i] {
			return gv[i] > mv[i]
		}
	}
	return true
}

func larkCLIBinaryNameForOS(goos string) string {
	if goos == "windows" {
		return "lark-cli.exe"
	}
	return "lark-cli"
}

func defaultLarkCLICacheDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".multica", "bin"), nil
}

// larkCLIInstaller resolves and on-demand downloads the official lark-cli
// binary with singleflight deduplication and mandatory SHA256 verification.
type larkCLIInstaller struct {
	goos        string
	goarch      string
	manifest    larkCLIManifest
	cacheDir    func() (string, error)
	httpClient  *http.Client
	probeBinary func(ctx context.Context, path string) (string, error)
	lookPath    func(file string) (string, error)
	getenv      func(string) string
	now         func() time.Time

	mu       sync.Mutex
	inflight *larkCLIInflight
}

type larkCLIInflight struct {
	mu               sync.Mutex
	events           []protocol.CLIToolStatus
	changed          chan struct{}
	finished         bool
	res              larkCLIResolution
	err              error
	canceledByLeader bool
}

func newLarkCLIInflight() *larkCLIInflight {
	return &larkCLIInflight{changed: make(chan struct{})}
}

func (c *larkCLIInflight) emit(st protocol.CLIToolStatus) {
	c.mu.Lock()
	c.events = append(c.events, st)
	ch := c.changed
	c.changed = make(chan struct{})
	c.mu.Unlock()
	close(ch)
}

func (c *larkCLIInflight) finish(res larkCLIResolution, err error, canceledByLeader bool) {
	c.mu.Lock()
	c.res = res
	c.err = err
	c.canceledByLeader = canceledByLeader
	c.finished = true
	ch := c.changed
	c.mu.Unlock()
	close(ch)
}

// wait drains progress updates sequentially on the caller's own goroutine so
// onProgress is never invoked concurrently, no lock is held during callback
// I/O, and the final status delivered to every waiter is guaranteed to be the
// terminal state (ready/failed).
func (c *larkCLIInflight) wait(ctx context.Context, onProgress func(protocol.CLIToolStatus)) (larkCLIResolution, error, bool) {
	c.mu.Lock()
	nextIdx := 0
	if len(c.events) > 0 {
		// Start from the latest snapshot so a late waiter never replays an
		// already-superseded earlier step.
		nextIdx = len(c.events) - 1
	}
	c.mu.Unlock()

	for {
		c.mu.Lock()
		if nextIdx < len(c.events) {
			// Always coalesce to the newest emitted status so a slow reporter
			// jumps straight to the latest progress or terminal state instead
			// of reporting stale intermediate states out of order.
			st := c.events[len(c.events)-1]
			nextIdx = len(c.events)
			c.mu.Unlock()
			if onProgress != nil {
				onProgress(st)
			}
			continue
		}
		if c.finished {
			res, err, canceled := c.res, c.err, c.canceledByLeader
			c.mu.Unlock()
			return res, err, canceled
		}
		ch := c.changed
		c.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return larkCLIResolution{}, ctx.Err(), false
		}
	}
}

type larkHTTPStatusError struct {
	StatusCode int
}

func (e *larkHTTPStatusError) Error() string {
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

func classifyLarkCLIDownloadError(err error) string {
	if err == nil {
		return ""
	}
	var statusErr *larkHTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.Error()
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "request timed out"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "request timed out"
	}
	var unknownAuthErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var certInvalidErr x509.CertificateInvalidError
	if errors.As(err, &unknownAuthErr) || errors.As(err, &hostErr) || errors.As(err, &certInvalidErr) {
		return "TLS verification failed"
	}
	if strings.Contains(err.Error(), "exceeds") && strings.Contains(err.Error(), "limit") {
		return "archive exceeds size limit"
	}
	return "connection failed"
}

var defaultLarkCLIInstaller = newDefaultLarkCLIInstaller()

func newDefaultLarkCLIInstaller() *larkCLIInstaller {
	m, err := loadLarkCLIManifest()
	if err != nil {
		panic("invalid embedded lark_cli_manifest.json: " + err.Error())
	}
	return &larkCLIInstaller{
		goos:        runtime.GOOS,
		goarch:      runtime.GOARCH,
		manifest:    m,
		cacheDir:    defaultLarkCLICacheDir,
		httpClient:  &http.Client{Timeout: larkCLIDownloadTimeout},
		probeBinary: probeLarkCLIVersion,
		lookPath:    exec.LookPath,
		getenv:      os.Getenv,
		now:         time.Now,
	}
}

func probeLarkCLIVersion(ctx context.Context, path string) (string, error) {
	probeCtx, cancel := context.WithTimeout(ctx, larkCLIProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, path, "--version")
	// Strip LARKSUITE_CLI_AUTH_PROXY from the probe env so an official binary
	// (without -tags authsidecar) never trips its fail-closed guard if the
	// daemon's parent shell happened to export that variable.
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "LARKSUITE_CLI_AUTH_PROXY=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("run %s --version: %w", path, err)
	}
	if v, ok := parseLarkSemver(string(out)); ok {
		return fmt.Sprintf("v%d.%d.%d", v[0], v[1], v[2]), nil
	}
	return strings.TrimSpace(string(out)), nil
}

// resolveExistingChecked inspects already-present lark-cli candidates without
// performing any network I/O, in the order MULTICA_LARK_CLI_PATH, PATH, the
// managed copy in ~/.multica/bin, then the sibling of the multica binary.
// Every candidate — including explicit MULTICA_LARK_CLI_PATH — is probed with
// `--version` and checked against manifest.MinVersion (v1.0.46+, where upstream introduced Proxy-Plugin mode).
// If MULTICA_LARK_CLI_PATH is set but invalid or incompatible, a non-nil error
// is returned so callers report an explicit failure instead of falsely marking
// ready or silently falling back to an incompatible PATH binary.
func (ins *larkCLIInstaller) resolveExistingChecked(ctx context.Context) (larkCLIResolution, bool, error) {
	binName := larkCLIBinaryNameForOS(ins.goos)
	minVer := ins.manifest.MinVersion

	if explicit := strings.TrimSpace(ins.getenv("MULTICA_LARK_CLI_PATH")); explicit != "" {
		info, err := os.Stat(explicit)
		if err != nil || info.IsDir() {
			return larkCLIResolution{}, false, errors.New("MULTICA_LARK_CLI_PATH does not point to an executable file")
		}
		ver, perr := ins.probeBinary(ctx, explicit)
		if perr != nil {
			return larkCLIResolution{}, false, errors.New("MULTICA_LARK_CLI_PATH could not be executed (--version probe failed)")
		}
		if minVer != "" && !larkSemverAtLeast(ver, minVer) {
			return larkCLIResolution{}, false, fmt.Errorf("MULTICA_LARK_CLI_PATH version %s is incompatible (requires >= v%s)", ver, strings.TrimPrefix(minVer, "v"))
		}
		return larkCLIResolution{
			Path:    explicit,
			Version: ver,
			Source:  protocol.CLIToolSourceExplicitEnv,
		}, true, nil
	}

	// A compatible binary the user installed on PATH wins over the copy the
	// daemon auto-downloads into ~/.multica/bin: that copy is only a fallback
	// for hosts where nothing usable was found (GitHub #13311).
	if ins.lookPath != nil {
		if p, err := ins.lookPath(binName); err == nil && p != "" {
			if ver, perr := ins.probeBinary(ctx, p); perr == nil && (minVer == "" || larkSemverAtLeast(ver, minVer)) {
				source := protocol.CLIToolSourceHostPath
				if ins.isManagedCopy(p, binName) {
					// ~/.multica/bin itself is on PATH; keep reporting it as managed.
					source = protocol.CLIToolSourceManaged
				}
				return larkCLIResolution{
					Path:    p,
					Version: ver,
					Source:  source,
				}, true, nil
			}
		}
	}

	if dir, err := ins.cacheDir(); err == nil && dir != "" {
		cached := filepath.Join(dir, binName)
		if info, err := os.Stat(cached); err == nil && !info.IsDir() {
			if ver, perr := ins.probeBinary(ctx, cached); perr == nil && (minVer == "" || larkSemverAtLeast(ver, minVer)) {
				return larkCLIResolution{
					Path:    cached,
					Version: ver,
					Source:  protocol.CLIToolSourceManaged,
				}, true, nil
			}
		}
	}

	if selfBin, err := resolveSelfExecutable(); err == nil {
		sibling := filepath.Join(filepath.Dir(selfBin), binName)
		if info, err := os.Stat(sibling); err == nil && !info.IsDir() {
			if ver, perr := ins.probeBinary(ctx, sibling); perr == nil && (minVer == "" || larkSemverAtLeast(ver, minVer)) {
				return larkCLIResolution{
					Path:    sibling,
					Version: ver,
					Source:  protocol.CLIToolSourceManaged,
				}, true, nil
			}
		}
	}

	return larkCLIResolution{}, false, nil
}

// isManagedCopy reports whether path is the managed copy in ~/.multica/bin.
func (ins *larkCLIInstaller) isManagedCopy(path, binName string) bool {
	dir, err := ins.cacheDir()
	if err != nil || dir == "" {
		return false
	}
	managedInfo, err := os.Stat(filepath.Join(dir, binName))
	if err != nil {
		return false
	}
	pathInfo, err := os.Stat(path)
	if err != nil {
		return false
	}
	return os.SameFile(managedInfo, pathInfo)
}

// ResolveExisting inspects already-present lark-cli candidates without
// performing any network I/O. Outdated or non-executable candidates are skipped
// so on-demand install can place a compatible official build into
// ~/.multica/bin/lark-cli.
func (ins *larkCLIInstaller) ResolveExisting(ctx context.Context) (larkCLIResolution, bool) {
	res, ok, _ := ins.resolveExistingChecked(ctx)
	return res, ok
}

// InspectStatus returns a point-in-time CLIToolStatus without triggering a download.
func (ins *larkCLIInstaller) InspectStatus(ctx context.Context) protocol.CLIToolStatus {
	ts := ins.now().UTC().Format(time.RFC3339)
	res, ok, explicitErr := ins.resolveExistingChecked(ctx)
	if explicitErr != nil {
		return protocol.CLIToolStatus{
			Status:    protocol.CLIToolStatusFailed,
			Error:     explicitErr.Error(),
			UpdatedAt: ts,
		}
	}
	if ok {
		return protocol.CLIToolStatus{
			Status:    protocol.CLIToolStatusReady,
			Version:   res.Version,
			Source:    res.Source,
			UpdatedAt: ts,
		}
	}
	return protocol.CLIToolStatus{
		Status:    protocol.CLIToolStatusNotInstalled,
		UpdatedAt: ts,
	}
}

// Ensure resolves an existing compatible lark-cli or downloads and verifies the
// pinned official release into ~/.multica/bin/lark-cli. Concurrent callers share
// one in-flight download and each waiter receives live progress and the final
// terminal status so multi-workspace runtimes never stall.
func (ins *larkCLIInstaller) Ensure(
	ctx context.Context,
	onProgress func(protocol.CLIToolStatus),
	logger *slog.Logger,
) (larkCLIResolution, error) {
	for {
		res, ok, explicitErr := ins.resolveExistingChecked(ctx)
		if explicitErr != nil {
			if onProgress != nil {
				onProgress(protocol.CLIToolStatus{
					Status:    protocol.CLIToolStatusFailed,
					Error:     explicitErr.Error(),
					UpdatedAt: ins.now().UTC().Format(time.RFC3339),
				})
			}
			return larkCLIResolution{}, explicitErr
		}
		if ok {
			if onProgress != nil {
				onProgress(protocol.CLIToolStatus{
					Status:    protocol.CLIToolStatusReady,
					Version:   res.Version,
					Source:    res.Source,
					UpdatedAt: ins.now().UTC().Format(time.RFC3339),
				})
			}
			return res, nil
		}

		ins.mu.Lock()
		if ins.inflight != nil {
			call := ins.inflight
			ins.mu.Unlock()
			res, err, canceledByLeader := call.wait(ctx, onProgress)
			if canceledByLeader && ctx.Err() == nil {
				continue
			}
			return res, err
		}
		call := newLarkCLIInflight()
		ins.inflight = call
		ins.mu.Unlock()

		leaderProgress := func(st protocol.CLIToolStatus) {
			call.emit(st)
			if onProgress != nil {
				onProgress(st)
			}
		}
		res, err := ins.downloadAndInstall(ctx, leaderProgress, logger)

		ins.mu.Lock()
		if ins.inflight == call {
			ins.inflight = nil
		}
		ins.mu.Unlock()
		call.finish(res, err, err != nil && ctx.Err() != nil)
		return res, err
	}
}

type larkDownloadCandidate struct {
	step string
	url  string
}

func (ins *larkCLIInstaller) downloadCandidates(art larkCLIManifestArtifact) []larkDownloadCandidate {
	tag := "v" + strings.TrimPrefix(ins.manifest.Version, "v")
	var out []larkDownloadCandidate
	if custom := strings.TrimRight(strings.TrimSpace(ins.getenv(larkCLIDownloadBaseURLEnv)), "/"); custom != "" {
		out = append(out, larkDownloadCandidate{
			step: "mirror",
			url:  fmt.Sprintf("%s/%s/%s", custom, tag, art.Archive),
		})
	} else if shared := strings.TrimRight(strings.TrimSpace(ins.getenv("MULTICA_RELEASE_DOWNLOAD_BASE_URL")), "/"); shared != "" {
		out = append(out, larkDownloadCandidate{
			step: "mirror",
			url:  fmt.Sprintf("%s/lark-cli/%s/%s", shared, tag, art.Archive),
		})
	}
	if repo := strings.TrimSpace(ins.manifest.Repo); repo != "" {
		out = append(out, larkDownloadCandidate{
			step: "github",
			url:  fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, tag, art.Archive),
		})
	}
	if mirror := strings.TrimRight(strings.TrimSpace(ins.manifest.NPMMirrorBase), "/"); mirror != "" {
		out = append(out, larkDownloadCandidate{
			step: "npmmirror",
			url:  fmt.Sprintf("%s/%s/%s", mirror, tag, art.Archive),
		})
	}
	return out
}

func (ins *larkCLIInstaller) downloadAndInstall(
	ctx context.Context,
	onProgress func(protocol.CLIToolStatus),
	logger *slog.Logger,
) (larkCLIResolution, error) {
	emit := func(st protocol.CLIToolStatus) {
		if onProgress != nil {
			st.UpdatedAt = ins.now().UTC().Format(time.RFC3339)
			onProgress(st)
		}
	}

	platformKey := ins.goos + "/" + ins.goarch
	art, ok := ins.manifest.Artifacts[platformKey]
	if !ok {
		err := fmt.Errorf("unsupported platform %s for official lark-cli", platformKey)
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: err.Error()})
		return larkCLIResolution{}, err
	}

	destDir, err := ins.cacheDir()
	if err != nil {
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: "failed to resolve local cache directory (~/.multica/bin)"})
		return larkCLIResolution{}, err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: "failed to prepare local cache directory (~/.multica/bin); check permissions"})
		return larkCLIResolution{}, fmt.Errorf("create lark-cli cache dir: %w", err)
	}

	candidates := ins.downloadCandidates(art)
	if len(candidates) == 0 {
		err := errors.New("no lark-cli download sources configured")
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: err.Error()})
		return larkCLIResolution{}, err
	}

	var archiveBytes []byte
	var usedStep string
	var attemptErrors []string
	for _, cand := range candidates {
		emit(protocol.CLIToolStatus{
			Status:  protocol.CLIToolStatusDownloading,
			Version: "v" + strings.TrimPrefix(ins.manifest.Version, "v"),
			Step:    cand.step,
		})
		data, dlErr := ins.fetchArchive(ctx, cand.url)
		if dlErr != nil {
			if logger != nil {
				logger.Warn("lark-cli download source failed; trying next source", "source", cand.step, "url", cand.url, "error", dlErr)
			}
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %s", cand.step, classifyLarkCLIDownloadError(dlErr)))
			if ctx.Err() != nil {
				break
			}
			continue
		}
		emit(protocol.CLIToolStatus{
			Status:  protocol.CLIToolStatusVerifying,
			Version: "v" + strings.TrimPrefix(ins.manifest.Version, "v"),
			Step:    "sha256",
		})
		sum := sha256.Sum256(data)
		gotHex := hex.EncodeToString(sum[:])
		if !strings.EqualFold(gotHex, strings.TrimSpace(art.SHA256)) {
			mismatchErr := fmt.Errorf("sha256 mismatch from %s: got %s, want %s", cand.step, gotHex, art.SHA256)
			if logger != nil {
				logger.Warn("lark-cli checksum verification failed", "source", cand.step, "error", mismatchErr)
			}
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: sha256 mismatch", cand.step))
			continue
		}
		archiveBytes = data
		usedStep = cand.step
		break
	}
	if len(archiveBytes) == 0 {
		err := fmt.Errorf("failed to download official lark-cli (%s)", strings.Join(attemptErrors, "; "))
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: err.Error()})
		return larkCLIResolution{}, err
	}

	binName := larkCLIBinaryNameForOS(ins.goos)
	binBytes, err := extractLarkCLIBinary(art.Archive, archiveBytes, binName)
	if err != nil {
		if logger != nil {
			logger.Warn("lark-cli archive extraction failed", "archive", art.Archive, "error", err)
		}
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: "failed to extract official lark-cli archive"})
		return larkCLIResolution{}, err
	}

	tmpFile, err := os.CreateTemp(destDir, ".lark-cli-*.tmp")
	if err != nil {
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: "failed to write lark-cli into ~/.multica/bin; check permissions"})
		return larkCLIResolution{}, fmt.Errorf("create temp lark-cli binary: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(binBytes); err != nil {
		_ = tmpFile.Close()
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: "failed to write lark-cli into ~/.multica/bin; check permissions"})
		return larkCLIResolution{}, fmt.Errorf("write temp lark-cli binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: "failed to write lark-cli into ~/.multica/bin; check permissions"})
		return larkCLIResolution{}, fmt.Errorf("close temp lark-cli binary: %w", err)
	}
	if ins.goos != "windows" {
		if err := os.Chmod(tmpPath, 0o755); err != nil {
			emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: "failed to mark lark-cli executable in ~/.multica/bin"})
			return larkCLIResolution{}, fmt.Errorf("chmod lark-cli binary: %w", err)
		}
	}

	// Verify the extracted executable before promoting it into ~/.multica/bin.
	probedVer, probeErr := ins.probeBinary(ctx, tmpPath)
	if probeErr != nil || (ins.manifest.MinVersion != "" && !larkSemverAtLeast(probedVer, ins.manifest.MinVersion)) {
		if logger != nil {
			logger.Warn("downloaded lark-cli failed compatibility probe", "version", probedVer, "error", probeErr)
		}
		safeMsg := fmt.Sprintf("downloaded lark-cli binary failed compatibility check (requires >= v%s)", strings.TrimPrefix(ins.manifest.MinVersion, "v"))
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: safeMsg})
		if probeErr != nil {
			return larkCLIResolution{}, fmt.Errorf("verify downloaded lark-cli binary: %w", probeErr)
		}
		return larkCLIResolution{}, errors.New(safeMsg)
	}

	destPath := filepath.Join(destDir, binName)
	if err := replaceFileAtomic(tmpPath, destPath); err != nil {
		emit(protocol.CLIToolStatus{Status: protocol.CLIToolStatusFailed, Error: "failed to install lark-cli into ~/.multica/bin; check permissions"})
		return larkCLIResolution{}, fmt.Errorf("install lark-cli binary: %w", err)
	}
	cleanupTmp = false

	ver := probedVer
	if ver == "" {
		ver = "v" + strings.TrimPrefix(ins.manifest.Version, "v")
	}
	res := larkCLIResolution{
		Path:    destPath,
		Version: ver,
		Source:  protocol.CLIToolSourceManaged,
	}
	if logger != nil {
		logger.Info("official lark-cli installed", "version", res.Version, "source", usedStep, "path", destPath)
	}
	emit(protocol.CLIToolStatus{
		Status:  protocol.CLIToolStatusReady,
		Version: res.Version,
		Source:  res.Source,
		Step:    usedStep,
	})
	return res, nil
}

func (ins *larkCLIInstaller) fetchArchive(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "multica-daemon")
	client := ins.httpClient
	if client == nil {
		client = &http.Client{Timeout: larkCLIDownloadTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &larkHTTPStatusError{StatusCode: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, larkCLIMaxArchiveBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > larkCLIMaxArchiveBytes {
		return nil, fmt.Errorf("archive exceeds %d MiB limit", larkCLIMaxArchiveBytes>>20)
	}
	return data, nil
}

func extractLarkCLIBinary(archiveName string, archiveBytes []byte, wantBinary string) ([]byte, error) {
	if strings.HasSuffix(strings.ToLower(archiveName), ".zip") {
		return extractFromZip(archiveBytes, wantBinary)
	}
	return extractFromTarGz(archiveBytes, wantBinary)
}

func isSafeArchiveEntryMatch(entryName, wantBinary string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(entryName))
	if cleaned == "." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return false
	}
	return filepath.Base(cleaned) == wantBinary
}

func extractFromTarGz(archiveBytes []byte, wantBinary string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archiveBytes))
	if err != nil {
		return nil, fmt.Errorf("open gzip archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if !isSafeArchiveEntryMatch(hdr.Name, wantBinary) {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, larkCLIMaxBinaryBytes+1))
		if err != nil {
			return nil, fmt.Errorf("extract %s from tar: %w", wantBinary, err)
		}
		if len(data) > larkCLIMaxBinaryBytes {
			return nil, fmt.Errorf("extracted %s exceeds size limit", wantBinary)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("extracted %s is empty", wantBinary)
		}
		return data, nil
	}
	return nil, fmt.Errorf("%s not found in tar.gz archive", wantBinary)
}

func extractFromZip(archiveBytes []byte, wantBinary string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
	if err != nil {
		return nil, fmt.Errorf("open zip archive: %w", err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if !isSafeArchiveEntryMatch(f.Name, wantBinary) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s in zip: %w", wantBinary, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, larkCLIMaxBinaryBytes+1))
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("extract %s from zip: %w", wantBinary, err)
		}
		if len(data) > larkCLIMaxBinaryBytes {
			return nil, fmt.Errorf("extracted %s exceeds size limit", wantBinary)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("extracted %s is empty", wantBinary)
		}
		return data, nil
	}
	return nil, fmt.Errorf("%s not found in zip archive", wantBinary)
}

func replaceFileAtomic(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if runtime.GOOS != "windows" {
		return err
	}
	// Windows cannot rename over an existing file atomically; remove target first.
	_ = os.Remove(dst)
	return os.Rename(src, dst)
}

// EnsureLarkCLI ensures an official lark-cli binary is available on this host
// (reusing an existing compatible binary or downloading and SHA256-verifying
// the pinned official release into ~/.multica/bin).
func EnsureLarkCLI(ctx context.Context, onProgress func(protocol.CLIToolStatus), logger *slog.Logger) (string, string, error) {
	res, err := defaultLarkCLIInstaller.Ensure(ctx, onProgress, logger)
	if err != nil {
		return "", "", err
	}
	return res.Path, res.Version, nil
}

func (d *Daemon) larkInstaller() *larkCLIInstaller {
	if d != nil && d.larkCLIInstaller != nil {
		return d.larkCLIInstaller
	}
	return defaultLarkCLIInstaller
}

func (d *Daemon) snapshotCLITools(ctx context.Context) map[string]protocol.CLIToolStatus {
	return map[string]protocol.CLIToolStatus{
		protocol.CLIToolLarkCLI: d.larkInstaller().InspectStatus(ctx),
	}
}

func (d *Daemon) reportLarkCLIStatus(ctx context.Context, runtimeID string, st protocol.CLIToolStatus) {
	if d == nil || d.client == nil || strings.TrimSpace(runtimeID) == "" {
		return
	}
	reportCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := d.client.ReportCLITools(reportCtx, runtimeID, map[string]protocol.CLIToolStatus{
		protocol.CLIToolLarkCLI: st,
	}); err != nil && d.logger != nil {
		d.logger.Debug("report lark-cli status failed", "runtime_id", runtimeID, "status", st.Status, "error", err)
	}
}

func (d *Daemon) ensureLarkCLIAndReport(ctx context.Context, runtimeID string) {
	if d == nil {
		return
	}
	var lastKey string
	onProgress := func(st protocol.CLIToolStatus) {
		key := st.Status + "|" + st.Step + "|" + st.Version + "|" + st.Error
		if key == lastKey {
			return
		}
		lastKey = key
		d.reportLarkCLIStatus(ctx, runtimeID, st)
	}
	if _, err := d.larkInstaller().Ensure(ctx, onProgress, d.logger); err != nil && d.logger != nil {
		d.logger.Warn("on-demand lark-cli ensure failed", "runtime_id", runtimeID, "error", err)
	}
}
