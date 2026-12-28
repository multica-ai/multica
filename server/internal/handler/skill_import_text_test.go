package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func importTextFiles() map[string]string {
	return map[string]string{
		"references/unicode.txt":     "中文 🚀\n",
		"references/replacement.txt": "literal \ufffd stays\n",
		"references/crlf.txt":        "first\r\nsecond\r\n",
		"references/empty.txt":       "",
		"scripts/run.sh":             "#!/bin/sh\nprintf 'hello'\n",
	}
}

func addUnsafeImportFiles(files map[string]string) {
	for p, c := range map[string]string{
		"references/unknown.bin":   "\xff\xfe\x80",
		"references/no-extension":  "\x80\x81",
		"references/disguised.txt": "\xc0\xaf",
		"references/nul.txt":       "before\x00after",
		"references/utf16.bin":     "A\x00B\x00",
		"references/table.parquet": "PAR1\xff",
		"references/logo.png":      "\x89PNG\x00",
	} {
		files[p] = c
	}
}

// Use the existing HTTP fixture transport, leaving parsing, downloads,
// admission, transactions and read APIs on their production paths.
func installTextImportSource(t *testing.T, source, name string, files map[string]string) string {
	t.Helper()
	if source == "clawhub" {
		installClawHubFixture(t, name, name, "Text import fixture", files)
		return "https://clawhub.ai/acme/" + name
	}
	dir := "skills/" + name
	rawPrefix := "/acme/skills/main/"
	client, _ := newGitHubFixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("X-Test-Original-Host") == "raw.githubusercontent.com":
			rel := strings.TrimPrefix(r.URL.Path, rawPrefix+dir+"/")
			if content, ok := files[rel]; ok {
				_, _ = w.Write([]byte(content))
				return
			}
		case strings.Contains(r.URL.Path, "/commits/"):
			if strings.HasSuffix(r.URL.Path, "/commits/main") {
				_, _ = w.Write([]byte("deadbeef"))
				return
			}
		case r.URL.Path == "/repos/acme/skills":
			writeJSON(w, 200, map[string]string{"default_branch": "main"})
			return
		case strings.Contains(r.URL.Path, "/git/trees/"):
			tree := make([]githubTreeEntry, 0, len(files))
			for p, c := range files {
				tree = append(tree, githubTreeEntry{Path: dir + "/" + p, Type: "blob", Size: int64(len(c))})
			}
			writeJSON(w, 200, githubTreeResponse{Tree: tree, Truncated: strings.HasSuffix(source, "crawl")})
			return
		case strings.Contains(r.URL.Path, "/contents/"):
			requested := strings.SplitN(r.URL.Path, "/contents/", 2)[1]
			entries := map[string]githubContentEntry{}
			for p := range files {
				full := dir + "/" + p
				if !strings.HasPrefix(full, requested+"/") {
					continue
				}
				tail := strings.TrimPrefix(full, requested+"/")
				first, _, nested := strings.Cut(tail, "/")
				entry := githubContentEntry{Name: first, Path: requested + "/" + first, Type: "file", DownloadURL: "https://raw.githubusercontent.com" + rawPrefix + full}
				if nested {
					entry.Type = "dir"
					entry.DownloadURL = ""
				}
				entries[first] = entry
			}
			listing := make([]githubContentEntry, 0, len(entries))
			for _, entry := range entries {
				listing = append(listing, entry)
			}
			writeJSON(w, 200, listing)
			return
		}
		http.NotFound(w, r)
	})
	previous := http.DefaultTransport
	http.DefaultTransport = client.Transport
	t.Cleanup(func() { http.DefaultTransport = previous })
	if strings.HasPrefix(source, "skillssh") {
		return "https://skills.sh/acme/skills/" + name
	}
	return "https://github.com/acme/skills/tree/main/" + dir
}

func importTextBundle(t *testing.T, source, name string, files map[string]string, strategy string) SkillWithFilesResponse {
	t.Helper()
	var req *http.Request
	if strings.HasPrefix(source, "archive") {
		entries := map[string]string{}
		prefix := ""
		if strings.Contains(source, "wrapper") {
			prefix = name + "/"
		}
		for p, c := range files {
			entries[prefix+p] = c
		}
		ext := ".zip"
		if strings.HasSuffix(source, "skill") {
			ext = ".skill"
		}
		req = newSkillArchiveImportRequest(testUserID, buildTestZip(t, entries), name+ext, strategy)
	} else {
		url := installTextImportSource(t, source, name, files)
		req = newRequestAsUser(testUserID, http.MethodPost, "/api/skills/import", map[string]string{"url": url, "on_conflict": strategy})
	}
	w := httptest.NewRecorder()
	testHandler.ImportSkill(w, req)
	want := http.StatusCreated
	if strategy == "overwrite" {
		want = http.StatusOK
	}
	if w.Code != want {
		t.Fatalf("import status=%d want=%d: %s", w.Code, want, w.Body.String())
	}
	var result SkillImportResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Skill == nil {
		t.Fatalf("missing imported skill: %+v", result)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteSkillByID, result.Skill.ID) })
	return *result.Skill
}

