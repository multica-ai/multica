package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkspaceLinkValidation(t *testing.T) {
	for _, tc := range []struct {
		name, url      string
		project, valid bool
	}{
		{"https", "https://example.com/{workspace_slug}?id={workspace_id}", false, true},
		{"valid port", "https://example.com:65535/", false, true},
		{"invalid port", "https://example.com:65536/", false, false},
		{"project", "https://example.com/{project_id}", true, true},
		{"http", "http://example.com", false, false},
		{"javascript", "javascript:alert(1)", false, false},
		{"data", "data:text/html,test", false, false},
		{"relative", "/docs", false, false},
		{"protocol relative", "//host/x", false, false},
		{"backslash", `https:\host`, false, false},
		{"double backslash", `https:\\host`, false, false},
		{"tab", "https://example.com/	x", false, false},
		{"newline", "https://example.com/\nx", false, false},
		{"encoded braces", "https://example.com/%7Bworkspace_slug%7D", false, true},
		{"empty userinfo", "https://@host/", false, false},
		{"malformed authority", "https://:443/", false, false},
		{"unknown", "https://example.com/{unknown}", false, false},
		{"project in workspace", "https://example.com/{project_id}", false, false},
		{"host", "https://{workspace_slug}.example.com", false, false},
		{"userinfo", "https://user:pass@example.com", false, false},
		{"long", "https://example.com/" + strings.Repeat("a", 2048), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateLinkURL(tc.url, tc.project)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
			if tc.name == "unknown" && !strings.Contains(err.Error(), "unknown") {
				t.Fatal(err)
			}
		})
	}
}

