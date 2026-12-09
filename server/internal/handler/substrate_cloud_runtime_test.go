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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Substrate cloud-profile regression guards.
//
// The substrate runtime profile is cloud-only: it is created without a
// machine binding and its runs are claimed by a server-side bridge that
// registers itself with runtime_mode "cloud" over the documented daemon HTTP
// boundary. Local-capable families keep the existing behavior: profiles must
// be machine-bound and registered as local instances.

// createSubstrateProfileFixture inserts an enabled, unscoped, command-less
// substrate runtime_profile and returns its id. It doubles as a live check of
// the widened protocol_family CHECK constraint: the insert only succeeds
// after migration 683 is applied.
func createSubstrateProfileFixture(t *testing.T, ctx context.Context, displayName string) string {
	t.Helper()
	var profileID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO runtime_profile (workspace_id, display_name, protocol_family, runtime_type, command_name, created_by)
		VALUES ($1, $2, 'substrate', 'substrate', '', $3)
		RETURNING id
	`, testWorkspaceID, displayName, testUserID).Scan(&profileID); err != nil {
		t.Fatalf("insert substrate runtime_profile fixture: %v", err)
	}
	t.Cleanup(func() {
		// Instance rows belong to this fixture profile; delete them before the
		// profile row so repeated test runs do not accumulate (profile_id, daemon_id)
		// rows.
		testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE profile_id = $1`, profileID)
		testPool.Exec(context.Background(), `DELETE FROM runtime_profile WHERE id = $1`, profileID)
	})
	return profileID
}

