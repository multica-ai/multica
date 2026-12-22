package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// The workspace view of MCP call logs hides the
// target of a call that the reader cannot see now, through the real Auth and
// workspace middleware the route runs behind.
func TestMCPCallLogsHideTargetsReaderCannotSee(t *testing.T) {
	ctx := context.Background()
	ws := dbfx.Workspace(t, "mcp log redaction", "mcp-log-redact-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-mcplog-"+uuid.NewString()+"@example.test")
	admin := dbfx.User(t, "Admin", "admin-mcplog-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, admin, "admin")
	reqAs := func(user, method, path string, body any) *http.Request {
		r := newRequestAs(user, method, path, body)
		r.Header.Set("X-Workspace-ID", ws)
		return r
	}

	// Alice's targets: a private doc, a workspace doc, a doc she deletes,
	// a private project she is in with an issue and a comment, and a doc that
	// was workspace when she read it and is private to her now.
	newDoc := func(title, vis string) string {
		var d DocResponse
		testutil.Call(t, testHandler.CreateDoc, reqAs(alice, "POST", "/api/docs", map[string]any{"title": title, "visibility": vis})).
			Want(http.StatusCreated).JSON(&d)
		t.Cleanup(func() {
			dbfx.Exec(t, "DELETE FROM doc_version WHERE doc_id=$1", d.ID)
			dbfx.Exec(t, "DELETE FROM doc WHERE id=$1", d.ID)
		})
		return d.ID
	}
	privDoc := newDoc("Alice private plan", "private")
	wsDoc := newDoc("Shared runbook", "workspace")
	gone := newDoc("Deleted private notes", "private")
	dbfx.Exec(t, "DELETE FROM doc WHERE id=$1", gone)
	reclaimed := newDoc("Later reclaimed", "workspace")
	dbfx.Exec(t, "UPDATE doc SET visibility='private', owner_id=$2 WHERE id=$1", reclaimed, alice)
	project := dbfx.Project(t, "Secret project", testutil.Cols{"workspace_id": ws, "visibility": "private"})
	dbfx.InsertNoID(t, "project_member", testutil.Cols{"workspace_id": ws, "project_id": project, "user_id": alice},
		"project_id = $1 AND user_id = $2", project, alice)
	issue := dbfx.Issue(t, "Secret issue", testutil.Cols{"workspace_id": ws, "project_id": project})
	openProject := dbfx.Project(t, "Open project", testutil.Cols{"workspace_id": ws})
	goneProject := dbfx.Project(t, "Deleted project", testutil.Cols{"workspace_id": ws})
	dbfx.Exec(t, "DELETE FROM project WHERE id=$1", goneProject)

	comment := dbfx.Comment(t, issue, "secret comment", testutil.Cols{"workspace_id": ws, "author_id": alice})
	// An issue outside any private project, with a live comment and a deleted
	// one, and an issue in another workspace.
	openIssue := dbfx.Issue(t, "Open issue", testutil.Cols{"workspace_id": ws})
	liveComment := dbfx.Comment(t, openIssue, "live comment", testutil.Cols{"workspace_id": ws, "author_id": alice})
	goneComment := dbfx.Comment(t, openIssue, "deleted comment", testutil.Cols{"workspace_id": ws, "author_id": alice})
	dbfx.Exec(t, "DELETE FROM comment WHERE id=$1", goneComment)
	softComment := dbfx.Comment(t, openIssue, "soft-deleted comment", testutil.Cols{"workspace_id": ws, "author_id": alice})
	dbfx.Exec(t, "UPDATE comment SET deleted_at = now() WHERE id=$1", softComment)
	otherWS := dbfx.Workspace(t, "mcp log other", "mcp-log-other-"+uuid.NewString())
	otherIssue := dbfx.Issue(t, "Other workspace issue", testutil.Cols{"workspace_id": otherWS})

	type entry struct {
		tool, targetType, targetID, issueID, summary string
		adminSees                                    bool
		identifier, errMsg, status                   string
		// ownHidden: the target is gone or elsewhere, so not even the caller
		// can open it.
		ownHidden bool
		// ownError: the caller can open what the failed call names, so the
		// error stays in the caller's own logs.
		ownError bool
		// strayTarget: the recorded target is an argument the call did not
		// act on, so it is not returned and grants nothing.
		strayTarget bool
	}
	entries := []entry{
		// Failed or denied calls that never resolved their target.
		{tool: "get_issue", targetType: "issue", summary: "", identifier: "SEC-7", errMsg: "issue SEC-7 not found", status: "error"},
		{tool: "get_issue", targetType: "issue", identifier: "SEC-7", errMsg: "comment " + comment + " does not fit one result", status: "error"},
		{tool: "add_comment", targetType: "comment", summary: "secret reply", identifier: "SEC-7", errMsg: "denied", status: "denied"},
		{tool: "get_project_context", targetType: "project", summary: "Secret project", errMsg: `project "Secret project" not found`, status: "error"},
		{tool: "create_doc", targetType: "doc", summary: "Private plan title", errMsg: "failed", status: "error"},
		// Failed creates that name a readable object they did not act on.
		{tool: "create_issue", targetType: "issue", targetID: openIssue, issueID: openIssue, identifier: "OPEN-1", summary: "Secret issue", errMsg: "Active duplicate issue exists: SEC-9", status: "error", strayTarget: true},
		{tool: "create_doc", targetType: "doc", targetID: wsDoc, summary: "Secret doc title", errMsg: "failed", status: "denied", strayTarget: true},
		{"create_issue", "issue", openIssue, openIssue, "Open issue", true, "", "", "", false, false, false},
		{"add_comment", "comment", comment, issue, "secret comment", false, "", "", "", false, false, false},
		{"get_doc", "doc", privDoc, "", "Alice private plan", false, "", "", "", false, false, false},
		{"get_doc", "doc", wsDoc, "", "Shared runbook", true, "", "", "", false, false, false},
		{"get_doc", "doc", gone, "", "Deleted private notes", false, "", "", "", true, false, false},
		{"get_doc", "doc", reclaimed, "", "Later reclaimed", false, "", "", "", false, false, false},
		{"get_project_context", "project", project, "", "Secret project", false, "", "", "", false, false, false},
		{"get_project_context", "project", openProject, "", "Open project", true, "", "", "", false, false, false},
		{"get_project_context", "project", goneProject, "", "Deleted project", false, "", "", "", true, false, false},
		{"get_issue", "issue", issue, issue, "Secret issue", false, "", "", "", false, false, false},
		{"create_comment", "comment", uuid.NewString(), issue, "comment body", false, "", "", "", true, false, false},
		{"add_comment", "comment", liveComment, openIssue, "live comment", true, "", "", "", false, false, false},
		{"add_comment", "comment", goneComment, openIssue, "deleted comment", false, "", "", "", true, false, false},
		{"add_comment", "comment", softComment, openIssue, "soft-deleted comment", false, "", "", "", true, false, false},
		// A comment call that failed before the comment was created still
		// records the (visible) issue it named.
		{tool: "add_comment", targetType: "comment", issueID: openIssue, summary: "unsent reply", errMsg: "failed", status: "error", ownError: true},
		{"get_issue", "issue", otherIssue, otherIssue, "Other workspace issue", false, "", "", "", true, false, false},
		{"resources/read", "resource", "multica://ws/docs/" + privDoc, "", "multica://ws/docs/" + privDoc, false, "", "", "", false, false, false},
	}
	ids := map[string]entry{}
	for _, e := range entries {
		id := dbid.NewV7()
		var issueID = parseUUIDOrInvalid(e.issueID)
		status := e.status
		if status == "" {
			status = "ok"
		}
		if _, err := testHandler.Queries.InsertMCPCallLog(ctx, db.InsertMCPCallLogParams{
			ID: id, WorkspaceID: parseUUID(ws), UserID: parseUUID(alice), AuthType: "pat",
			TokenName: "t", TokenPrefix: "mul_x", ClientName: "client", ToolName: e.tool, ActionKind: "read",
			Status: status, TargetType: e.targetType, TargetID: e.targetID, IssueID: issueID, Summary: e.summary,
			IssueIdentifier: e.identifier, ErrorMessage: e.errMsg, IdempotencyKey: "key-" + e.summary,
		}); err != nil {
			t.Fatal(err)
		}
		ids[uuidToString(id)] = e
	}
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM mcp_call_log WHERE workspace_id=$1", ws) })

	list := func(user, scope string) []MCPCallLogResponse {
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": user, "exp": time.Now().Add(time.Hour).Unix()}).SignedString(auth.JWTSecret())
		if err != nil {
			t.Fatal(err)
		}
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/mcp/logs?scope="+scope, nil),
			"X-Workspace-ID", ws, "Authorization", "Bearer "+token)
		serve := middleware.Auth(testHandler.Queries, nil, nil)(middleware.RequireWorkspaceMember(testHandler.Queries)(http.HandlerFunc(testHandler.ListMCPCallLogs)))
		var resp ListMCPCallLogsResponse
		testutil.Call(t, serve.ServeHTTP, req).Want(http.StatusOK).JSON(&resp)
		if len(resp.Logs) != len(entries) {
			t.Fatalf("%s logs = %d, want %d", scope, len(resp.Logs), len(entries))
		}
		return resp.Logs
	}

	for _, l := range list(admin, "workspace") {
		e := ids[l.ID]
		redacted := l.TargetID == "" && l.IssueID == nil && l.Summary == "" && l.IssueIdentifier == "" && l.ErrorMessage == "" && l.IdempotencyKey == ""
		if e.adminSees == redacted {
			t.Errorf("admin view of %s %s: target=%q issue=%v summary=%q, want visible=%v", e.tool, e.targetType, l.TargetID, l.IssueID, l.Summary, e.adminSees)
		}
		if l.ToolName != e.tool || l.Status == "" {
			t.Errorf("call metadata lost: %+v", l)
		}
	}
	// Alice sees the details of her own calls, including what she typed in
	// failed ones, unless the recorded target is gone. The error text needs a
	// target she can open.
	for _, l := range list(alice, "me") {
		e := ids[l.ID]
		if e.ownHidden {
			if l.TargetID != "" || l.IssueID != nil || l.Summary != "" || l.IssueIdentifier != "" || l.ErrorMessage != "" || l.IdempotencyKey != "" {
				t.Errorf("own log of a missing target %s %s shows details: %+v", l.ToolName, l.TargetType, l)
			}
			continue
		}
		if e.strayTarget {
			e.targetID, e.issueID, e.identifier = "", "", ""
		}
		wantError := ""
		if e.ownError {
			wantError = e.errMsg
		}
		if l.Summary != e.summary || l.TargetID != e.targetID || (l.IssueID != nil) != (e.issueID != "") || l.IssueIdentifier != e.identifier || l.ErrorMessage != wantError || l.IdempotencyKey != "key-"+e.summary {
			t.Errorf("own log %s %s redacted: %+v", l.ToolName, l.TargetType, l)
		}
	}
	// The comment_id filter matches nothing for a reader who cannot see the
	// comment, and still works for one who can.
	byComment := func(user, scope string, commentIDs ...string) int {
		target := comment
		if len(commentIDs) > 0 {
			target = commentIDs[0]
		}
		token, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": user, "exp": time.Now().Add(time.Hour).Unix()}).SignedString(auth.JWTSecret())
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/mcp/logs?scope="+scope+"&comment_id="+target, nil),
			"X-Workspace-ID", ws, "Authorization", "Bearer "+token)
		serve := middleware.Auth(testHandler.Queries, nil, nil)(middleware.RequireWorkspaceMember(testHandler.Queries)(http.HandlerFunc(testHandler.ListMCPCallLogs)))
		var resp ListMCPCallLogsResponse
		testutil.Call(t, serve.ServeHTTP, req).Want(http.StatusOK).JSON(&resp)
		return len(resp.Logs)
	}
	if n := byComment(admin, "workspace"); n != 0 {
		t.Errorf("admin found %d logs by a hidden comment id", n)
	}
	if n := byComment(alice, "me"); n != 1 {
		t.Errorf("alice found %d logs by her comment id, want 1", n)
	}
	// The filter follows the list's rule: a deleted comment matches nothing,
	// while a live one on a visible issue still does.
	if n := byComment(admin, "workspace", softComment); n != 0 {
		t.Errorf("admin found %d logs by a soft-deleted comment id, want 0", n)
	}
	if n := byComment(admin, "workspace", liveComment); n != 1 {
		t.Errorf("admin found %d logs by a live comment id, want 1", n)
	}
}

