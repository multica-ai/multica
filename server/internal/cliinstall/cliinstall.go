// Package cliinstall serves the Multica CLI installers and release assets from
// the deployment itself. Self-hosted networks without internet access install
// runtimes by pointing the documented install command at this server instead
// of GitHub.
//
// The installer scripts and archives use the same environment variable
// contract as `multica update`: MULTICA_RELEASE_DOWNLOAD_BASE_URL names a
// static mirror laid out as /<tag>/<asset>, and MULTICA_CLI_VERSION pins the
// tag. The handlers prepend those two values to the canonical installer script
// so `curl <deployment>/api/cli/install.sh | bash` needs no extra arguments.
package cliinstall

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// InstallerDirEnv points at a directory containing install.sh and
	// install.ps1. The backend image ships them there; a source checkout can
	// point this at its scripts/ directory.
	InstallerDirEnv = "MULTICA_CLI_INSTALLER_DIR"
	// ReleaseDirEnv points at a directory of release assets laid out as
	// <tag>/<asset>, the same layout MULTICA_RELEASE_DOWNLOAD_BASE_URL
	// expects.
	ReleaseDirEnv = "MULTICA_CLI_RELEASE_DIR"
	// VersionEnv pins the release tag served to clients.
	VersionEnv = "MULTICA_CLI_VERSION"

	// DefaultInstallerDir matches the backend image layout.
	DefaultInstallerDir = "/app/cli-installer"

	// ChecksumManifestName is the manifest GoReleaser publishes and the
	// installer verifies before replacing a binary.
	ChecksumManifestName = "checksums.txt"

	KindShell      = "shell"
	KindPowerShell = "powershell"
)

// ReadSeekCloser is the shape http.ServeContent needs. Local assets are
// *os.File; generated assets are byte readers.
type ReadSeekCloser interface {
	io.Reader
	io.Seeker
	io.Closer
}

type cachedBundle struct {
	archive   []byte
	checksums []byte
}

// readSeekNopCloser keeps bytes.Reader's Seek while satisfying Close for
// http.ServeContent.
type readSeekNopCloser struct {
	*bytes.Reader
}

func (readSeekNopCloser) Close() error { return nil }

// Source resolves installer scripts and release assets for one deployment.
// It is safe for concurrent use; generated archives are cached.
type Source struct {
	installerDir string
	releaseDir   string
	// pinTag is the normalized MULTICA_CLI_VERSION. pinInvalid records a
	// supplied but malformed pin, which must keep the deployment unavailable
	// instead of silently falling back to another source.
	pinTag     string
	pinInvalid bool
	serverTag  string
	// bundledBinary is the multica CLI built alongside the server. It only
	// matches the server's own OS/arch.
	bundledBinary string
	goos          string
	goarch        string

	mu      sync.Mutex
	bundles map[string]cachedBundle
}

type Config struct {
	InstallerDir string
	ReleaseDir   string
	// Version is the raw MULTICA_CLI_VERSION value.
	Version       string
	ServerVersion string
	// BundledBinary overrides detection of <server-executable-dir>/multica.
	BundledBinary string
	// GOOS and GOARCH default to the running server's platform.
	GOOS   string
	GOARCH string
}

// New builds a Source from explicit configuration. Tests use it directly;
// production calls FromEnv.
func New(cfg Config) *Source {
	s := &Source{
		installerDir:  strings.TrimSpace(cfg.InstallerDir),
		releaseDir:    strings.TrimSpace(cfg.ReleaseDir),
		bundledBinary: strings.TrimSpace(cfg.BundledBinary),
		goos:          cfg.GOOS,
		goarch:        cfg.GOARCH,
		bundles:       map[string]cachedBundle{},
	}
	if s.installerDir == "" {
		s.installerDir = DefaultInstallerDir
	}
	if s.goos == "" {
		s.goos = runtime.GOOS
	}
	if s.goarch == "" {
		s.goarch = runtime.GOARCH
	}
	if s.bundledBinary == "" {
		if exe, err := os.Executable(); err == nil {
			s.bundledBinary = filepath.Join(filepath.Dir(exe), "multica")
		}
	}

	if raw := strings.TrimSpace(cfg.Version); raw != "" {
		if tag, ok := normalizeTag(raw); ok {
			s.pinTag = tag
		} else {
			s.pinInvalid = true
		}
	}
	if tag, ok := normalizeTag(cfg.ServerVersion); ok {
		s.serverTag = tag
	}
	return s
}

// FromEnv builds a Source from the deployment environment.
func FromEnv(serverVersion string) *Source {
	return New(Config{
		InstallerDir:  os.Getenv(InstallerDirEnv),
		ReleaseDir:    os.Getenv(ReleaseDirEnv),
		Version:       os.Getenv(VersionEnv),
		ServerVersion: serverVersion,
	})
}

