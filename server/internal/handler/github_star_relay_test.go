package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type githubStarPendingWorkRecorder struct {
	mu      sync.Mutex
	notified chan string
	events  []string
}

func newGithubStarPendingWorkRecorder() *githubStarPendingWorkRecorder {
	return &githubStarPendingWorkRecorder{notified: make(chan string, 16)}
}

func (r *githubStarPendingWorkRecorder) NotifyPendingWork(runtimeID, kind string) {
	r.mu.Lock()
	r.events = append(r.events, runtimeID+":"+kind)
	r.mu.Unlock()
	select {
	case r.notified <- runtimeID + ":" + kind:
	default:
	}
}

func (r *githubStarPendingWorkRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

func insertGithubStarRuntime(t *testing.T, f *testutil.Fixture, ownerID, runtimeMode, status, visibility string, capable bool) string {
	t.Helper()
	meta := `{}`
	if capable {
		meta = `{"capabilities":["` + protocol.DaemonCapabilityGithubStarV1 + `"]}`
	}
	return f.Insert(t, "agent_runtime", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"daemon_id":    "daemon-" + randomID(),
		"name":         "Star Relay Runtime",
		"runtime_mode": runtimeMode,
		"provider":     "claude",
		"status":       status,
		"visibility":   visibility,
		"owner_id":     ownerID,
		"device_info":  "macOS",
		"metadata":     testutil.Raw("'" + meta + "'::jsonb"),
		"last_seen_at": testutil.Raw("now()"),
	})
}

func withGithubStarStoreAndNotifier(t *testing.T) (*githubStarPendingWorkRecorder, func()) {
	t.Helper()
	origStore := testHandler.GithubStarRelayStore
	origNotifier := testHandler.DaemonPendingWork
	rec := newGithubStarPendingWorkRecorder()
	testHandler.GithubStarRelayStore = NewInMemoryGithubStarRelayStore()
	testHandler.DaemonPendingWork = rec
	return rec, func() {
		testHandler.GithubStarRelayStore = origStore
		testHandler.DaemonPendingWork = origNotifier
	}
}

