package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type firstTurnClaim struct {
	ID             string          `json:"id"`
	AuthToken      string          `json:"auth_token"`
	FirstTurnIssue json.RawMessage `json:"first_turn_issue"`
}

func firstTurnClaimRequest(runtimeID string, capable bool) *http.Request {
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	if capable {
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityCoalescedCommentsV1+","+protocol.DaemonCapabilityFirstTurnIssueV1)
	}
	return withURLParam(req, "runtimeId", runtimeID)
}

// claimFirstTurn claims runtimeID's next task as a daemon that advertises
// first-turn-issue-v1 when capable is set.
func claimFirstTurn(t *testing.T, runtimeID string, capable bool) firstTurnClaim {
	t.Helper()
	req := firstTurnClaimRequest(runtimeID, capable)
	var resp struct {
		Task *firstTurnClaim `json:"task"`
	}
	w := testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK)
	w.JSON(&resp)
	if resp.Task == nil {
		t.Fatalf("expected a claimed task, got none: %s", w.Body.String())
	}
	return *resp.Task
}

// readIssueAsRun is the run's own opening read, `multica issue get <id>
// --compact --output json`, sent with the token the claim minted for it and
// the CLI's attachment URL capability.
func readIssueAsRun(t *testing.T, token, issueID string) map[string]any {
	t.Helper()
	chain := middleware.RequireWorkspaceMember(testHandler.Queries)(http.HandlerFunc(testHandler.GetIssue))
	req := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodGet, "/api/issues/"+issueID+"?include=pinned_comments&compact=true", nil),
		"X-Workspace-ID", testWorkspaceID,
		"X-Client-Capabilities", ClientCapabilityStableAttachmentURLs,
		"Authorization", "Bearer "+token,
	)
	req = testutil.WithURLParams(req, "id", issueID)
	var body map[string]any
	testutil.Call(t, middleware.Auth(testHandler.Queries, nil, nil)(chain).ServeHTTP, req).Want(http.StatusOK).JSON(&body)
	return body
}

// withFirstTurnBudget overrides firstTurnIssueBudget for deterministic
// correctness tests on loaded CI runners (AGENTS.md: avoid short wall-clock
// deadlines on DB-backed correctness flows) while keeping the production
// budget intact.
func withFirstTurnBudget(t *testing.T, d time.Duration) {
	t.Helper()
	prev := firstTurnIssueBudget
	firstTurnIssueBudget = d
	t.Cleanup(func() { firstTurnIssueBudget = prev })
}

