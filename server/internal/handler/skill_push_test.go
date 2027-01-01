package handler

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// fakeGitHubRepo implements the part of GitHub's Git database, ref and pull
// request APIs a skill push uses, over an in-memory object store. Trees are
// stored flattened (path -> content), so a test can state a repository as a map.
type fakeGitHubRepo struct {
	t        *testing.T
	trees    map[string]map[string]string
	commits  map[string]fakeCommit
	branches map[string]string
	pulls    []*fakePull
	// refusePulls makes opening a pull request fail.
	refusePulls bool
	// tokenPermissions records the permissions of every minted token.
	tokenPermissions []map[string]string
	unauthenticated  int
}

type fakeCommit struct {
	tree    string
	parents []string
}

type fakePull struct {
	Head, Base, Body, State string
}

const fakeInstallationToken = "installation-token"

func objectID(kind string, v any) string {
	encoded, _ := json.Marshal(v) // map keys are sorted, so equal trees share an ID
	sum := sha1.Sum(append([]byte(kind), encoded...))
	return hex.EncodeToString(sum[:])
}

func (g *fakeGitHubRepo) putTree(files map[string]string) string {
	id := objectID("tree", files)
	g.trees[id] = files
	return id
}

func (g *fakeGitHubRepo) commit(branch string, files map[string]string) string {
	var parents []string
	if p := g.branches[branch]; p != "" {
		parents = []string{p}
	}
	id := g.putCommit(fakeCommit{tree: g.putTree(maps.Clone(files)), parents: parents})
	g.branches[branch] = id
	return id
}

func (g *fakeGitHubRepo) putCommit(c fakeCommit) string {
	id := objectID("commit", []any{c.tree, c.parents, len(g.commits)})
	g.commits[id] = c
	return id
}

// filesAt returns the repository content of a branch.
func (g *fakeGitHubRepo) filesAt(branch string) map[string]string {
	return g.trees[g.commits[g.branches[branch]].tree]
}

// merge closes the pull request the way a squash merge without other upstream
// changes would.
func (g *fakeGitHubRepo) merge(number int) {
	p := g.pulls[number-1]
	p.State = "closed"
	g.commit(p.Base, g.filesAt(p.Head))
	delete(g.branches, p.Head)
}

func subtree(files map[string]string, dir string) map[string]string {
	out := map[string]string{}
	for path, content := range files {
		if rest, ok := strings.CutPrefix(path, dir+"/"); ok {
			out[rest] = content
		}
	}
	return out
}

func (g *fakeGitHubRepo) listTree(id string, recursive bool) githubTreeResponse {
	seen := map[string]bool{}
	tree := []githubTreeEntry{}
	for path, content := range g.trees[id] {
		dir, _, nested := strings.Cut(path, "/")
		if nested && !recursive {
			if !seen[dir] {
				seen[dir] = true
				tree = append(tree, githubTreeEntry{Path: dir, Mode: "040000", Type: "tree", SHA: g.putTree(subtree(g.trees[id], dir))})
			}
			continue
		}
		tree = append(tree, githubTreeEntry{Path: path, Mode: "100644", Type: "blob", SHA: gitBlobSHA(content), Size: int64(len(content))})
	}
	return githubTreeResponse{Tree: tree}
}

