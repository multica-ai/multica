package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/collab"
	"github.com/multica-ai/multica/server/internal/contentscreen"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// fakeScreenToken builds a token in a provider's credential shape at run
// time, so no credential-shaped literal sits in the source.
func fakeScreenToken() string {
	return strings.Join([]string{"gh", "p_", strings.Repeat("a1B2c3D4e5", 4)[:36]}, "")
}

// useContentScreen turns on screening for one test and restores the
// handler's (and the issue service's) previous screen afterwards.
func useContentScreen(t *testing.T, s contentscreen.Screener) {
	t.Helper()
	prevHandler, prevService := testHandler.ContentScreen, testHandler.IssueService.ContentScreen
	testHandler.ContentScreen, testHandler.IssueService.ContentScreen = s, s
	t.Cleanup(func() {
		testHandler.ContentScreen, testHandler.IssueService.ContentScreen = prevHandler, prevService
	})
}

func builtinScreen() contentscreen.Screener {
	return &contentscreen.Pipeline{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// screened is what the built-in screen stores for s: the result of the
// detector comment secret scanning uses.
func screened(s string) string { return redact.Replace(s, redact.Find(s)) }

// hidingScreen is an external screen that replaces secret with "[hidden]".
func hidingScreen(t *testing.T, secret string) contentscreen.Screener {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Texts []string `json:"texts"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		for i, text := range req.Texts {
			req.Texts[i] = strings.ReplaceAll(text, secret, "[hidden]")
		}
		_ = json.NewEncoder(w).Encode(req)
	}))
	t.Cleanup(srv.Close)
	ext, err := contentscreen.NewHTTP(contentscreen.HTTPConfig{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &contentscreen.Pipeline{External: ext, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// failingScreen is an external screen that is down, without fail-open.
func failingScreen(t *testing.T) contentscreen.Screener {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	ext, err := contentscreen.NewHTTP(contentscreen.HTTPConfig{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &contentscreen.Pipeline{External: ext, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func countStoredWithText(t *testing.T, query, needle string, args ...any) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), query, append(args, "%"+needle+"%")...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// Comments are secret scanning's: the built-in screen stores them as
// written, and a configured external screen still sees them first.
func TestContentScreenLeavesCommentsToSecretScanning(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	token := fakeScreenToken()
	issueID := createTestIssue(t, "comment screening", "todo", "medium")
	t.Cleanup(func() { deleteTestIssue(t, issueID) })

	useContentScreen(t, builtinScreen())
	var plain CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
		"content": "deploy with " + token + " please",
	}), "id", issueID)).Want(http.StatusCreated).JSON(&plain)
	if want := "deploy with " + token + " please"; plain.Content != want {
		t.Fatalf("built-in screen changed a comment to %q", plain.Content)
	}

	useContentScreen(t, hidingScreen(t, token))
	var created CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
		"content": "deploy with " + token + " please",
	}), "id", issueID)).Want(http.StatusCreated).JSON(&created)
	if want := "deploy with [hidden] please"; created.Content != want {
		t.Fatalf("created content = %q, want %q", created.Content, want)
	}

	var updated CommentResponse
	testutil.Call(t, testHandler.UpdateComment, withURLParam(newRequest("PUT", "/api/comments/"+created.ID, map[string]any{
		"content": "rotated, the new one is " + token,
	}), "commentId", created.ID)).Want(http.StatusOK).JSON(&updated)
	if want := "rotated, the new one is [hidden]"; updated.Content != want {
		t.Fatalf("updated content = %q, want %q", updated.Content, want)
	}

	if n := countStoredWithText(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND id <> $2 AND content LIKE $3`, token, issueID, plain.ID); n != 0 {
		t.Fatalf("%d externally screened comments still hold the credential", n)
	}
}

func TestContentScreenRedactsIssueDescriptionsOnWrite(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	useContentScreen(t, builtinScreen())
	token := fakeScreenToken()

	var created IssueResponse
	testutil.Call(t, testHandler.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title": "description screening", "description": "token: " + token,
	})).Want(http.StatusCreated).JSON(&created)
	t.Cleanup(func() { deleteTestIssue(t, created.ID) })
	if want := screened("token: " + token); created.Description == nil || *created.Description != want {
		t.Fatalf("created description = %v", created.Description)
	}

	var updated IssueResponse
	putIssueForTest(t, created.ID, map[string]any{"description": "now " + token}).Want(http.StatusOK).JSON(&updated)
	if want := screened("now " + token); updated.Description == nil || *updated.Description != want {
		t.Fatalf("updated description = %v", updated.Description)
	}

	var edited IssueResponse
	testutil.Call(t, testHandler.EditIssueDescription, withURLParam(newRequest("POST", "/api/issues/"+created.ID+"/description/edits", map[string]any{
		"edits": []collab.TextEdit{{OldText: "now", NewText: "then " + token}},
	}), "id", created.ID)).Want(http.StatusOK).JSON(&edited)
	if want := screened("then " + token + " " + token); edited.Description == nil || *edited.Description != want {
		t.Fatalf("edited description = %v, want %q", edited.Description, want)
	}

	if n := countStoredWithText(t, `SELECT count(*) FROM issue WHERE id = $1 AND description LIKE $2`, token, created.ID); n != 0 {
		t.Fatal("stored description still holds the credential")
	}
	if n := countStoredWithText(t, `SELECT count(*) FROM issue_description_revision WHERE issue_id = $1 AND content LIKE $2`, token, created.ID); n != 0 {
		t.Fatal("description history still holds the credential")
	}
}