// MUL-11514: a cold start on an issue without comments carries the issue record
// the run would read itself — the same record, through the same visibility —
// so the agent can skip its opening reads.
func TestClaimFirstTurnIssueMatchesTheRunsOwnRead(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	withFirstTurnBudget(t, 30*time.Second)
	ctx := context.Background()
	marker := fmt.Sprintf("ft%d", time.Now().UnixNano())
	outsider := createPlainMember(t, marker+"-outsider@multica.test")
	projectID := dbfx.Project(t, marker+" private", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
	addProjectMemberRow(t, projectID, testUserID)

	for _, tc := range []struct {
		name          string
		originator    string
		wantBlockedBy int
	}{
		// The agent's owner is in the project, and so is this originator.
		{"run for a project member", testUserID, 1},
		// A run started by someone outside the project must not learn of the
		// private blocker, although the daemon's owner could see it.
		{"run for an outsider", outsider, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := 600000 + int(time.Now().UnixNano()%100000)*10
			secret := dbfx.Issue(t, marker+" secret blocker", testutil.Cols{"project_id": projectID, "number": base})
			fileURL := "https://cdn.example.com/" + marker + "/"
			issueID := dbfx.Issue(t, marker+" assigned issue", testutil.Cols{
				"number":      base + 1,
				"description": "Fix the `login` page <b>now</b> & keep \"quotes\"\n```\nnot a fence\n```\n[spec.txt](" + fileURL + "spec.txt)",
				"metadata":    testutil.Raw(`'{"external_issue_url":"https://example.com/1"}'::jsonb`),
			})
			dbfx.InsertNoID(t, "issue_blocker", testutil.Cols{
				"workspace_id": testWorkspaceID, "issue_id": issueID, "blocker_issue_id": secret,
				"created_by_type": "member", "created_by_id": testUserID,
			}, "issue_id = $1 AND blocker_issue_id = $2", issueID, secret)
			for _, name := range []string{"spec.txt", "unreferenced.txt"} {
				dbfx.Insert(t, "attachment", testutil.Cols{
					"workspace_id": testWorkspaceID, "issue_id": issueID, "uploader_type": "member", "uploader_id": testUserID,
					"filename": name, "url": fileURL + name, "content_type": "text/plain", "size_bytes": 4,
				})
			}

			runtimeID := createClaimReclaimRuntime(t, ctx, marker+" runtime "+tc.name)
			agentID := dbfx.Agent(t, marker+" agent "+tc.name, runtimeID)
			dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id": runtimeID, "issue_id": issueID,
				"originator_user_id": tc.originator, "accountable_user_id": tc.originator,
			})

			claim := claimFirstTurn(t, runtimeID, true)
			if len(claim.FirstTurnIssue) == 0 {
				t.Fatal("first_turn_issue missing for a cold start on an issue without comments")
			}
			if strings.Contains(string(claim.FirstTurnIssue), "\n") {
				t.Fatalf("first_turn_issue is not one line of JSON: %s", claim.FirstTurnIssue)
			}
			var carried map[string]any
			if err := json.Unmarshal(claim.FirstTurnIssue, &carried); err != nil {
				t.Fatalf("first_turn_issue is not JSON: %v", err)
			}
			read := readIssueAsRun(t, claim.AuthToken, issueID)
			if !reflect.DeepEqual(carried, read) {
				t.Fatalf("first_turn_issue differs from the run's own read:\n  claim %s\n  read  %v", claim.FirstTurnIssue, read)
			}
			attachments, _ := carried["attachments"].([]any)
			if len(attachments) != 1 || attachments[0].(map[string]any)["filename"] != "spec.txt" {
				t.Fatalf("attachments = %v, want only the referenced spec.txt", carried["attachments"])
			}
			blockedBy, _ := carried["blocked_by"].([]any)
			if len(blockedBy) != tc.wantBlockedBy {
				t.Fatalf("blocked_by = %v, want %d visible blocker(s)", carried["blocked_by"], tc.wantBlockedBy)
			}
			if carried["blocked_count"] != float64(1) {
				t.Fatalf("blocked_count = %v, want 1", carried["blocked_count"])
			}
			if _, ok := carried["pinned_comments"]; ok {
				t.Fatalf("compact record carries an empty pinned_comments: %s", claim.FirstTurnIssue)
			}
		})
	}
}

// Every run that does not open with the two reads, and every issue the record
// would not fully answer, gets no first-turn record: the daemon then hands the
// reads over as before.
func TestClaimFirstTurnIssueOnlyForColdStartsWithoutComments(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	withFirstTurnBudget(t, 30*time.Second)
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		capable bool
		seed    func(t *testing.T, agentID, runtimeID, issueID string)
	}{
		{
			name: "daemon without the capability", capable: false,
			seed: func(t *testing.T, agentID, runtimeID, issueID string) {
				dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
			},
		},
		{
			name: "issue with a comment", capable: true,
			seed: func(t *testing.T, agentID, runtimeID, issueID string) {
				dbfx.Comment(t, issueID, "earlier discussion")
				dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
			},
		},
		{
			name: "comment-triggered run", capable: true,
			seed: func(t *testing.T, agentID, runtimeID, issueID string) {
				createCommentTriggeredClaimTask(t, ctx, agentID, runtimeID, issueID, nil)
			},
		},
		{
			name: "resumed session", capable: true,
			seed: func(t *testing.T, agentID, runtimeID, issueID string) {
				seedPriorRunWithSnapshot(t, agentID, runtimeID, issueID, "")
				dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
			},
		},
		{
			name: "record over budget", capable: true,
			seed: func(t *testing.T, agentID, runtimeID, issueID string) {
				// Each '<' is six bytes in JSON (<).
				dbfx.Exec(t, `UPDATE issue SET description = $2 WHERE id = $1`, issueID, strings.Repeat("<", maxFirstTurnIssueBytes/6+1))
				dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID := createClaimReclaimRuntime(t, ctx, "First turn runtime "+tc.name)
			agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "First turn agent "+tc.name)
			tc.seed(t, agentID, runtimeID, issueID)
			if claim := claimFirstTurn(t, runtimeID, tc.capable); len(claim.FirstTurnIssue) != 0 {
				t.Fatalf("first_turn_issue = %s, want none", claim.FirstTurnIssue)
			}
		})
	}
}

