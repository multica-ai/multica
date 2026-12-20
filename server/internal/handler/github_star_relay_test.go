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
	mu       sync.Mutex
	notified chan string
	events   []string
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

	// 1. Check round-trip: web caller waits, daemon claims and reports "not_starred",
	//    and server returns a probe_token bound to ownRT.
	var checkResp struct {
		Status     string `json:"status"`
		ProbeToken string `json:"probe_token"`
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
	if checkResp.Status != protocol.GithubStarStatusNotStarred || checkResp.ProbeToken == "" {
		t.Fatalf("checkResp = %+v, want status=not_starred with non-empty probe_token", checkResp)
	}

	// 2. Star round-trip: web caller clicks Star with probe_token, daemon confirms ok=true,
	//    and server persists star_prompt_starred_at.
	var starResp struct {
		OK bool `json:"ok"`
	}
	doneStar := make(chan struct{})
	go func() {
		defer close(doneStar)
		req := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/star", map[string]string{
			"probe_token": checkResp.ProbeToken,
		})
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

func TestGithubStarRelayBindsProbeToMachineAndRefusesSwitch(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	callerID := f.User(t, "Multi-Machine Owner", "star-relay-multimachine@example.test")
	f.Member(t, testWorkspaceID, callerID, "member")
	otherUserID := f.User(t, "Other Owner", "star-relay-multimachine-other@example.test")
	f.Member(t, testWorkspaceID, otherUserID, "member")

	machineA := insertGithubStarRuntime(t, f, callerID, "local", "online", "private", true)
	rec, cleanup := withGithubStarStoreAndNotifier(t)
	defer cleanup()

	// Step 1: Probe on machine A returns not_starred + probe_token bound to A.
	var checkResp struct {
		Status     string `json:"status"`
		ProbeToken string `json:"probe_token"`
	}
	doneCheck := make(chan struct{})
	go func() {
		defer close(doneCheck)
		req := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/check", nil)
		testutil.Call(t, testHandler.CheckStarPromptGithubStar, req).Want(http.StatusOK).JSON(&checkResp)
	}()
	ev := <-rec.notified
	if ev != machineA+":"+protocol.PendingWorkKindGithubStar {
		t.Fatalf("check notified = %q, want machineA", ev)
	}
	var claimed protocol.DaemonGithubStarClaimResponse
	testutil.Call(t, testHandler.ClaimDaemonGithubStarRequest, withURLParam(newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+machineA+"/github-star/claim", nil), "runtimeId", machineA)).Want(http.StatusOK).JSON(&claimed)
	testutil.Call(t, testHandler.CompleteDaemonGithubStarRequest, withURLParams(
		newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+machineA+"/github-star/"+claimed.Request.RequestID+"/complete", protocol.DaemonGithubStarResultRequest{Status: protocol.GithubStarStatusNotStarred}),
		"runtimeId", machineA, "requestId", claimed.Request.RequestID,
	)).Want(http.StatusOK)
	<-doneCheck
	if checkResp.ProbeToken == "" {
		t.Fatal("expected probe_token from not_starred check")
	}

	// Step 2: Machine B comes online with a newer last_seen_at.
	machineB := insertGithubStarRuntime(t, f, callerID, "local", "online", "private", true)
	f.Exec(t, `UPDATE agent_runtime SET last_seen_at = now() + interval '5 minutes' WHERE id = $1`, machineB)

	// Clicking Star with machine A's token MUST still target machine A, never B.
	var starResp struct {
		OK bool `json:"ok"`
	}
	doneStar := make(chan struct{})
	go func() {
		defer close(doneStar)
		req := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/star", map[string]string{
			"probe_token": checkResp.ProbeToken,
		})
		testutil.Call(t, testHandler.StarStarPromptGithubStar, req).Want(http.StatusOK).JSON(&starResp)
	}()
	starEv := <-rec.notified
	if starEv != machineA+":"+protocol.PendingWorkKindGithubStar {
		t.Fatalf("star notified %q, want machineA (%s) — must never switch to newer machineB (%s)", starEv, machineA, machineB)
	}
	// Machine B sees nothing to claim.
	var claimB protocol.DaemonGithubStarClaimResponse
	testutil.Call(t, testHandler.ClaimDaemonGithubStarRequest, withURLParam(newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+machineB+"/github-star/claim", nil), "runtimeId", machineB)).Want(http.StatusOK).JSON(&claimB)
	if claimB.Request != nil {
		t.Fatalf("machineB unexpectedly claimed %+v", claimB.Request)
	}
	// Complete on machine A.
	var claimA protocol.DaemonGithubStarClaimResponse
	testutil.Call(t, testHandler.ClaimDaemonGithubStarRequest, withURLParam(newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+machineA+"/github-star/claim", nil), "runtimeId", machineA)).Want(http.StatusOK).JSON(&claimA)
	testutil.Call(t, testHandler.CompleteDaemonGithubStarRequest, withURLParams(
		newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+machineA+"/github-star/"+claimA.Request.RequestID+"/complete", protocol.DaemonGithubStarResultRequest{OK: false}),
		"runtimeId", machineA, "requestId", claimA.Request.RequestID,
	)).Want(http.StatusOK)
	<-doneStar

	// Step 3: Machine A goes offline while Machine B stays online.
	// Using A's probe_token MUST fail cleanly (ok=false) without waking B.
	f.Exec(t, `UPDATE agent_runtime SET status = 'offline' WHERE id = $1`, machineA)
	beforeCount := rec.count()
	testutil.Call(t, testHandler.StarStarPromptGithubStar, newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/star", map[string]string{
		"probe_token": checkResp.ProbeToken,
	})).Want(http.StatusOK).JSON(&starResp)
	if starResp.OK {
		t.Fatalf("star ok = true after probed machineA went offline, want false")
	}
	if rec.count() != beforeCount {
		t.Fatalf("machineB was woken when machineA went offline: %v", rec.events)
	}

	// Step 4: Missing probe_token or another user reusing caller's probe_token fails cleanly.
	testutil.Call(t, testHandler.StarStarPromptGithubStar, newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/star", nil)).Want(http.StatusOK).JSON(&starResp)
	if starResp.OK {
		t.Fatalf("star without probe_token succeeded, want false")
	}
	testutil.Call(t, testHandler.StarStarPromptGithubStar, newRequestAs(otherUserID, http.MethodPost, "/api/me/star-prompt/github-star/star", map[string]string{
		"probe_token": checkResp.ProbeToken,
	})).Want(http.StatusOK).JSON(&starResp)
	if starResp.OK {
		t.Fatalf("other user using caller's probe_token succeeded, want false")
	}
}

