package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/cli"
)

const manifestGitHub = `{"source":"github","url":"https://github.com/acme/tools/tree/main/skills/review"}`
const manifestSample = `{"skills":[` + manifestGitHub + `,
	{"url":"https://skills.sh/acme/repo/notes","source":"skills_sh"},
	{"source":"clawhub","url":"https://clawhub.ai/acme/check"}]}`

func TestSkillManifestURLs(t *testing.T) {
	for _, tt := range []struct {
		source, url string
		valid       bool
	}{
		{"github", "HTTPS://www.GitHub.com/Owner/Repo.git/", true},
		{"github", "https://github.com/o/r/tree/release/v2/dir", true},
		{"github", "https://github.com/o/r/blob/main/SKILL.md", true},
		{"clawhub", "https://clawhub.ai/slug", true},
		{"skills_sh", "https://skills.sh/o/r/skill", true},
		{"github", "https://github.com/o", false},
		{"github", "https://github.com/o/r/tree", false},
		{"github", "https://github.com/o/r/blob/SKILL.md", false},
		{"github", "https://github.com/o/r/blob/main/file", false},
		{"github", "https://github.com/o/r/issues/1", false},
		{"github", "https://github.com/o/r/tree/main//path", false},
		{"github", "https://github.com/o/r/tree/main/../other", false},
		{"github", "https://github.com/o/r/tree/main/%2e%2e", false},
		{"github", "https://github.com/o/r/tree/main/$(command)", false},
		{"github", "github.com/o/r", false},
		{"github", "http://github.com/o/r", false},
		{"github", "https://github.com:443/o/r", false},
		{"github", "https://github.com.example.org/o/r", false},
		{"github", "https://github.com/o/r#token", false},
		{"github", "https://github.com/o/r?token=secret", false},
		{"skills_sh", "https://skills.sh/o/r", false},
		{"clawhub", "https://clawhub.ai/", false},
		{"clawhub", "https://clawhub.ai/o/r/skill", false},
		{"clawhub", "https://github.com/o/r", false},
		{"local", "file:///skills/example", false},
		{"unknown", "https://github.com/o/r", false},
	} {
		if (skillManifestEntry{tt.source, tt.url}).validURL() != tt.valid {
			t.Errorf("unexpected validation for %s %q", tt.source, tt.url)
		}
	}
}

func TestSkillManifestLimits(t *testing.T) {
	data := `{"skills":[` + strings.Repeat(manifestGitHub+",", maxSkillManifestEntries-1) + manifestGitHub + `]}`
	path := filepath.Join(t.TempDir(), "skills.json")
	data += strings.Repeat(" ", maxSkillManifestBytes-len(data))
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := readSkillManifest(path)
	if err != nil || len(entries) != maxSkillManifestEntries {
		t.Fatalf("got %d entries, err %v", len(entries), err)
	}
}

// A bad last row must prevent even the first POST, including with overwrite.
func TestSkillManifestRejectsBeforeWriting(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(500)
	}))
	defer srv.Close()
	setSkillServerEnv(t, srv.URL)
	last := func(entry string) string { return `{"skills":[` + manifestGitHub + "," + entry + `]}` }
	for _, data := range []string{
		"", "null", "[]", `{"skills":null}`, `{"skills":[]}`, manifestSample + "{}",
		`{"skills":[], "skills":[` + manifestGitHub + `]}`,
		`{"skills":[` + manifestGitHub + `],"extra":true}`,
		`{"skills":[` + strings.Repeat(manifestGitHub+",", maxSkillManifestEntries) + manifestGitHub + `]}`,
		manifestSample + strings.Repeat(" ", maxSkillManifestBytes),
		last("null"), last("{}"), last("[]"), last(`{"source": 1}`),
		last(`{"source":"github","url":"  "}`),
		last(`{"source":"github","url":"https://user:secret@github.com/o/r"}`),
		last(`{"source":"github","url":"https://github.com/o/r","dir":"."}`),
		last(`{"source":"github","url":"https://github.com/o/r","on_conflict":"overwrite"}`),
		last(`{"source":"github","url":"secret","\u0075rl":"https://github.com/o/r"}`),
		last(`{"Source":"github","url":"https://github.com/o/r"}`),
		last(`{"source":"clawhub","url":"https://github.com/o/r"}`),
		last(`{"source":"github","url":"https://github.com/o/r/tree"}`),
	} {
		out, err := executeManifest(t, t.Context(), data, "--on-conflict", "overwrite")
		if err == nil || out != "" || strings.Contains(err.Error(), "secret") {
			t.Fatalf("manifest %.120q: output %q, err %v", data, out, err)
		}
	}
	for _, flag := range []string{"--url=", "--file=abc", "--dir=.", "--output=csv", "--on-conflict=no"} {
		if _, err := executeManifest(t, t.Context(), manifestSample, flag); err == nil {
			t.Errorf("accepted %s", flag)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid manifests caused %d requests", calls.Load())
	}
}

func executeManifest(t *testing.T, ctx context.Context, data string, args ...string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := newSkillImportTestCmd()
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("dir", "", "")
	cmd.Flags().String("manifest", "", "")
	cmd.SetContext(ctx)
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.ParseFlags(append([]string{"--manifest", path}, args...)); err != nil {
		t.Fatal(err)
	}
	err := runSkillImport(cmd, cmd.Flags().Args())
	return out.String(), err
}