func assertTextImportFiles(t *testing.T, skill SkillWithFilesResponse, want map[string]string) {
	t.Helper()
	files := map[string]string{}
	for _, f := range skill.Files {
		files[f.Path] = f.Content
	}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("response files=%q want=%q", files, want)
	}
	rows, err := testPool.Query(t.Context(), "SELECT path,content FROM skill_file WHERE skill_id=$1 ORDER BY path", skill.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := map[string]string{}
	for rows.Next() {
		var p, c string
		if err := rows.Scan(&p, &c); err != nil {
			t.Fatal(err)
		}
		stored[p] = c
		t.Logf("DB %s bytes=%x", p, []byte(c))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stored, want) {
		t.Errorf("stored files=%q want=%q", stored, want)
	}
	w := httptest.NewRecorder()
	req := withURLParams(newRequestAsUser(testUserID, "GET", "/api/skills/"+skill.ID, nil), "id", skill.ID)
	testHandler.GetSkill(w, req)
	if w.Code != 200 {
		t.Fatalf("read status=%d: %s", w.Code, w.Body.String())
	}
	var read SkillWithFilesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &read); err != nil {
		t.Fatal(err)
	}
	readFiles := map[string]string{}
	for _, f := range read.Files {
		readFiles[f.Path] = f.Content
	}
	if read.ID != skill.ID || read.Revision != skill.Revision || read.Content != skill.Content || !reflect.DeepEqual(readFiles, files) {
		t.Errorf("skill read differs from import: %+v", read)
	}
	var revision int64
	dbfx.QueryRow(t, "SELECT revision FROM skill WHERE id=$1", skill.ID).Scan(&revision)
	if revision != skill.Revision {
		t.Errorf("DB revision=%d response=%d", revision, skill.Revision)
	}
	t.Logf("HTTP read skill=%s revision=%d files=%d", read.ID, read.Revision, len(read.Files))
}