func TestWorkspaceLinkLifecycle(t *testing.T) {
	ws := dbfx.Workspace(t, "Links", "links-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM workspace_link WHERE workspace_id=$1", ws) })
	call := func(method string, body any, id string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := newRequest(method, "/api/links?workspace_id="+ws, body)
		req.Header.Set("X-Workspace-ID", ws)
		req = withURLParam(req, "id", id)
		w := httptest.NewRecorder()
		switch method {
		case "POST":
			testHandler.CreateWorkspaceLink(w, req)
		case "GET":
			testHandler.ListWorkspaceLinks(w, req)
		case "PATCH":
			testHandler.UpdateWorkspaceLink(w, req)
		case "DELETE":
			testHandler.DeleteWorkspaceLink(w, req)
		}
		if w.Code != want {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
		return w
	}
	w := call("POST", map[string]any{
		"name":              "  Docs  ",
		"icon":              "book-open",
		"url_template":      "https://example.com/{workspace_slug}",
		"open_mode":         "new_tab",
		"allow_same_origin": true,
		"position":          7,
	}, "", http.StatusCreated)
	var link WorkspaceLinkResponse
	if err := json.Unmarshal(w.Body.Bytes(), &link); err != nil {
		t.Fatal(err)
	}
	if link.Name != "Docs" {
		t.Fatal(link.Name)
	}
	if !link.ShowName {
		t.Fatal("create without show_name must default to true")
	}
	call("GET", nil, "", 200)
	w = call("PATCH", map[string]any{"position": 4, "name": "Dashboard"}, link.ID, http.StatusOK)
	var patched WorkspaceLinkResponse
	if err := json.Unmarshal(w.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Name != "Dashboard" || patched.Position != 4 || patched.Icon != link.Icon ||
		patched.URLTemplate != link.URLTemplate || patched.OpenMode != link.OpenMode ||
		patched.AllowSameOrigin != link.AllowSameOrigin || patched.ShowName != link.ShowName {
		t.Fatalf("partial PATCH did not preserve omitted fields: %+v", patched)
	}
	w = call("PATCH", map[string]any{"position": 0, "allow_same_origin": false, "show_name": false}, link.ID, http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Position != 0 || patched.AllowSameOrigin || patched.ShowName || patched.Name != "Dashboard" ||
		patched.Icon != link.Icon || patched.URLTemplate != link.URLTemplate || patched.OpenMode != link.OpenMode {
		t.Fatalf("explicit zero/false PATCH was not applied correctly: %+v", patched)
	}
	call("DELETE", nil, link.ID, 204)
	call("PATCH", map[string]any{"name": "Gone"}, link.ID, 404)
	w = call("POST", map[string]any{
		"name":         "Icon only",
		"url_template": "https://example.com",
		"show_name":    false,
	}, "", http.StatusCreated)
	if err := json.Unmarshal(w.Body.Bytes(), &link); err != nil {
		t.Fatal(err)
	}
	if link.ShowName {
		t.Fatal("create with show_name=false must preserve false")
	}
	w = call("PATCH", map[string]any{"name": "Still icon only"}, link.ID, http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.ShowName {
		t.Fatal("PATCH must preserve omitted show_name=false")
	}
	call("DELETE", nil, link.ID, 204)
	for i := 0; i < maxLinksPerScope; i++ {
		call("POST", map[string]any{"name": "Docs", "url_template": "https://example.com"}, "", 201)
	}
	call("POST", map[string]any{"name": "Too many", "url_template": "https://example.com"}, "", 400)
	if _, err := testPool.Exec(context.Background(), `UPDATE member SET role='member' WHERE workspace_id=$1 AND user_id=$2`, ws, testUserID); err != nil {
		t.Fatal(err)
	}
	call("GET", nil, "", 200)
	call("POST", map[string]any{"name": "Denied", "url_template": "https://example.com"}, "", 403)
	call("PATCH", map[string]any{"name": "Denied"}, uuid.NewString(), 403)
	call("DELETE", nil, uuid.NewString(), 403)
}

func TestWorkspaceLinkArchivedProjectIsReadOnly(t *testing.T) {
	ws := dbfx.Workspace(t, "Archived links", "links-archived-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	project := dbfx.Insert(t, "project", testutil.Cols{
		"workspace_id": ws,
		"title":        "Shipped",
		"archived_at":  testutil.Raw("now()"),
	})
	link := dbfx.Insert(t, "workspace_link", testutil.Cols{
		"workspace_id": ws,
		"project_id":   project,
		"name":         "Shipped dashboard",
		"url_template": "https://example.com/dashboard",
	})
	for _, tc := range []struct {
		method string
		body   any
		want   int
		run    http.HandlerFunc
	}{
		{http.MethodGet, nil, http.StatusOK, testHandler.ListWorkspaceLinks},
		{http.MethodPost, map[string]any{"project_id": project, "name": "New", "url_template": "https://example.com"}, http.StatusConflict, testHandler.CreateWorkspaceLink},
		{http.MethodPatch, map[string]any{"name": "Renamed"}, http.StatusConflict, testHandler.UpdateWorkspaceLink},
		{http.MethodDelete, nil, http.StatusConflict, testHandler.DeleteWorkspaceLink},
	} {
		t.Run(tc.method, func(t *testing.T) {
			req := newRequest(tc.method, "/api/links?project_id="+project, tc.body)
			req.Header.Set("X-Workspace-ID", ws)
			w := httptest.NewRecorder()
			tc.run.ServeHTTP(w, withURLParam(req, "id", link))
			if w.Code != tc.want {
				t.Fatalf("want %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
			if tc.method == http.MethodGet && !strings.Contains(w.Body.String(), link) {
				t.Fatalf("archived link was not listed: %s", w.Body.String())
			}
		})
	}
}

type inspectLinkBodyReader func([]byte) (int, error)

func (r inspectLinkBodyReader) Read(p []byte) (int, error) { return r(p) }

func TestWorkspaceLinkDecodesPatchBeforeLock(t *testing.T) {
	ws := dbfx.Workspace(t, "Link body", "link-body-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	id := dbfx.Insert(t, "workspace_link", testutil.Cols{
		"workspace_id": ws,
		"name":         "Dashboard",
		"url_template": "https://example.com/dashboard",
	})
	req := newRequest(http.MethodPatch, "/api/links/"+id, nil).WithContext(t.Context())
	req.Header.Set("X-Workspace-ID", ws)
	req = withURLParam(req, "id", id)
	body := strings.NewReader(`{"name":"New dashboard"}`)
	read := false
	req.Body = io.NopCloser(inspectLinkBodyReader(func(p []byte) (int, error) {
		if !read {
			read = true
			if _, err := testPool.Exec(t.Context(), "SELECT id FROM workspace_link WHERE id=$1 FOR UPDATE NOWAIT", id); err != nil {
				t.Errorf("PATCH had already acquired the link lock before reading the body: %v", err)
			}
		}
		return body.Read(p)
	}))
	testutil.Call(t, testHandler.UpdateWorkspaceLink, req).Want(http.StatusOK)
	if !read {
		t.Fatal("PATCH body reader was not exercised")
	}
}

func TestWorkspaceLinkProjectWritesFitOneConnection(t *testing.T) {
	ws := dbfx.Workspace(t, "Project link pool", "link-pool-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	project := dbfx.Insert(t, "project", testutil.Cols{
		"workspace_id": ws,
		"title":        "Launch",
	})
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			id := dbfx.Insert(t, "workspace_link", testutil.Cols{
				"workspace_id": ws,
				"project_id":   project,
				"name":         "Dashboard",
				"url_template": "https://example.com/dashboard",
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cfg := testPool.Config()
			cfg.MaxConns = 1
			cfg.ConnConfig.Tracer = triggerPoolTracer{cancel: cancel}
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			h := &Handler{Queries: db.New(pool), TxStarter: pool}
			req := newRequest(method, "/api/links/"+id, map[string]any{"name": "Release dashboard"})
			req.Header.Set("X-Workspace-ID", ws)
			req = withURLParam(req.WithContext(ctx), "id", id)
			w := httptest.NewRecorder()
			want := http.StatusOK
			if method == http.MethodPatch {
				h.UpdateWorkspaceLink(w, req)
			} else {
				want = http.StatusNoContent
				h.DeleteWorkspaceLink(w, req)
			}
			if ctx.Err() != nil {
				t.Fatal("project link write requested a second connection while holding the transaction")
			}
			if w.Code != want {
				t.Fatalf("want %d, got %d: %s", want, w.Code, w.Body.String())
			}
		})
	}
}

func TestWorkspaceLinkWriteWaitsForWorkspaceTeardownFence(t *testing.T) {
	ws := dbfx.Workspace(t, "Link teardown fence", "link-fence-"+uuid.NewString())
	project := dbfx.Insert(t, "project", testutil.Cols{"workspace_id": ws, "title": "Launch"})
	id := dbfx.Insert(t, "workspace_link", testutil.Cols{
		"workspace_id": ws,
		"project_id":   project,
		"name":         "Dashboard",
		"url_template": "https://example.com/dashboard",
	})
	wsID := parseUUID(ws)
	ctx := t.Context()
	scope, err := testHandler.Queries.GetWorkspaceLink(ctx, db.GetWorkspaceLinkParams{ID: parseUUID(id), WorkspaceID: wsID})
	if err != nil {
		t.Fatal(err)
	}
	teardown, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer teardown.Rollback(ctx)
	// Hold only the workspace lock, before teardown deletes any link or project.
	if _, err := testHandler.Queries.WithTx(teardown).LockWorkspaceForDelete(ctx, wsID); err != nil {
		t.Fatal(err)
	}
	writer, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	if _, err := writer.Exec(ctx, "SET LOCAL lock_timeout = 200"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	req := newRequest(http.MethodPatch, "/api/links/"+id, nil).WithContext(ctx)
	if _, ok := lockWorkspaceLinkForWrite(w, req, testHandler.Queries.WithTx(writer), wsID, scope); ok {
		t.Fatal("link writer locked a project and link while workspace teardown held its fence")
	}
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected lock failure, got %d: %s", w.Code, w.Body.String())
	}
}

func TestWorkspaceLinkConcurrentDisjointPatches(t *testing.T) {
	ws := dbfx.Workspace(t, "Concurrent links", "link-concurrent-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	id := dbfx.Insert(t, "workspace_link", testutil.Cols{
		"workspace_id": ws,
		"name":         "Docs",
		"url_template": "https://example.com/old",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	blocker, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	var blockerPID int
	if err := blocker.QueryRow(ctx, `
		SELECT pg_backend_pid() FROM workspace_link WHERE id=$1 FOR UPDATE
	`, id).Scan(&blockerPID); err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	for _, body := range []map[string]any{
		{"position": 12},
		{"url_template": "https://example.com/new"},
	} {
		req := newRequest(http.MethodPatch, "/api/links/"+id, body).WithContext(ctx)
		req.Header.Set("X-Workspace-ID", ws)
		req = withURLParam(req, "id", id)
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			w := httptest.NewRecorder()
			testHandler.UpdateWorkspaceLink(w, req)
			results <- w
		}()
	}
	close(start)

	// Keep both requests behind the same row lock. Before the fix they can
	// both read stale values and then block in UPDATE; with FOR UPDATE they
	// block before reading. Release only once both are in that lock queue.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting int
		if err := testPool.QueryRow(ctx, `
			WITH RECURSIVE waiting AS (
				SELECT pid FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))
				UNION
				SELECT a.pid FROM pg_stat_activity a
				JOIN waiting w ON w.pid = ANY(pg_blocking_pids(a.pid))
			)
			SELECT count(*) FROM waiting
		`, blockerPID).Scan(&waiting); err != nil {
			t.Fatalf("wait for concurrent PATCH lock queue: %v", err)
		}
		if waiting >= 2 {
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("concurrent PATCH requests did not reach the row lock")
		}
	}
	if err := blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case w := <-results:
			if w.Code != http.StatusOK {
				t.Fatalf("concurrent PATCH: %d %s", w.Code, w.Body.String())
			}
		case <-ctx.Done():
			t.Fatal("concurrent PATCH did not complete")
		}
	}
	stored, err := testHandler.Queries.GetWorkspaceLink(ctx, db.GetWorkspaceLinkParams{
		ID:          parseUUID(id),
		WorkspaceID: parseUUID(ws),
	})
	if err != nil {
		t.Fatal(err)
	}
	if stored.Position != 12 || stored.UrlTemplate != "https://example.com/new" {
		t.Fatalf("disjoint PATCH changes were lost: position=%d url=%q", stored.Position, stored.UrlTemplate)
	}
}