func (g *fakeGitHubRepo) serve(w http.ResponseWriter, r *http.Request) {
	var in map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&in)
	}
	str := func(key string) string { s, _ := in[key].(string); return s }
	notFound := func() { writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"}) }

	if r.URL.Host == rawGitHubContentHost {
		ref, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/acme/skills/"), "/")
		content, ok := g.filesAt(ref)[path]
		if !ok || r.Header.Get("Authorization") != "Bearer "+fakeInstallationToken {
			notFound()
			return
		}
		fmt.Fprint(w, content)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/app/installations/") {
		if r.Method == http.MethodGet {
			writeJSON(w, 200, map[string]any{"permissions": map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"}})
			return
		}
		permissions := map[string]string{}
		for k, v := range in["permissions"].(map[string]any) {
			permissions[k] = v.(string)
		}
		g.tokenPermissions = append(g.tokenPermissions, permissions)
		writeJSON(w, 201, map[string]any{"token": fakeInstallationToken, "repositories": []any{
			map[string]any{"name": "skills", "owner": map[string]any{"login": "acme"}},
		}})
		return
	}
	// The repository is private: nothing below is visible without the token.
	if r.Header.Get("Authorization") != "Bearer "+fakeInstallationToken {
		g.unauthenticated++
		notFound()
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/repos/acme/skills")
	arg := func(prefix string) string { return strings.TrimPrefix(path, prefix) }
	switch route := r.Method + " " + path; {
	case route == "GET ":
		writeJSON(w, 200, map[string]any{"default_branch": "main"})
	case strings.HasPrefix(route, "GET /commits/"):
		if sha, ok := g.branches[arg("/commits/")]; ok {
			fmt.Fprint(w, sha)
			return
		}
		notFound()
	case strings.HasPrefix(route, "GET /git/ref/heads/"):
		sha, ok := g.branches[arg("/git/ref/heads/")]
		if !ok {
			notFound()
			return
		}
		writeJSON(w, 200, map[string]any{"object": map[string]string{"sha": sha}})
	case strings.HasPrefix(route, "GET /git/commits/"):
		c, ok := g.commits[arg("/git/commits/")]
		if !ok {
			notFound()
			return
		}
		writeJSON(w, 200, map[string]any{"tree": map[string]string{"sha": c.tree}})
	case strings.HasPrefix(route, "GET /git/trees/"):
		id := arg("/git/trees/")
		if sha, ok := g.branches[id]; ok {
			id = g.commits[sha].tree
		}
		writeJSON(w, 200, g.listTree(id, r.URL.Query().Get("recursive") != ""))
	case route == "POST /git/trees":
		files := map[string]string{}
		maps.Copy(files, g.trees[str("base_tree")])
		for _, raw := range in["tree"].([]any) {
			change := raw.(map[string]any)
			p := change["path"].(string)
			content, isContent := change["content"].(string)
			sha, isSHA := change["sha"].(string)
			switch {
			case isContent:
				files[p] = content
			case isSHA: // replace a directory
				maps.DeleteFunc(files, func(k, _ string) bool { return strings.HasPrefix(k, p+"/") })
				for rest, c := range g.trees[sha] {
					files[p+"/"+rest] = c
				}
			default:
				delete(files, p)
			}
		}
		writeJSON(w, 201, map[string]string{"sha": g.putTree(files)})
	case route == "POST /git/commits":
		c := fakeCommit{tree: str("tree")}
		for _, p := range in["parents"].([]any) {
			c.parents = append(c.parents, p.(string))
		}
		writeJSON(w, 201, map[string]string{"sha": g.putCommit(c)})
	case route == "POST /git/refs":
		g.branches[strings.TrimPrefix(str("ref"), "refs/heads/")] = str("sha")
		writeJSON(w, 201, map[string]string{})
	case strings.HasPrefix(route, "PATCH /git/refs/heads/"):
		branch := arg("/git/refs/heads/")
		if !slices.Contains(g.commits[str("sha")].parents, g.branches[branch]) {
			writeJSON(w, 422, map[string]string{"message": "Update is not a fast forward"})
			return
		}
		g.branches[branch] = str("sha")
		writeJSON(w, 200, map[string]string{})
	case strings.HasPrefix(route, "DELETE /git/refs/heads/"):
		delete(g.branches, arg("/git/refs/heads/"))
		w.WriteHeader(http.StatusNoContent)
	case route == "POST /pulls":
		if g.refusePulls {
			writeJSON(w, 422, map[string]any{"message": "Validation Failed", "errors": []any{map[string]string{"message": "pull requests are disabled"}}})
			return
		}
		g.pulls = append(g.pulls, &fakePull{Head: str("head"), Base: str("base"), Body: str("body"), State: "open"})
		writeJSON(w, 201, g.pullJSON(len(g.pulls)))
	case strings.HasPrefix(route, "GET /pulls/"):
		var n int
		fmt.Sscanf(arg("/pulls/"), "%d", &n)
		writeJSON(w, 200, g.pullJSON(n))
	default:
		g.t.Errorf("unexpected GitHub request: %s", route)
		notFound()
	}
}

func (g *fakeGitHubRepo) pullJSON(n int) map[string]any {
	p := g.pulls[n-1]
	return map[string]any{
		"number": n, "state": p.State, "html_url": fmt.Sprintf("https://github.com/acme/skills/pull/%d", n),
		"head": map[string]string{"sha": g.branches[p.Head]},
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// newFakeGitHubRepo connects acme/skills (private) to the test workspace.
func newFakeGitHubRepo(t *testing.T, files map[string]string) *fakeGitHubRepo {
	t.Helper()
	g := &fakeGitHubRepo{
		t: t, trees: map[string]map[string]string{}, commits: map[string]fakeCommit{}, branches: map[string]string{},
	}
	g.commit("main", files)
	previous := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		g.serve(rec, r)
		if r.Body != nil {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		resp := rec.Result()
		resp.Request = r
		return resp, nil
	})
	t.Cleanup(func() { http.DefaultTransport = previous })

	pemBytes, _ := generateTestRSAKeyPEM(t)
	t.Setenv("GITHUB_APP_ID", "11111")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
	t.Setenv("GITHUB_TOKEN", "")
	dbfx.Insert(t, "github_installation", testutil.Cols{
		"workspace_id": testWorkspaceID, "installation_id": time.Now().UnixNano(),
		"account_login": "acme", "account_type": "Organization", "connected_by_id": testUserID,
	})
	return g
}

const fooSkillMd = "---\nname: foo\ndescription: original\n---\n# Foo\n"

func fooRepo() map[string]string {
	return map[string]string{
		"README.md":                "readme",
		"skills/foo/SKILL.md":      fooSkillMd,
		"skills/foo/refs/guide.md": "guide",
		"skills/foo/refs/old.md":   "old",
		"skills/foo/LICENSE":       "license",
		"skills/foo/logo.png":      "png",
	}
}

const fooSourceURL = "https://github.com/acme/skills/tree/main/skills/foo"

func importFoo(t *testing.T) SkillWithFilesResponse {
	t.Helper()
	skill := testutil.Decode[SkillWithFilesResponse](t, testHandler.ImportSkill,
		newRequest("POST", "/api/skills/import", map[string]any{"url": fooSourceURL}), http.StatusCreated)
	t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteSkillByID, skill.ID) })
	return skill
}

func skillPushTestRequest(userID, method, id, action string, body any) *http.Request {
	return testutil.WithURLParams(newRequestAsUser(userID, method, "/api/skills/"+id+action, body), "id", id)
}

func editSkill(t *testing.T, id string, body map[string]any) {
	t.Helper()
	testutil.Call(t, testHandler.UpdateSkill, skillPushTestRequest(testUserID, "PUT", id, "", body)).Want(200)
}

func pushSkill(t *testing.T, id string, body any) PushSkillResponse {
	t.Helper()
	return testutil.Decode[PushSkillResponse](t, testHandler.PushSkill, skillPushTestRequest(testUserID, "POST", id, "/push", body), 200)
}

func storedOrigin(t *testing.T, id string) skillGitHubOrigin {
	t.Helper()
	var config []byte
	dbfx.QueryRow(t, "SELECT config FROM skill WHERE id = $1", id).Scan(&config)
	origin, ok := parseSkillGitHubOrigin(config)
	if !ok {
		t.Fatalf("skill has no GitHub origin: %s", config)
	}
	return origin
}

func wantFiles(t *testing.T, got, want map[string]string) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Fatalf("files = %#v\nwant %#v", got, want)
	}
}

