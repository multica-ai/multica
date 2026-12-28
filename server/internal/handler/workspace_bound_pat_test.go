package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// MUL-10994: a workspace-bound personal access token acts only in the
// workspace it is bound to, even when its user belongs to other workspaces.
// WorkspaceMiddleware already enforces that for workspace-scoped routes; these
// tests cover the handlers that resolve the workspace themselves.

// boundPATWorkspaceID is a workspace the fixture user is not acting in. The
// checks compare against the token's binding, so it need not exist.
const boundPATWorkspaceID = "00000000-0000-0000-0000-0000000109a4"

func withBoundPAT(r *http.Request, workspaceID string) *http.Request {
	return r.WithContext(middleware.WithPersonalAccessToken(r.Context(), middleware.PATAuth{
		UserID:      testUserID,
		TokenPrefix: "mul_test",
		WorkspaceID: workspaceID,
	}))
}

func TestPatBoundToOtherWorkspace(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if patBoundToOtherWorkspace(req, testWorkspaceIDOrFixed()) {
		t.Fatal("a request without a PAT is not bound anywhere")
	}
	if patBoundToOtherWorkspace(withBoundPAT(req, ""), boundPATWorkspaceID) {
		t.Fatal("an unbound PAT may reach any of its user's workspaces")
	}
	bound := withBoundPAT(req, boundPATWorkspaceID)
	if patBoundToOtherWorkspace(bound, strings.ToUpper(boundPATWorkspaceID)) {
		t.Fatal("the bound workspace in another spelling is the same workspace")
	}
	for _, other := range []string{"00000000-0000-0000-0000-000000000001", "", "not-a-uuid"} {
		if !patBoundToOtherWorkspace(bound, other) {
			t.Fatalf("workspace %q must count as a different workspace", other)
		}
	}
}

// testWorkspaceIDOrFixed keeps the DB-free test above independent of the
// fixture workspace, which is empty when no database is available.
func testWorkspaceIDOrFixed() string {
	if testWorkspaceID != "" {
		return testWorkspaceID
	}
	return "00000000-0000-0000-0000-000000000002"
}

func TestRequireWorkspaceMemberRefusesPATBoundElsewhere(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	req := newRequest(http.MethodGet, "/", nil)

	w := httptest.NewRecorder()
	if _, ok := testHandler.requireWorkspaceMember(w, withBoundPAT(req, boundPATWorkspaceID), testWorkspaceID, "workspace not found"); ok {
		t.Fatal("a PAT bound to another workspace passed the membership check")
	}
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}

	w = httptest.NewRecorder()
	if _, ok := testHandler.requireWorkspaceMember(w, withBoundPAT(req, testWorkspaceID), testWorkspaceID, "workspace not found"); !ok {
		t.Fatalf("a PAT bound to this workspace was refused: %d %s", w.Code, w.Body.String())
	}
}

