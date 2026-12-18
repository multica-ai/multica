package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/integrations/lark"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestFeishuScheduledResults(t *testing.T) {
	if testPool == nil {
		t.Skip("requires database")
	}
	ctx := t.Context()
	agent := dbfx.Agent(t, "scheduled-"+uuid.NewString(), "")
	ap := createWebhookTestAutopilot(t, agent, "active", "run_only")
	box, err := secretbox.New(make([]byte, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := lark.NewInstallationService(testHandler.Queries, box)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := svc.Upsert(ctx, lark.InstallationParams{WorkspaceID: parseUUID(testWorkspaceID), AgentID: parseUUID(agent), InstallerUserID: parseUUID(testUserID), AppID: "cli_" + uuid.NewString(), AppSecret: "fixture", BotOpenID: "ou_bot"})
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, "DELETE FROM channel_installation WHERE id=$1", inst.ID)
	var mu sync.Mutex
	accepted := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"fixture","expire":7200}`)
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/open-apis/im/v1/messages" || r.URL.Query().Get("receive_id_type") != "open_id" || body["receive_id"] != "ou_creator" || body["msg_type"] != "text" || body["content"] != `{"text":"report"}` {
			t.Error("wrong private message")
		}
		mu.Lock()
		defer mu.Unlock()
		accepted[body["uuid"]]++
		if accepted[body["uuid"]] == 1 {
			// Provider accepted the request but the response was lost.
			conn, _, e := w.(http.Hijacker).Hijack()
			if e != nil {
				t.Error(e)
				return
			}
			conn.Close()
			return
		}
		fmt.Fprint(w, `{"code":0,"data":{"message_id":"om_ack"}}`)
	}))
	defer srv.Close()
	worker := func() *Handler {
		return &Handler{DB: testPool, Queries: testHandler.Queries, LarkInstallations: svc, LarkAPIClient: lark.NewHTTPAPIClient(lark.HTTPClientConfig{BaseURL: srv.URL})}
	}
	h := worker()
	set := func(method string, status int) {
		req := withURLParam(newRequest(method, "/", nil), "id", ap)
		testutil.Call(t, h.FeishuResults, req).Want(status)
	}
	set("PUT", 409)
	other := dbfx.User(t, "Another member", uuid.NewString()+"@example.com")
	dbfx.Member(t, testWorkspaceID, other, "admin")
	testutil.Call(t, h.FeishuResults, withURLParam(newRequestAs(other, "PUT", "/", nil), "id", ap)).Want(http.StatusForbidden)
	binding := dbfx.Insert(t, "channel_user_binding", testutil.Cols{"workspace_id": testWorkspaceID, "multica_user_id": testUserID, "installation_id": inst.ID, "channel_type": "feishu", "channel_user_id": "ou_creator"})
	dbfx.Cleanup(t, "DELETE FROM feishu_result_subscription WHERE autopilot_id=$1", ap)
	task := dbfx.Task(t, agent, testutil.Cols{"status": "completed", "completed_at": testutil.Raw("now()")})
	enqueue := func(source string) string {
		run := dbfx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": ap, "source": source, "task_id": task, "status": "running"})
		dbfx.Cleanup(t, "DELETE FROM feishu_result_delivery WHERE run_id=$1", run)
		for range 2 {
			_, err := h.Queries.UpdateAutopilotRunTerminalWithQuota(ctx, db.UpdateAutopilotRunTerminalWithQuotaParams{RunID: parseUUID(run), TerminalStatus: "completed", Result: []byte(`{"output":"report","session_id":"private"}`)})
			if err != nil {
				t.Fatal(err)
			}
		}
		return run
	}
	empty := func() {
		if _, err := h.claimFeishuResult(ctx); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("unexpected claim: %v", err)
		}
	}
	enqueue("schedule")
	empty()
	set("PUT", 204)
	// A rollback must remove both the completed status and the enqueue.
	rolled := dbfx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": ap, "source": "schedule", "task_id": task, "status": "running"})
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = h.Queries.WithTx(tx).UpdateAutopilotRunTerminalWithQuota(ctx, db.UpdateAutopilotRunTerminalWithQuotaParams{RunID: parseUUID(rolled), TerminalStatus: "completed", Result: []byte(`{"output":"report"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM feishu_result_delivery WHERE run_id=$1", rolled).Scan(&n); err != nil || n != 1 {
		t.Fatalf("transactional enqueue: %d %v", n, err)
	}
	empty()
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	empty()
	enqueue("manual")
	empty()
	run := enqueue("schedule")
	set("PUT", 204)
	claim := func() feishuClaim {
		c, err := h.claimFeishuResult(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	send := func(c feishuClaim) {
		if err := h.deliverFeishuResult(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	due := func(id string) {
		dbfx.Exec(t, "UPDATE feishu_result_delivery SET next_attempt_at=now() WHERE run_id=$1", id)
	}
	// Two replicas racing for the same result get a single lease.
	type outcome struct {
		c   feishuClaim
		err error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() { c, err := h.claimFeishuResult(ctx); results <- outcome{c, err} }()
	}
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || !errors.Is(b.err, pgx.ErrNoRows) {
		t.Fatalf("lease race: %v %v", a.err, b.err)
	}
	first := a.c
	empty()
	send(first)
	empty()
	h = worker()
	due(run)
	crashed := claim()
	due(run)
	// Start a fresh polling loop against the same database after the
	// previous worker died holding a lease. No in-memory retry survives.
	func() {
		restarted := worker()
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		done := make(chan struct{})
		go func() { defer close(done); restarted.RunFeishuResults(runCtx) }()
		defer func() { cancel(); <-done }()
		for dbfx.Count(t, "SELECT count(*) FROM feishu_result_delivery WHERE run_id=$1 AND state='sent'", run) == 0 {
			select {
			case <-runCtx.Done():
				t.Fatal("restarted worker failed to recover")
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	if err := h.finishFeishuResult(ctx, crashed, "pending", "stale", ""); err != nil {
		t.Fatal(err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM feishu_result_delivery WHERE run_id=$1 AND state='sent' AND message_id='om_ack' AND attempts=3", run) != 1 {
		t.Fatal("ACK missing or stale lease overwrote it")
	}
	empty()
	var status struct {
		Enabled bool   `json:"enabled"`
		Last    string `json:"last_delivery"`
	}
	testutil.Call(t, h.FeishuResults, withURLParam(newRequest("GET", "/", nil), "id", ap)).Want(200).JSON(&status)
	if !status.Enabled || status.Last != "sent" {
		t.Fatalf("unexpected delivery status %+v", status)
	}
	expired := enqueue("schedule")
	dbfx.Exec(t, "UPDATE feishu_result_delivery SET first_attempt_at=now()-interval '1 hour' WHERE run_id=$1", expired)
	send(claim())
	if dbfx.Count(t, "SELECT count(*) FROM feishu_result_delivery WHERE run_id=$1 AND state='uncertain'", expired) != 1 {
		t.Fatal("unsafe replay after dedup window")
	}
	cancelled := enqueue("schedule")
	set("DELETE", 204)
	set("GET", 200)
	set("PUT", 204)
	send(claim())
	if dbfx.Count(t, "SELECT count(*) FROM feishu_result_delivery WHERE run_id=$1 AND state='cancelled'", cancelled) != 1 {
		t.Fatal("old subscription replayed")
	}
	enqueue("schedule")
	dbfx.Exec(t, "DELETE FROM channel_user_binding WHERE id=$1", binding)
	send(claim())
	mu.Lock()
	defer mu.Unlock()
	if len(accepted) != 1 || accepted[run] != 2 {
		t.Fatalf("expected one stable UUID across both sends: %v", accepted)
	}
}