func TestSubstrateProfileCreationRules(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	dbfx.Runtime(t, "Substrate profile fixture machine", testutil.Cols{"daemon_id": "substrate-profile-machine"})

	t.Run("unscoped and command-less", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/runtime-profiles", map[string]any{
			"display_name":    "Substrate Bridge PoC",
			"protocol_family": "substrate",
		})
		req = withURLParam(req, "id", testWorkspaceID)
		testHandler.CreateRuntimeProfile(w, req)
		if w.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
		}
		var resp RuntimeProfileResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM runtime_profile WHERE id = $1`, resp.ID)
		})

		// protocol_family derived from the (cloud-only) family; runtime_type
		// recorded so the instance provider stays stable.
		if resp.ProtocolFamily != "substrate" || resp.RuntimeType != "substrate" {
			t.Errorf("family/type = %q/%q, want substrate/substrate", resp.ProtocolFamily, resp.RuntimeType)
		}
		// Cloud profiles are machine-less: no daemon binding.
		if resp.DaemonID != nil {
			t.Errorf("daemon_id = %q, want NULL for a cloud-only profile", *resp.DaemonID)
		}
		if resp.CommandName != "" {
			t.Errorf("command_name = %q, want empty for a cloud-only profile", resp.CommandName)
		}

		var dbDaemonID *string
		if err := testPool.QueryRow(ctx, `SELECT daemon_id FROM runtime_profile WHERE id = $1`, resp.ID).Scan(&dbDaemonID); err != nil {
			t.Fatalf("reload profile: %v", err)
		}
		if dbDaemonID != nil {
			t.Errorf("db daemon_id = %q, want NULL", *dbDaemonID)
		}
	})

	t.Run("daemon_id refused", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/runtime-profiles", map[string]any{
			"display_name":    "Substrate Machine-Bound",
			"protocol_family": "substrate",
			"daemon_id":       "substrate-profile-machine",
		})
		req = withURLParam(req, "id", testWorkspaceID)
		testHandler.CreateRuntimeProfile(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for a machine-bound cloud profile, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("command_name still rejected for local families", func(t *testing.T) {
		w := httptest.NewRecorder()
		req := newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/runtime-profiles", map[string]any{
			"display_name":    "Claude Without Command",
			"protocol_family": "claude",
		})
		req = withURLParam(req, "id", testWorkspaceID)
		testHandler.CreateRuntimeProfile(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for command-less local profile, got %d: %s", w.Code, w.Body.String())
		}
	})
}

// TestSubstrateProfileCloudRegistrationAndClaim is acceptance criterion 1:
// a bridge can register as a cloud runtime for a substrate-profile agent and
// claim a run over the documented HTTP boundary. The claim payload carries
// instructions, skills, custom env/args, MCP config, repos, project
// resources, the trigger comment and the task auth_token.
func TestSubstrateProfileCloudRegistrationAndClaim(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Claim Bridge")

	// The bridge registers with its own stable daemon_id under the runtime
	// owner's credential (the documented standalone path).
	req := newOwnerDaemonRequest("POST", "/api/daemon/register", map[string]any{
		"workspace_id": testWorkspaceID,
		"daemon_id":    "substrate-bridge-claim",
		"device_name":  "substrate-bridge",
		"runtimes": []map[string]any{
			{
				"name":         "Substrate Bridge",
				"type":         "substrate",
				"profile_id":   profileID,
				"runtime_mode": "cloud",
				"version":      "1.0.0",
				"status":       "online",
			},
		},
	})
	w := testutil.Call(t, testHandler.DaemonRegister, req).Want(http.StatusOK)

	var regResp struct {
		Runtimes []struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
			Mode     string `json:"runtime_mode"`
		} `json:"runtimes"`
	}
	if err := json.NewDecoder(w.Body).Decode(&regResp); err != nil {
		t.Fatalf("decode register response: %v", err)
	}
	if len(regResp.Runtimes) != 1 {
		t.Fatalf("expected 1 registered runtime, got %d: code=%d body=%s", len(regResp.Runtimes), w.Code, w.Body.String())
	}
	runtimeID := regResp.Runtimes[0].ID
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent WHERE runtime_id = $1`, runtimeID)
		testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE id = $1`, runtimeID)
	})
	if regResp.Runtimes[0].Provider != "substrate" {
		t.Errorf("registered provider = %q, want substrate", regResp.Runtimes[0].Provider)
	}

	var (
		mode     string
		provider string
		dbProfID string
		ownerID  string
	)
	if err := testPool.QueryRow(ctx,
		`SELECT runtime_mode, provider, profile_id::text, owner_id::text FROM agent_runtime WHERE id = $1`,
		runtimeID).Scan(&mode, &provider, &dbProfID, &ownerID); err != nil {
		t.Fatalf("load registered runtime: %v", err)
	}
	if mode != "cloud" {
		t.Errorf("runtime_mode = %q, want cloud", mode)
	}
	if provider != "substrate" {
		t.Errorf("provider = %q, want substrate (the profile's derived family)", provider)
	}
	if dbProfID != profileID {
		t.Errorf("profile_id = %q, want %q", dbProfID, profileID)
	}
	if ownerID != testUserID {
		t.Errorf("owner_id = %q, want %q", ownerID, testUserID)
	}

	// A substrate-profile agent with the per-run surface the boundary
	// documents, bound to the cloud runtime the bridge just registered.
	agentID := dbfx.Agent(t, "Substrate claim agent", runtimeID, testutil.Cols{
		"instructions": "Ship the substrate bridge.",
		"custom_env":   testutil.Raw(`'{"SUBSTRATE_MODE":"poc"}'::jsonb`),
		"custom_args":  []string{"--verbose"},
		"mcp_config":   testutil.Raw(`'{"mcpServers":{"fs":{"command":"fs-mcp"}}}'::jsonb`),
	})
	issueID := dbfx.Issue(t, "Substrate claim issue")
	commentID := dbfx.Comment(t, issueID, "Please run on substrate")
	taskID := createDispatchedClaimFixtureTask(t, ctx, agentID, runtimeID, issueID, "120 seconds", false)
	dbfx.Exec(t, `UPDATE agent_task_queue SET trigger_comment_id = $2 WHERE id = $1`, taskID, commentID)
	setHandlerTestWorkspaceRepos(t, []map[string]string{{"url": "https://example.com/org/repo.git", "description": "repo under test"}})

	claimReq := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	claimReq = withURLParam(claimReq, "runtimeId", runtimeID)
	claimW := testutil.Call(t, testHandler.ClaimTaskByRuntime, claimReq).Want(http.StatusOK)

	var claim struct {
		Task *struct {
			ID    string `json:"id"`
			Repos []RepoData
			Agent *struct {
				Instructions string            `json:"instructions"`
				CustomEnv    map[string]string `json:"custom_env"`
				CustomArgs   []string          `json:"custom_args"`
				McpConfig    json.RawMessage   `json:"mcp_config"`
			} `json:"agent"`
			TriggerCommentID      *string `json:"trigger_comment_id"`
			TriggerCommentContent string  `json:"trigger_comment_content"`
			AuthToken             string  `json:"auth_token"`
		} `json:"task"`
	}
	if err := json.NewDecoder(claimW.Body).Decode(&claim); err != nil {
		t.Fatalf("decode claim response: %v", err)
	}
	if claim.Task == nil || claim.Task.ID != taskID {
		t.Fatalf("expected task %s to be claimed by the substrate bridge, got: %s", taskID, claimW.Body.String())
	}
	if claim.Task.AuthToken == "" {
		t.Errorf("claim payload missing auth_token")
	}
	if claim.Task.Agent == nil || claim.Task.Agent.Instructions != "Ship the substrate bridge." {
		t.Errorf("claim payload agent instructions = %+v, want the substrate agent's", claim.Task.Agent)
	}
	if env := claim.Task.Agent.CustomEnv; env == nil || env["SUBSTRATE_MODE"] != "poc" {
		t.Errorf("claim payload custom_env = %+v, want SUBSTRATE_MODE=poc", claim.Task.Agent.CustomEnv)
	}
	if args := claim.Task.Agent.CustomArgs; len(args) != 1 || args[0] != "--verbose" {
		t.Errorf("claim payload custom_args = %v, want [--verbose]", args)
	}
	if len(claim.Task.Agent.McpConfig) == 0 {
		t.Errorf("claim payload missing mcp_config")
	}
	if len(claim.Task.Repos) != 1 || claim.Task.Repos[0].URL != "https://example.com/org/repo.git" {
		t.Errorf("claim payload repos = %+v, want the workspace repo", claim.Task.Repos)
	}
	if claim.Task.TriggerCommentID == nil || *claim.Task.TriggerCommentID != commentID {
		t.Errorf("claim payload trigger_comment_id = %v, want %q", claim.Task.TriggerCommentID, commentID)
	}
	if claim.Task.TriggerCommentContent != "Please run on substrate" {
		t.Errorf("claim payload trigger_comment_content = %q", claim.Task.TriggerCommentContent)
	}
}

// TestSubstrateProfileSingleBridgeFence pins the single-active-bridge
// fence: for a cloud-only substrate profile, re-registration from the same
// (profile_id, daemon_id) is an idempotent refresh, while a registration from a
// DIFFERENT daemon_id is refused with 409 rather than displacing the registered
// bridge. Only an online instance fences: once the registered bridge is forced
// offline (as the stale sweeper does when a bridge stops heartbeating), a
// replacement daemon may register the profile.
func TestSubstrateProfileSingleBridgeFence(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Fence Profile")

	register := func(daemonID string) int {
		req := newOwnerDaemonRequest("POST", "/api/daemon/register", map[string]any{
			"workspace_id": testWorkspaceID,
			"daemon_id":    daemonID,
			"device_name":  "substrate-bridge-" + daemonID,
			"runtimes": []map[string]any{
				{
					"name":         "Substrate Bridge " + daemonID,
					"type":         "substrate",
					"profile_id":   profileID,
					"runtime_mode": "cloud",
					"version":      "1.0.0",
					"status":       "online",
				},
			},
		})
		return testutil.Call(t, testHandler.DaemonRegister, req).Code
	}

	const bridgeA = "substrate-bridge-fence-a"
	const bridgeB = "substrate-bridge-fence-b"

	if code := register(bridgeA); code != http.StatusOK {
		t.Fatalf("registering bridge A: expected 200, got %d", code)
	}

	t.Run("same daemon_id is an idempotent refresh", func(t *testing.T) {
		if code := register(bridgeA); code != http.StatusOK {
			t.Fatalf("re-registering the same daemon_id: expected 200, got %d", code)
		}
		var count int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE profile_id = $1`, profileID).Scan(&count); err != nil {
			t.Fatalf("count profile instances: %v", err)
		}
		if count != 1 {
			t.Fatalf("profile has %d instances after idempotent refresh, want 1", count)
		}
	})

	t.Run("different daemon_id is refused, not displaced", func(t *testing.T) {
		req := newOwnerDaemonRequest("POST", "/api/daemon/register", map[string]any{
			"workspace_id": testWorkspaceID,
			"daemon_id":    bridgeB,
			"device_name":  "substrate-bridge-b",
			"runtimes": []map[string]any{
				{
					"name":         "Substrate Bridge B",
					"type":         "substrate",
					"profile_id":   profileID,
					"runtime_mode": "cloud",
					"version":      "1.0.0",
					"status":       "online",
				},
			},
		})
		testutil.Call(t, testHandler.DaemonRegister, req).Want(http.StatusConflict)
		var count int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE profile_id = $1`, profileID).Scan(&count); err != nil {
			t.Fatalf("count profile instances: %v", err)
		}
		if count != 1 {
			t.Fatalf("refused registration displaced the fence: %d profile instances, want 1", count)
		}
	})

	// the registration persists which daemon is the profile's
	// active bridge, so the takeover path below has something authoritative
	// to gate heartbeats and claims against.
	t.Run("registration persists the active bridge binding", func(t *testing.T) {
		var binding *string
		if err := testPool.QueryRow(ctx, `SELECT active_daemon_id FROM runtime_profile WHERE id = $1`, profileID).Scan(&binding); err != nil {
			t.Fatalf("read active_daemon_id: %v", err)
		}
		if binding == nil || *binding != bridgeA {
			t.Fatalf("active_daemon_id = %v, want %q", binding, bridgeA)
		}
	})

	t.Run("offline bridge no longer fences, takeover persists", func(t *testing.T) {
		// Mirror the stale sweeper: take the previously-registered bridge A
		// offline (its heartbeats stopped, its row was marked offline).
		if _, err := testPool.Exec(ctx,
			`UPDATE agent_runtime SET status = 'offline' WHERE profile_id = $1 AND daemon_id = $2`,
			profileID, bridgeA); err != nil {
			t.Fatalf("force bridge A offline: %v", err)
		}
		// A replacement daemon may now register the profile: the fence only
		// holds while the registered bridge is online. The takeover persists
		// the new binding and leaves A's instance row in place (offline) so
		// its daemon keeps getting fenced treatment instead of a silent flip
		// back online.
		if code := register(bridgeB); code != http.StatusOK {
			t.Fatalf("registering bridge B after A went offline: expected 200, got %d", code)
		}
		var binding string
		if err := testPool.QueryRow(ctx, `SELECT active_daemon_id FROM runtime_profile WHERE id = $1`, profileID).Scan(&binding); err != nil {
			t.Fatalf("read active_daemon_id after takeover: %v", err)
		}
		if binding != bridgeB {
			t.Fatalf("active_daemon_id = %q after takeover, want %q", binding, bridgeB)
		}
		var aStatus, bStatus string
		if err := testPool.QueryRow(ctx, `SELECT status FROM agent_runtime WHERE profile_id = $1 AND daemon_id = $2`, profileID, bridgeA).Scan(&aStatus); err != nil {
			t.Fatalf("bridge A row must survive the takeover: %v", err)
		}
		if aStatus != "offline" {
			t.Fatalf("bridge A row status = %q after takeover, want offline", aStatus)
		}
		if err := testPool.QueryRow(ctx, `SELECT status FROM agent_runtime WHERE profile_id = $1 AND daemon_id = $2 AND runtime_mode = 'cloud' AND status = 'online'`, profileID, bridgeB).Scan(&bStatus); err != nil {
			t.Fatalf("bridge B must have an online instance: %v", err)
		}

		// And with B now the online active bridge, a third daemon is fenced
		// again.
		const bridgeC = "substrate-bridge-fence-c"
		if code := register(bridgeC); code != http.StatusConflict {
			t.Fatalf("registering bridge C while B is active: expected 409, got %d", code)
		}
	})

	t.Run("superseded bridge heartbeat cannot flip its row online", func(t *testing.T) {
		var bridgeAID string
		if err := testPool.QueryRow(ctx,
			`SELECT id FROM agent_runtime WHERE profile_id = $1 AND daemon_id = $2`,
			profileID, bridgeA).Scan(&bridgeAID); err != nil {
			t.Fatalf("load bridge A runtime row: %v", err)
		}
		// Bridge A's heartbeat is acked (the daemon is being drained, not
		// lied to) but the flip is refused: the profile is registered to B, so
		// A's row must stay offline instead of coming back online behind the
		// takeover.
		testutil.Call(t, testHandler.DaemonHeartbeat,
			newOwnerDaemonRequest("POST", "/api/daemon/heartbeat", map[string]any{"runtime_id": bridgeAID})).
			Want(http.StatusOK)
		var status string
		if err := testPool.QueryRow(ctx, `SELECT status FROM agent_runtime WHERE id = $1`, bridgeAID).Scan(&status); err != nil {
			t.Fatalf("reload bridge A row: %v", err)
		}
		if status != "offline" {
			t.Fatalf("superseded bridge A heartbeat flipped its row to %q, want offline", status)
		}
	})

	// a superseded bridge must not resume claiming either. The
	// heartbeat gate above keeps its row offline; this pins the claim fence
	// independently by making the row online again (the stale zombie
	// shape a racing heartbeat used to be able to produce) and proving the
	// claim itself refuses, so the invariant does not depend on the flip gate
	// alone.
	t.Run("superseded bridge cannot resume claiming", func(t *testing.T) {
		var bridgeAID, bridgeBID string
		if err := testPool.QueryRow(ctx,
			`SELECT id FROM agent_runtime WHERE profile_id = $1 AND daemon_id = $2`, profileID, bridgeA).Scan(&bridgeAID); err != nil {
			t.Fatalf("load bridge A runtime row: %v", err)
		}
		if err := testPool.QueryRow(ctx,
			`SELECT id FROM agent_runtime WHERE profile_id = $1 AND daemon_id = $2`, profileID, bridgeB).Scan(&bridgeBID); err != nil {
			t.Fatalf("load bridge B runtime row: %v", err)
		}
		// Recreate the zombie: a stale bridge whose row is somehow online and
		// fresh. Without the claim fence this row would claim again.
		if _, err := testPool.Exec(ctx,
			`UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1`, bridgeAID); err != nil {
			t.Fatalf("force bridge A online: %v", err)
		}

		claimOne := func(runtimeID string) (claimedID string, body string) {
			req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
			req = withURLParam(req, "runtimeId", runtimeID)
			w := testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK)
			var resp struct {
				Task *struct {
					ID string `json:"id"`
				} `json:"task"`
			}
			w.JSON(&resp)
			if resp.Task != nil {
				return resp.Task.ID, w.Body.String()
			}
			return "", ""
		}

		aAgent, aIssue := createClaimReclaimAgentAndIssue(t, ctx, bridgeAID, "Substrate fence A agent")
		aTask := seedQueuedIssueTask(t, ctx, aAgent, bridgeAID, aIssue)
		if _, body := claimOne(bridgeAID); body != "" {
			t.Fatalf("superseded bridge A claimed a task: %s", body)
		}
		var status string
		if err := testPool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, aTask).Scan(&status); err != nil {
			t.Fatalf("read superseded task status: %v", err)
		}
		if status != "queued" {
			t.Fatalf("superseded bridge A moved its task to %q, want still queued", status)
		}

		// Positive control: the same fence leaves the registered bridge's own
		// claiming untouched.
		bAgent, bIssue := createClaimReclaimAgentAndIssue(t, ctx, bridgeBID, "Substrate fence B agent")
		bTask := seedQueuedIssueTask(t, ctx, bAgent, bridgeBID, bIssue)
		claimed, body := claimOne(bridgeBID)
		if claimed == "" {
			t.Fatalf("active bridge B could not claim its task: %s", body)
		}
		if claimed != bTask {
			t.Fatalf("bridge B claimed %q, want its seeded task %q", claimed, bTask)
		}
	})

	// the superseded-instance fence also guards the
	// dispatched-task reclaim statements — the "resume" path for tasks whose
	// first delivery may have been lost. These are separate sqlc statements,
	// so the fence is pinned independently here: a displaced bridge must not
	// re-deliver a dispatched task any more than it may claim a queued one.
	t.Run("superseded bridge cannot reclaim dispatched tasks", func(t *testing.T) {
		var bridgeAID, bridgeBID string
		if err := testPool.QueryRow(ctx,
			`SELECT id FROM agent_runtime WHERE profile_id = $1 AND daemon_id = $2`, profileID, bridgeA).Scan(&bridgeAID); err != nil {
			t.Fatalf("load bridge A runtime row: %v", err)
		}
		if err := testPool.QueryRow(ctx,
			`SELECT id FROM agent_runtime WHERE profile_id = $1 AND daemon_id = $2`, profileID, bridgeB).Scan(&bridgeBID); err != nil {
			t.Fatalf("load bridge B runtime row: %v", err)
		}
		// Same zombie shape as the claim pin above: the displaced row is online
		// and fresh, so liveness does not disqualify it — only the
		// superseded-instance fence can refuse it.
		if _, err := testPool.Exec(ctx,
			`UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1`, bridgeAID); err != nil {
			t.Fatalf("force bridge A online: %v", err)
		}

		seedStaleDispatched := func(runtimeID, label string) string {
			aID, iID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, label)
			task := seedQueuedIssueTask(t, ctx, aID, runtimeID, iID)
			if _, err := testPool.Exec(ctx, `
				UPDATE agent_task_queue
				SET status = 'dispatched',
				    dispatched_at = now() - interval '1 hour',
				    prepare_lease_expires_at = now() - interval '1 minute'
				WHERE id = $1
			`, task); err != nil {
				t.Fatalf("dispatch task to %s: %v", runtimeID, err)
			}
			return task
		}
		aTask := seedStaleDispatched(bridgeAID, "Substrate reclaim A agent")
		bTask := seedStaleDispatched(bridgeBID, "Substrate reclaim B agent")

		reclaimSingular := func(runtimeID string) (string, error) {
			row, err := testHandler.Queries.ReclaimStaleDispatchedTaskForRuntime(ctx, db.ReclaimStaleDispatchedTaskForRuntimeParams{
				RuntimeID:         parseUUID(runtimeID),
				ClaimRecoverySecs: 0,
				PrepareLeaseSecs:  60,
				RuntimeStaleSecs:  service.RuntimeClaimFreshnessSeconds,
			})
			if err != nil {
				return "", err
			}
			return uuidToString(row.ID), nil
		}

		// The displaced bridge gets nothing back, and its task stays dispatched
		// with its aged dispatch stamp.
		if id, err := reclaimSingular(bridgeAID); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("superseded bridge A reclaimed %q (err=%v), want ErrNoRows", id, err)
		}
		var aStatus string
		var aDispatchedAt time.Time
		if err := testPool.QueryRow(ctx,
			`SELECT status, dispatched_at FROM agent_task_queue WHERE id = $1`, aTask).Scan(&aStatus, &aDispatchedAt); err != nil {
			t.Fatalf("read superseded task after singular reclaim: %v", err)
		}
		if aStatus != "dispatched" {
			t.Fatalf("superseded reclaim moved A's task to %q, want dispatched", aStatus)
		}
		if !aDispatchedAt.Before(time.Now().Add(-30 * time.Minute)) {
			t.Fatalf("superseded reclaim refreshed A's dispatched_at to %s, want untouched", aDispatchedAt)
		}

		// Positive control: the active bridge's own stale dispatch is
		// re-delivered by the same statement.
		bGot, err := reclaimSingular(bridgeBID)
		if err != nil {
			t.Fatalf("active bridge B reclaim: %v", err)
		}
		if bGot != bTask {
			t.Fatalf("bridge B reclaimed %q, want its seeded task %q", bGot, bTask)
		}

		// Batch variant: the superseded instance is skipped while the active
		// bridge's own stale task is re-delivered.
		b2Task := seedStaleDispatched(bridgeBID, "Substrate reclaim B2 agent")
		rows, err := testHandler.Queries.ReclaimStaleDispatchedTasksForRuntimes(ctx, db.ReclaimStaleDispatchedTasksForRuntimesParams{
			RuntimeIds:        []pgtype.UUID{parseUUID(bridgeAID), parseUUID(bridgeBID)},
			MaxTasks:          10,
			ClaimRecoverySecs: 0,
			PrepareLeaseSecs:  60,
			RuntimeStaleSecs:  service.RuntimeClaimFreshnessSeconds,
		})
		if err != nil {
			t.Fatalf("batch reclaim: %v", err)
		}
		if len(rows) != 1 || uuidToString(rows[0].ID) != b2Task {
			t.Fatalf("batch reclaimed %d tasks (want just B's %q): %+v", len(rows), b2Task, rows)
		}
		var aStatus2 string
		if err := testPool.QueryRow(ctx,
			`SELECT status FROM agent_task_queue WHERE id = $1`, aTask).Scan(&aStatus2); err != nil {
			t.Fatalf("read superseded task after batch reclaim: %v", err)
		}
		if aStatus2 != "dispatched" {
			t.Fatalf("batch reclaim moved A's task to %q, want dispatched", aStatus2)
		}
	})
}

// TestSubstrateProfileSingleBridgeFenceConcurrentRegistration pins the W1
// finding behind the registration lock must be mutually exclusive
// with itself. Two concurrent DaemonRegister transactions for one profile may
// not both pass the fence — with the old KEY SHARE lock both could hold the
// profile lock, both see no online instance, and both register online. With
// the NO KEY UPDATE lock the second waits, then its fence check sees the
// winner's online instance and is refused.
func TestSubstrateProfileSingleBridgeFenceConcurrentRegistration(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Fence Concurrency")
	registerMany := func(daemonID string, profileIDs ...string) int {
		runtimes := make([]map[string]any, 0, len(profileIDs))
		for _, pid := range profileIDs {
			runtimes = append(runtimes, map[string]any{
				"name":         "Substrate Bridge " + daemonID,
				"type":         "substrate",
				"profile_id":   pid,
				"runtime_mode": "cloud",
				"version":      "1.0.0",
				"status":       "online",
			})
		}
		req := newOwnerDaemonRequest("POST", "/api/daemon/register", map[string]any{
			"workspace_id": testWorkspaceID,
			"daemon_id":    daemonID,
			"device_name":  "substrate-bridge-" + daemonID,
			"runtimes":     runtimes,
		})
		return testutil.Call(t, testHandler.DaemonRegister, req).Code
	}
	register := func(daemonID string) int {
		return registerMany(daemonID, profileID)
	}
	assertWinnerBindings := func(winnerDaemon string, profileIDs ...string) {
		t.Helper()
		for _, pid := range profileIDs {
			var binding string
			if err := testPool.QueryRow(ctx, `SELECT active_daemon_id FROM runtime_profile WHERE id = $1`, pid).Scan(&binding); err != nil {
				t.Fatalf("read active_daemon_id for %s: %v", pid, err)
			}
			if binding != winnerDaemon {
				t.Fatalf("profile %s binding = %q, want winner %q", pid, binding, winnerDaemon)
			}
		}
	}

	const racerX = "substrate-bridge-race-x"
	const racerY = "substrate-bridge-race-y"

	codes := make([]int, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		codes[0] = register(racerX)
	}()
	go func() {
		defer wg.Done()
		codes[1] = register(racerY)
	}()
	wg.Wait()

	onlyOneOK := (codes[0] == http.StatusOK && codes[1] == http.StatusConflict) ||
		(codes[0] == http.StatusConflict && codes[1] == http.StatusOK)
	if !onlyOneOK {
		t.Fatalf("concurrent registrations both passed the fence or both failed: X=%d Y=%d (want exactly one 200)", codes[0], codes[1])
	}
	winner := racerX
	if codes[1] == http.StatusOK {
		winner = racerY
	}
	var binding string
	if err := testPool.QueryRow(ctx, `SELECT active_daemon_id FROM runtime_profile WHERE id = $1`, profileID).Scan(&binding); err != nil {
		t.Fatalf("read active_daemon_id: %v", err)
	}
	if binding != winner {
		t.Fatalf("active_daemon_id = %q, want the winning daemon %q", binding, winner)
	}
	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE profile_id = $1`, profileID).Scan(&count); err != nil {
		t.Fatalf("count profile instances: %v", err)
	}
	if count != 1 {
		t.Fatalf("profile has %d instances after the concurrent fence, want 1 (only the winner)", count)
	}

	// a registration spanning several profiles locks
	// them all up front in id order. If it locked one-by-one in request order,
	// two concurrent registrations locking the same profiles in the opposite
	// order could deadlock (SQLSTATE 40P01) and one would die with a retriable
	// 500. The lock order makes that impossible: each iteration still admits
	// exactly one winner (the fence refuses the loser), but the loser now
	// gets a clean 409 instead of a deadlock abort — a 500 here is the
	// failure this test guards. It cannot deterministically reproduce the
	// pre-fix interleaving, so it is a canary: any deadlock that does occur
	// surfaces as a 500 and fails the run.
	t.Run("concurrent registrations over shared profiles do not deadlock", func(t *testing.T) {
		const iterations = 4
		for i := 0; i < iterations; i++ {
			p1 := createSubstrateProfileFixture(t, ctx, fmt.Sprintf("Substrate Deadlock %d A", i))
			p2 := createSubstrateProfileFixture(t, ctx, fmt.Sprintf("Substrate Deadlock %d B", i))
			daemonX := fmt.Sprintf("substrate-deadlock-x-%d-%d", time.Now().UnixNano(), i)
			daemonY := fmt.Sprintf("substrate-deadlock-y-%d-%d", time.Now().UnixNano(), i)

			codes := make([]int, 2)
			var pairWG sync.WaitGroup
			pairWG.Add(2)
			go func() {
				defer pairWG.Done()
				codes[0] = registerMany(daemonX, p1, p2)
			}()
			go func() {
				defer pairWG.Done()
				codes[1] = registerMany(daemonY, p2, p1) // opposite order
			}()
			pairWG.Wait()

			for di, code := range codes {
				if code != http.StatusOK && code != http.StatusConflict {
					t.Fatalf("iteration %d: daemon %d died with %d (deadlock abort surfaces as a 5xx), want 200 or 409", i, di, code)
				}
			}
			if (codes[0] == http.StatusOK) == (codes[1] == http.StatusOK) {
				t.Fatalf("iteration %d: X=%d Y=%d, want exactly one 200", i, codes[0], codes[1])
			}
			winnerDaemon := daemonX
			if codes[1] == http.StatusOK {
				winnerDaemon = daemonY
			}
			assertWinnerBindings(winnerDaemon, p1, p2)
		}
	})

	// The deterministic lock order itself: regardless of the order the caller
	// passes the profile IDs in, the registration locks come back in ascending
	// id order — that is the property that keeps the wait-for graph acyclic.
	t.Run("profile registration locks are acquired in id order", func(t *testing.T) {
		p1 := createSubstrateProfileFixture(t, ctx, "Substrate Lock Order 1")
		p2 := createSubstrateProfileFixture(t, ctx, "Substrate Lock Order 2")
		wsUUID, err := util.ParseUUID(testWorkspaceID)
		if err != nil {
			t.Fatalf("parse workspace id: %v", err)
		}
		u1, err := util.ParseUUID(p1)
		if err != nil {
			t.Fatalf("parse profile id: %v", err)
		}
		u2, err := util.ParseUUID(p2)
		if err != nil {
			t.Fatalf("parse profile id: %v", err)
		}
		rows, err := testHandler.Queries.LockRuntimeProfilesForRegistration(ctx, db.LockRuntimeProfilesForRegistrationParams{
			Ids:         []pgtype.UUID{u2, u1}, // deliberately reversed input
			WorkspaceID: wsUUID,
		})
		if err != nil {
			t.Fatalf("LockRuntimeProfilesForRegistration: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("locked %d profiles, want 2", len(rows))
		}
		for i := 1; i < len(rows); i++ {
			if rows[i].ID.String() <= rows[i-1].ID.String() {
				t.Fatalf("profile locks not in ascending id order: %s then %s", rows[i-1].ID.String(), rows[i].ID.String())
			}
		}
	})
}

// TestSubstrateProfileFailedProfileEntrySkipped pins the review round 2 (W1)
// failed_profiles fence: a stale or fabricated failed_profiles entry for a
// cloud-family profile must not mint an offline cloud instance under the
// reporter's ownership — the entry skips exactly like the daemon-side pull
// skips cloud families. The request still succeeds and no agent_runtime row
// may be created for the (profile_id, daemon_id) pair, regardless of who
// reports it.
func TestSubstrateProfileFailedProfileEntrySkipped(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Failed Guard")
	suffix := time.Now().UnixNano()
	otherUserID := dbfx.User(t,
		fmt.Sprintf("substrate-failed-stranger-%d", suffix),
		fmt.Sprintf("substrate-failed-stranger-%d@example.com", suffix),
	)
	dbfx.Member(t, testWorkspaceID, otherUserID, "member")

	daemonID := fmt.Sprintf("substrate-failed-%d", suffix)
	req := newRequestAsUser(otherUserID, "POST", "/api/daemon/register", map[string]any{
		"workspace_id": testWorkspaceID,
		"daemon_id":    daemonID,
		"failed_profiles": []map[string]any{{
			"profile_id":   profileID,
			"command_name": "",
			"reason":       "fabricated by a stale daemon",
		}},
	})
	testutil.Call(t, testHandler.DaemonRegister, req).Want(http.StatusOK)

	var n int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE profile_id = $1 AND daemon_id = $2`, profileID, daemonID).Scan(&n); err != nil {
		t.Fatalf("count agent_runtime: %v", err)
	}
	if n != 0 {
		t.Fatalf("failed_profiles entry minted %d runtime row(s) for the cloud profile; expected none", n)
	}
}

// TestSubstrateFailedProfileRecordDoesNotTakeOverBinding pins review round 4
// (W1): upsertRuntimeWithProfile is shared by genuine registrations and
// failed_profiles records, but only genuine entries may claim the profile's
// active-bridge binding. A failure record for a substrate profile whose
// legitimate bridge was swept offline by a network blip passes the online
// fence — the record must not steal active_daemon_id or touch the displaced
// bridge's instance, or the profile would be served by no one until the
// failed daemon is removed (and with the binding unset the reporter would
// silently become its first binding owner). The TOCTOU that lets a failure
// record reach the cloud branch cannot be driven deterministically over HTTP
// (the pre-read skip beats it), so the helper invariant is pinned directly.
func TestSubstrateFailedProfileRecordDoesNotTakeOverBinding(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Failed-Record Binding")
	const daemonA = "substrate-failed-record-a"
	const daemonR = "substrate-failed-record-r"

	runtimeA := createSubstrateProfileInstanceFixture(t, ctx, profileID, daemonA, "online")
	if _, err := testPool.Exec(ctx,
		`UPDATE runtime_profile SET active_daemon_id = $2 WHERE id = $1`, profileID, daemonA); err != nil {
		t.Fatalf("bind profile to bridge A: %v", err)
	}
	binding := func() string {
		var b *string
		if err := testPool.QueryRow(ctx,
			`SELECT active_daemon_id FROM runtime_profile WHERE id = $1`, profileID).Scan(&b); err != nil {
			t.Fatalf("read active_daemon_id: %v", err)
		}
		if b == nil {
			return ""
		}
		return *b
	}
	instanceState := func(runtimeID string) (status string, updatedAt time.Time) {
		if err := testPool.QueryRow(ctx,
			`SELECT status, updated_at FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&status, &updatedAt); err != nil {
			t.Fatalf("read instance state for %s: %v", runtimeID, err)
		}
		return status, updatedAt
	}

	upsertAs := func(entryKind registrationEntryKind, daemonID, status string) (db.UpsertAgentRuntimeWithProfileRow, error) {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer tx.Rollback(ctx) // committed explicitly on the happy paths
		row, _, err := testHandler.upsertRuntimeWithProfile(ctx,
			testHandler.Queries.WithTx(tx),
			parseUUID(testWorkspaceID),
			parseUUID(profileID),
			entryKind,
			func(profile db.RuntimeProfile) (db.UpsertAgentRuntimeWithProfileParams, error) {
				metadata, _ := json.Marshal(map[string]any{
					"runtime_profile_registration_error": entryKind == registrationEntryFailureRecord,
					"runtime_profile_failure_reason":     "launch failed on this machine",
				})
				return db.UpsertAgentRuntimeWithProfileParams{
					WorkspaceID:     parseUUID(testWorkspaceID),
					DaemonID:        strToText(daemonID),
					Name:            "Substrate bridge " + daemonID,
					RuntimeMode:     "cloud",
					Provider:        agent.ProfileRuntimeType(profile.RuntimeType, profile.ProtocolFamily),
					Status:          status,
					Metadata:        metadata,
					OwnerID:         parseUUID(testUserID),
					ProfileID:       parseUUID(profileID),
					RequiredOwnerID: parseUUID(testUserID),
				}, nil
			},
		)
		if err != nil {
			return db.UpsertAgentRuntimeWithProfileRow{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		return row, nil
	}

	t.Run("binding survives a failure record", func(t *testing.T) {
		// The sweep scenario: the legitimate bridge's row was demoted offline
		// by the stale sweeper, so the online fence does not refuse the
		// failure record. The record itself must still be written, but the
		// binding and the displaced bridge's instance must be untouched.
		if _, err := testPool.Exec(ctx,
			`UPDATE agent_runtime SET status = 'offline', last_seen_at = now() - interval '1 hour' WHERE id = $1`, runtimeA); err != nil {
			t.Fatalf("sweep bridge A offline: %v", err)
		}
		aStatusBefore, aUpdatedAtBefore := instanceState(runtimeA)

		row, err := upsertAs(registrationEntryFailureRecord, daemonR, "offline")
		if err != nil {
			t.Fatalf("failure record from R: %v", err)
		}
		if got := binding(); got != daemonA {
			t.Fatalf("failure record stole the binding: active_daemon_id = %q, want %q", got, daemonA)
		}
		aStatusAfter, aUpdatedAtAfter := instanceState(runtimeA)
		if aStatusAfter != aStatusBefore || !aUpdatedAtAfter.Equal(aUpdatedAtBefore) {
			t.Fatalf("failure record touched bridge A's instance: status %q->%q updated_at %s->%s",
				aStatusBefore, aStatusAfter, aUpdatedAtBefore, aUpdatedAtAfter)
		}
		var recordMetadata map[string]any
		if err := testPool.QueryRow(ctx,
			`SELECT metadata FROM agent_runtime WHERE id = $1`, row.ID).Scan(&recordMetadata); err != nil {
			t.Fatalf("load failure record: %v", err)
		}
		if recordMetadata["runtime_profile_registration_error"] != true {
			t.Fatalf("failure record metadata = %v, want registration error flag", recordMetadata)
		}
	})

	t.Run("online bridge still fences a failure record", func(t *testing.T) {
		// Defense in depth holds: while A is live, a failure record cannot be
		// minted either (the online fence refuses), so a failure record can
		// never push a live bridge out of a profile it is serving.
		if _, err := testPool.Exec(ctx,
			`UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1`, runtimeA); err != nil {
			t.Fatalf("revive bridge A: %v", err)
		}
		if _, err := upsertAs(registrationEntryFailureRecord, daemonR, "offline"); err == nil {
			t.Fatalf("failure record accepted while bridge A is online; expected fence refusal")
		}
		if got := binding(); got != daemonA {
			t.Fatalf("refused failure record disturbed the binding: active_daemon_id = %q, want %q", got, daemonA)
		}
	})

	t.Run("genuine registration still takes over", func(t *testing.T) {
		// Positive control: the same helper with a genuine entry moves the
		// binding and forces the displaced bridge offline — the takeover path
		// the fence is for.
		if _, err := testPool.Exec(ctx,
			`UPDATE agent_runtime SET status = 'offline', last_seen_at = now() - interval '1 hour' WHERE id = $1`, runtimeA); err != nil {
			t.Fatalf("sweep bridge A offline: %v", err)
		}
		row, err := upsertAs(registrationEntryGenuine, daemonR, "online")
		if err != nil {
			t.Fatalf("genuine registration from R: %v", err)
		}
		if got := binding(); got != daemonR {
			t.Fatalf("genuine registration left the binding at %q, want %q", got, daemonR)
		}
		status, _ := instanceState(row.ID.String())
		if status != "online" {
			t.Fatalf("registered bridge R row status = %q, want online", status)
		}
	})
}

// TestSubstrateProfileRegistrationFences pins the routing rules around the
// new seam: substrate profiles register only as cloud instances; local
// families never declare cloud execution.
func TestSubstrateProfileRegistrationFences(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	substrateProfileID := createSubstrateProfileFixture(t, ctx, "Substrate Fence Profile")
	claudeProfileID := insertRuntimeProfileFixture(t, ctx, "Claude Fence Profile", "claude", "fence-claude")

	t.Run("substrate profile as local instance refused", func(t *testing.T) {
		req := newOwnerDaemonRequest("POST", "/api/daemon/register", map[string]any{
			"workspace_id": testWorkspaceID,
			"daemon_id":    "substrate-fence-local",
			"device_name":  "local machine",
			"runtimes": []map[string]any{
				{
					"name":         "Substrate Local",
					"type":         "substrate",
					"profile_id":   substrateProfileID,
					"runtime_mode": "local",
					"status":       "online",
				},
			},
		})
		w := testutil.Call(t, testHandler.DaemonRegister, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for a local substrate registration, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("local family as cloud instance refused", func(t *testing.T) {
		req := newOwnerDaemonRequest("POST", "/api/daemon/register", map[string]any{
			"workspace_id": testWorkspaceID,
			"daemon_id":    "substrate-fence-cloud",
			"device_name":  "substrate-bridge",
			"runtimes": []map[string]any{
				{
					"name":         "Claude Cloud",
					"type":         "claude",
					"profile_id":   claudeProfileID,
					"runtime_mode": "cloud",
					"status":       "online",
				},
			},
		})
		w := testutil.Call(t, testHandler.DaemonRegister, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for a cloud claude profile registration, got %d: %s", w.Code, w.Body.String())
		}
	})
}

// TestSubstrateProfileRuntimeTypeImmutable covers acceptance criterion 3:
// runtime_type/protocol_family cannot be edited into something else, and a
// substrate profile's identity survives a regular update.
func TestSubstrateProfileRuntimeTypeImmutable(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Immutable")

	update := func(body map[string]any) *httptest.ResponseRecorder {
		req := newRequest("PATCH", "/api/workspaces/"+testWorkspaceID+"/runtime-profiles/"+profileID, body)
		req = withURLParams(req, "id", testWorkspaceID, "profileId", profileID)
		w := httptest.NewRecorder()
		testHandler.UpdateRuntimeProfile(w, req)
		return w
	}

	if got := update(map[string]any{"runtime_type": "pi"}); got.Code != http.StatusBadRequest {
		t.Errorf("runtime_type edit: expected 400, got %d: %s", got.Code, got.Body.String())
	}
	if got := update(map[string]any{"protocol_family": "pi"}); got.Code != http.StatusBadRequest {
		t.Errorf("protocol_family edit: expected 400, got %d: %s", got.Code, got.Body.String())
	}
	w := update(map[string]any{"display_name": "Substrate Renamed"})
	if w.Code != http.StatusOK {
		t.Fatalf("display_name update failed: %d: %s", w.Code, w.Body.String())
	}
	var family, runtimeType string
	if err := testPool.QueryRow(ctx,
		`SELECT protocol_family, runtime_type FROM runtime_profile WHERE id = $1`, profileID).
		Scan(&family, &runtimeType); err != nil {
		t.Fatalf("reload profile: %v", err)
	}
	if family != "substrate" || runtimeType != "substrate" {
		t.Errorf("family/type after update = %q/%q, want substrate/substrate (immutable)", family, runtimeType)
	}
}

// TestSubstrateProfileRegistrationOwnerFence pins the review round 1 (W1)
// owner fence: a substrate (cloud-family) profile may only be registered as a
// cloud runtime by its creator. The bridge instance claims the profile's runs
// and receives the claim payload (custom_env, mcp_config, repos, per-run
// tokens), so any other member — even a valid one — is refused with 403 and
// no instance row may be created. The creator's own registration still
// succeeds (positive control; the end-to-end claim flow is covered by
// TestSubstrateProfileCloudRegistrationAndClaim).
func TestSubstrateProfileRegistrationOwnerFence(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	profileID := createSubstrateProfileFixture(t, ctx, "Substrate Owner Fence")
	suffix := time.Now().UnixNano()
	otherUserID := dbfx.User(t,
		fmt.Sprintf("substrate-stranger-%d", suffix),
		fmt.Sprintf("substrate-stranger-%d@example.com", suffix),
	)
	dbfx.Member(t, testWorkspaceID, otherUserID, "member")

	registerBody := func(daemonID string) map[string]any {
		return map[string]any{
			"workspace_id": testWorkspaceID,
			"daemon_id":    daemonID,
			"runtimes": []map[string]any{{
				"type":         "substrate",
				"profile_id":   profileID,
				"runtime_mode": "cloud",
				"version":      "1.0.0",
				"status":       "online",
			}},
		}
	}

	t.Run("another member is refused and nothing is registered", func(t *testing.T) {
		daemonID := fmt.Sprintf("substrate-fence-stranger-%d", suffix)
		req := newRequestAsUser(otherUserID, "POST", "/api/daemon/register", registerBody(daemonID))
		testutil.Call(t, testHandler.DaemonRegister, req).Want(http.StatusForbidden)

		var n int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE daemon_id = $1`, daemonID).Scan(&n); err != nil {
			t.Fatalf("count agent_runtime: %v", err)
		}
		if n != 0 {
			t.Fatalf("non-creator registration created %d runtime rows; expected none", n)
		}
	})

	t.Run("the profile creator registers the bridge", func(t *testing.T) {
		daemonID := fmt.Sprintf("substrate-fence-owner-%d", suffix)
		req := newRequest("POST", "/api/daemon/register", registerBody(daemonID))
		w := testutil.Call(t, testHandler.DaemonRegister, req).Want(http.StatusOK)
		var resp struct {
			Runtimes []struct {
				ID   string `json:"id"`
				Mode string `json:"runtime_mode"`
			} `json:"runtimes"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode register response: %v", err)
		}
		if len(resp.Runtimes) != 1 || resp.Runtimes[0].Mode != "cloud" {
			t.Fatalf("creator registration response = %+v", resp)
		}
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM agent WHERE runtime_id = $1`, resp.Runtimes[0].ID)
			testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE id = $1`, resp.Runtimes[0].ID)
		})
	})
}