func TestPushSkill_RoundTrip(t *testing.T) {
	g := newFakeGitHubRepo(t, fooRepo())
	skill := importFoo(t)
	if want := []map[string]string{{"contents": "read", "metadata": "read"}}; len(g.tokenPermissions) != 1 || !maps.Equal(g.tokenPermissions[0], want[0]) {
		t.Fatalf("import token permissions = %v, want read-only", g.tokenPermissions)
	}

	if got := pushSkill(t, skill.ID, nil); got.Status != skillPushUpToDate || len(g.pulls) != 0 {
		t.Fatalf("push of an unedited skill = %+v, pulls = %d", got, len(g.pulls))
	}

	// Edit the description and body, change one file, drop one, add one.
	editSkill(t, skill.ID, map[string]any{
		"description": "better", "content": fooSkillMd + "More\n",
		"files": []map[string]string{{"path": "refs/guide.md", "content": "guide 2"}, {"path": "new.md", "content": "new"}},
	})
	got := pushSkill(t, skill.ID, nil)
	if got.Status != skillPushCreated || got.PullRequestURL != "https://github.com/acme/skills/pull/1" || got.PullRequestNumber != 1 {
		t.Fatalf("push = %+v", got)
	}
	want := map[string]string{
		"README.md":                "readme",
		"skills/foo/SKILL.md":      "---\nname: foo\ndescription: better\n---\n# Foo\nMore\n",
		"skills/foo/refs/guide.md": "guide 2",
		"skills/foo/new.md":        "new",
		// The import skipped these, so their absence is not a deletion.
		"skills/foo/LICENSE":  "license",
		"skills/foo/logo.png": "png",
	}
	wantFiles(t, g.filesAt(g.pulls[0].Head), want)
	wantFiles(t, g.filesAt("main"), fooRepo())

	// Pushing again without edits changes nothing; with edits it adds to the
	// open pull request.
	if got := pushSkill(t, skill.ID, nil); got.Status != skillPushUpToDate || got.PullRequestNumber != 1 {
		t.Fatalf("repeated push = %+v", got)
	}
	editSkill(t, skill.ID, map[string]any{"files": []map[string]string{{"path": "new.md", "content": "newer"}}})
	if got := pushSkill(t, skill.ID, nil); got.Status != skillPushUpdated || got.PullRequestNumber != 1 || len(g.pulls) != 1 {
		t.Fatalf("second push = %+v, pulls = %d", got, len(g.pulls))
	}
	want["skills/foo/new.md"] = "newer"
	delete(want, "skills/foo/refs/guide.md")
	wantFiles(t, g.filesAt(g.pulls[0].Head), want)

	// Once merged, a further edit starts a new pull request from the merge
	// without a pull in between.
	g.merge(1)
	merged := g.branches["main"]
	if got := pushSkill(t, skill.ID, nil); got.Status != skillPushUpToDate {
		t.Fatalf("push after merge = %+v", got)
	}
	editSkill(t, skill.ID, map[string]any{"files": []map[string]string{}})
	if got := pushSkill(t, skill.ID, nil); got.Status != skillPushCreated || got.PullRequestNumber != 2 {
		t.Fatalf("push of a later edit = %+v", got)
	}
	if parents := g.commits[g.branches[g.pulls[1].Head]].parents; !slices.Equal(parents, []string{merged}) {
		t.Fatalf("parents = %v, want the merged commit %s", parents, merged)
	}
}