func TestGithubStarRelayRejectsCloudOtherUserOfflineIncapableAndRemovedMember(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	callerID := f.User(t, "Relay Caller", "star-relay-caller@example.test")
	f.Member(t, testWorkspaceID, callerID, "owner")
	otherUserID := f.User(t, "Other Member", "star-relay-other@example.test")
	f.Member(t, testWorkspaceID, otherUserID, "member")

	// 1. Caller's own CLOUD runtime advertising github-star-v1: MUST NEVER be selected.
	cloudRT := insertGithubStarRuntime(t, f, callerID, "cloud", "online", "private", true)
	// 2. Another user's PUBLIC online local runtime advertising github-star-v1:
	//    MUST NEVER be selected even though caller is a workspace owner.
	otherRT := insertGithubStarRuntime(t, f, otherUserID, "local", "online", "public", true)
	// 3. Caller's own OFFLINE local runtime advertising github-star-v1.
	insertGithubStarRuntime(t, f, callerID, "local", "offline", "private", true)
	// 4. Caller's own ONLINE local runtime WITHOUT github-star-v1 capability.
	insertGithubStarRuntime(t, f, callerID, "local", "online", "private", false)

	rec, cleanup := withGithubStarStoreAndNotifier(t)
	defer cleanup()

	var checkResp struct {
		Status string `json:"status"`
	}
	reqCheck := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/check", nil)
	testutil.Call(t, testHandler.CheckStarPromptGithubStar, reqCheck).Want(http.StatusOK).JSON(&checkResp)
	if checkResp.Status != protocol.GithubStarStatusUnavailable {
		t.Fatalf("check status = %q, want %q", checkResp.Status, protocol.GithubStarStatusUnavailable)
	}

	var starResp struct {
		OK bool `json:"ok"`
	}
	reqStar := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/star", nil)
	testutil.Call(t, testHandler.StarStarPromptGithubStar, reqStar).Want(http.StatusOK).JSON(&starResp)
	if starResp.OK {
		t.Fatalf("star ok = true, want false when no eligible personal local runtime exists")
	}
	if rec.count() != 0 {
		t.Fatalf("expected 0 daemon pending-work notifications, got %d (%v)", rec.count(), rec.events)
	}

	// Defense-in-depth: cloud runtime attempting to claim/complete directly gets 403.
	cloudClaimReq := withURLParam(newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+cloudRT+"/github-star/claim", nil), "runtimeId", cloudRT)
	testutil.Call(t, testHandler.ClaimDaemonGithubStarRequest, cloudClaimReq).Want(http.StatusForbidden)
	cloudCompleteReq := withURLParams(
		newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+cloudRT+"/github-star/req-1/complete", map[string]any{"ok": true}),
		"runtimeId", cloudRT, "requestId", "req-1",
	)
	testutil.Call(t, testHandler.CompleteDaemonGithubStarRequest, cloudCompleteReq).Want(http.StatusForbidden)

	// Cross-runtime tampering: otherRT cannot complete a request belonging to caller's runtime.
	ownRT := insertGithubStarRuntime(t, f, callerID, "local", "online", "private", true)
	queued, err := testHandler.GithubStarRelayStore.Create(context.Background(), callerID, ownRT, protocol.GithubStarActionStar)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	tamperReq := withURLParams(
		newRequestAs(otherUserID, http.MethodPost, "/api/daemon/runtimes/"+otherRT+"/github-star/"+queued.ID+"/complete", map[string]any{"ok": true}),
		"runtimeId", otherRT, "requestId", queued.ID,
	)
	testutil.Call(t, testHandler.CompleteDaemonGithubStarRequest, tamperReq).Want(http.StatusNotFound)

	// Workspace-bound PAT scoped to another workspace must not relay through ownRT.
	boundCheckReq := withBoundPAT(newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/check", nil), boundPATWorkspaceID)
	testutil.Call(t, testHandler.CheckStarPromptGithubStar, boundCheckReq).Want(http.StatusOK).JSON(&checkResp)
	if checkResp.Status != protocol.GithubStarStatusUnavailable {
		t.Fatalf("workspace-bound PAT check status = %q, want unavailable", checkResp.Status)
	}

	// Removed workspace member must not relay through a stale runtime row.
	f.Exec(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, callerID)
	removedCheckReq := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/check", nil)
	testutil.Call(t, testHandler.CheckStarPromptGithubStar, removedCheckReq).Want(http.StatusOK).JSON(&checkResp)
	if checkResp.Status != protocol.GithubStarStatusUnavailable {
		t.Fatalf("removed member check status = %q, want unavailable", checkResp.Status)
	}
}

