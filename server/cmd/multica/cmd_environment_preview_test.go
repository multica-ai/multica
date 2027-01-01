package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const previewOrigin = "https://env-245d40eabc27432295d65597d5d99911.preview.example.org"

func previewFixture() (previewEnvironment, previewRow) {
	local := previewEnvironment{
		daemonEnvironment: daemonEnvironment{Key: "repo:web", Name: "web", URL: "http://localhost:41000/demo%20app?token=private#secret", Port: 41000, State: "running", StartedAt: time.Unix(1710000000, 123456789).UTC()},
		IssueID:           "ea4963ce-63c8-422b-bc8e-714ade5ac89b", TaskID: "task", Source: "config", Kind: "server",
	}
	row := previewRow{previewEnvironment: local, ID: "245d40ea-bc27-4322-95d6-5597d5d99911", LocalKey: local.Key}
	row.URL = previewOrigin + "/demo%20app?token=private#secret"
	row.StartedAt = local.StartedAt.Truncate(time.Second)
	return local, row
}

func TestEnvironmentPreview(t *testing.T) {
	local, row := previewFixture()
	fakeEnvironmentDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/environments/list" || r.Header.Get("Authorization") != "Bearer mat_task" {
			t.Error("expected task-scoped daemon lookup")
		}
		json.NewEncoder(w).Encode(map[string]any{"environments": []previewEnvironment{local}})
	})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/issues/"+local.IssueID+"/environments" || r.Header.Get("Authorization") != "Bearer mat_task" || r.Header.Get("X-Workspace-ID") != "workspace" {
			t.Error("expected scoped issue lookup")
		}
		json.NewEncoder(w).Encode(map[string]any{"environments": []previewRow{row}})
	}))
	defer api.Close()
	t.Setenv("MULTICA_SERVER_URL", api.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "workspace")
	cmd := newEnvironmentTestCmd(nil)
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := runEnvironmentPreview(cmd, []string{"web"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != previewOrigin+"/demo%20app\n" {
		t.Fatalf("unexpected link %q", out.String())
	}
}

func TestEnvironmentPreviewRejectsUnsafeOrStaleRows(t *testing.T) {
	local, row := previewFixture()
	now := time.Now()
	for name, change := range map[string]func(*previewRow){
		"unrelayed":       func(r *previewRow) { r.URL = local.URL },
		"direct":          func(r *previewRow) { r.URL = "https://example.org/" },
		"wrong host":      func(r *previewRow) { r.ID = local.IssueID },
		"userinfo":        func(r *previewRow) { r.URL = strings.Replace(r.URL, "https://", "https://user@", 1) },
		"insecure":        func(r *previewRow) { r.URL = strings.Replace(r.URL, "https", "http", 1) },
		"different task":  func(r *previewRow) { r.TaskID = "other" },
		"different issue": func(r *previewRow) { r.IssueID = "other" },
		"different key":   func(r *previewRow) { r.LocalKey = "other" },
		"different port":  func(r *previewRow) { r.Port++ },
		"detected":        func(r *previewRow) { r.Source = "detected" },
		"desktop":         func(r *previewRow) { r.Kind = "app" },
		"offline":         func(r *previewRow) { r.State = "unreachable" },
		"restarted":       func(r *previewRow) { r.StartedAt = r.StartedAt.Add(time.Second) },
		"ended":           func(r *previewRow) { r.EndedAt = &now },
		"expired":         func(r *previewRow) { r.ExpiresAt = &now },
	} {
		t.Run(name, func(t *testing.T) {
			bad := row
			change(&bad)
			if link, err := previewLink(local, []previewRow{bad}, now); err == nil || link != "" {
				t.Fatalf("returned %q, %v", link, err)
			}
		})
	}
	if _, err := previewLink(local, []previewRow{row, row}, now); err == nil {
		t.Fatal("accepted duplicate rows")
	}
	local.URL = "https://example.org:41000"
	if _, err := previewLink(local, []previewRow{row}, now); err == nil {
		t.Fatal("accepted non-loopback declaration")
	}
}

func TestEnvironmentPreviewDoesNotFollowRedirects(t *testing.T) {
	local, _ := previewFixture()
	fakeEnvironmentDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"environments": []previewEnvironment{local}})
	})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview" {
			t.Error("followed a redirect with the task client")
			return
		}
		http.Redirect(w, r, "/preview", http.StatusFound)
	}))
	defer api.Close()
	t.Setenv("MULTICA_SERVER_URL", api.URL)
	cmd := newEnvironmentTestCmd(nil)
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := runEnvironmentPreview(cmd, []string{"web"}); err == nil || out.Len() != 0 {
		t.Fatalf("redirect returned %q, %v", out.String(), err)
	}
}