// LatestTag returns the release tag this deployment serves, or "" when it
// cannot serve a consistent set. An invalid supplied pin wins over nothing:
// the operator asked for a version this deployment cannot honour.
func (s *Source) LatestTag() string {
	if s == nil || s.pinInvalid {
		return ""
	}
	if s.pinTag != "" {
		return s.pinTag
	}
	if tag := s.releaseLatestTag(); tag != "" {
		return tag
	}
	return s.serverTag
}

// Available reports whether /api/config should advertise platform install
// commands. It requires an operator-provided release directory: the bundled
// Linux CLI keeps direct downloads working, but advertising it on every
// existing self-hosted deployment would break macOS and Windows users whose
// GitHub install works today. A release directory is the explicit opt-in.
func (s *Source) Available() bool {
	tag := s.LatestTag()
	if tag == "" {
		return false
	}
	if !s.hasInstaller("install.sh") || !s.hasInstaller("install.ps1") {
		return false
	}
	return s.hasReleaseTag(tag)
}

// InstallerScript returns the canonical installer with a preamble that points
// the CLI download at this deployment. baseURL is the deployment origin the
// client reached (for example https://multica.example.com).
func (s *Source) InstallerScript(kind, baseURL string) ([]byte, error) {
	if s == nil {
		return nil, errors.New("cli installer source is not configured")
	}
	tag := s.LatestTag()
	if tag == "" {
		return nil, errors.New("no CLI release version is available")
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, errors.New("no public deployment URL is configured")
	}
	releasesURL := base + "/api/cli/releases"

	var name string
	switch kind {
	case KindShell:
		name = "install.sh"
	case KindPowerShell:
		name = "install.ps1"
	default:
		return nil, fmt.Errorf("unknown installer kind %q", kind)
	}
	data, err := os.ReadFile(filepath.Join(s.installerDir, name))
	if err != nil {
		return nil, err
	}

	preamble := shellPreamble(releasesURL, tag)
	if kind == KindPowerShell {
		preamble = powerShellPreamble(releasesURL, tag)
	}
	return insertPreamble(data, preamble), nil
}

// OpenAsset opens a release asset for serving. tag is the URL tag (for
// example v0.4.20), name is the asset filename. Assets come from the release
// directory when present, otherwise from the CLI binary bundled in the server
// image for the server's own platform.
func (s *Source) OpenAsset(tag, name string) (ReadSeekCloser, time.Time, error) {
	if s == nil {
		return nil, time.Time{}, os.ErrNotExist
	}
	tag, ok := normalizeTag(tag)
	if !ok {
		return nil, time.Time{}, os.ErrNotExist
	}
	if !validAssetName(name) {
		return nil, time.Time{}, os.ErrNotExist
	}

	if s.releaseDir != "" {
		if f, mod, err := openReleaseFile(s.releaseDir, tag, name); err == nil {
			return f, mod, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, time.Time{}, err
		}
	}

	bundle, err := s.bundleForTag(tag)
	if err != nil {
		return nil, time.Time{}, os.ErrNotExist
	}
	switch name {
	case ChecksumManifestName:
		return readSeekNopCloser{bytes.NewReader(bundle.checksums)}, time.Time{}, nil
	}
	if name != bundleAssetName(s.serverTag, s.goos, s.goarch) {
		return nil, time.Time{}, os.ErrNotExist
	}
	return readSeekNopCloser{bytes.NewReader(bundle.archive)}, time.Time{}, nil
}

func (s *Source) hasInstaller(name string) bool {
	info, err := os.Stat(filepath.Join(s.installerDir, name))
	return err == nil && info.Mode().IsRegular()
}

// hasReleaseTag reports whether the release directory can serve assets for
// tag. A tag directory without checksums.txt cannot satisfy the installer's
// verification step, so it does not count.
func (s *Source) hasReleaseTag(tag string) bool {
	if s.releaseDir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(s.releaseDir, tag, ChecksumManifestName))
	return err == nil && info.Mode().IsRegular()
}

func (s *Source) releaseLatestTag() string {
	if s.releaseDir == "" {
		return ""
	}
	entries, err := os.ReadDir(s.releaseDir)
	if err != nil {
		return ""
	}
	var tags []string
	for _, entry := range entries {
		if entry.IsDir() {
			if tag, ok := normalizeTag(entry.Name()); ok {
				tags = append(tags, tag)
			}
		}
	}
	sort.Slice(tags, func(i, j int) bool { return compareTags(tags[i], tags[j]) > 0 })
	if len(tags) == 0 {
		return ""
	}
	return tags[0]
}

