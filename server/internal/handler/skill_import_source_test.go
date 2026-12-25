package handler

import (
	"net/http"
	"strings"
	"testing"
)

func TestDetectImportSource_HTTPSchemeCase(t *testing.T) {
	sources := []struct {
		host, path string
		source     importSource
	}{
		{"GiThUb.CoM", "/Acme/Skills/tree/Feature/Review", sourceGitHub},
		{"Skills.Sh", "/Acme/Skills/Review", sourceSkillsSh},
		{"ClawHub.Ai", "/Acme/Review", sourceClawHub},
	}
	for _, source := range sources {
		for _, scheme := range []string{"https://", "HTTPS://", "HtTpS://", "http://", "HTTP://", ""} {
			t.Run(source.host+"/"+scheme, func(t *testing.T) {
				raw := scheme + source.host + source.path
				got, normalized, err := detectImportSource("  " + raw + "  ")
				if err != nil {
					t.Fatalf("detectImportSource(%q): %v", raw, err)
				}
				if got != source.source {
					t.Fatalf("source=%v, want %v", got, source.source)
				}
				want := raw
				if scheme == "" {
					want = "https://" + raw
				}
				if normalized != want {
					t.Fatalf("normalized=%q, want %q (preserve host, repository, ref and file path case)", normalized, want)
				}
				if !strings.HasSuffix(normalized, source.path) {
					t.Fatalf("source path changed: %q", normalized)
				}
			})
		}
	}
}

func TestDetectImportSource_HTTPSchemeCaseKeepsSourceRestrictions(t *testing.T) {
	for _, raw := range []string{
		"HTTPS://git.example.com/Acme/Skills",
		"HTTPS://github.com.evil.test/Acme/Skills",
		"HTTPS://github.com@evil.test/Acme/Skills",
		"ssh://git@git.example.com/Acme/Skills.git",
		"FTP://github.com/Acme/Skills",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, _, err := detectImportSource(raw); err == nil {
				t.Fatalf("unsupported source accepted: %q", raw)
			}
		})
	}
}

func TestDetectImportSource_HTTPSchemeCasePreservesGitHubFetch(t *testing.T) {
	client, _ := newGitHubFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Test-Original-Host") {
		case "api.github.com":
			switch r.URL.Path {
			case "/repos/Acme/Skills/commits/Feature":
				_, _ = w.Write([]byte("deadbeef"))
			case "/repos/Acme/Skills/contents/Guides/Review":
				if r.URL.Query().Get("ref") != "Feature" {
					t.Errorf("ref case changed: %q", r.URL.Query().Get("ref"))
				}
				writeJSON(w, http.StatusOK, []githubContentEntry{})
			default:
				http.NotFound(w, r)
			}
		case "raw.githubusercontent.com":
			if r.URL.Path == "/Acme/Skills/Feature/Guides/Review/SKILL.md" {
				_, _ = w.Write([]byte("---\nname: review-helper\n---\nSynthetic review instructions."))
				return
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	source, normalized, err := detectImportSource("HTTPS://GitHub.Com/Acme/Skills/blob/Feature/Guides/Review/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if source != sourceGitHub {
		t.Fatalf("source = %v, want GitHub", source)
	}
	imported, err := fetchFromGitHub(t.Context(), client, normalized)
	if err != nil {
		t.Fatal(err)
	}
	if imported.name != "review-helper" || imported.origin["path"] != "Guides/Review" || imported.origin["ref"] != "Feature" {
		t.Fatalf("import lost source case: name=%q origin=%v", imported.name, imported.origin)
	}
}