func assertTextTaskBundle(t *testing.T, skill SkillWithFilesResponse, want map[string]string) {
	t.Helper()
	runtimeID := createClaimReclaimRuntime(t, t.Context(), "text import runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, t.Context(), runtimeID, "text import agent")
	dbfx.InsertNoID(t, "agent_skill", testutil.Cols{"agent_id": agentID, "skill_id": skill.ID}, "agent_id=$1 AND skill_id=$2", agentID, skill.ID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID, "status": "dispatched", "dispatched_at": testutil.Raw("now()")})
	var response struct {
		Bundles []service.AgentSkillData `json:"bundles"`
	}
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(skill.ID)).Want(200).JSON(&response)
	if len(response.Bundles) != 1 {
		t.Fatalf("bundle count=%d", len(response.Bundles))
	}
	bundle := response.Bundles[0]
	got := map[string]string{}
	taskSkill := execenv.SkillContextForEnv{ID: bundle.ID, Name: bundle.Name, Description: bundle.Description, Content: bundle.Content}
	for _, f := range bundle.Files {
		got[f.Path] = f.Content
		taskSkill.Files = append(taskSkill.Files, execenv.SkillFileContextForEnv{Path: f.Path, Content: f.Content})
	}
	if bundle.ID != skill.ID || bundle.Hash == "" || !reflect.DeepEqual(got, want) {
		t.Errorf("resolved bundle=%+v want files=%q", bundle, want)
	}
	env, err := execenv.Prepare(execenv.PrepareParams{WorkspacesRoot: t.TempDir(), WorkspaceID: testWorkspaceID, TaskID: taskID, Provider: "amp", Task: execenv.TaskContextForEnv{IssueID: issueID, AgentID: agentID, AgentSkills: []execenv.SkillContextForEnv{taskSkill}}}, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := env.Cleanup(true); err != nil {
			t.Error(err)
		}
	}()
	dir := env.SkillDirectories[skill.ID]
	materialized := map[string]string{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel == "SKILL.md" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		materialized[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(materialized, want) {
		t.Errorf("materialized files=%q want=%q", materialized, want)
	}
}

var textImportSources = []string{"archive-root-zip", "archive-wrapper-zip", "archive-root-skill", "archive-wrapper-skill", "github-tree", "github-crawl", "skillssh-tree", "skillssh-crawl", "clawhub"}

func TestImportSkill_TextFilesRoundTrip(t *testing.T) {
	testTextImportRoundTrip(t, false)
}

func TestImportSkill_RejectsByteUnsafeSupportingFiles(t *testing.T) {
	testTextImportRoundTrip(t, true)
}

func testTextImportRoundTrip(t *testing.T, unsafe bool) {
	t.Helper()
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for i, source := range textImportSources {
		t.Run(source, func(t *testing.T) {
			name := fmt.Sprintf("text-import-%t-%d", unsafe, i)
			want := importTextFiles()
			files := importTextFiles()
			if unsafe {
				addUnsafeImportFiles(files)
			}
			files["SKILL.md"] = skillMdWithName(name, "Text fixture")
			skill := importTextBundle(t, source, name, files, "fail")
			if skill.Revision != 1 {
				t.Errorf("created revision=%d want=1", skill.Revision)
			}
			assertTextImportFiles(t, skill, want)
			assertTextTaskBundle(t, skill, want)
		})
	}
}

func TestImportSkill_ByteSafeOverwriteAndRefresh(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for i, source := range textImportSources {
		t.Run(source, func(t *testing.T) {
			name := fmt.Sprintf("text-replay-%d", i)
			files := map[string]string{"SKILL.md": skillMdWithName(name, "Original"), "obsolete.md": "old"}
			skill := importTextBundle(t, source, name, files, "fail")
			bindAgentToSkill(t, skill.ID)
			created := skillCreatedAt(t, skill.ID)
			// Reuse the original endpoint for source refresh, with fresh raw bytes.
			for p := range files {
				delete(files, p)
			}
			for p, c := range importTextFiles() {
				files[p] = c
			}
			addUnsafeImportFiles(files)
			files["SKILL.md"] = skillMdWithName(name, "Updated")
			var updated SkillWithFilesResponse
			if strings.HasPrefix(source, "archive") {
				updated = importTextBundle(t, source, name, files, "overwrite")
			} else {
				w := doRefreshSkill(t, testUserID, skill.ID)
				if w.Code != 200 {
					t.Fatalf("refresh status=%d: %s", w.Code, w.Body.String())
				}
				if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
					t.Fatal(err)
				}
			}
			if updated.ID != skill.ID || skillCreatedAt(t, skill.ID) != created || updated.CreatedBy == nil || *updated.CreatedBy != testUserID || countAgentSkillBindings(t, skill.ID) != 1 {
				t.Fatal("replay lost identity or bindings")
			}
			if updated.Revision != skill.Revision+1 {
				t.Errorf("revision did not advance once: %d -> %d", skill.Revision, updated.Revision)
			}
			assertTextImportFiles(t, updated, importTextFiles())
			var version int
			var sourceKind string
			var snapshot []byte
			dbfx.QueryRow(t, `SELECT version,source,files FROM skill_version WHERE skill_id=$1 ORDER BY version DESC LIMIT 1`, skill.ID).Scan(&version, &sourceKind, &snapshot)
			var versionFiles []SkillFileResponse
			if err := json.Unmarshal(snapshot, &versionFiles); err != nil {
				t.Fatal(err)
			}
			versionContents := map[string]string{}
			for _, file := range versionFiles {
				versionContents[file.Path] = file.Content
			}
			wantSource := skillVersionSourceRefresh
			if strings.HasPrefix(source, "archive") {
				wantSource = skillVersionSourceImport
			}
			if version != 2 || sourceKind != wantSource || !reflect.DeepEqual(versionContents, importTextFiles()) {
				t.Errorf("version snapshot=%d source=%s files=%q", version, sourceKind, versionContents)
			}

		})
	}
}

// Keep the filename-derived binary gate and caps independent of content checks.
func TestImportedSkill_ByteUnsafeFilesDoNotConsumeBudgets(t *testing.T) {
	s := &importedSkill{}
	files := map[string]string{}
	addUnsafeImportFiles(files)
	for p, c := range files {
		if err := s.addFile(p, c); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.files) != 0 || s.bundleSize != 0 {
		t.Errorf("skipped files consume budget: files=%d bytes=%d", len(s.files), s.bundleSize)
	}
}
