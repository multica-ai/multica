package vcs

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestListForgeRepositories(t *testing.T) {
	for _, kind := range []string{"forgejo", "gitea"} {
		t.Run(kind, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/forge/api/v1/user/repos" ||
					r.URL.Query().Get("page") != "2" || r.URL.Query().Get("limit") != "50" ||
					r.Header.Get("Authorization") != "token example" || strings.Contains(r.URL.String(), "example") {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
				// An instance can cap the page size below the requested limit.
				w.Header().Set("Link", `<https://unused.example/page>; rel="next", <https://unused.example/end>; rel="last"`)
				fmt.Fprintf(w, `[
					{"id":1,"full_name":"org/app","clone_url":"http://%[1]s/forge/org/app.git","description":"App","private":true,"owner":{"email":"omit@example.com"}},
					{"id":2,"full_name":"org/old","clone_url":"http://%[1]s/forge/org/old.git","archived":true},
					{"id":3,"full_name":"org/invalid","clone_url":"http://user:pass@%[1]s/forge/org/invalid.git"},
					{"id":4,"full_name":"org/external","clone_url":"http://other.example/forge/org/external.git"},
					{"id":5,"full_name":"org/query","clone_url":"http://%[1]s/forge/org/query.git?ref=branch"}
				]`, r.Host)
			}))
			defer srv.Close()

			provider, _ := For(kind)
			page, err := provider.(RepositoryLister).ListRepositories(t.Context(), srv.URL+"/forge/", "example", 2)
			if err != nil {
				t.Fatal(err)
			}
			if page.NextPage == nil || *page.NextPage != 3 || len(page.Repositories) != 2 || page.URLMismatchCount != 1 {
				t.Fatalf("unexpected page: %+v", page)
			}
			first := page.Repositories[0]
			if first.ID != 1 || first.FullName != "org/app" || first.CloneURL != srv.URL+"/forge/org/app.git" ||
				!first.Private || first.Description != "App" || !page.Repositories[1].Archived {
				t.Errorf("unexpected repositories: %+v", page.Repositories)
			}
			data, err := json.Marshal(page)
			if err != nil || strings.Contains(string(data), "omit@example.com") || strings.Contains(string(data), "other.example") {
				t.Errorf("expected only repository metadata: %s, %v", data, err)
			}
		})
	}
}

func TestListForgeRepositoriesNoMatches(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"empty", `[]`, 0},
		{"different origin", `[
			{"id":1,"full_name":"org/site","clone_url":"https://git.example/org/site.git"},
			{"id":2,"full_name":"org/app","clone_url":"https://git.example/org/app.git"}
		]`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.want > 0 {
					w.Header().Set("X-Total-Count", "4")
				}
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			provider, _ := For("gitea")
			page, err := provider.(RepositoryLister).ListRepositories(t.Context(), srv.URL, "example", 1)
			if err != nil {
				t.Fatal(err)
			}
			if page.URLMismatchCount != tc.want || len(page.Repositories) != 0 || (page.NextPage != nil) != (tc.want > 0) {
				t.Fatalf("unexpected page: %+v", page)
			}
		})
	}
}

func TestSameRepositoryOrigin(t *testing.T) {
	for _, tc := range []struct {
		instance string
		clone    string
		want     bool
	}{
		{"https://git.example", "https://GIT.example:443/org/app.git", true},
		{"http://git.example:80/forge", "http://git.example/forge/org/app.git", true},
		{"https://git.example", "https://git.example:8443/org/app.git", false},
		{"http://git.example:443", "https://git.example/org/app.git", false},
		{"http://gitea:3000", "https://git.example/org/app.git", false},
	} {
		instance, err := url.Parse(tc.instance)
		if err != nil {
			t.Fatal(err)
		}
		clone, err := url.Parse(tc.clone)
		if err != nil {
			t.Fatal(err)
		}
		if got := sameRepositoryOrigin(instance, clone); got != tc.want {
			t.Errorf("sameRepositoryOrigin(%q, %q) = %v, want %v", tc.instance, tc.clone, got, tc.want)
		}
	}
}

func TestForgeRepositoryPages(t *testing.T) {
	for _, tc := range []struct {
		name  string
		link  string
		total string
		n     int
		more  bool
	}{
		{"last link", `<https://forge.test/prev>; rel="prev"`, "100", 50, false},
		{"next by count", "", "101", 50, true},
		{"last by count", "", "100", 50, false},
		{"short last page with link", `<https://forge.test/prev>; rel="prev"`, "52", 2, false},
		{"ambiguous short page without link", "", "52", 2, true},
		{"capped without link", "", "9", 4, true},
		{"capped without link at apparent end", "", "75", 25, true},
		{"capped without link at actual end", "", "50", 25, false},
		{"full without headers", "", "", 50, true},
		{"short without headers", "", "", 13, false},
		{"empty", "", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("Link", tc.link)
			h.Set("X-Total-Count", tc.total)
			if got := forgeHasNextPage(h, 2, tc.n); got != tc.more {
				t.Errorf("more = %v, want %v", got, tc.more)
			}
		})
	}
}

func TestForgeRepositoryErrorsOmitResponseContent(t *testing.T) {
	for _, status := range []int{200, 401, 403, 502} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			fmt.Fprint(w, "private upstream detail")
		}))
		provider, _ := For("forgejo")
		_, err := provider.(RepositoryLister).ListRepositories(t.Context(), srv.URL, "test-token", 1)
		srv.Close()
		if err == nil || strings.Contains(err.Error(), "private upstream detail") || strings.Contains(err.Error(), "test-token") {
			t.Fatalf("status %d: unexpected error: %v", status, err)
		}
		if errors.Is(err, ErrUnauthorized) != (status == 401 || status == 403) {
			t.Errorf("status %d: wrong error class: %v", status, err)
		}
	}
}