// A failed call records whatever UUID the caller typed, under the kind of the
// tool it called. The same ID logged as two kinds on one page must still be
// checked as each kind: a doc lookup by an issue's ID must not hide the issue
// call from an admin, and an issue lookup by a doc's ID must not reveal a doc
// the reader has since lost access to.
func TestMCPCallLogsCheckEachTargetKindSeparately(t *testing.T) {
	ctx := context.Background()
	ws := dbfx.Workspace(t, "mcp log kinds", "mcp-log-kinds-"+uuid.NewString())
	alice := dbfx.User(t, "Alice", "alice-mcpkind-"+uuid.NewString()+"@example.test")
	bob := dbfx.User(t, "Bob", "bob-mcpkind-"+uuid.NewString()+"@example.test")
	admin := dbfx.User(t, "Admin", "admin-mcpkind-"+uuid.NewString()+"@example.test")
	dbfx.Member(t, ws, alice, "member")
	dbfx.Member(t, ws, bob, "member")
	dbfx.Member(t, ws, admin, "admin")

	openIssue := dbfx.Issue(t, "Public audit target", testutil.Cols{"workspace_id": ws})
	var doc DocResponse
	req := newRequestAs(bob, "POST", "/api/docs", map[string]any{"title": "Board draft", "visibility": "workspace"})
	req.Header.Set("X-Workspace-ID", ws)
	testutil.Call(t, testHandler.CreateDoc, req).Want(http.StatusCreated).JSON(&doc)
	t.Cleanup(func() {
		dbfx.Exec(t, "DELETE FROM doc_version WHERE doc_id=$1", doc.ID)
		dbfx.Exec(t, "DELETE FROM doc WHERE id=$1", doc.ID)
	})
	// Alice read the doc while it was shared; Bob has made it private since.
	dbfx.Exec(t, "UPDATE doc SET visibility='private', owner_id=$2 WHERE id=$1", doc.ID, bob)
	// Alice read an issue of a private project she has since left.
	project := dbfx.Project(t, "Merger", testutil.Cols{"workspace_id": ws, "visibility": "private"})
	secretIssue := dbfx.Issue(t, "Secret merger issue", testutil.Cols{"workspace_id": ws, "project_id": project})

	type entry struct {
		name                                         string
		tool, targetType, targetID, issueID, summary string
		status                                       string
	}
	// Oldest first: each successful call is followed by a failed call that
	// names the same ID as another kind, so the failed one is read first.
	entries := []entry{
		{"issue read", "get_issue", "issue", openIssue, openIssue, "Public audit target", "ok"},
		{"doc lookup by issue id", "get_doc", "doc", openIssue, "", "", "error"},
		{"doc read", "get_doc", "doc", doc.ID, "", "Board draft", "ok"},
		{"issue lookup by doc id", "get_issue", "issue", doc.ID, doc.ID, "", "error"},
		{"private issue read", "get_issue", "issue", secretIssue, secretIssue, "Secret merger issue", "ok"},
		{"doc lookup by private issue id", "get_doc", "doc", secretIssue, "", "", "error"},
	}
	byID := map[string]entry{}
	for _, e := range entries {
		id := dbid.NewV7()
		if _, err := testHandler.Queries.InsertMCPCallLog(ctx, db.InsertMCPCallLogParams{
			ID: id, WorkspaceID: parseUUID(ws), UserID: parseUUID(alice), AuthType: "pat",
			TokenName: "t", TokenPrefix: "mul_x", ClientName: "client", ToolName: e.tool, ActionKind: "read",
			Status: e.status, TargetType: e.targetType, TargetID: e.targetID, IssueID: parseUUIDOrInvalid(e.issueID),
			Summary: e.summary,
		}); err != nil {
			t.Fatal(err)
		}
		byID[uuidToString(id)] = e
	}
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM mcp_call_log WHERE workspace_id=$1", ws) })

	list := func(user, scope string) map[string]MCPCallLogResponse {
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"sub": user, "exp": time.Now().Add(time.Hour).Unix()}).SignedString(auth.JWTSecret())
		if err != nil {
			t.Fatal(err)
		}
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/mcp/logs?scope="+scope, nil),
			"X-Workspace-ID", ws, "Authorization", "Bearer "+token)
		serve := middleware.Auth(testHandler.Queries, nil, nil)(middleware.RequireWorkspaceMember(testHandler.Queries)(http.HandlerFunc(testHandler.ListMCPCallLogs)))
		var resp ListMCPCallLogsResponse
		testutil.Call(t, serve.ServeHTTP, req).Want(http.StatusOK).JSON(&resp)
		if len(resp.Logs) != len(entries) {
			t.Fatalf("%s logs = %d, want %d", scope, len(resp.Logs), len(entries))
		}
		out := map[string]MCPCallLogResponse{}
		for _, l := range resp.Logs {
			out[byID[l.ID].name] = l
		}
		return out
	}

	// The admin still sees the call on the public issue.
	adminView := list(admin, "workspace")
	if l := adminView["issue read"]; l.TargetID != openIssue || l.IssueID == nil || l.Summary != "Public audit target" {
		t.Errorf("admin view of the public issue call redacted: %+v", l)
	}
	// Alice no longer sees what she lost access to.
	own := list(alice, "me")
	if l := own["doc read"]; l.TargetID != "" || l.Summary != "" {
		t.Errorf("own log of a doc now private to someone else not redacted: %+v", l)
	}
	if l := own["private issue read"]; l.TargetID != "" || l.IssueID != nil || l.Summary != "" {
		t.Errorf("own log of an issue in a project she left not redacted: %+v", l)
	}
}
