package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReleaseSourceDefaultsToGitHub(t *testing.T) {
	t.Setenv(releaseAPIBaseURLEnv, "")
	t.Setenv(releaseDownloadBaseURLEnv, "")

	if got := releaseAPIBaseURL(); got != "" {
		t.Fatalf("release API base URL = %q, want none", got)
	}
	if got := releaseAssetDownloadURL("archive.tar.gz", "v1.2.3", "https://github.example/archive.tar.gz"); got != "https://github.example/archive.tar.gz" {
		t.Fatalf("fallback download URL = %q", got)
	}
}

func TestReleaseSourceOverridesGitHub(t *testing.T) {
	t.Setenv(releaseAPIBaseURLEnv, "https://mirror.example/api/")
	t.Setenv(releaseDownloadBaseURLEnv, "https://mirror.example/releases/")

	if got := releaseAPIBaseURL(); got != "https://mirror.example/api" {
		t.Fatalf("release API base URL = %q", got)
	}
	if got := releaseAssetDownloadURL("multica-cli-1.2.3-linux-amd64.tar.gz", "v1.2.3", "https://github.example/archive.tar.gz"); got != "https://mirror.example/releases/v1.2.3/multica-cli-1.2.3-linux-amd64.tar.gz" {
		t.Fatalf("mirror download URL = %q", got)
	}
}

func TestFetchLatestReleaseUsesConfiguredAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/multica-ai/multica/releases/latest" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GitHubRelease{TagName: "v9.8.7"})
	}))
	defer server.Close()
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	got, err := FetchLatestRelease()
	if err != nil {
		t.Fatalf("FetchLatestRelease() error = %v", err)
	}
	if got.TagName != "v9.8.7" {
		t.Fatalf("release tag = %q, want v9.8.7", got.TagName)
	}
}

// useReleasesPage serves the public releases page from handler, with no release
// API or artifact mirror configured.
func useReleasesPage(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	previous := releasesPageURL
	releasesPageURL = server.URL + "/multica-ai/multica/releases"
	t.Cleanup(func() { releasesPageURL = previous })
	t.Setenv(releaseAPIBaseURLEnv, "")
	t.Setenv(releaseDownloadBaseURLEnv, "")
	return server
}

func TestFetchLatestReleaseReadsReleasesPageRedirect(t *testing.T) {
	const latest = "/multica-ai/multica/releases/latest"
	tests := []struct {
		name      string
		redirects map[string]string
		status    int
		want      string
		wantErr   string
	}{
		{
			name:      "redirect to the latest tag",
			redirects: map[string]string{latest: "/multica-ai/multica/releases/tag/v9.8.7"},
			want:      "v9.8.7",
		},
		{
			name: "renamed repository",
			redirects: map[string]string{
				latest:                      "/new/name/releases/latest",
				"/new/name/releases/latest": "/new/name/releases/tag/v9.8.7",
			},
			want: "v9.8.7",
		},
		{name: "page without a redirect", wantErr: "returned 200"},
		{
			name:      "no releases",
			redirects: map[string]string{latest: "/multica-ai/multica/releases"},
			wantErr:   "returned 200",
		},
		{
			name:      "tag that is not a release",
			redirects: map[string]string{latest: "/multica-ai/multica/releases/tag/nightly"},
			wantErr:   "without redirecting to a release",
		},
		{
			name:      "path below a tag",
			redirects: map[string]string{latest: "/multica-ai/multica/releases/tag/v9.8.7/assets"},
			wantErr:   "without redirecting to a release",
		},
		{
			name:      "redirect loop",
			redirects: map[string]string{latest: latest},
			wantErr:   "stopped after 10 redirects",
		},
		{
			name:      "space inside the tag",
			redirects: map[string]string{latest: "/multica-ai/multica/releases/tag/v%209.8.7"},
			wantErr:   "without redirecting to a release",
		},
		{
			name:      "uppercase tag",
			redirects: map[string]string{latest: "/multica-ai/multica/releases/tag/V9.8.7"},
			wantErr:   "without redirecting to a release",
		},
		{
			name:      "tag only in the query",
			redirects: map[string]string{latest: "/login?return_to=/multica-ai/multica/releases/tag/v9.8.7"},
			wantErr:   "without redirecting to a release",
		},
		{
			name:      "tag on another site",
			redirects: map[string]string{latest: "https://other.example/multica-ai/multica/releases/tag/v9.8.7"},
			wantErr:   "another site",
		},
		{
			name:      "error status with a tag location",
			redirects: map[string]string{latest: "/multica-ai/multica/releases/tag/v9.8.7"},
			status:    http.StatusForbidden,
			wantErr:   "returned 403",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useReleasesPage(t, func(w http.ResponseWriter, r *http.Request) {
				if location, ok := tt.redirects[r.URL.Path]; ok {
					w.Header().Set("Location", location)
					if tt.status == 0 {
						tt.status = http.StatusFound
					}
					w.WriteHeader(tt.status)
				}
			})

			got, err := FetchLatestRelease()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("FetchLatestRelease() = %+v, %v; want error containing %q", got, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("FetchLatestRelease() error = %v", err)
			}
			if got.TagName != tt.want {
				t.Fatalf("release tag = %q, want %q", got.TagName, tt.want)
			}
		})
	}
}

