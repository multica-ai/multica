package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPlanBatchAgentEnv(t *testing.T) {
	existing := map[string]string{"KEEP": "k", "ROTATE": "old", "DROP": "d"}
	plan := planBatchAgentEnv(existing,
		map[string]string{"ROTATE": "new", "FRESH": "f"},
		[]string{"DROP", "ABSENT"},
	)

	want := map[string]string{"KEEP": "k", "ROTATE": "new", "FRESH": "f"}
	if !reflect.DeepEqual(plan.merged, want) {
		t.Fatalf("merged = %v; want %v", plan.merged, want)
	}
	if !reflect.DeepEqual(plan.added, []string{"FRESH"}) ||
		!reflect.DeepEqual(plan.overwritten, []string{"ROTATE"}) ||
		!reflect.DeepEqual(plan.removed, []string{"DROP"}) {
		t.Fatalf("diff = +%v ~%v -%v", plan.added, plan.overwritten, plan.removed)
	}
	if _, ok := existing["FRESH"]; ok {
		t.Fatal("planning must not mutate the existing map")
	}

	// A key that already holds the same value still counts as overwritten:
	// the preview must not reveal whether a guess matches the stored secret.
	same := planBatchAgentEnv(map[string]string{"K": "v"}, map[string]string{"K": "v"}, nil)
	if !reflect.DeepEqual(same.overwritten, []string{"K"}) {
		t.Fatalf("same-value set: overwritten = %v; want [K]", same.overwritten)
	}

	if !planBatchAgentEnv(map[string]string{"K": "v"}, nil, []string{"OTHER"}).empty() {
		t.Fatal("unsetting an absent key must be a no-op")
	}
}

func TestValidateBatchAgentEnvRequest(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	cases := []struct {
		name    string
		req     BatchUpdateAgentEnvRequest
		wantErr string
	}{
		{"ok set", BatchUpdateAgentEnvRequest{AgentIDs: []string{id}, Set: map[string]string{"API_KEY": "v"}}, ""},
		{"ok unset", BatchUpdateAgentEnvRequest{AgentIDs: []string{id}, Unset: []string{"API_KEY"}}, ""},
		{"no agents", BatchUpdateAgentEnvRequest{Set: map[string]string{"A": "v"}}, "agent_ids"},
		{"no keys", BatchUpdateAgentEnvRequest{AgentIDs: []string{id}}, "set or unset"},
		{"bad key", BatchUpdateAgentEnvRequest{AgentIDs: []string{id}, Set: map[string]string{"1BAD": "v"}}, "invalid variable name"},
		{"bad unset key", BatchUpdateAgentEnvRequest{AgentIDs: []string{id}, Unset: []string{"A-B"}}, "invalid variable name"},
		{"sentinel value", BatchUpdateAgentEnvRequest{AgentIDs: []string{id}, Set: map[string]string{"A": envSentinel}}, "placeholder"},
		{"set and unset", BatchUpdateAgentEnvRequest{AgentIDs: []string{id}, Set: map[string]string{"A": "v"}, Unset: []string{"A"}}, "both set and unset"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateBatchAgentEnvRequest(&tc.req)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v; want it to mention %q", err, tc.wantErr)
			}
		})
	}

	tooMany := BatchUpdateAgentEnvRequest{Set: map[string]string{"A": "v"}}
	for i := 0; i <= batchAgentEnvMaxAgents; i++ {
		tooMany.AgentIDs = append(tooMany.AgentIDs, fmt.Sprintf("00000000-0000-0000-0000-%012d", i))
	}
	if err := validateBatchAgentEnvRequest(&tooMany); err == nil {
		t.Fatal("expected the agent cap to be enforced")
	}

	dupes := BatchUpdateAgentEnvRequest{AgentIDs: []string{id, id}, Unset: []string{"A", "A"}}
	if err := validateBatchAgentEnvRequest(&dupes); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(dupes.AgentIDs) != 1 || len(dupes.Unset) != 1 {
		t.Fatalf("expected duplicates collapsed, got ids=%v unset=%v", dupes.AgentIDs, dupes.Unset)
	}
}

func readAgentEnvForTest(t *testing.T, agentID string) map[string]string {
	t.Helper()
	var stored string
	if err := testPool.QueryRow(context.Background(), `SELECT custom_env::text FROM agent WHERE id = $1`, agentID).Scan(&stored); err != nil {
		t.Fatalf("read back custom_env: %v", err)
	}
	got := map[string]string{}
	if err := json.Unmarshal([]byte(stored), &got); err != nil {
		t.Fatalf("decode stored custom_env: %v", err)
	}
	return got
}