// With live editing on, the record carries the description flushed from the
// live session, which can be newer than the row the claim loaded. The claim's
// issue snapshot is what a later resumed run compares against, so it must
// describe that flushed description too.
func TestClaimFirstTurnIssueSnapshotsTheFlushedDescription(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	withFirstTurnBudget(t, 30*time.Second)
	withFeatureFlag(t, testHandler, featureflags.IssueDescriptionLive, true)
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "First turn live runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "First turn live agent")
	dbfx.Exec(t, `UPDATE issue SET description = 'Saved' WHERE id = $1`, issueID)

	var flushCalls atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/documents/issue:"+issueID+"/flush" {
			_, _ = w.Write([]byte(`{"loaded":false}`))
			return
		}
		flushCalls.Add(1)
		// The live session stores what was typed since the last save.
		tag, err := testPool.Exec(r.Context(), `UPDATE issue SET description = 'Typed live' WHERE id = $1`, issueID)
		if err != nil {
			t.Errorf("store flushed description: %v", err)
		} else if tag.RowsAffected() != 1 {
			t.Errorf("store flushed description affected %d rows, want 1", tag.RowsAffected())
		}
		_, _ = w.Write([]byte(`{"loaded":true}`))
	}))
	defer service.Close()
	useCollab(t, service.URL)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})

	claim := claimFirstTurn(t, runtimeID, true)
	if got := flushCalls.Load(); got != 1 {
		t.Fatalf("collab flush calls = %d, want 1", got)
	}
	var carried struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(claim.FirstTurnIssue, &carried); err != nil || carried.Description != "Typed live" {
		t.Fatalf("first_turn_issue must carry the flushed description, got %s (%v)", claim.FirstTurnIssue, err)
	}
	var raw []byte
	if err := testPool.QueryRow(ctx, `SELECT issue_snapshot FROM agent_task_queue WHERE id = $1`, taskID).Scan(&raw); err != nil {
		t.Fatalf("read back issue_snapshot: %v", err)
	}
	stored, ok := decodeIssueStateSnapshot(raw)
	if !ok {
		t.Fatalf("claim did not persist a decodable issue snapshot, got %q", raw)
	}
	if stored.DescriptionSHA256 != sha256Hex("Typed live") {
		t.Fatalf("issue snapshot describes the description before the flush, not the one handed to the run")
	}
}

func TestClaimNeedsFirstTurnIssueExcludesPriorWorkDirAndUnavailableResume(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodPost, "/api/daemon/runtimes/r1/tasks/claim", nil)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityFirstTurnIssueV1)
	baseTask := &db.AgentTaskQueue{IssueID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true}}

	if !claimNeedsFirstTurnIssue(req, baseTask, &AgentTaskResponse{}) {
		t.Fatal("expected cold-start assignment with capability to be eligible")
	}
	if claimNeedsFirstTurnIssue(req, baseTask, &AgentTaskResponse{PriorWorkDir: "/tmp/prior-workdir"}) {
		t.Fatal("expected run with PriorWorkDir (cross-runtime continuation) to be excluded")
	}
	if claimNeedsFirstTurnIssue(req, baseTask, &AgentTaskResponse{PriorSessionResumeUnavailable: true}) {
		t.Fatal("expected run with PriorSessionResumeUnavailable to be excluded")
	}
}

