package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

func newSkillVersionsTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "versions"}
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().String("output", "table", "")
	return cmd
}

func newSkillGetVersionTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "get"}
	cmd.Flags().String("server-url", "", "")
	cmd.Flags().String("workspace-id", "", "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Bool("with-content", false, "")
	cmd.Flags().Int("version", 0, "")
	return cmd
}

func TestSkillVersionCommandRegistration(t *testing.T) {
	versionsCmd, _, err := skillCmd.Find([]string{"versions"})
	if err != nil {
		t.Fatalf("find skill versions subcommand: %v", err)
	}
	if versionsCmd != skillVersionsCmd {
		t.Fatalf("found command %q, want skillVersionsCmd", versionsCmd.Name())
	}
	if outFlag := versionsCmd.Flags().Lookup("output"); outFlag == nil || outFlag.DefValue != "table" {
		t.Fatalf("skill versions --output flag = %#v, want default table", outFlag)
	}

	verFlag := skillGetCmd.Flags().Lookup("version")
	if verFlag == nil || verFlag.DefValue != "0" {
		t.Fatalf("skill get --version flag = %#v, want default 0", verFlag)
	}
	if outFlag := skillGetCmd.Flags().Lookup("output"); outFlag == nil || outFlag.DefValue != "json" {
		t.Fatalf("skill get --output flag = %#v, want default json", outFlag)
	}
}

func TestRunSkillVersionsTableAndJSON(t *testing.T) {
	redirectTestHome(t, t.TempDir())

	payload := []map[string]any{
		{
			"id":                    "ver-3",
			"skill_id":              "skill-123",
			"version":               3,
			"name":                  "code-review-helper",
			"source":                "restore",
			"restored_from_version": 1,
			"created_by":            "user-2",
			"created_at":            "2026-12-23T12:00:00Z",
		},
		{
			"id":                    "ver-2",
			"skill_id":              "skill-123",
			"version":               2,
			"name":                  "code-review-helper",
			"source":                "update",
			"restored_from_version": nil,
			"created_by":            "user-1",
			"created_at":            "2026-12-22T10:30:00Z",
		},
		{
			"id":                    "ver-1",
			"skill_id":              "skill-123",
			"version":               1,
			"name":                  "code-review-helper",
			"source":                "create",
			"restored_from_version": nil,
			"created_by":            nil,
			"created_at":            "2026-12-21T08:00:00Z",
		},
	}

	var gotMethod, gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	}))
	defer srv.Close()
	setSkillServerEnv(t, srv.URL)

	t.Run("table", func(t *testing.T) {
		cmd := newSkillVersionsTestCmd()
		out, err := captureStdout(t, func() error {
			return runSkillVersions(cmd, []string{"skill-123"})
		})
		if err != nil {
			t.Fatalf("runSkillVersions table: %v", err)
		}
		if gotMethod != http.MethodGet || gotPath != "/api/skills/skill-123/versions" || gotQuery != "" {
			t.Fatalf("request = %s %s?%s, want GET /api/skills/skill-123/versions", gotMethod, gotPath, gotQuery)
		}

		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 4 {
			t.Fatalf("expected 4 table lines (header + 3 rows), got %d:\n%s", len(lines), out)
		}
		for _, col := range []string{"VERSION", "SOURCE", "RESTORED_FROM", "CREATED_BY", "CREATED_AT"} {
			if !strings.Contains(lines[0], col) {
				t.Errorf("header %q missing %q", lines[0], col)
			}
		}
		if !strings.Contains(lines[1], "3") || !strings.Contains(lines[1], "restore") || !strings.Contains(lines[1], "1") || !strings.Contains(lines[1], "user-2") || !strings.Contains(lines[1], "2026-12-23T12:00:00Z") {
			t.Errorf("row 1 = %q", lines[1])
		}
		if !strings.Contains(lines[2], "2") || !strings.Contains(lines[2], "update") || !strings.Contains(lines[2], "user-1") {
			t.Errorf("row 2 = %q", lines[2])
		}
		if strings.Contains(out, "<nil>") {
			t.Errorf("table rendered <nil>:\n%s", out)
		}
	})

	t.Run("json", func(t *testing.T) {
		cmd := newSkillVersionsTestCmd()
		_ = cmd.Flags().Set("output", "json")
		out, err := captureStdout(t, func() error {
			return runSkillVersions(cmd, []string{"skill-123"})
		})
		if err != nil {
			t.Fatalf("runSkillVersions json: %v", err)
		}

		var got []map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("decode JSON %q: %v", out, err)
		}
		if len(got) != 3 {
			t.Fatalf("len(got) = %d, want 3", len(got))
		}
		if got[0]["version"] != float64(3) || got[0]["source"] != "restore" || got[0]["restored_from_version"] != float64(1) {
			t.Fatalf("got[0] = %#v", got[0])
		}
		if _, hasKey := got[1]["restored_from_version"]; !hasKey || got[1]["restored_from_version"] != nil {
			t.Fatalf("got[1].restored_from_version = %#v, want explicit null", got[1]["restored_from_version"])
		}
	})
}

