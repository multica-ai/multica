package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReleaseSourceDefaultsToGitHub(t *testing.T) {
	t.Setenv(releaseAPIBaseURLEnv, "")
	t.Setenv(releaseDownloadBaseURLEnv, "")

	if got := releaseAPIBaseURL(); got != defaultReleaseAPIBaseURL {
		t.Fatalf("release API base URL = %q, want %q", got, defaultReleaseAPIBaseURL)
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

func TestAddReleaseAPIAuthHeaderUsesGitHubToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_github_token")
	t.Setenv("GH_TOKEN", "ghp_gh_token")
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/multica-ai/multica/releases/latest", nil)
	if err != nil {
		t.Fatal(err)
	}
	addReleaseAPIAuthHeader(req)
	if got := req.Header.Get("Authorization"); got != "Bearer ghp_github_token" {
		t.Fatalf("Authorization = %q, want Bearer GITHUB_TOKEN", got)
	}
}

func TestAddReleaseAPIAuthHeaderFallsBackToGHToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "ghp_gh_token")
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/multica-ai/multica/releases/latest", nil)
	if err != nil {
		t.Fatal(err)
	}
	addReleaseAPIAuthHeader(req)
	if got := req.Header.Get("Authorization"); got != "Bearer ghp_gh_token" {
		t.Fatalf("Authorization = %q, want Bearer GH_TOKEN", got)
	}
}

func TestAddReleaseAPIAuthHeaderSkipsWithoutToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/multica-ai/multica/releases/latest", nil)
	if err != nil {
		t.Fatal(err)
	}
	addReleaseAPIAuthHeader(req)
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization = %q, want empty", got)
	}
}

func TestAddReleaseAPIAuthHeaderNeverSendsTokenToMirror(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_github_token")
	t.Setenv("GH_TOKEN", "ghp_gh_token")
	for _, rawURL := range []string{
		"https://mirror.example/repos/multica-ai/multica/releases/latest",
		"https://api.github.com.evil.example/repos/multica-ai/multica/releases/latest",
		"http://127.0.0.1:8080/repos/multica-ai/multica/releases/latest",
	} {
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		addReleaseAPIAuthHeader(req)
		if got := req.Header.Get("Authorization"); got != "" {
			t.Fatalf("%s: Authorization = %q, want empty", rawURL, got)
		}
	}
}

func TestFetchLatestReleaseDoesNotSendTokenToMirror(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("mirror received Authorization = %q, want empty", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GitHubRelease{TagName: "v9.8.7"})
	}))
	defer server.Close()
	t.Setenv("GITHUB_TOKEN", "ghp_github_token")
	t.Setenv("GH_TOKEN", "ghp_gh_token")
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	if _, err := FetchLatestRelease(); err != nil {
		t.Fatalf("FetchLatestRelease() error = %v", err)
	}
}
