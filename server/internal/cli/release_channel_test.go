package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestParseReleaseChannel(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    ReleaseChannel
		wantErr bool
	}{
		{name: "empty means stable", input: "", want: ReleaseChannelStable},
		{name: "stable", input: "stable", want: ReleaseChannelStable},
		{name: "candidate", input: "candidate", want: ReleaseChannelCandidate},
		{name: "candidate with different case", input: "Candidate", want: ReleaseChannelCandidate},
		{name: "unknown channel", input: "nightly", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseReleaseChannel(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseReleaseChannel(%q) = %q, want an error", tt.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseReleaseChannel(%q) error = %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("ParseReleaseChannel(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestReleaseRepoUsesDefaultUnlessConfigured(t *testing.T) {
	t.Setenv(releaseRepoEnv, "")
	if got := releaseRepo(); got != defaultReleaseRepo {
		t.Fatalf("release repo = %q, want %q", got, defaultReleaseRepo)
	}

	t.Setenv(releaseRepoEnv, "example/mirror")
	if got := releaseRepo(); got != "example/mirror" {
		t.Fatalf("release repo = %q, want example/mirror", got)
	}

	// A malformed value ends up in a request path, so it is ignored rather
	// than reshaped into a different URL.
	for _, value := range []string{"not-a-repo", "owner/repo/extra", "owner repo"} {
		t.Setenv(releaseRepoEnv, value)
		if got := releaseRepo(); got != defaultReleaseRepo {
			t.Fatalf("release repo for %q = %q, want %q", value, got, defaultReleaseRepo)
		}
	}

	// Surrounding slashes are trimmed rather than rejected.
	t.Setenv(releaseRepoEnv, "/example/mirror/")
	if got := releaseRepo(); got != "example/mirror" {
		t.Fatalf("release repo = %q, want example/mirror", got)
	}
}

func TestFetchLatestReleaseInChannelStableUsesLatestEndpoint(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/multica-ai/multica/releases/latest" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GitHubRelease{TagName: "v1.2.3"})
	}))
	defer server.Close()
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	got, err := FetchLatestReleaseInChannel(ReleaseChannelStable)
	if err != nil {
		t.Fatalf("FetchLatestReleaseInChannel(stable) error = %v", err)
	}
	if got.TagName != "v1.2.3" {
		t.Fatalf("release tag = %q, want v1.2.3", got.TagName)
	}
}

func TestFetchLatestReleaseInChannelCandidatePicksNewestPrerelease(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/multica-ai/multica/releases" {
			http.NotFound(w, r)
			return
		}
		if got := r.URL.Query().Get("per_page"); got != "30" {
			t.Errorf("per_page = %q, want 30", got)
		}
		w.Header().Set("Content-Type", "application/json")
		// Newest first, the way GitHub returns them.
		_ = json.NewEncoder(w).Encode([]GitHubRelease{
			{TagName: "v1.3.0"},
			{TagName: "v1.2.4-candidate.2", Prerelease: true},
			{TagName: "v1.2.4-candidate.3", Prerelease: true, Draft: true},
			{TagName: "v1.2.3-candidate.7", Prerelease: true},
		})
	}))
	defer server.Close()
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	got, err := FetchLatestReleaseInChannel(ReleaseChannelCandidate)
	if err != nil {
		t.Fatalf("FetchLatestReleaseInChannel(candidate) error = %v", err)
	}
	if got.TagName != "v1.2.4-candidate.2" {
		t.Fatalf("release tag = %q, want v1.2.4-candidate.2", got.TagName)
	}
}

func TestFetchLatestReleaseInChannelCandidateWithoutPrereleaseFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]GitHubRelease{{TagName: "v1.3.0"}})
	}))
	defer server.Close()
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	if _, err := FetchLatestReleaseInChannel(ReleaseChannelCandidate); err == nil {
		t.Fatal("candidate channel without a pre-release returned no error")
	}
}

func TestResolveUpdateTargetPrefersExplicitVersion(t *testing.T) {
	// An explicit version must not reach the release source at all, so the
	// unset base URL would fail the request if it did.
	t.Setenv(releaseAPIBaseURLEnv, "http://127.0.0.1:1")

	got, err := ResolveUpdateTarget(ReleaseChannelCandidate, "1.2.3")
	if err != nil {
		t.Fatalf("ResolveUpdateTarget() error = %v", err)
	}
	if got != "v1.2.3" {
		t.Fatalf("target = %q, want v1.2.3", got)
	}
}

func TestResolveUpdateTargetUsesChannel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]GitHubRelease{
			{TagName: "v1.3.0"},
			{TagName: "v1.2.4-candidate.2", Prerelease: true},
		})
	}))
	defer server.Close()
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	got, err := ResolveUpdateTarget(ReleaseChannelCandidate, "")
	if err != nil {
		t.Fatalf("ResolveUpdateTarget() error = %v", err)
	}
	if got != "v1.2.4-candidate.2" {
		t.Fatalf("target = %q, want v1.2.4-candidate.2", got)
	}
}