func TestSkillManifestOrderedResults(t *testing.T) {
	const legacy = `{"id":"old","name":"old","content":"secret"}`
	const created = `{"status":"created","skill":{"id":"new","name":"new","config":{"origin":"secret"}}}`
	const skipped = `{"status":"skipped","existing_skill":{"id":"existing","name":"one"}}`
	const conflict = `{"status":"conflict","existing_skill":{"id":"existing","name":"one"}}`
	const legacyConflict = `{"error":"duplicate","existing_skill":{"id":"existing","name":"one"}}`
	const denied = `{"status":"failed","reason":"https://user:secret@github.com/o/r","existing_skill":{"id":"existing","name":"one"}}`
	urls := []string{"https://github.com/acme/tools/tree/main/skills/review", "https://skills.sh/acme/repo/notes", "https://clawhub.ai/acme/check"}
	for _, tt := range []struct {
		name, policy string
		code         int
		body, status string
		exit         int
	}{
		{"skip and continue", "skip", 200, skipped, "skipped", 0},
		{"rename", "rename", 201, created, "created", 0},
		{"overwrite", "overwrite", 200, `{"status":"updated","skill":{"id":"existing","name":"one"}}`, "updated", 0},
		{"default", "fail", 409, conflict, "conflict", 1},
		{"legacy", "skip", 409, legacyConflict, "conflict", 1},
		{"plain conflict", "fail", 409, "duplicate", "conflict", 1},
		{"forbidden", "overwrite", 403, denied, "failed", 3},
		{"source error", "fail", 422, `{"error":"secret"}`, "failed", 5},
		{"upstream error", "fail", 502, `{"error":"secret"}`, "failed", 1},
		{"failed in 200", "fail", 200, denied, "failed", 1},
		{"conflict in 200", "fail", 200, conflict, "conflict", 1},
		{"redact name", "fail", 201, `{"status":"created","skill":{"id":"one","name":"https://u:secret@github.com/o/r"}}`, "created", 0},
		{"redact conflict", "fail", 409, `{"existing_skill":{"id":"existing","name":"https://github.com/o/r?token=secret"}}`, "conflict", 1},
		{"missing skip identity", "skip", 200, `{"status":"skipped"}`, "failed", 1},
		{"blank identity", "fail", 200, `{"id":" ","name":"one"}`, "failed", 1},
		{"missing identity", "fail", 201, `{"status":"created"}`, "failed", 1},
		{"invalid response", "fail", 200, "null", "failed", 1},
		{"unknown status", "fail", 200, `{"status":"secret"}`, "failed", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(calls.Add(1)) - 1
				var body map[string]string
				if i >= len(urls) || r.Method != "POST" || r.URL.Path != "/api/skills/import" ||
					json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 2 ||
					body["url"] != urls[i] || body["on_conflict"] != tt.policy {
					t.Errorf("unexpected request %d: %s %s %v", i, r.Method, r.URL, body)
					w.WriteHeader(500)
					return
				}
				w.WriteHeader([]int{201, tt.code, 201}[i])
				fmt.Fprint(w, []string{legacy, tt.body, created}[i])
			}))
			defer srv.Close()
			setSkillServerEnv(t, srv.URL)
			var flags []string
			if tt.policy != "fail" {
				flags = []string{"--on-conflict", tt.policy}
			}
			out, err := executeManifest(t, t.Context(), manifestSample, flags...)
			if cli.ExitCodeFor(err) != tt.exit || strings.Contains(out+fmt.Sprint(err), "secret") {
				t.Fatalf("output %s, err %v", out, err)
			}
			var got struct{ Results []manifestResult }
			if json.Unmarshal([]byte(out), &got) != nil || len(got.Results) != 3 {
				t.Fatalf("expected one JSON report, got %s", out)
			}
			first, middle, last := got.Results[0], got.Results[1], got.Results[2]
			if first.Status != "created" || first.Skill == nil || first.Skill.ID != "old" ||
				middle.Status != tt.status || middle.Source != "skills_sh" || middle.Index != 2 ||
				(tt.exit == 0 && (last.Status != "created" || calls.Load() != 3)) ||
				(tt.exit != 0 && (last.Status != "not_attempted" || calls.Load() != 2)) {
				t.Fatalf("%d requests, got %s", calls.Load(), out)
			}
			if strings.Contains(tt.body, "existing_skill") && (middle.Existing == nil || middle.Existing.ID != "existing") {
				t.Errorf("lost existing skill: %s", out)
			}
		})
	}
}

func TestSkillManifestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		cancel()
	}))
	defer srv.Close()
	setSkillServerEnv(t, srv.URL)
	out, err := executeManifest(t, ctx, manifestSample, "--output", "table")
	if err == nil || calls.Load() != 1 || !strings.Contains(out, "failed") || strings.Count(out, "not_attempted") != 2 {
		t.Fatalf("%d requests, got %s, err %v", calls.Load(), out, err)
	}
	out, err = executeManifest(t, ctx, manifestSample)
	if err == nil || calls.Load() != 1 || strings.Count(out, "not_attempted") != 3 {
		t.Fatalf("canceled before start: %d requests, got %s, err %v", calls.Load(), out, err)
	}
}