func TestClaimTasksByRuntime_WorkspaceBoundPATClaimsOnlyItsWorkspace(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	rt := createClaimReclaimRuntime(t, ctx, "Bound PAT claim rt")
	a, i := createClaimReclaimAgentAndIssue(t, ctx, rt, "Bound PAT claim agent")
	taskID := seedQueuedIssueTask(t, ctx, a, rt, i)
	body := map[string]any{"daemon_id": batchClaimTestDaemonID, "runtime_ids": []string{rt}, "max_tasks": 5}

	w := httptest.NewRecorder()
	testHandler.ClaimTasksByRuntime(w, withBoundPAT(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/claim", body), boundPATWorkspaceID))
	if got := decodeBatchClaim(t, w); len(got.Tasks) != 0 {
		t.Fatalf("a PAT bound to another workspace claimed %d tasks", len(got.Tasks))
	}
	assertTaskStatus(t, ctx, taskID, "queued")

	w = httptest.NewRecorder()
	testHandler.ClaimTasksByRuntime(w, withBoundPAT(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/claim", body), testWorkspaceID))
	if got := decodeBatchClaim(t, w); len(got.Tasks) != 1 || got.Tasks[0].ID != taskID {
		t.Fatalf("a PAT bound to the runtime's workspace claimed %+v, want task %s", got.Tasks, taskID)
	}
}

func TestDaemonRPCClaim_ReplaysWorkspaceBoundPAT(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	rt := createClaimReclaimRuntime(t, ctx, "Bound PAT rpc rt")
	a, i := createClaimReclaimAgentAndIssue(t, ctx, rt, "Bound PAT rpc agent")
	taskID := seedQueuedIssueTask(t, ctx, a, rt, i)
	body, _ := json.Marshal(map[string]any{"daemon_id": batchClaimTestDaemonID, "runtime_ids": []string{rt}, "max_tasks": 5})

	claim := func(boundTo string) batchClaimResponse {
		t.Helper()
		identity := daemonws.ClientIdentity{
			UserID:              testUserID,
			PersonalAccessToken: &daemonws.PersonalAccessToken{TokenPrefix: "mul_test", WorkspaceID: boundTo},
		}
		status, raw, err := testHandler.DaemonRPCHandler(ctx, identity, "tasks.claim", body)
		if err != nil || status != http.StatusOK {
			t.Fatalf("rpc claim: status=%d err=%v body=%s", status, err, raw)
		}
		var resp batchClaimResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("decode rpc claim: %v", err)
		}
		return resp
	}

	if got := claim(boundPATWorkspaceID); len(got.Tasks) != 0 {
		t.Fatalf("a WS connection with a PAT bound to another workspace claimed %d tasks", len(got.Tasks))
	}
	assertTaskStatus(t, ctx, taskID, "queued")
	if got := claim(testWorkspaceID); len(got.Tasks) != 1 || got.Tasks[0].ID != taskID {
		t.Fatalf("a WS connection with a PAT bound to the runtime's workspace claimed %+v, want task %s", got.Tasks, taskID)
	}
}

func TestDaemonWebSocketIdentity_KeepsWorkspaceBoundPAT(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	req := withBoundPAT(newRequest(http.MethodGet, "/api/daemon/ws", nil), boundPATWorkspaceID)

	identity, ok := testHandler.buildDaemonWebSocketIdentity(httptest.NewRecorder(), req, nil, testUserID)
	if !ok {
		t.Fatal("identity without runtimes was refused")
	}
	if identity.PersonalAccessToken == nil || identity.PersonalAccessToken.WorkspaceID != boundPATWorkspaceID {
		t.Fatalf("identity dropped the PAT binding: %+v", identity.PersonalAccessToken)
	}

	// A runtime in another workspace cannot join the connection at all.
	rt := createClaimReclaimRuntime(t, context.Background(), "Bound PAT ws rt")
	w := httptest.NewRecorder()
	if _, ok := testHandler.buildDaemonWebSocketIdentity(w, req, []string{rt}, testUserID); ok {
		t.Fatal("a PAT bound to another workspace connected a runtime outside it")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
}

func TestDaemonDeregister_WorkspaceBoundPATSkipsOtherWorkspace(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	rt := createClaimReclaimRuntime(t, ctx, "Bound PAT deregister rt")
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET status = 'online' WHERE id = $1`, rt); err != nil {
		t.Fatalf("mark runtime online: %v", err)
	}

	w := httptest.NewRecorder()
	testHandler.DaemonDeregister(w, withBoundPAT(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/deregister",
		map[string]any{"runtime_ids": []string{rt}}), boundPATWorkspaceID))
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_runtime WHERE id = $1`, rt).Scan(&status); err != nil {
		t.Fatalf("read runtime status: %v", err)
	}
	if status != "online" {
		t.Fatalf("a PAT bound to another workspace took the runtime %s (response %d %s)", status, w.Code, w.Body.String())
	}
}

func TestDownloadAttachment_WorkspaceBoundPATReadsOnlyItsWorkspace(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	store := &mockStorage{}
	origStorage, origCfg, origSigner := testHandler.Storage, testHandler.cfg, testHandler.CFSigner
	testHandler.Storage = store
	testHandler.cfg.AttachmentDownloadMode = "proxy"
	testHandler.CFSigner = nil
	t.Cleanup(func() {
		testHandler.Storage, testHandler.cfg, testHandler.CFSigner = origStorage, origCfg, origSigner
	})

	key := "downloads/bound-pat.txt"
	store.put(key, []byte("bound pat body"))
	id := seedAttachmentURL(t, "https://s3.example.com/test-bucket/"+key, "bound-pat.txt", "text/plain", int64(len("bound pat body")))

	download := func(boundTo string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/attachments/"+id+"/download", nil)
		req.Header.Set("X-User-ID", testUserID)
		w := httptest.NewRecorder()
		newDownloadRouter().ServeHTTP(w, withBoundPAT(req, boundTo))
		return w.Code
	}
	if code := download(boundPATWorkspaceID); code != http.StatusNotFound {
		t.Fatalf("a PAT bound to another workspace got %d for this workspace's attachment, want 404", code)
	}
	if code := download(testWorkspaceID); code != http.StatusOK {
		t.Fatalf("a PAT bound to the attachment's workspace got %d, want 200", code)
	}
}

func TestUploadFile_WorkspaceBoundPATUploadsOnlyIntoItsWorkspace(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	origStorage := testHandler.Storage
	testHandler.Storage = &mockStorage{}
	t.Cleanup(func() {
		testHandler.Storage = origStorage
		testPool.Exec(context.Background(), `DELETE FROM attachment WHERE workspace_id = $1 AND filename = 'bound-pat-upload.txt'`, testWorkspaceID)
	})

	upload := func(workspaceHeader, boundTo string) int {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, err := writer.CreateFormFile("file", "bound-pat-upload.txt")
		if err != nil {
			t.Fatal(err)
		}
		part.Write([]byte("hello"))
		writer.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/upload-file", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("X-User-ID", testUserID)
		if workspaceHeader != "" {
			req.Header.Set("X-Workspace-ID", workspaceHeader)
		}
		w := httptest.NewRecorder()
		testHandler.UploadFile(w, withBoundPAT(req, boundTo))
		return w.Code
	}
	if code := upload(testWorkspaceID, boundPATWorkspaceID); code != http.StatusForbidden {
		t.Fatalf("upload into another workspace: status %d, want 403", code)
	}
	if code := upload("", boundPATWorkspaceID); code != http.StatusForbidden {
		t.Fatalf("user-level upload with a bound PAT: status %d, want 403", code)
	}
	if code := upload(testWorkspaceID, testWorkspaceID); code != http.StatusOK {
		t.Fatalf("upload into the bound workspace: status %d, want 200", code)
	}
}

func TestPluginAction_WorkspaceBoundPATReachesOnlyItsWorkspace(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	installationID := installPluginForAction(t, []string{"issues:read"})
	issueID := createTestIssue(t, "Bound PAT plugin issue", "todo", "none")

	get := func(boundTo string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := pluginActionRequest(http.MethodGet, "/issues", installationID, nil, map[string]string{"issue_ref": issueID})
		testHandler.GetPluginIssue(w, withBoundPAT(req, boundTo))
		return w
	}
	if w := get(boundPATWorkspaceID); w.Code != http.StatusForbidden {
		t.Fatalf("a PAT bound to another workspace reached its installation: status=%d body=%s", w.Code, w.Body.String())
	}
	if w := get(testWorkspaceID); w.Code != http.StatusOK {
		t.Fatalf("a PAT bound to the installation's workspace was refused: status=%d body=%s", w.Code, w.Body.String())
	}
}

func decodeBatchClaim(t *testing.T, w *httptest.ResponseRecorder) batchClaimResponse {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("claim: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp batchClaimResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	return resp
}