func TestRunSkillVersionsEmptyHistoryReturnsEmptyJSONArray(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"empty_array", `[]`},
		{"null_body", `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/skills/skill-empty/versions" {
					t.Errorf("path = %q, want /api/skills/skill-empty/versions", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			setSkillServerEnv(t, srv.URL)

			cmd := newSkillVersionsTestCmd()
			_ = cmd.Flags().Set("output", "json")
			out, err := captureStdout(t, func() error {
				return runSkillVersions(cmd, []string{"skill-empty"})
			})
			if err != nil {
				t.Fatalf("runSkillVersions: %v", err)
			}
			if strings.TrimSpace(out) != "[]" {
				t.Fatalf("stdout = %q, want []", strings.TrimSpace(out))
			}

			tableCmd := newSkillVersionsTestCmd()
			tableOut, err := captureStdout(t, func() error {
				return runSkillVersions(tableCmd, []string{"skill-empty"})
			})
			if err != nil {
				t.Fatalf("runSkillVersions table: %v", err)
			}
			if !strings.Contains(tableOut, "VERSION") || !strings.Contains(tableOut, "CREATED_AT") {
				t.Fatalf("expected header row in empty table output, got %q", tableOut)
			}
		})
	}
}

func TestRunSkillVersionsRejectsInvalidOutputWithoutRequest(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("no HTTP request expected for invalid --output, got %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()
	setSkillServerEnv(t, srv.URL)

	cmd := newSkillVersionsTestCmd()
	_ = cmd.Flags().Set("output", "yaml")
	err := runSkillVersions(cmd, []string{"skill-123"})
	if err == nil || !strings.Contains(err.Error(), "--output") {
		t.Fatalf("err = %v, want invalid --output error", err)
	}
}

func TestRunSkillGetVersionSnapshotAndWithContent(t *testing.T) {
	snapshot := map[string]any{
		"id":                    "ver-2",
		"skill_id":              "skill-123",
		"version":               2,
		"name":                  "code-review-helper",
		"description":           "Review helper v2",
		"source":                "update",
		"restored_from_version": nil,
		"created_by":            "user-1",
		"created_at":            "2026-12-22T10:30:00Z",
		"content":               "# SKILL.md body at v2\n",
		"files": []map[string]any{
			{"path": "scripts/check.py", "content": "print('v2')\n"},
			{"path": "references/rules.md", "content": "rule 1\n"},
		},
	}

	for _, tc := range []struct {
		name        string
		withContent bool
	}{
		{"version_only", false},
		{"version_with_content", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			var gotMethod, gotPath, gotQuery string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotQuery = r.URL.RawQuery
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(snapshot)
			}))
			defer srv.Close()
			setSkillServerEnv(t, srv.URL)

			cmd := newSkillGetVersionTestCmd()
			_ = cmd.Flags().Set("version", "2")
			if tc.withContent {
				_ = cmd.Flags().Set("with-content", "true")
			}

			out, err := captureStdout(t, func() error {
				return runSkillGet(cmd, []string{"skill-123"})
			})
			if err != nil {
				t.Fatalf("runSkillGet --version 2: %v", err)
			}
			if gotMethod != http.MethodGet || gotPath != "/api/skills/skill-123/versions/2" || gotQuery != "" {
				t.Fatalf("request = %s %s?%s, want GET /api/skills/skill-123/versions/2", gotMethod, gotPath, gotQuery)
			}

			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("decode JSON %q: %v", out, err)
			}
			if got["skill_id"] != "skill-123" || got["version"] != float64(2) || got["name"] != "code-review-helper" {
				t.Fatalf("snapshot metadata = %#v", got)
			}
			if got["content"] != "# SKILL.md body at v2\n" {
				t.Fatalf("content = %#v", got["content"])
			}
			files, ok := got["files"].([]any)
			if !ok || len(files) != 2 {
				t.Fatalf("files = %#v, want 2 files", got["files"])
			}
		})
	}
}

func TestRunSkillGetVersionTableOutput(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/skills/skill-123/versions/4" {
			t.Errorf("path = %q, want /api/skills/skill-123/versions/4", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "ver-4",
			"skill_id":    "skill-123",
			"version":     4,
			"name":        "code-review-helper",
			"description": "Frozen snapshot",
			"source":      "update",
			"created_at":  "2026-12-23T12:00:00Z",
			"content":     "# body",
			"files": []map[string]any{
				{"path": "a.py", "content": "1"},
				{"path": "b.md", "content": "2"},
			},
		})
	}))
	defer srv.Close()
	setSkillServerEnv(t, srv.URL)

	cmd := newSkillGetVersionTestCmd()
	_ = cmd.Flags().Set("version", "4")
	_ = cmd.Flags().Set("output", "table")

	out, err := captureStdout(t, func() error {
		return runSkillGet(cmd, []string{"skill-123"})
	})
	if err != nil {
		t.Fatalf("runSkillGet --version 4 --output table: %v", err)
	}
	for _, want := range []string{"SKILL_ID", "VERSION", "NAME", "DESCRIPTION", "SOURCE", "FILES", "CREATED_AT", "skill-123", "4", "code-review-helper", "Frozen snapshot", "update", "2", "2026-12-23T12:00:00Z"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
}

func TestRunSkillGetVersionRejectsInvalidFlagsWithoutRequest(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("no HTTP request expected, got %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()
	setSkillServerEnv(t, srv.URL)

	for _, tc := range []struct {
		name    string
		version string
		output  string
		wantErr string
	}{
		{"zero_version", "0", "json", "--version"},
		{"negative_version", "-1", "json", "--version"},
		{"invalid_output", "2", "yaml", "--output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newSkillGetVersionTestCmd()
			_ = cmd.Flags().Set("version", tc.version)
			_ = cmd.Flags().Set("output", tc.output)

			err := runSkillGet(cmd, []string{"skill-123"})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestRunSkillGetVersionPropagatesServerNotFound(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	setEnglishLocale(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"skill version not found"}`))
	}))
	defer srv.Close()
	setSkillServerEnv(t, srv.URL)

	cmd := newSkillGetVersionTestCmd()
	_ = cmd.Flags().Set("version", "99")
	err := runSkillGet(cmd, []string{"skill-123"})
	if err == nil {
		t.Fatal("expected error for 404 version")
	}
	var httpErr *cli.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		t.Fatalf("err = %v, want wrapped 404 HTTPError", err)
	}
	if msg := cli.ServerMessage(err); msg != "skill version not found" {
		t.Fatalf("ServerMessage(err) = %q, want %q", msg, "skill version not found")
	}
	if formatted := cli.FormatError(err, false); !strings.Contains(formatted, "not found") {
		t.Fatalf("FormatError(err, false) = %q, want not-found guidance", formatted)
	}
}

func TestRunSkillGetWithoutVersionPreservesDefaultBehavior(t *testing.T) {
	for _, tc := range []struct {
		name        string
		withContent bool
		wantQuery   string
	}{
		{"metadata_default", false, "include=metadata"},
		{"with_content", true, "include=content"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			var gotPath, gotQuery string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotQuery = r.URL.RawQuery
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":       "skill-123",
					"name":     "code-review-helper",
					"revision": 5,
				})
			}))
			defer srv.Close()
			setSkillServerEnv(t, srv.URL)

			cmd := newSkillGetVersionTestCmd()
			if tc.withContent {
				_ = cmd.Flags().Set("with-content", "true")
			}

			out, err := captureStdout(t, func() error {
				return runSkillGet(cmd, []string{"skill-123"})
			})
			if err != nil {
				t.Fatalf("runSkillGet: %v", err)
			}
			if gotPath != "/api/skills/skill-123" || gotQuery != tc.wantQuery {
				t.Fatalf("request = %s?%s, want /api/skills/skill-123?%s", gotPath, gotQuery, tc.wantQuery)
			}
			if !strings.Contains(out, `"id": "skill-123"`) {
				t.Fatalf("unexpected output: %q", out)
			}
		})
	}
}
