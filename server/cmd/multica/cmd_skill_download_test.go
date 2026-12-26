package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/skillbundle"
)

func TestSkillDownloadTaskScopeAndReauthorization(t *testing.T) {
	temp := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, temp)
	}
	taskID := uuid.NewString()
	t.Setenv("MULTICA_TASK_ID", taskID)
	t.Setenv("MULTICA_TOKEN", "mat_test")
	bundle := skillbundle.Skill{
		ID: uuid.NewString(), Source: skillbundle.SourceWorkspace, Name: "review", Content: "Read references/check.txt\n",
		Files: []skillbundle.File{{Path: "references/check.txt", Content: "receipt\n"}},
	}
	hash := skillbundle.BuildManifest(bundle).Hash
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/skills/"+bundle.ID+"/download" || r.URL.Query().Get("hash") != hash ||
			r.URL.Query().Get("task_id") != taskID || r.Header.Get("Authorization") != "Bearer mat_test" {
			t.Errorf("unexpected skill request: %s", r.URL)
		}
		w.WriteHeader(status)
		if status == 200 {
			_ = json.NewEncoder(w).Encode(bundle)
		}
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	cmd := newSkillGetTestCmd(true)
	cmd.Flags().String("hash", hash, "")
	var output bytes.Buffer
	cmd.SetOut(&output)
	run := func() (string, error) {
		output.Reset()
		err := runSkillDownload(cmd, []string{bundle.ID})
		return strings.TrimSuffix(output.String(), "\n"), err
	}
	path, err := run()
	if err != nil || !filepath.IsAbs(path) || filepath.Base(path) != "SKILL.md" {
		t.Fatalf("download = %q, %v", path, err)
	}
	for name, want := range map[string]string{"SKILL.md": bundle.Content, "references/check.txt": "receipt\n"} {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(path), name))
		if err != nil || string(b) != want {
			t.Fatalf("file %q = %q, %v", name, b, err)
		}
	}
	if cached, err := run(); cached != path || err != nil {
		t.Fatalf("second download = %q, %v", cached, err)
	}
	for _, code := range []int{401, 403, 409} {
		status = code
		if p, err := run(); p != "" || err == nil {
			t.Fatalf("returned cached bundle after HTTP %d: %q, %v", code, p, err)
		}
	}
	status = 200
	bundle.Files[0].Content = "corrupt"
	if p, err := run(); p != "" || err == nil {
		t.Fatalf("accepted corrupt response: %q, %v", p, err)
	}
	bundle.Files[0].Content = "receipt\n"
	taskID = uuid.NewString()
	t.Setenv("MULTICA_TASK_ID", taskID)
	next, err := run()
	if err != nil || next == path || !strings.Contains(next, taskID) {
		t.Fatalf("next task download = %q, %v", next, err)
	}
	t.Setenv("MULTICA_TOKEN", "mul_user")
	if p, err := run(); p != "" || err == nil {
		t.Fatalf("accepted member credential: %q, %v", p, err)
	}
}

func TestSkillDownloadConcurrentPublishAndCacheIntegrity(t *testing.T) {
	root := filepath.Join(t.TempDir(), "task")
	bundle := skillbundle.Skill{ID: uuid.NewString(), Content: "body",
		Files: []skillbundle.File{{Path: "SKILL.md", Content: "body"}, {Path: "scripts/probe", Content: "#!/bin/sh\nexit 0\n"}}}
	hash := skillbundle.BuildManifest(bundle).Hash
	results := make(chan error, 4)
	for range cap(results) {
		go func() {
			_, err := installTaskSkill(root, bundle, hash)
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	path, err := installTaskSkill(root, bundle, hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := installTaskSkill(root, bundle, hash); err == nil {
		t.Fatal("reused a modified SKILL.md")
	}
}

func TestSkillDownloadNeverPublishesPartialDirectory(t *testing.T) {
	for _, paths := range [][]string{{"../escape"}, {"a", "a/b"}, {"a", "a"}, {"skill.md"}, {"/absolute"}} {
		t.Run(strings.Join(paths, ","), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "task")
			bundle := skillbundle.Skill{ID: uuid.NewString(), Content: "main"}
			for _, path := range paths {
				bundle.Files = append(bundle.Files, skillbundle.File{Path: path, Content: "file"})
			}
			_, err := installTaskSkill(root, bundle, skillbundle.BuildManifest(bundle).Hash)
			if err == nil {
				t.Fatal("accepted invalid bundle")
			}
			items, err := os.ReadDir(root)
			if err != nil || len(items) != 0 {
				t.Fatalf("partial installation: %v, %v", items, err)
			}
		})
	}
}