func TestGithubStarRelayPersistsStarredEvenWhenBrowserDisconnects(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	callerID := f.User(t, "Disconnect Owner", "star-relay-disconnect@example.test")
	f.Member(t, testWorkspaceID, callerID, "member")
	ownRT := insertGithubStarRuntime(t, f, callerID, "local", "online", "private", true)

	rec, cleanup := withGithubStarStoreAndNotifier(t)
	defer cleanup()

	grant, err := testHandler.GithubStarRelayStore.SaveProbeGrant(context.Background(), callerID, ownRT)
	if err != nil {
		t.Fatalf("SaveProbeGrant: %v", err)
	}

	browserCtx, cancelBrowser := context.WithCancel(context.Background())
	doneStar := make(chan struct{})
	go func() {
		defer close(doneStar)
		req := newRequestAs(callerID, http.MethodPost, "/api/me/star-prompt/github-star/star", map[string]string{
			"probe_token": grant.Token,
		}).WithContext(browserCtx)
		testutil.Call(t, testHandler.StarStarPromptGithubStar, req).Want(http.StatusOK)
	}()

	<-rec.notified
	var claimed protocol.DaemonGithubStarClaimResponse
	testutil.Call(t, testHandler.ClaimDaemonGithubStarRequest, withURLParam(newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+ownRT+"/github-star/claim", nil), "runtimeId", ownRT)).Want(http.StatusOK).JSON(&claimed)
	if claimed.Request == nil {
		t.Fatal("expected claimed star request")
	}

	// Simulate the browser tab closing / aborting HTTP request while daemon executes gh.
	cancelBrowser()
	<-doneStar

	// Daemon still finishes and reports ok=true; DB MUST persist star_prompt_starred_at.
	testutil.Call(t, testHandler.CompleteDaemonGithubStarRequest, withURLParams(
		newRequestAs(callerID, http.MethodPost, "/api/daemon/runtimes/"+ownRT+"/github-star/"+claimed.Request.RequestID+"/complete", protocol.DaemonGithubStarResultRequest{OK: true}),
		"runtimeId", ownRT, "requestId", claimed.Request.RequestID,
	)).Want(http.StatusOK)

	var starredAt *time.Time
	if err := testPool.QueryRow(context.Background(), `SELECT star_prompt_starred_at FROM "user" WHERE id = $1`, callerID).Scan(&starredAt); err != nil {
		t.Fatalf("query star_prompt_starred_at: %v", err)
	}
	if starredAt == nil {
		t.Fatalf("star_prompt_starred_at remained NULL after daemon confirmed star following browser disconnect")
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

	grant, err := nodeA.SaveProbeGrant(ctx, "user-1", "rt-1")
	if err != nil {
		t.Fatalf("SaveProbeGrant: %v", err)
	}
	loaded, err := nodeB.GetProbeGrant(ctx, grant.Token)
	if err != nil || loaded == nil || loaded.UserID != "user-1" || loaded.RuntimeID != "rt-1" {
		t.Fatalf("cross-node GetProbeGrant = (%+v, %v), want user-1/rt-1", loaded, err)
	}
}