func TestGithubStarRelayPersonalLocalDaemonEndToEnd(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	callerID := f.User(t, "Relay Owner", "star-relay-e2e@example.test")
	f.Member(t, testWorkspaceID, callerID, "member")
	ownRT := insertGithubStarRuntime(t, f, callerID, "local", "online", "private", true)

	rec, cleanup := withGithubStarStoreAndNotifier(t)
	defer cleanup()

	// 1. Check round-trip: web caller waits, daemon claims and reports "not_starred".
	var checkResp struct {
		Status string `json:"status"`
	}
	doneCheck := make(chan struct{})
	go func() {
		defer close(doneCheck)
		req := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/check", nil)
		testutil.Call(t, testHandler.CheckStarPromptGithubStar, req).Want(http.StatusOK).JSON(&checkResp)
	}()

	select {
	case ev := <-rec.notified:
		if ev != ownRT+":"+protocol.PendingWorkKindGithubStar {
			t.Fatalf("notified = %q, want %q", ev, ownRT+":"+protocol.PendingWorkKindGithubStar)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pending-work wakeup on check")
	}

	var claimed protocol.DaemonGithubStarClaimResponse
	claimReq := withURLParam(newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+ownRT+"/github-star/claim", nil), "runtimeId", ownRT)
	testutil.Call(t, testHandler.ClaimDaemonGithubStarRequest, claimReq).Want(http.StatusOK).JSON(&claimed)
	if claimed.Request == nil || claimed.Request.Action != protocol.GithubStarActionCheck {
		t.Fatalf("claimed = %+v, want action=check", claimed.Request)
	}

	completeReq := withURLParams(
		newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+ownRT+"/github-star/"+claimed.Request.RequestID+"/complete", protocol.DaemonGithubStarResultRequest{
			Status: protocol.GithubStarStatusNotStarred,
		}),
		"runtimeId", ownRT, "requestId", claimed.Request.RequestID,
	)
	testutil.Call(t, testHandler.CompleteDaemonGithubStarRequest, completeReq).Want(http.StatusOK)

	<-doneCheck
	if checkResp.Status != protocol.GithubStarStatusNotStarred {
		t.Fatalf("check status = %q, want not_starred", checkResp.Status)
	}

	// 2. Star round-trip: web caller clicks Star, daemon confirms ok=true,
	//    and server persists star_prompt_starred_at.
	var starResp struct {
		OK bool `json:"ok"`
	}
	doneStar := make(chan struct{})
	go func() {
		defer close(doneStar)
		req := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/star", nil)
		testutil.Call(t, testHandler.StarStarPromptGithubStar, req).Want(http.StatusOK).JSON(&starResp)
	}()

	select {
	case <-rec.notified:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for pending-work wakeup on star")
	}

	claimed = protocol.DaemonGithubStarClaimResponse{}
	claimStarReq := withURLParam(newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+ownRT+"/github-star/claim", nil), "runtimeId", ownRT)
	testutil.Call(t, testHandler.ClaimDaemonGithubStarRequest, claimStarReq).Want(http.StatusOK).JSON(&claimed)
	if claimed.Request == nil || claimed.Request.Action != protocol.GithubStarActionStar {
		t.Fatalf("claimed = %+v, want action=star", claimed.Request)
	}

	completeStarReq := withURLParams(
		newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+ownRT+"/github-star/"+claimed.Request.RequestID+"/complete", protocol.DaemonGithubStarResultRequest{
			OK: true,
		}),
		"runtimeId", ownRT, "requestId", claimed.Request.RequestID,
	)
	testutil.Call(t, testHandler.CompleteDaemonGithubStarRequest, completeStarReq).Want(http.StatusOK)

	<-doneStar
	if !starResp.OK {
		t.Fatalf("star ok = false, want true")
	}
	var starredAt *time.Time
	if err := testPool.QueryRow(context.Background(), `SELECT star_prompt_starred_at FROM "user" WHERE id = $1`, callerID).Scan(&starredAt); err != nil {
		t.Fatalf("query star_prompt_starred_at: %v", err)
	}
	if starredAt == nil {
		t.Fatalf("star_prompt_starred_at was not persisted after confirmed daemon star")
	}
}

func TestRedisGithubStarRelayStore_CrossNodeWaitAndAtomicClaim(t *testing.T) {
	rdb := newRedisTestClient(t)
	ctx := context.Background()
	nodeA := NewRedisGithubStarRelayStore(rdb)
	nodeB := NewRedisGithubStarRelayStore(rdb)

	created, err := nodeA.Create(ctx, "user-1", "rt-1", protocol.GithubStarActionStar)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// Concurrent PopPending across two nodes: only one wins the atomic claim.
	var wg sync.WaitGroup
	var won []*GithubStarRelayRequest
	var mu sync.Mutex
	for _, store := range []GithubStarRelayStore{nodeA, nodeB} {
		wg.Add(1)
		go func(s GithubStarRelayStore) {
			defer wg.Done()
			req, err := s.PopPending(ctx, "rt-1")
			if err != nil {
				t.Errorf("PopPending: %v", err)
				return
			}
			if req != nil {
				mu.Lock()
				won = append(won, req)
				mu.Unlock()
			}
		}(store)
	}
	wg.Wait()
	if len(won) != 1 || won[0].ID != created.ID {
		t.Fatalf("concurrent claims won = %+v, want exactly 1 for %s", won, created.ID)
	}

	waitDone := make(chan *GithubStarRelayRequest, 1)
	go func() {
		waitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		got, err := nodeA.Wait(waitCtx, created.ID)
		if err != nil {
			t.Errorf("Wait: %v", err)
			return
		}
		waitDone <- got
	}()

	if err := nodeB.Complete(ctx, created.ID, "rt-1", "", true); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	got := <-waitDone
	if got == nil || got.Status != GithubStarRelayCompleted || !got.OK {
		raw, _ := json.Marshal(got)
		t.Fatalf("Wait result = %s, want completed ok=true", raw)
	}
}