// TestDaemonRegisterMixedProfileModeIsAtomic pins the review round 1 (W2)
// atomicity fix: a registration request that mixes a valid built-in runtime
// with an invalid profile-backed entry (local family claiming "cloud") is
// rejected with 400 in the pre-write pass — before any entry is written — so
// the valid entry must NOT be registered and no partial state may persist.
func TestDaemonRegisterMixedProfileModeIsAtomic(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	claudeProfileID := insertRuntimeProfileFixture(t, ctx, "Mixed Mode Claude", "claude", "claude-cli")
	suffix := time.Now().UnixNano()
	daemonID := fmt.Sprintf("substrate-mixed-%d", suffix)
	req := newRequest("POST", "/api/daemon/register", map[string]any{
		"workspace_id": testWorkspaceID,
		"daemon_id":    daemonID,
		"runtimes": []map[string]any{
			{"type": "claude", "version": "1.0.0"},
			{"type": "claude", "profile_id": claudeProfileID, "runtime_mode": "cloud"},
		},
	})
	testutil.Call(t, testHandler.DaemonRegister, req).Want(http.StatusBadRequest)

	var n int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_runtime WHERE daemon_id = $1`, daemonID).Scan(&n); err != nil {
		t.Fatalf("count agent_runtime: %v", err)
	}
	if n != 0 {
		t.Fatalf("mixed registration persisted %d runtime rows; expected atomic rejection", n)
	}
}

// TestLocalFamilyProfileNeverClaimsBridgeBinding pins the invariant the
// The registration gates rely on: only substrate (cloud-family) registrations ever
// write runtime_profile.active_daemon_id, so the flip gates and the claim /
// reclaim fences can only ever fence substrate bridge instances. Review round
// 5 (W1) asked what happens when a second daemon registers a shared
// local-family profile: the substrate branch is keyed on
// IsCloudRuntimeFamily(profile.ProtocolFamily) — substrate only — so a
// local-family registration never reaches the binding write, no binding
// appears, and both daemons keep claiming their instances' tasks.
func TestLocalFamilyProfileNeverClaimsBridgeBinding(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	const daemonA = "local-shared-a"
	const daemonB = "local-shared-b"

	// createLocalProfileFixture inserts a claude (local-capable family)
	// runtime_profile; boundDaemon optionally pins it to one machine.
	createLocalProfileFixture := func(t *testing.T, displayName, boundDaemon string) string {
		t.Helper()
		var profileID string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO runtime_profile (workspace_id, display_name, protocol_family, runtime_type, command_name, created_by, daemon_id)
			VALUES ($1, $2, 'claude', 'claude', '', $3, NULLIF($4, ''))
			RETURNING id
		`, testWorkspaceID, displayName, testUserID, boundDaemon).Scan(&profileID); err != nil {
			t.Fatalf("insert local runtime_profile fixture: %v", err)
		}
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE profile_id = $1`, profileID)
			testPool.Exec(context.Background(), `DELETE FROM runtime_profile WHERE id = $1`, profileID)
		})
		return profileID
	}
	// createLocalInstanceFixture inserts a local instance of the profile for
	// one daemon, online and fresh so only a fence could refuse it.
	createLocalInstanceFixture := func(t *testing.T, profileID, daemonID string) string {
		t.Helper()
		var runtimeID string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO agent_runtime (
				workspace_id, daemon_id, profile_id, name, runtime_mode, provider, status, device_info, metadata, last_seen_at, visibility, owner_id
			)
			VALUES ($1, $2, $3, $4, 'local', 'claude', 'online', 'x', '{}'::jsonb, now(), 'private', $5)
			RETURNING id
		`, testWorkspaceID, daemonID, profileID, "Local instance "+daemonID, testUserID).Scan(&runtimeID); err != nil {
			t.Fatalf("create local instance: %v", err)
		}
		t.Cleanup(func() { testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE runtime_id = $1`, runtimeID) })
		return runtimeID
	}
	binding := func(profileID string) any {
		var b *string
		if err := testPool.QueryRow(ctx,
			`SELECT active_daemon_id FROM runtime_profile WHERE id = $1`, profileID).Scan(&b); err != nil {
			t.Fatalf("read active_daemon_id: %v", err)
		}
		if b == nil {
			return nil
		}
		return *b
	}
	instanceState := func(runtimeID string) (status string, updatedAt time.Time) {
		if err := testPool.QueryRow(ctx,
			`SELECT status, updated_at FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&status, &updatedAt); err != nil {
			t.Fatalf("read instance state for %s: %v", runtimeID, err)
		}
		return status, updatedAt
	}

	upsertAs := func(t *testing.T, profileID, daemonID string) (db.UpsertAgentRuntimeWithProfileRow, error) {
		t.Helper()
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer tx.Rollback(ctx) // committed explicitly on the happy paths
		row, _, err := testHandler.upsertRuntimeWithProfile(ctx,
			testHandler.Queries.WithTx(tx),
			parseUUID(testWorkspaceID),
			parseUUID(profileID),
			registrationEntryGenuine,
			func(profile db.RuntimeProfile) (db.UpsertAgentRuntimeWithProfileParams, error) {
				mode, err := profileRuntimeMode(profile.ProtocolFamily, "")
				if err != nil {
					return db.UpsertAgentRuntimeWithProfileParams{}, err
				}
				return db.UpsertAgentRuntimeWithProfileParams{
					WorkspaceID:     parseUUID(testWorkspaceID),
					DaemonID:        strToText(daemonID),
					Name:            "Local instance " + daemonID,
					RuntimeMode:     mode,
					Provider:        agent.ProfileRuntimeType(profile.RuntimeType, profile.ProtocolFamily),
					Status:          "online",
					Metadata:        []byte(`{}`),
					OwnerID:         parseUUID(testUserID),
					ProfileID:       parseUUID(profileID),
					RequiredOwnerID: parseUUID(testUserID),
				}, nil
			},
		)
		if err != nil {
			return db.UpsertAgentRuntimeWithProfileRow{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		return row, nil
	}
	claim := func(t *testing.T, agentID, runtimeID string) db.AgentTaskQueue {
		t.Helper()
		task, err := testHandler.Queries.ClaimAgentTask(ctx, db.ClaimAgentTaskParams{
			AgentID:          parseUUID(agentID),
			RuntimeID:        parseUUID(runtimeID),
			PrepareLeaseSecs: 60,
			RuntimeStaleSecs: 120,
		})
		if err != nil {
			t.Fatalf("claim for %s: %v", runtimeID, err)
		}
		return task
	}

	t.Run("unscoped shared profile keeps both daemons claiming", func(t *testing.T) {
		profileID := createLocalProfileFixture(t, "Local Shared Unbound", "")
		runtimeA := createLocalInstanceFixture(t, profileID, daemonA)
		runtimeB := createLocalInstanceFixture(t, profileID, daemonB)
		agentA, issueA := createClaimReclaimAgentAndIssue(t, ctx, runtimeA, "Local shared A")
		agentB, issueB := createClaimReclaimAgentAndIssue(t, ctx, runtimeB, "Local shared B")
		seedQueuedIssueTask(t, ctx, agentA, runtimeA, issueA)
		seedQueuedIssueTask(t, ctx, agentB, runtimeB, issueB)
		aStatusBefore, aUpdatedAtBefore := instanceState(runtimeA)

		if got := claim(t, agentA, runtimeA).ID; !got.Valid {
			t.Fatal("empty claim id for A")
		}
		if got := claim(t, agentB, runtimeB).ID; !got.Valid {
			t.Fatal("empty claim id for B")
		}

		// The second daemon's registration refreshes its own existing
		// instance (the unscoped-legacy shape admits only refreshes). It
		// must not claim a binding and must not touch A's instance.
		if _, err := upsertAs(t, profileID, daemonB); err != nil {
			t.Fatalf("second daemon registration: %v", err)
		}
		if got := binding(profileID); got != nil {
			t.Fatalf("local-family registration wrote a binding: %v, want NULL", got)
		}
		if aStatusAfter, aUpdatedAtAfter := instanceState(runtimeA); aStatusAfter != aStatusBefore || !aUpdatedAtAfter.Equal(aUpdatedAtBefore) {
			t.Fatalf("second daemon registration touched A's instance: status %q->%q updated_at %s->%s",
				aStatusBefore, aStatusAfter, aUpdatedAtBefore, aUpdatedAtAfter)
		}

		// Both daemons keep claiming after the second registration (fresh
		// issue for the second round — one pending task per issue/agent).
		agentA2, issueA2 := createClaimReclaimAgentAndIssue(t, ctx, runtimeA, "Local shared A round 2")
		agentB2, issueB2 := createClaimReclaimAgentAndIssue(t, ctx, runtimeB, "Local shared B round 2")
		seedQueuedIssueTask(t, ctx, agentA2, runtimeA, issueA2)
		seedQueuedIssueTask(t, ctx, agentB2, runtimeB, issueB2)
		if got := claim(t, agentA2, runtimeA).ID; !got.Valid {
			t.Fatal("empty claim id for A after the second registration")
		}
		if got := claim(t, agentB2, runtimeB).ID; !got.Valid {
			t.Fatal("empty claim id for B after the second registration")
		}
	})

	t.Run("machine-bound profile refuses the second daemon", func(t *testing.T) {
		profileID := createLocalProfileFixture(t, "Local Shared Bound", daemonA)
		runtimeA := createLocalInstanceFixture(t, profileID, daemonA)
		aStatusBefore, aUpdatedAtBefore := instanceState(runtimeA)

		_, err := upsertAs(t, profileID, daemonB)
		if !errors.Is(err, errRuntimeProfileMachine) {
			t.Fatalf("second daemon registration of a machine-bound profile: got %v, want errRuntimeProfileMachine", err)
		}
		if got := binding(profileID); got != nil {
			t.Fatalf("refused registration wrote a binding: %v, want NULL", got)
		}
		if aStatusAfter, aUpdatedAtAfter := instanceState(runtimeA); aStatusAfter != aStatusBefore || !aUpdatedAtAfter.Equal(aUpdatedAtBefore) {
			t.Fatalf("refused registration touched A's instance: status %q->%q updated_at %s->%s",
				aStatusBefore, aStatusAfter, aUpdatedAtBefore, aUpdatedAtAfter)
		}
	})
}