func TestWorkspaceLinkCrossWorkspaceMutations(t *testing.T) {
	ws := dbfx.Workspace(t, "Other link scope", "link-foreign-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	id := dbfx.Insert(t, "workspace_link", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"name":         "Private workspace docs",
		"url_template": "https://example.com/original",
	})
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		req := withURLParam(newRequest(method, "/api/links/"+id, map[string]any{"name": "Denied"}), "id", id)
		req.Header.Set("X-Workspace-ID", ws)
		if method == http.MethodPatch {
			testutil.Call(t, testHandler.UpdateWorkspaceLink, req).Want(http.StatusNotFound)
		} else {
			testutil.Call(t, testHandler.DeleteWorkspaceLink, req).Want(http.StatusNotFound)
		}
	}
	stored, err := testHandler.Queries.GetWorkspaceLink(context.Background(), db.GetWorkspaceLinkParams{
		ID:          parseUUID(id),
		WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatal(err)
	}
	if stored.Name != "Private workspace docs" || stored.UrlTemplate != "https://example.com/original" {
		t.Fatalf("foreign workspace mutations changed the link: %+v", stored)
	}
}

func TestWorkspaceLinkCrossWorkspaceProject(t *testing.T) {
	project := createTestProjectForResources(t, "Link foreign project")
	ws := dbfx.Workspace(t, "Other links", "links-other-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	req := newRequest("POST", "/api/links?workspace_id="+ws, map[string]any{"name": "Foreign", "url_template": "https://example.com", "project_id": project.ID})
	req.Header.Set("X-Workspace-ID", ws)
	testutil.Call(t, testHandler.CreateWorkspaceLink, req).Want(http.StatusNotFound)
	req = newRequest("GET", "/api/links?workspace_id="+ws+"&project_id="+project.ID, nil)
	req.Header.Set("X-Workspace-ID", ws)
	testutil.Call(t, testHandler.ListWorkspaceLinks, req).Want(http.StatusNotFound)
}

func TestWorkspaceLinkConcurrentCreatesKeepScopeCap(t *testing.T) {
	ws := dbfx.Workspace(t, "Link cap", "link-cap-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	project := dbfx.Insert(t, "project", testutil.Cols{"workspace_id": ws, "title": "Launch"})
	for _, scope := range []struct{ name, project string }{{"workspace", ""}, {"project", project}} {
		t.Run(scope.name, func(t *testing.T) {
			dbfx.Exec(t, `
INSERT INTO workspace_link (workspace_id, project_id, name, url_template)
SELECT $1, NULLIF($2, '')::uuid, 'Dashboard', 'https://example.com/dashboard'
FROM generate_series(1, $3::int)
`, ws, scope.project, maxLinksPerScope-1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			start := make(chan struct{})
			statuses := make(chan int, 2)
			var workers sync.WaitGroup
			for range 2 {
				body := map[string]any{"name": "Final slot", "url_template": "https://example.com/remaining"}
				if scope.project != "" {
					body["project_id"] = scope.project
				}
				req := newRequest(http.MethodPost, "/api/links", body).WithContext(ctx)
				req.Header.Set("X-Workspace-ID", ws)
				workers.Go(func() {
					<-start
					w := httptest.NewRecorder()
					testHandler.CreateWorkspaceLink(w, req)
					statuses <- w.Code
				})
			}
			close(start)
			workers.Wait()
			first, second := <-statuses, <-statuses
			if min(first, second) != http.StatusCreated || max(first, second) != http.StatusBadRequest {
				t.Fatalf("one create should take the last slot and the other should be rejected: %d, %d", first, second)
			}
			var count int
			dbfx.QueryRow(t, `SELECT count(*) FROM workspace_link WHERE workspace_id=$1 AND project_id IS NOT DISTINCT FROM NULLIF($2, '')::uuid`, ws, scope.project).Scan(&count)
			if count != maxLinksPerScope {
				t.Fatalf("stored %d links, want %d", count, maxLinksPerScope)
			}
		})
	}
}

func TestWorkspaceLinkCreateDoesNotBlockLeadWorkspaceLock(t *testing.T) {
	ws := dbfx.Workspace(t, "Links and lead", "link-lead-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	project := dbfx.Insert(t, "project", testutil.Cols{"workspace_id": ws, "title": "Launch"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := testPool.Config()
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pid := int32(conn.Conn().PgConn().PID())
	conn.Release()
	lead, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lead.Rollback(t.Context())
	lq := testHandler.Queries.WithTx(lead)
	// Same FOR UPDATE row mode as the first-lead update, before binding a chat.
	if _, err := lq.LockProjectForDelete(ctx, db.LockProjectForDeleteParams{
		ID: parseUUID(project), WorkspaceID: parseUUID(ws),
	}); err != nil {
		t.Fatal(err)
	}
	h := &Handler{Queries: db.New(pool), TxStarter: pool}
	req := newRequest(http.MethodPost, "/api/links", map[string]any{
		"project_id": project, "name": "Dashboard", "url_template": "https://example.com/dashboard",
	}).WithContext(ctx)
	req.Header.Set("X-Workspace-ID", ws)
	done := make(chan *httptest.ResponseRecorder, 1)
	var worker sync.WaitGroup
	worker.Go(func() {
		w := httptest.NewRecorder()
		h.CreateWorkspaceLink(w, req)
		done <- w
	})
	defer func() {
		cancel()
		worker.Wait()
	}()
	waitForBlockedWriter(t, ctx, pid)
	if _, err := lead.Exec(ctx, "SET LOCAL lock_timeout = 250"); err != nil {
		t.Fatal(err)
	}
	if _, err := lq.LockWorkspaceForChatSessionCreate(ctx, parseUUID(ws)); err != nil {
		t.Fatalf("waiting link creation blocked the first lead from taking its shared workspace lock: %v", err)
	}
	if err := lead.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	w := <-done
	if w.Code != http.StatusCreated {
		t.Fatalf("create after lead releases locks: %d %s", w.Code, w.Body.String())
	}
}

func TestWorkspaceLinkCleanupDoesNotInvertProjectLock(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		project      bool
		want         int
		run          func(*Handler, http.ResponseWriter, *http.Request)
	}{
		{"patch link", http.MethodPatch, false, http.StatusOK, (*Handler).UpdateWorkspaceLink},
		{"delete link", http.MethodDelete, false, http.StatusNoContent, (*Handler).DeleteWorkspaceLink},
		{"delete project", http.MethodDelete, true, http.StatusNoContent, (*Handler).DeleteProject},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := dbfx.Workspace(t, "Link cleanup", "link-cleanup-"+uuid.NewString())
			dbfx.Member(t, ws, testUserID, "owner")
			project := dbfx.Insert(t, "project", testutil.Cols{"workspace_id": ws, "title": "Launch"})
			link := dbfx.Insert(t, "workspace_link", testutil.Cols{
				"workspace_id": ws, "project_id": project, "name": "Dashboard",
				"url_template": "https://example.com/dashboard",
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cfg := testPool.Config()
			cfg.MaxConns = 1
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			conn, err := pool.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			pid := int32(conn.Conn().PgConn().PID())
			conn.Release()
			teardown, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer teardown.Rollback(t.Context())
			q := testHandler.Queries.WithTx(teardown)
			if _, err := q.LockWorkspaceForDelete(ctx, parseUUID(ws)); err != nil {
				t.Fatal(err)
			}
			// Pause workspace teardown after its link sweep and before it takes
			// the project lock. Only the new fixture's row is touched.
			if _, err := teardown.Exec(ctx, "DELETE FROM workspace_link WHERE id = $1", link); err != nil {
				t.Fatal(err)
			}
			id, path := link, "/api/links/"+link
			if tc.project {
				id, path = project, "/api/projects/"+project
			}
			req := newRequest(tc.method, path, map[string]any{"name": "Release dashboard"})
			req.Header.Set("X-Workspace-ID", ws)
			req = withURLParam(req.WithContext(ctx), "id", id)
			h := &Handler{Queries: db.New(pool), TxStarter: pool, Bus: events.New()}
			done := make(chan *httptest.ResponseRecorder, 1)
			var worker sync.WaitGroup
			worker.Go(func() {
				w := httptest.NewRecorder()
				tc.run(h, w, req)
				done <- w
			})
			defer func() {
				cancel()
				worker.Wait()
			}()
			waitForBlockedWriter(t, ctx, pid)
			if _, err := teardown.Exec(ctx, "SELECT id FROM project WHERE id = $1 FOR UPDATE NOWAIT", project); err != nil {
				t.Fatalf("workspace cleanup cannot lock the project while the concurrent write is waiting: %v", err)
			}
			if err := teardown.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case w := <-done:
				if w.Code != tc.want {
					t.Fatalf("want %d after teardown releases locks, got %d: %s", tc.want, w.Code, w.Body.String())
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestWorkspaceLinkProjectDeletion(t *testing.T) {
	project := createTestProjectForResources(t, "Link cleanup")
	req := newRequest("POST", "/api/links?workspace_id="+testWorkspaceID, map[string]any{"name": "Project docs", "url_template": "https://example.com/{project_id}", "project_id": project.ID})
	testutil.Call(t, testHandler.CreateWorkspaceLink, req).Want(http.StatusCreated)
	req = withURLParam(newRequest("DELETE", "/api/projects/"+project.ID, nil), "id", project.ID)
	testutil.Call(t, testHandler.DeleteProject, req).Want(http.StatusNoContent)
	var count int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM workspace_link WHERE project_id=$1`, project.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("orphan links: %d", count)
	}
}

func TestWorkspaceLinkValidationHTTP(t *testing.T) {
	for _, tc := range []struct{ name, url, icon, mode string }{
		{"http", "http://example.com", "", "embed"},
		{"javascript", "javascript:alert(1)", "", "embed"},
		{"unknown variable", "https://example.com/{unknown}", "", "embed"},
		{"project variable", "https://example.com/{project_id}", "", "embed"},
		{"host variable", "https://{workspace_id}.example.com", "", "embed"},
		{"userinfo", "https://user:pass@example.com", "", "embed"},
		{"bad icon", "https://example.com", "random text", "embed"},
		{"bad mode", "https://example.com", "", "popup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest("POST", "/api/links", map[string]any{"name": "Docs", "url_template": tc.url, "icon": tc.icon, "open_mode": tc.mode})
			testutil.Call(t, testHandler.CreateWorkspaceLink, req).Want(http.StatusBadRequest)
		})
	}
}

func TestWorkspaceLinkDBErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{{pgx.ErrNoRows, 404}, {errors.New("connection failed"), 500}} {
		w := httptest.NewRecorder()
		writeLinkDBError(w, tc.err)
		if w.Code != tc.want {
			t.Fatalf("%v: got %d want %d", tc.err, w.Code, tc.want)
		}
	}
}

func TestWorkspaceLinkScopes(t *testing.T) {
	ws := dbfx.Workspace(t, "Link scopes", "link-scopes-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "admin")
	project := dbfx.Project(t, "Scoped links", testutil.Cols{"workspace_id": ws})
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM workspace_link WHERE workspace_id=$1", ws) })
	create := func(projectID string, want int) {
		t.Helper()
		req := newRequest("POST", "/api/links", map[string]any{"name": "Docs", "url_template": "https://example.com", "project_id": projectID})
		req.Header.Set("X-Workspace-ID", ws)
		testutil.Call(t, testHandler.CreateWorkspaceLink, req).Want(want)
	}
	create("", http.StatusCreated)
	for i := 0; i < maxLinksPerScope; i++ {
		create(project, http.StatusCreated)
	}
	create(project, http.StatusBadRequest)
	for _, scope := range []struct {
		project string
		want    int
	}{{"", 1}, {project, maxLinksPerScope}} {
		req := newRequest("GET", "/api/links?project_id="+scope.project, nil)
		req.Header.Set("X-Workspace-ID", ws)
		var out struct {
			Links []WorkspaceLinkResponse `json:"links"`
		}
		testutil.Call(t, testHandler.ListWorkspaceLinks, req).Want(http.StatusOK).JSON(&out)
		if len(out.Links) != scope.want {
			t.Fatalf("scope %q: %d links, want %d", scope.project, len(out.Links), scope.want)
		}
	}
}

func TestWorkspaceLinkFields(t *testing.T) {
	for _, icon := range []string{"", "globe", "book-open", "🚀", "❤️", "🇫🇷", "👨‍👩‍👧", "👍🏽", "1️⃣", "©️"} {
		link := db.WorkspaceLink{Name: "  " + strings.Repeat("名", 40) + "  ", Icon: icon, UrlTemplate: "https://example.com", OpenMode: "embed"}
		if err := validateWorkspaceLink(&link); err != nil {
			t.Fatalf("icon %q: %v", icon, err)
		}
		if link.Name != strings.Repeat("名", 40) {
			t.Fatal("name was not trimmed")
		}
	}
	for _, icon := range []string{"abc", "🚀🚀", "a", "https://example.com/icon.png"} {
		link := db.WorkspaceLink{Name: "Docs", Icon: icon, UrlTemplate: "https://example.com", OpenMode: "embed"}
		if err := validateWorkspaceLink(&link); err == nil {
			t.Fatalf("invalid icon accepted: %q", icon)
		}
	}
	for _, name := range []string{"  ", strings.Repeat("名", 41)} {
		link := db.WorkspaceLink{Name: name, UrlTemplate: "https://example.com", OpenMode: "embed"}
		if err := validateWorkspaceLink(&link); err == nil {
			t.Fatal("invalid name accepted")
		}
	}
}

func TestWorkspaceLinkIconByteLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		icon  string
		valid bool
	}{
		{"family emoji fits", "👨‍👩‍👧‍👦", true},
		{"32 bytes", strings.Repeat("🚀\u200d", 4) + "🚀", true},
		{"over 32 bytes", strings.Repeat("🚀\u200d", 5) + "🚀", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			link := db.WorkspaceLink{
				Name:        "Docs",
				Icon:        tc.icon,
				UrlTemplate: "https://example.com",
				OpenMode:    "embed",
			}
			err := validateWorkspaceLink(&link)
			if (err == nil) != tc.valid {
				t.Fatalf("%d-byte icon valid=%v, error=%v", len(tc.icon), tc.valid, err)
			}
			if !tc.valid && !strings.Contains(err.Error(), "32 bytes") {
				t.Fatalf("expected icon byte-limit error, got %v", err)
			}
		})
	}
}

func TestWorkspaceLinkWorkspaceDeletion(t *testing.T) {
	ws := dbfx.Workspace(t, "Links teardown", "link-teardown-"+uuid.NewString())
	dbfx.Member(t, ws, testUserID, "owner")
	req := newRequest("POST", "/api/links", map[string]any{"name": "Docs", "url_template": "https://example.com"})
	req.Header.Set("X-Workspace-ID", ws)
	testutil.Call(t, testHandler.CreateWorkspaceLink, req).Want(http.StatusCreated)
	req = withURLParam(newRequest("DELETE", "/api/workspaces/"+ws, nil), "id", ws)
	testutil.Call(t, testHandler.DeleteWorkspace, req).Want(http.StatusNoContent)
	var count int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM workspace_link WHERE workspace_id=$1`, ws).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("orphan workspace links: %d", count)
	}
}