func TestPushSkill_StartsFromTheLastSyncedVersion(t *testing.T) {
	g := newFakeGitHubRepo(t, fooRepo())
	imported := g.branches["main"]
	skill := importFoo(t)
	editSkill(t, skill.ID, map[string]any{"content": fooSkillMd + "Local\n"})

	// The skill changed upstream too. Building on the imported commit leaves
	// the merge, and any conflict, to Git.
	upstream := fooRepo()
	upstream["skills/foo/refs/guide.md"] = "changed on GitHub"
	g.commit("main", upstream)

	pushSkill(t, skill.ID, nil)
	head := g.pulls[0].Head
	if parents := g.commits[g.branches[head]].parents; !slices.Equal(parents, []string{imported}) {
		t.Fatalf("parents = %v, want the imported commit %s", parents, imported)
	}
	if got := g.filesAt(head)["skills/foo/refs/guide.md"]; got != "guide" {
		t.Fatalf("guide.md = %q; the push must not carry an edit it did not make", got)
	}
}

func TestPushSkill_IgnoresUnrelatedUpstreamCommits(t *testing.T) {
	g := newFakeGitHubRepo(t, fooRepo())
	skill := importFoo(t)
	upstream := fooRepo()
	upstream["README.md"] = "readme 2"
	latest := g.commit("main", upstream)
	editSkill(t, skill.ID, map[string]any{"content": fooSkillMd + "Local\n"})
	pushSkill(t, skill.ID, nil)

	head := g.pulls[0].Head
	if parents := g.commits[g.branches[head]].parents; !slices.Equal(parents, []string{latest}) {
		t.Fatalf("parents = %v, want %s", parents, latest)
	}
	// A second push onto the open pull request must not bring back the
	// repository as it was at import time.
	editSkill(t, skill.ID, map[string]any{"content": fooSkillMd + "Local 2\n"})
	pushSkill(t, skill.ID, nil)
	if got := g.filesAt(head)["README.md"]; got != "readme 2" {
		t.Fatalf("README.md = %q after the second push", got)
	}
}