func TestIsPrereleaseVersion(t *testing.T) {
	tests := []struct {
		version string
		want    bool
	}{
		{version: "0.14.3-candidate.1", want: true},
		{version: "v0.14.3-candidate.1", want: true},
		{version: "v0.15.0-rc.1", want: true},
		{version: "0.14.3", want: false},
		{version: "v0.14.3", want: false},
		{version: "", want: false},
		{version: "0.14", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			if got := IsPrereleaseVersion(tt.version); got != tt.want {
				t.Fatalf("IsPrereleaseVersion(%q) = %v, want %v", tt.version, got, tt.want)
			}
		})
	}
}

// tarGz builds a gzipped tar holding the given files.
func tarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}); err != nil {
			t.Fatalf("write tar header: %v", err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("write tar content: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

// fakeReleaseServer serves one release whose archive carries binaryPayload,
// so a test can drive the real download, checksum and replace path.
func fakeReleaseServer(t *testing.T, tag string, binaryPayload []byte) *httptest.Server {
	t.Helper()
	return fakeReleaseServerWithManifest(t, tag, binaryPayload, "")
}

// fakeReleaseServerWithManifest serves a release whose checksum manifest is
// replaced when manifestOverride is set, so a test can feed a bad digest.
func fakeReleaseServerWithManifest(t *testing.T, tag string, binaryPayload []byte, manifestOverride string) *httptest.Server {
	t.Helper()
	archiveName := releaseAssetCandidates(tag, runtime.GOOS, runtime.GOARCH)[0]
	archive := tarGz(t, map[string][]byte{"multica": binaryPayload})
	manifest := manifestOverride
	if manifest == "" {
		sum := sha256.Sum256(archive)
		manifest = fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), archiveName)
	}

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/tags/"+tag):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(GitHubRelease{
				TagName: tag,
				Assets: []GitHubReleaseAsset{
					{Name: archiveName, BrowserDownloadURL: server.URL + "/assets/" + archiveName},
					{Name: ChecksumManifestName, BrowserDownloadURL: server.URL + "/assets/" + ChecksumManifestName},
				},
			})
		case r.URL.Path == "/assets/"+archiveName:
			_, _ = w.Write(archive)
		case r.URL.Path == "/assets/"+ChecksumManifestName:
			_, _ = w.Write([]byte(manifest))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestInstallReleaseBinaryInstallsCandidateBuild(t *testing.T) {
	tag := "v1.2.3-candidate.1"
	payload := []byte("candidate binary")
	server := fakeReleaseServer(t, tag, payload)
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	target := filepath.Join(t.TempDir(), "multica")
	if err := os.WriteFile(target, []byte("previous binary"), 0o755); err != nil {
		t.Fatalf("seed binary: %v", err)
	}

	message, err := installReleaseBinary(target, tag, 10*time.Second)
	if err != nil {
		t.Fatalf("installReleaseBinary() error = %v", err)
	}
	if !strings.Contains(message, releaseAssetCandidates(tag, runtime.GOOS, runtime.GOARCH)[0]) {
		t.Fatalf("message = %q, want the installed asset name", message)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read installed binary: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("installed binary = %q, want %q", got, payload)
	}
}

func TestInstallReleaseBinaryInstallsPublishedBuild(t *testing.T) {
	tag := "v1.2.3"
	payload := []byte("published binary")
	server := fakeReleaseServer(t, tag, payload)
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	target := filepath.Join(t.TempDir(), "multica")
	if err := os.WriteFile(target, []byte("previous binary"), 0o755); err != nil {
		t.Fatalf("seed binary: %v", err)
	}

	if _, err := installReleaseBinary(target, tag, 10*time.Second); err != nil {
		t.Fatalf("installReleaseBinary() error = %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read installed binary: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("installed binary = %q, want %q", got, payload)
	}
}

func TestInstallReleaseBinaryRejectsCorruptedArchive(t *testing.T) {
	tag := "v1.2.3-candidate.2"
	archiveName := releaseAssetCandidates(tag, runtime.GOOS, runtime.GOARCH)[0]
	server := fakeReleaseServerWithManifest(t, tag, []byte("candidate binary"),
		"0000000000000000000000000000000000000000000000000000000000000000  "+archiveName+"\n")
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	target := filepath.Join(t.TempDir(), "multica")
	if err := os.WriteFile(target, []byte("previous binary"), 0o755); err != nil {
		t.Fatalf("seed binary: %v", err)
	}

	if _, err := installReleaseBinary(target, tag, 10*time.Second); err == nil {
		t.Fatal("installReleaseBinary() accepted a checksum mismatch")
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read binary: %v", err)
	}
	if string(got) != "previous binary" {
		t.Fatalf("binary = %q, want the previous binary untouched", got)
	}
}