func TestResolveReleaseArchiveFromReleasesPage(t *testing.T) {
	const (
		versioned = "multica-cli-1.2.3-linux-amd64.tar.gz"
		legacy    = "multica_linux_amd64.tar.gz"
	)
	tests := []struct {
		name     string
		manifest string
		want     releaseArchive
		wantErr  string
	}{
		{name: "prefers the versioned name", manifest: "aaa  " + legacy + "\nbbb  " + versioned + "\n", want: releaseArchive{name: versioned, sha256: "bbb"}},
		{name: "older release with only the legacy name", manifest: "aaa  " + legacy + "\n", want: releaseArchive{name: legacy, sha256: "aaa"}},
		{name: "no archive for the platform", manifest: "aaa  multica_linux_arm64.tar.gz\n", wantErr: "no entry for linux/amd64"},
		{
			name:     "unreadable manifest does not fall back to the legacy name",
			manifest: "aaa  " + legacy + "\n" + strings.Repeat("x", 64*1024) + "\nbbb  " + versioned + "\n",
			wantErr:  "read checksum manifest",
		},
		{name: "missing manifest", wantErr: "download checksum manifest: HTTP 404"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serve := func(prefix string) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != prefix+"/v1.2.3/checksums.txt" || tt.manifest == "" {
						http.NotFound(w, r)
						return
					}
					_, _ = w.Write([]byte(tt.manifest))
				}
			}
			check := func(t *testing.T, base string) {
				t.Helper()
				got, err := resolveReleaseArchive("v1.2.3", "linux", "amd64", time.Minute)
				if tt.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
						t.Fatalf("resolveReleaseArchive() = %+v, %v; want error containing %q", got, err, tt.wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("resolveReleaseArchive() error = %v", err)
				}
				want := tt.want
				want.url = base + "/v1.2.3/" + want.name
				if *got != want {
					t.Fatalf("resolveReleaseArchive() = %+v, want %+v", *got, want)
				}
			}

			t.Run("github", func(t *testing.T) {
				useReleasesPage(t, serve("/multica-ai/multica/releases/download"))
				check(t, releasesPageURL+"/download")
			})
			t.Run("artifact mirror only", func(t *testing.T) {
				useReleasesPage(t, func(w http.ResponseWriter, r *http.Request) {
					t.Errorf("artifact request %s went to GitHub instead of the mirror", r.URL.Path)
				})
				mirror := httptest.NewServer(serve("/mirror"))
				defer mirror.Close()
				t.Setenv(releaseDownloadBaseURLEnv, mirror.URL+"/mirror")
				check(t, mirror.URL+"/mirror")
			})
		})
	}
}

func TestResolveReleaseArchiveUsesConfiguredAPI(t *testing.T) {
	const asset = "multica-cli-1.2.3-linux-amd64.tar.gz"
	useReleasesPage(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request %s went to the releases page instead of the configured API", r.URL.Path)
	})
	var api *httptest.Server
	api = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/multica-ai/multica/releases/tags/v1.2.3":
			_ = json.NewEncoder(w).Encode(GitHubRelease{TagName: "v1.2.3", Assets: []GitHubReleaseAsset{
				{Name: asset, BrowserDownloadURL: api.URL + "/files/archive"},
				{Name: ChecksumManifestName, BrowserDownloadURL: api.URL + "/files/sums"},
			}})
		case "/files/sums":
			_, _ = w.Write([]byte("abc  " + asset + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	t.Setenv(releaseAPIBaseURLEnv, api.URL)

	got, err := resolveReleaseArchive("v1.2.3", "linux", "amd64", time.Minute)
	if err != nil {
		t.Fatalf("resolveReleaseArchive() error = %v", err)
	}
	want := releaseArchive{name: asset, url: api.URL + "/files/archive", sha256: "abc"}
	if *got != want {
		t.Fatalf("resolveReleaseArchive() = %+v, want %+v", *got, want)
	}
}