func TestPushSkill_LinksManualSkill(t *testing.T) {
	g := newFakeGitHubRepo(t, fooRepo())
	id := createImportTargetSkillWithConfig(t, "Review Helper", testUserID, `{"theme":"kept"}`, map[string]string{"a.md": "a"})

	testutil.Call(t, testHandler.PushSkill, skillPushTestRequest(testUserID, "POST", id, "/push", nil)).Want(422)

	var before int64
	dbfx.QueryRow(t, "SELECT revision FROM skill WHERE id = $1", id).Scan(&before)
	got := pushSkill(t, id, map[string]any{"source_url": "github.com/acme/skills"})
	if got.Status != skillPushCreated || got.SourceURL != "https://github.com/acme/skills/tree/main/skills/review-helper" {
		t.Fatalf("push = %+v", got)
	}
	want := fooRepo()
	want["skills/review-helper/SKILL.md"] = "---\nname: Review Helper\ndescription: original description\n---\n\n# original"
	want["skills/review-helper/a.md"] = "a"
	wantFiles(t, g.filesAt(g.pulls[0].Head), want)

	var after int64
	var theme string
	dbfx.QueryRow(t, "SELECT revision, config->>'theme' FROM skill WHERE id = $1", id).Scan(&after, &theme)
	if after != before || theme != "kept" {
		t.Fatalf("revision %d -> %d, theme %q; linking must not count as an edit or drop config", before, after, theme)
	}

	// The link is stored, so the next push needs no URL, and after the merge
	// the skill can be refreshed.
	g.merge(1)
	if got := pushSkill(t, id, nil); got.Status != skillPushUpToDate {
		t.Fatalf("push after merge = %+v", got)
	}
	testutil.Call(t, testHandler.RefreshSkill, skillPushTestRequest(testUserID, "POST", id, "/refresh", map[string]any{"keep_local_edits": true})).Want(200)
}

func TestPushSkill_UnknownBaseKeepsUpstreamFiles(t *testing.T) {
	g := newFakeGitHubRepo(t, fooRepo())
	id := createImportTargetSkillWithConfig(t, "foo", testUserID, `{}`, map[string]string{"refs/guide.md": "guide"})
	for range 2 { // still unknown after the first push
		pushSkill(t, id, map[string]any{"source_url": fooSourceURL})
		if got := g.filesAt(g.pulls[0].Head)["skills/foo/refs/old.md"]; got != "old" {
			t.Fatalf("a file Multica never had was deleted")
		}
		editSkill(t, id, map[string]any{"content": "# changed"})
	}
	if body := g.pulls[0].Body; !strings.Contains(body, "no record") || !strings.Contains(body, "`refs/old.md`") {
		t.Fatalf("pull request does not warn about the unknown base: %s", body)
	}
	if origin := storedOrigin(t, id); origin.CommitSHA != "" {
		t.Fatalf("recorded %s as synced although the copies differ", origin.CommitSHA)
	}
}