func openReleaseFile(dir, tag, name string) (ReadSeekCloser, time.Time, error) {
	path := filepath.Join(dir, tag, name)
	if !pathWithin(dir, path) {
		return nil, time.Time{}, os.ErrNotExist
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, time.Time{}, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	return f, info.ModTime(), nil
}

// pathWithin rejects names that escape the release directory, including
// encoded traversal that reached the route as literal path characters.
func pathWithin(root, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(path))
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	return rel != ".." && !strings.HasPrefix(rel, "../") && !strings.HasPrefix(rel, "/")
}

func (s *Source) bundleForTag(tag string) (cachedBundle, error) {
	if s.serverTag == "" || tag != s.serverTag || s.bundledBinary == "" {
		return cachedBundle{}, os.ErrNotExist
	}
	info, err := os.Stat(s.bundledBinary)
	if err != nil || !info.Mode().IsRegular() {
		return cachedBundle{}, os.ErrNotExist
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if cached, ok := s.bundles[tag]; ok {
		return cached, nil
	}

	data, err := os.ReadFile(s.bundledBinary)
	if err != nil {
		return cachedBundle{}, err
	}
	asset := bundleAssetName(tag, s.goos, s.goarch)
	archive, err := tarGz(data, bundleBinaryName(s.goos))
	if err != nil {
		return cachedBundle{}, err
	}
	sum := sha256.Sum256(archive)
	checksums := []byte(hex.EncodeToString(sum[:]) + "  " + asset + "\n")

	cached := cachedBundle{archive: archive, checksums: checksums}
	s.bundles[tag] = cached
	return cached, nil
}

func bundleBinaryName(goos string) string {
	if goos == "windows" {
		return "multica.exe"
	}
	return "multica"
}

func bundleAssetName(tag, goos, goarch string) string {
	version := strings.TrimPrefix(tag, "v")
	ext := "tar.gz"
	if goos == "windows" {
		ext = "zip"
	}
	return fmt.Sprintf("multica-cli-%s-%s-%s.%s", version, goos, goarch, ext)
}

func tarGz(binary []byte, name string) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name:     name,
		Mode:     0o755,
		Size:     int64(len(binary)),
		ModTime:  time.Unix(0, 0),
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return nil, err
	}
	if _, err := tw.Write(binary); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

var (
	tagPattern   = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)
	assetPattern = regexp.MustCompile(`^(checksums\.txt|multica-cli-[0-9]+\.[0-9]+\.[0-9]+-(darwin|linux|windows)-(amd64|arm64)\.(tar\.gz|zip)|multica_(darwin|linux|windows)_(amd64|arm64)\.(tar\.gz|zip))$`)
)

func normalizeTag(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if !tagPattern.MatchString(raw) {
		return "", false
	}
	if !strings.HasPrefix(raw, "v") {
		raw = "v" + raw
	}
	return raw, true
}

func validAssetName(name string) bool {
	return assetPattern.MatchString(name)
}

func compareTags(a, b string) int {
	av := tagParts(a)
	bv := tagParts(b)
	for i := 0; i < 3; i++ {
		if av[i] != bv[i] {
			if av[i] > bv[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func tagParts(tag string) [3]int {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		out[i], _ = strconv.Atoi(parts[i])
	}
	return out
}

func shellPreamble(releasesURL, tag string) string {
	// Respect an operator-provided mirror: the deployment defaults are
	// fallbacks, not overrides.
	return "MULTICA_RELEASE_DOWNLOAD_BASE_URL=\"${MULTICA_RELEASE_DOWNLOAD_BASE_URL:-" + releasesURL + "}\"\n" +
		"MULTICA_CLI_VERSION=\"${MULTICA_CLI_VERSION:-" + tag + "}\"\n" +
		"export MULTICA_RELEASE_DOWNLOAD_BASE_URL MULTICA_CLI_VERSION\n"
}

func powerShellPreamble(releasesURL, tag string) string {
	return "if (-not $env:MULTICA_RELEASE_DOWNLOAD_BASE_URL) { $env:MULTICA_RELEASE_DOWNLOAD_BASE_URL = \"" + releasesURL + "\" }\n" +
		"if (-not $env:MULTICA_CLI_VERSION) { $env:MULTICA_CLI_VERSION = \"" + tag + "\" }\n"
}

// insertPreamble keeps the shebang the first line so the served script stays
// executable when an operator saves it to disk instead of piping it.
func insertPreamble(script []byte, preamble string) []byte {
	if bytes.HasPrefix(script, []byte("#!")) {
		if idx := bytes.IndexByte(script, '\n'); idx >= 0 {
			out := make([]byte, 0, len(script)+len(preamble))
			out = append(out, script[:idx+1]...)
			out = append(out, preamble...)
			out = append(out, script[idx+1:]...)
			return out
		}
	}
	return append([]byte(preamble), script...)
}