// A title built from the description (auto_title) is built from the screened
// text, both when a short description becomes the title and when it is
// shortened into one.
func TestContentScreenRedactsAutoTitles(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	useContentScreen(t, builtinScreen())
	token := fakeScreenToken()
	for name, description := range map[string]string{
		"promoted": "deploy with " + token,
		"fallback": "deploy with " + token + "\n\nand then check the logs",
	} {
		t.Run(name, func(t *testing.T) {
			var created IssueResponse
			testutil.Call(t, testHandler.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
				"auto_title": true, "description": description,
			})).Want(http.StatusCreated).JSON(&created)
			t.Cleanup(func() { deleteTestIssue(t, created.ID) })
			if created.Title == "" || strings.Contains(created.Title, token) {
				t.Fatalf("created title = %q", created.Title)
			}
			if n := countStoredWithText(t, `SELECT count(*) FROM issue WHERE id = $1 AND (title || coalesce(description, '')) LIKE $2`, token, created.ID); n != 0 {
				t.Fatal("stored issue still holds the credential")
			}
		})
	}
}

func TestContentScreenLiveSaveDropsEditorState(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	useContentScreen(t, builtinScreen())
	token := fakeScreenToken()
	id := dbfx.Issue(t, "live screening", testutil.Cols{"description": "One"})
	start := getIssueForTest(t, id)
	state := base64.StdEncoding.EncodeToString([]byte{9, 9, 9})

	storeIssueDescription(t, id, map[string]any{
		"base_revision": *start.DescriptionRevision, "content": "One " + token, "ystate": state, "live": true,
		"contributors": []DocContributor{{Type: "member", ID: testUserID}},
	}).Want(http.StatusOK)

	after := getIssueForTest(t, id)
	if want := screened("One " + token); after.Description == nil || *after.Description != want {
		t.Fatalf("live description = %v", after.Description)
	}
	// The editor state holds the typed text, so it must not be stored.
	var states int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM issue_description_collab_state WHERE issue_id = $1`, id).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != 0 {
		t.Fatal("editor state holding the credential was stored")
	}

	// A save with nothing to redact stores its state as before.
	storeIssueDescription(t, id, map[string]any{
		"base_revision": *after.DescriptionRevision, "content": "One two", "ystate": state, "live": true,
		"contributors": []DocContributor{{Type: "member", ID: testUserID}},
	}).Want(http.StatusOK)
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM issue_description_collab_state WHERE issue_id = $1`, id).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != 1 {
		t.Fatalf("clean save stored %d editor states, want 1", states)
	}
}

func TestContentScreenRedactsChatMessagesOnWrite(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	useContentScreen(t, builtinScreen())
	token := fakeScreenToken()
	agentID := createHandlerTestAgent(t, "ContentScreenChatAgent", []byte("[]"))
	sessionID := createHandlerTestChatSession(t, agentID)

	req := newRequest("POST", "/api/chat-sessions/"+sessionID+"/messages", map[string]any{
		"content": "here is my key " + token,
	})
	req = withChatTestWorkspaceCtx(t, withURLParam(req, "sessionId", sessionID))
	testutil.Call(t, testHandler.SendChatMessage, req).Want(http.StatusCreated)

	var content string
	if err := testPool.QueryRow(context.Background(),
		`SELECT content FROM chat_message WHERE chat_session_id = $1 AND role = 'user'`, sessionID).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if want := screened("here is my key " + token); content != want {
		t.Fatalf("stored chat message = %q, want %q", content, want)
	}
	var title string
	if err := testPool.QueryRow(context.Background(), `SELECT title FROM chat_session WHERE id = $1`, sessionID).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(title, token) {
		t.Fatal("chat title derived from the message holds the credential")
	}
}

func TestContentScreenFailsClosed(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	useContentScreen(t, failingScreen(t))
	issueID := dbfx.Issue(t, "fail closed")
	marker := "fail-closed-marker-" + issueID

	resp := testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
		"content": marker,
	}), "id", issueID)).Want(http.StatusServiceUnavailable)
	if body := resp.Map(); body["code"] != "content_screen_unavailable" {
		t.Fatalf("refusal body = %v", body)
	}
	if n := countStoredWithText(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND content LIKE $2`, marker, issueID); n != 0 {
		t.Fatal("a comment was stored although the screen was down")
	}

	putIssueForTest(t, issueID, map[string]any{"description": marker}).Want(http.StatusServiceUnavailable)
	testutil.Call(t, testHandler.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title": "never created", "description": marker,
	})).Want(http.StatusServiceUnavailable)
	if n := countStoredWithText(t, `SELECT count(*) FROM issue WHERE workspace_id = $1 AND description LIKE $2`, marker, testWorkspaceID); n != 0 {
		t.Fatal("a description was stored although the screen was down")
	}

	// Writes without text to screen are not held up.
	putIssueForTest(t, issueID, map[string]any{"priority": "high"}).Want(http.StatusOK)
}

func TestContentScreenOffStoresTextAsWritten(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	useContentScreen(t, nil)
	token := fakeScreenToken()
	issueID := createTestIssue(t, "screening off", "todo", "medium")
	t.Cleanup(func() { deleteTestIssue(t, issueID) })
	var created CommentResponse
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{
		"content": token,
	}), "id", issueID)).Want(http.StatusCreated).JSON(&created)
	if created.Content != token {
		t.Fatalf("screening off changed the comment to %q", created.Content)
	}
}