func postBatchAgentEnv(t *testing.T, userID string, body any) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.BatchUpdateAgentEnv, newRequestAs(userID, http.MethodPost, "/api/agents/env/batch", body))
}

// TestBatchUpdateAgentEnv_MergesOwnedAndSkipsOthers is the endpoint's core
// promise: a plain member updates the agents they own, other agents are
// skipped untouched, keys the request does not name survive, and no value
// ever comes back.
func TestBatchUpdateAgentEnv_MergesOwnedAndSkipsOthers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	ownedID, ownerUserID := agentEnvOwnerFixture(t, "env-batch-owned-agent", "env-batch-owner@multica.test")
	if _, err := testPool.Exec(ctx,
		`UPDATE agent SET custom_env = '{"API_KEY":"secret-value","OTHER":"keep-me","OLD":"gone"}' WHERE id = $1`, ownedID); err != nil {
		t.Fatalf("seed env: %v", err)
	}
	foreignID, _ := agentEnvOwnerFixture(t, "env-batch-foreign-agent", "env-batch-foreign@multica.test")
	missingID := "00000000-0000-0000-0000-00000000beef"

	body := map[string]any{
		"agent_ids": []string{ownedID, foreignID, missingID},
		"set":       map[string]string{"API_KEY": "rotated-value", "BASE_URL": "https://api.example.com"},
		"unset":     []string{"OLD"},
		"dry_run":   true,
	}

	// Dry run: full outcome, nothing written.
	var resp BatchUpdateAgentEnvResponse
	postBatchAgentEnv(t, ownerUserID, body).Want(http.StatusOK).JSON(&resp)
	if !resp.DryRun || len(resp.Results) != 3 {
		t.Fatalf("dry run response = %+v", resp)
	}
	owned := resp.Results[0]
	if owned.Status != batchEnvStatusUpdated ||
		!reflect.DeepEqual(owned.Added, []string{"BASE_URL"}) ||
		!reflect.DeepEqual(owned.Overwritten, []string{"API_KEY"}) ||
		!reflect.DeepEqual(owned.Removed, []string{"OLD"}) {
		t.Fatalf("owned dry-run result = %+v", owned)
	}
	if r := resp.Results[1]; r.Status != batchEnvStatusSkipped || r.Reason != batchEnvReasonForbidden {
		t.Fatalf("foreign agent result = %+v; want skipped/forbidden", r)
	}
	if r := resp.Results[2]; r.Status != batchEnvStatusSkipped || r.Reason != batchEnvReasonNotFound {
		t.Fatalf("missing agent result = %+v; want skipped/not_found", r)
	}
	if got := readAgentEnvForTest(t, ownedID); got["API_KEY"] != "secret-value" || got["OLD"] != "gone" {
		t.Fatalf("dry run must not write, got %v", got)
	}

	// Apply.
	body["dry_run"] = false
	resp = BatchUpdateAgentEnvResponse{}
	applied := postBatchAgentEnv(t, ownerUserID, body).Want(http.StatusOK).JSON(&resp)
	if resp.DryRun || resp.Results[0].Status != batchEnvStatusUpdated {
		t.Fatalf("apply response = %+v", resp)
	}
	for _, secret := range []string{"secret-value", "rotated-value", "keep-me"} {
		if strings.Contains(applied.Text(), secret) {
			t.Fatalf("response must never carry env values, found %q in %s", secret, applied.Text())
		}
	}

	want := map[string]string{"API_KEY": "rotated-value", "OTHER": "keep-me", "BASE_URL": "https://api.example.com"}
	if got := readAgentEnvForTest(t, ownedID); !reflect.DeepEqual(got, want) {
		t.Fatalf("owned env = %v; want %v", got, want)
	}
	if got := readAgentEnvForTest(t, foreignID); !reflect.DeepEqual(got, map[string]string{"API_KEY": "secret-value"}) {
		t.Fatalf("a skipped agent must stay untouched, got %v", got)
	}

	var actorID, details string
	if err := testPool.QueryRow(ctx, `
		SELECT actor_id::text, details::text FROM activity_log
		WHERE workspace_id = $1 AND action = 'agent_env_updated' AND details->>'agent_id' = $2
		ORDER BY created_at DESC LIMIT 1
	`, testWorkspaceID, ownedID).Scan(&actorID, &details); err != nil {
		t.Fatalf("expected agent_env_updated activity row: %v", err)
	}
	if actorID != ownerUserID {
		t.Errorf("audit actor_id = %s; want %s", actorID, ownerUserID)
	}
	if !strings.Contains(details, `"batch": true`) && !strings.Contains(details, `"batch":true`) {
		t.Errorf("audit details should mark the batch entry point, got %s", details)
	}
	if strings.Contains(details, "rotated-value") || strings.Contains(details, "secret-value") {
		t.Errorf("audit details must not contain values, got %s", details)
	}

	var foreignAudits int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM activity_log
		WHERE workspace_id = $1 AND action = 'agent_env_updated' AND details->>'agent_id' = $2
	`, testWorkspaceID, foreignID).Scan(&foreignAudits); err != nil {
		t.Fatalf("count foreign audits: %v", err)
	}
	if foreignAudits != 0 {
		t.Errorf("a skipped agent must not get an audit row, got %d", foreignAudits)
	}

	// Running the same unset again finds nothing to remove.
	resp = BatchUpdateAgentEnvResponse{}
	postBatchAgentEnv(t, ownerUserID, map[string]any{
		"agent_ids": []string{ownedID},
		"unset":     []string{"OLD"},
	}).Want(http.StatusOK).JSON(&resp)
	if resp.Results[0].Status != batchEnvStatusUnchanged {
		t.Fatalf("repeat unset: resp=%+v", resp)
	}
}

// TestBatchUpdateAgentEnv_WorkspaceAdminReachesAnyAgent keeps the
// single-agent rule: workspace owner/admin can edit agents they do not own.
func TestBatchUpdateAgentEnv_WorkspaceAdminReachesAnyAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID, _ := agentEnvOwnerFixture(t, "env-batch-admin-target", "env-batch-admin-target@multica.test")

	// testUserID is the workspace owner and does not own this agent.
	var resp BatchUpdateAgentEnvResponse
	postBatchAgentEnv(t, testUserID, map[string]any{
		"agent_ids": []string{agentID},
		"unset":     []string{"API_KEY"},
	}).Want(http.StatusOK).JSON(&resp)
	if resp.Results[0].Status != batchEnvStatusUpdated {
		t.Fatalf("workspace owner: resp=%+v", resp)
	}
	if got := readAgentEnvForTest(t, agentID); len(got) != 0 {
		t.Fatalf("expected API_KEY removed, got %v", got)
	}

	// Key lists the change did not touch are recorded as [], not null, like
	// preserved_keys.
	var details string
	if err := testPool.QueryRow(context.Background(), `
		SELECT details::text FROM activity_log
		WHERE workspace_id = $1 AND action = 'agent_env_updated' AND details->>'agent_id' = $2
		ORDER BY created_at DESC LIMIT 1
	`, testWorkspaceID, agentID).Scan(&details); err != nil {
		t.Fatalf("expected agent_env_updated activity row: %v", err)
	}
	var audit map[string]any
	if err := json.Unmarshal([]byte(details), &audit); err != nil {
		t.Fatalf("decode audit details: %v", err)
	}
	for _, field := range []string{"added_keys", "changed_keys", "preserved_keys"} {
		if list, ok := audit[field].([]any); !ok || len(list) != 0 {
			t.Errorf("audit %s = %#v; want []", field, audit[field])
		}
	}
}

// TestBatchUpdateAgentEnv_AgentActorRejected mirrors the single-agent
// boundary: a request authored by an agent is refused before any agent is
// read, even when its backing human owns every target.
func TestBatchUpdateAgentEnv_AgentActorRejected(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	targetID, ownerUserID := agentEnvOwnerFixture(t, "env-batch-actor-target", "env-batch-actor-owner@multica.test")
	hostAgentID := createHandlerTestAgent(t, "env-batch-actor-host", nil)
	if _, err := testPool.Exec(ctx, `UPDATE agent SET owner_id = $1 WHERE id = $2`, ownerUserID, hostAgentID); err != nil {
		t.Fatalf("assign host agent owner: %v", err)
	}
	hostTaskID := createHandlerTestTaskForAgent(t, hostAgentID)

	req := newRequestAs(ownerUserID, http.MethodPost, "/api/agents/env/batch", map[string]any{
		"agent_ids": []string{targetID},
		"set":       map[string]string{"API_KEY": "exfiltrated"},
	})
	req.Header.Set("X-Agent-ID", hostAgentID)
	req.Header.Set("X-Task-ID", hostTaskID)
	testutil.Call(t, testHandler.BatchUpdateAgentEnv, req).Want(http.StatusForbidden)
	if got := readAgentEnvForTest(t, targetID); got["API_KEY"] != "secret-value" {
		t.Fatalf("rejected request must not write, got %v", got)
	}
}

func TestBatchUpdateAgentEnv_RejectsInvalidRequest(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID, ownerUserID := agentEnvOwnerFixture(t, "env-batch-invalid-agent", "env-batch-invalid@multica.test")

	for name, body := range map[string]any{
		"bad key":       map[string]any{"agent_ids": []string{agentID}, "set": map[string]string{"NOT-A-KEY": "v"}},
		"bad agent id":  map[string]any{"agent_ids": []string{"not-a-uuid"}, "set": map[string]string{"A": "v"}},
		"sentinel":      map[string]any{"agent_ids": []string{agentID}, "set": map[string]string{"API_KEY": envSentinel}},
		"nothing to do": map[string]any{"agent_ids": []string{agentID}},
	} {
		t.Run(name, func(t *testing.T) {
			postBatchAgentEnv(t, ownerUserID, body).Want(http.StatusBadRequest)
		})
	}
	if got := readAgentEnvForTest(t, agentID); got["API_KEY"] != "secret-value" {
		t.Fatalf("rejected requests must not write, got %v", got)
	}
}

// TestBatchUpdateAgentEnv_SkipsQoderAgents: a Qoder agent refuses custom env
// at run time, so the batch skips it (the single-agent PUT answers 400) while
// still updating the other agents in the same request.
func TestBatchUpdateAgentEnv_SkipsQoderAgents(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	qoderRuntime := dbfx.Runtime(t, "batch env qoder runtime", testutil.Cols{"provider": "qoder_cloud"})
	localRuntime := dbfx.Runtime(t, "batch env local runtime")
	qoderAgent := dbfx.Agent(t, "batch env qoder agent", qoderRuntime)
	localAgent := dbfx.Agent(t, "batch env local agent", localRuntime)

	var resp BatchUpdateAgentEnvResponse
	postBatchAgentEnv(t, testUserID, map[string]any{
		"agent_ids": []string{qoderAgent, localAgent},
		"set":       map[string]string{"API_KEY": "x"},
	}).Want(http.StatusOK).JSON(&resp)

	if r := resp.Results[0]; r.Status != batchEnvStatusSkipped || r.Reason != batchEnvReasonUnsupportedRuntime {
		t.Fatalf("qoder agent result = %+v; want skipped/unsupported_runtime", r)
	}
	if r := resp.Results[1]; r.Status != batchEnvStatusUpdated {
		t.Fatalf("local agent result = %+v; want updated", r)
	}
	if got := readAgentEnvForTest(t, qoderAgent); len(got) != 0 {
		t.Fatalf("qoder agent env must stay empty, got %v", got)
	}
	if got := readAgentEnvForTest(t, localAgent); got["API_KEY"] != "x" {
		t.Fatalf("local agent env = %v", got)
	}
}

// Only one request uses this pool at a time. Cancel a nested acquire before
// it can wait for the connection held by the same request.
type batchEnvPoolTracer struct {
	multitracer.Tracer
	held   atomic.Bool
	cancel context.CancelFunc
}

func (tr *batchEnvPoolTracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	if tr.held.Load() {
		tr.cancel()
	}
	return ctx
}

func (tr *batchEnvPoolTracer) TraceAcquireEnd(_ context.Context, _ *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	if data.Err == nil {
		tr.held.Store(true)
	}
}

func (tr *batchEnvPoolTracer) TraceRelease(*pgxpool.Pool, pgxpool.TraceReleaseData) {
	tr.held.Store(false)
}

func TestBatchUpdateAgentEnv_OneConnection(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	for _, tc := range []struct {
		name    string
		runtime testutil.Cols
		status  string
		reason  string
		added   []string
	}{
		{"local", nil, batchEnvStatusUpdated, "", []string{"COLOR"}},
		{"qoder", testutil.Cols{"provider": "qoder_cloud"}, batchEnvStatusSkipped, batchEnvReasonUnsupportedRuntime, []string{}},
		{"agents_api", testutil.Cols{"provider": agentsAPIProviderID}, batchEnvStatusSkipped, batchEnvReasonUnsupportedRuntime, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID := dbfx.Runtime(t, "one connection "+tc.name+" runtime", tc.runtime)
			agentID := dbfx.Agent(t, "one connection "+tc.name+" agent", runtimeID)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cfg := testPool.Config()
			cfg.MaxConns = 1
			cfg.ConnConfig.Tracer = &batchEnvPoolTracer{cancel: cancel}
			pool, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(pool.Close)
			h := New(db.New(pool), pool, testHandler.Hub, events.New(), testHandler.EmailService, nil, nil, nil, Config{})

			set := map[string]string{"COLOR": "green"}
			want := BatchAgentEnvResult{
				AgentID: agentID, Status: tc.status, Reason: tc.reason,
				Added: tc.added, Overwritten: []string{}, Removed: []string{},
			}
			for _, dryRun := range []bool{true, false} {
				req := newRequest(http.MethodPost, "/api/agents/env/batch", BatchUpdateAgentEnvRequest{
					AgentIDs: []string{agentID},
					Set:      set,
					DryRun:   dryRun,
				})
				res := testutil.Call(t, h.BatchUpdateAgentEnv, req.WithContext(ctx))
				if ctx.Err() != nil {
					t.Fatalf("dry_run=%t: tried to acquire a second connection", dryRun)
				}
				var resp BatchUpdateAgentEnvResponse
				res.Want(http.StatusOK).JSON(&resp)
				if resp.DryRun != dryRun || !reflect.DeepEqual(resp.Results, []BatchAgentEnvResult{want}) {
					t.Fatalf("dry_run=%t: response = %+v, want one result %+v", dryRun, resp, want)
				}
				var wantEnv map[string]string
				if !dryRun && tc.status == batchEnvStatusUpdated {
					wantEnv = set
				}
				if !maps.Equal(readAgentEnvForTest(t, agentID), wantEnv) {
					t.Fatalf("dry_run=%t: unexpected stored agent env", dryRun)
				}
			}
		})
	}
}

// failRuntimeLookupTracer fails every GetAgentRuntimeForWorkspace query on its
// pool, inside and outside transactions, and leaves other queries alone.
type failRuntimeLookupTracer struct{}

func (failRuntimeLookupTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "-- name: GetAgentRuntimeForWorkspace ") {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		return ctx
	}
	return ctx
}

func (failRuntimeLookupTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func newRuntimeLookupFailureHandler(t *testing.T) *Handler {
	t.Helper()
	cfg := testPool.Config()
	cfg.ConnConfig.Tracer = failRuntimeLookupTracer{}
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return New(db.New(pool), pool, testHandler.Hub, events.New(), testHandler.EmailService, nil, nil, nil, Config{})
}

// A failed runtime lookup must not pass for a runtime that accepts env: the
// preview and the save both report the agent as failed.
func TestBatchUpdateAgentEnv_RuntimeLookupFailure(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	h := newRuntimeLookupFailureHandler(t)
	agentID := dbfx.Agent(t, "lookup failure batch agent", dbfx.Runtime(t, "lookup failure batch runtime"))
	want := BatchAgentEnvResult{
		AgentID: agentID, Status: batchEnvStatusFailed, Reason: batchEnvReasonError,
		Added: []string{}, Overwritten: []string{}, Removed: []string{},
	}
	for _, dryRun := range []bool{true, false} {
		var resp BatchUpdateAgentEnvResponse
		testutil.Call(t, h.BatchUpdateAgentEnv, newRequest(http.MethodPost, "/api/agents/env/batch", BatchUpdateAgentEnvRequest{
			AgentIDs: []string{agentID},
			Set:      map[string]string{"COLOR": "green"},
			DryRun:   dryRun,
		})).Want(http.StatusOK).JSON(&resp)
		if !reflect.DeepEqual(resp.Results, []BatchAgentEnvResult{want}) {
			t.Fatalf("dry_run=%t: results = %+v, want %+v", dryRun, resp.Results, want)
		}
		if got := readAgentEnvForTest(t, agentID); len(got) != 0 {
			t.Fatalf("dry_run=%t: stored env = %v, want none", dryRun, got)
		}
	}
}

// An agent without a runtime is not a lookup failure: its env stays editable.
func TestBatchUpdateAgentEnv_AgentWithoutRuntime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "no runtime batch agent", "")
	for _, dryRun := range []bool{true, false} {
		var resp BatchUpdateAgentEnvResponse
		testutil.Call(t, testHandler.BatchUpdateAgentEnv, newRequest(http.MethodPost, "/api/agents/env/batch", BatchUpdateAgentEnvRequest{
			AgentIDs: []string{agentID},
			Set:      map[string]string{"COLOR": "green"},
			DryRun:   dryRun,
		})).Want(http.StatusOK).JSON(&resp)
		if len(resp.Results) != 1 || resp.Results[0].Status != batchEnvStatusUpdated {
			t.Fatalf("dry_run=%t: results = %+v, want one update", dryRun, resp.Results)
		}
	}
	if got := readAgentEnvForTest(t, agentID); !maps.Equal(got, map[string]string{"COLOR": "green"}) {
		t.Fatalf("stored env = %v", got)
	}
}