// TestClaimFirstTurnIssueFailsClosedOnFlushChangesAndErrors verifies that when
// live editing is enabled, concurrent project moves to restricted projects,
// concurrent comments arriving during flush, or collab 503 errors all omit
// first_turn_issue rather than leaking restricted content or stale descriptions.
func TestClaimFirstTurnIssueFailsClosedOnFlushChangesAndErrors(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	withFirstTurnBudget(t, 30*time.Second)
	withFeatureFlag(t, testHandler, featureflags.IssueDescriptionLive, true)
	ctx := context.Background()

	// Exercise preparation and final delivery independently. A cancelled
	// claim alone cannot tell us what the optional opening read contained.
	setupMove := func(t *testing.T) (runtimeID, taskID string) {
		t.Helper()
		marker := fmt.Sprintf("ftmove%d", time.Now().UnixNano())
		outsider := createPlainMember(t, marker+"-outsider@multica.test")
		restrictedProjectID := dbfx.Project(t, marker+" private", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
		addProjectMemberRow(t, restrictedProjectID, testUserID)

		runtimeID = createClaimReclaimRuntime(t, ctx, marker+" runtime")
		agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, marker+" agent")
		dbfx.Exec(t, `UPDATE issue SET description = 'Before move' WHERE id = $1`, issueID)

		var flushCalls atomic.Int32
		service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/internal/documents/issue:"+issueID+"/flush" {
				flushCalls.Add(1)
				// Move issue into the private project and update description
				// while collab flush is in flight.
				tag, err := testPool.Exec(r.Context(), `UPDATE issue SET project_id = $1, description = 'Restricted secret' WHERE id = $2`, restrictedProjectID, issueID)
				if err != nil {
					t.Errorf("move issue during flush: %v", err)
				} else if tag.RowsAffected() != 1 {
					t.Errorf("move issue during flush affected %d rows, want 1", tag.RowsAffected())
				}
				_, _ = w.Write([]byte(`{"loaded":true}`))
				return
			}
			_, _ = w.Write([]byte(`{"loaded":false}`))
		}))
		t.Cleanup(service.Close)
		useCollab(t, service.URL)
		t.Cleanup(func() {
			if got := flushCalls.Load(); got != 1 {
				t.Errorf("collab flush calls = %d, want 1", got)
			}
		})

		taskID = dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": runtimeID, "issue_id": issueID,
			"originator_user_id": outsider, "accountable_user_id": outsider,
		})
		return runtimeID, taskID
	}

	t.Run("opening read omits issue moved to restricted project", func(t *testing.T) {
		runtimeID, taskID := setupMove(t)
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		issue, err := testHandler.Queries.GetIssue(ctx, task.IssueID)
		if err != nil {
			t.Fatal(err)
		}
		record, snapshot := testHandler.firstTurnIssue(firstTurnClaimRequest(runtimeID, true), &task, issue)
		if len(record) != 0 || snapshot.Description != issue.Description {
			t.Fatal("expected no opening record and the original issue description")
		}
	})

	t.Run("moved to restricted project during flush", func(t *testing.T) {
		runtimeID, taskID := setupMove(t)
		w := testutil.Call(t, testHandler.ClaimTaskByRuntime, firstTurnClaimRequest(runtimeID, true)).Want(http.StatusOK)
		if strings.TrimSpace(w.Body.String()) != `{"task":null}` {
			t.Fatal("expected an empty poll after the project move")
		}
		if dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id = $1 AND status = 'cancelled'`, taskID) != 1 ||
			dbfx.Count(t, `SELECT count(*) FROM task_token WHERE task_id = $1`, taskID) != 0 {
			t.Fatal("expected cancellation without a task token")
		}
	})

	t.Run("comment added during flush", func(t *testing.T) {
		marker := fmt.Sprintf("ftcmt%d", time.Now().UnixNano())
		runtimeID := createClaimReclaimRuntime(t, ctx, marker+" runtime")
		agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, marker+" agent")

		var flushCalls atomic.Int32
		service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/internal/documents/issue:"+issueID+"/flush" {
				flushCalls.Add(1)
				tag, err := testPool.Exec(r.Context(),
					`INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content) VALUES ($1, $2, 'member', $3, 'New concurrent comment')`,
					testWorkspaceID, issueID, testUserID)
				if err != nil {
					t.Errorf("insert concurrent comment during flush: %v", err)
				} else if tag.RowsAffected() != 1 {
					t.Errorf("insert concurrent comment affected %d rows, want 1", tag.RowsAffected())
				}
				_, _ = w.Write([]byte(`{"loaded":true}`))
				return
			}
			_, _ = w.Write([]byte(`{"loaded":false}`))
		}))
		defer service.Close()
		useCollab(t, service.URL)

		dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
		claim := claimFirstTurn(t, runtimeID, true)
		if got := flushCalls.Load(); got != 1 {
			t.Fatalf("collab flush calls = %d, want 1 (test must actually exercise post-flush recheck)", got)
		}
		if len(claim.FirstTurnIssue) != 0 {
			t.Fatalf("first_turn_issue carried despite comment arriving during flush: %s", claim.FirstTurnIssue)
		}
	})

	t.Run("collab flush 503 falls back to opening reads", func(t *testing.T) {
		marker := fmt.Sprintf("ft503%d", time.Now().UnixNano())
		runtimeID := createClaimReclaimRuntime(t, ctx, marker+" runtime")
		agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, marker+" agent")
		dbfx.Exec(t, `UPDATE issue SET description = 'Stale saved body' WHERE id = $1`, issueID)

		var flushCalls atomic.Int32
		service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/internal/documents/issue:"+issueID+"/flush" {
				flushCalls.Add(1)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer service.Close()
		useCollab(t, service.URL)

		dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})
		claim := claimFirstTurn(t, runtimeID, true)
		if got := flushCalls.Load(); got != 1 {
			t.Fatalf("collab flush calls = %d, want 1 (test must actually hit 503 response)", got)
		}
		if len(claim.FirstTurnIssue) != 0 {
			t.Fatalf("first_turn_issue carried stale description after collab 503: %s", claim.FirstTurnIssue)
		}
	})
}

type firstTurnCommentObserverDBTX struct {
	db.DBTX
	mu       sync.Mutex
	calls    int
	firstCtx context.Context
}

func (o *firstTurnCommentObserverDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "-- name: ListCommentsForIssue") {
		o.mu.Lock()
		o.calls++
		if o.firstCtx == nil {
			o.firstCtx = ctx
		}
		o.mu.Unlock()
	}
	return o.DBTX.Query(ctx, sql, args...)
}

// TestClaimTasksBatchSharedFirstTurnBudgetProtectsBatchThroughput verifies that
// a slow optional first-turn path cannot starve subsequent tasks in a batch
// claim: all tasks share one bounded optional budget (production default), the
// first task's optional budget expires with context.DeadlineExceeded (whether
// in DB reads under load or in collab flush), subsequent tasks skip without
// re-opening a budget, and all 3/3 tasks deliver cleanly.
func TestClaimTasksBatchSharedFirstTurnBudgetProtectsBatchThroughput(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	withFeatureFlag(t, testHandler, featureflags.IssueDescriptionLive, true)
	ctx := context.Background()
	marker := fmt.Sprintf("ftbatch%d", time.Now().UnixNano())
	daemonID := "daemon-" + marker
	providers := []string{"claude", "codex", "antigravity"}
	runtimeIDs := make([]string, 0, len(providers))
	for i, prov := range providers {
		rtID := createClaimReclaimRuntime(t, ctx, fmt.Sprintf("%s runtime %d", marker, i))
		dbfx.Exec(t, `UPDATE agent_runtime SET daemon_id = $1, provider = $2 WHERE id = $3`, daemonID, prov, rtID)
		agentID := dbfx.Agent(t, fmt.Sprintf("%s agent %d", marker, i), rtID)
		issueID := dbfx.Issue(t, fmt.Sprintf("%s issue %d", marker, i), nil)
		dbfx.Task(t, agentID, testutil.Cols{"runtime_id": rtID, "issue_id": issueID})
		runtimeIDs = append(runtimeIDs, rtID)
	}

	var collabCalls atomic.Int32
	release := make(chan struct{})
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		collabCalls.Add(1)
		// Stay blocked until after ClaimTasksByRuntime returns; returning 3/3
		// tasks while release is still open proves the client-side shared
		// first-turn budget aborted this stalled flush rather than waiting.
		select {
		case <-r.Context().Done():
		case <-release:
			_, _ = w.Write([]byte(`{"loaded":true}`))
		}
	}))
	t.Cleanup(func() {
		close(release)
		service.Close()
	})
	useCollab(t, service.URL)

	observer := &firstTurnCommentObserverDBTX{DBTX: testPool}
	h := *testHandler
	h.Queries = db.New(observer)

	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/claim", map[string]any{
		"daemon_id":   daemonID,
		"runtime_ids": runtimeIDs,
		"max_tasks":   3,
	})
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityCoalescedCommentsV1+","+protocol.DaemonCapabilityFirstTurnIssueV1)

	var resp struct {
		Tasks []firstTurnClaim `json:"tasks"`
	}
	testutil.Call(t, h.ClaimTasksByRuntime, req).Want(http.StatusOK).JSON(&resp)

	if len(resp.Tasks) != 3 {
		t.Fatalf("delivered %d/3 tasks; slow optional first-turn flush starved batch claim", len(resp.Tasks))
	}
	observer.mu.Lock()
	commentCalls := observer.calls
	firstBudgetCtx := observer.firstCtx
	observer.mu.Unlock()
	if commentCalls != 1 {
		t.Fatalf("first-turn ListCommentsForIssue called %d times across 3-task batch; want 1 (shared budget must expire after first attempt)", commentCalls)
	}
	if firstBudgetCtx == nil || !errors.Is(firstBudgetCtx.Err(), context.DeadlineExceeded) {
		var err error
		if firstBudgetCtx != nil {
			err = firstBudgetCtx.Err()
		}
		t.Fatalf("first-turn budget context err = %v, want context.DeadlineExceeded", err)
	}
	if got := collabCalls.Load(); got > 1 {
		t.Fatalf("collab flush called %d times across 3-task batch after shared budget expired; want <= 1", got)
	}
	for i, tk := range resp.Tasks {
		if len(tk.FirstTurnIssue) != 0 {
			t.Errorf("task[%d] unexpectedly carried first_turn_issue despite timed-out flush", i)
		}
	}
}

func TestFirstTurnIssueContextSkipsWhenHeadroomExhausted(t *testing.T) {
	t.Parallel()
	tightCtx, cancel := context.WithTimeout(context.Background(), firstTurnIssueRequestHeadroom/2)
	defer cancel()
	if ctx, c, ok := firstTurnIssueContext(tightCtx); ok {
		c()
		t.Fatalf("expected firstTurnIssueContext to skip when remaining request time < headroom, got ctx=%v", ctx)
	}
}

// TestClaimFirstTurnIssueIgnoresPriorQuickCreateSession verifies that when an
// agent runs Quick Create (which stamps issue_id onto the completed
// quick_create task row) and is then assigned the newly created zero-comment
// issue, the first execution turn does not inherit the quick_create session or
// workdir and still receives first_turn_issue.
func TestClaimFirstTurnIssueIgnoresPriorQuickCreateSession(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	withFirstTurnBudget(t, 30*time.Second)
	ctx := context.Background()
	marker := fmt.Sprintf("ftqc%d", time.Now().UnixNano())
	runtimeID := createClaimReclaimRuntime(t, ctx, marker+" runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, marker+" agent")

	// Seed a completed quick_create task linked to the new issue on the same
	// agent and runtime, mirroring what Quick Create leaves behind.
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "completed",
		"session_id": "qc-session-" + marker,
		"work_dir":   "/tmp/task-qc-" + marker + "/workdir",
		"context":    testutil.Raw(`'{"type":"quick_create","prompt":"create issue"}'::jsonb`),
	})
	// Now enqueue the real first execution turn on the newly created issue.
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
	})

	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityCoalescedCommentsV1+","+protocol.DaemonCapabilityFirstTurnIssueV1)
	req = withURLParam(req, "runtimeId", runtimeID)
	var resp struct {
		Task *struct {
			ID             string          `json:"id"`
			PriorSessionID string          `json:"prior_session_id"`
			PriorWorkDir   string          `json:"prior_work_dir"`
			FirstTurnIssue json.RawMessage `json:"first_turn_issue"`
		} `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK).JSON(&resp)
	if resp.Task == nil {
		t.Fatal("expected claimed task")
	}
	if resp.Task.PriorSessionID != "" || resp.Task.PriorWorkDir != "" {
		t.Fatalf("first issue execution inherited quick_create session/workdir: session=%q workdir=%q", resp.Task.PriorSessionID, resp.Task.PriorWorkDir)
	}
	if len(resp.Task.FirstTurnIssue) == 0 {
		t.Fatal("first_turn_issue omitted after prior quick_create task on the same agent")
	}
}