func TestPushSkill_Refusals(t *testing.T) {
	g := newFakeGitHubRepo(t, fooRepo())
	skill := importFoo(t)
	editSkill(t, skill.ID, map[string]any{"content": fooSkillMd + "Local\n"})
	push := func(userID, url string) *testutil.Response {
		return testutil.Call(t, testHandler.PushSkill, skillPushTestRequest(userID, "POST", skill.ID, "/push", map[string]any{"source_url": url}))
	}

	member := dbfx.User(t, "Push member", fmt.Sprintf("push-%d@example.invalid", time.Now().UnixNano()))
	dbfx.Member(t, testWorkspaceID, member, "member")
	push(member, "").Want(403)
	push(testUserID, "https://clawhub.ai/acme/foo").Want(422)
	push(testUserID, "https://github.com/other/skills").Want(422)
	push(testUserID, "https://github.com/acme/skills/tree/main/README.md").Want(422)

	g.branches["v1"] = g.branches["main"]
	push(testUserID, "https://github.com/acme/skills/tree/v2/skills/foo").Want(422)

	g.refusePulls = true
	branches := len(g.branches)
	push(testUserID, "").Want(422)
	if len(g.branches) != branches || storedOrigin(t, skill.ID).Push != nil {
		t.Fatal("a refused pull request left a branch or a record behind")
	}
	g.refusePulls = false

	// Someone else committed to the pull request: do not write over it.
	pushSkill(t, skill.ID, nil)
	theirs := maps.Clone(g.filesAt(g.pulls[0].Head))
	theirs["skills/foo/refs/guide.md"] = "review fix"
	g.commit(g.pulls[0].Head, theirs)
	editSkill(t, skill.ID, map[string]any{"content": fooSkillMd + "Local 2\n"})
	push(testUserID, "").Want(409)
	wantFiles(t, g.filesAt(g.pulls[0].Head), theirs)
}

func TestSkillSource_MemberCannotReadThroughTheGitHubApp(t *testing.T) {
	g := newFakeGitHubRepo(t, fooRepo())
	member := dbfx.User(t, "Import member", fmt.Sprintf("import-%d@example.invalid", time.Now().UnixNano()))
	dbfx.Member(t, testWorkspaceID, member, "member")
	testutil.Call(t, testHandler.ImportSkill, newRequestAsUser(member, "POST", "/api/skills/import", map[string]any{"url": fooSourceURL})).Want(422)
	if len(g.tokenPermissions) != 0 || g.unauthenticated == 0 {
		t.Fatalf("minted %d tokens for a member", len(g.tokenPermissions))
	}
}

func TestRefreshSkill_KeepLocalEdits(t *testing.T) {
	g := newFakeGitHubRepo(t, fooRepo())
	skill := importFoo(t)
	refresh := func(keep bool) *testutil.Response {
		return testutil.Call(t, testHandler.RefreshSkill, skillPushTestRequest(testUserID, "POST", skill.ID, "/refresh", map[string]any{"keep_local_edits": keep}))
	}

	// Unedited: an upstream change comes in.
	upstream := fooRepo()
	upstream["skills/foo/SKILL.md"] = fooSkillMd + "Upstream\n"
	g.commit("main", upstream)
	refresh(true).Want(200)
	if origin := storedOrigin(t, skill.ID); origin.CommitSHA != g.branches["main"] {
		t.Fatalf("commit_sha = %q, want %s", origin.CommitSHA, g.branches["main"])
	}

	// Edited, pushed, not merged: the edit is not on the branch yet.
	editSkill(t, skill.ID, map[string]any{"content": fooSkillMd + "Local\n"})
	pushSkill(t, skill.ID, nil)
	refresh(true).Want(409)
	refresh(false).Want(200)
	if storedOrigin(t, skill.ID).Push == nil {
		t.Fatal("refresh forgot the open pull request")
	}
}
