package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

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

// claimFirstTurn claims runtimeID's next task as a daemon that advertises
// first-turn-issue-v1 when capable is set.
func claimFirstTurn(t *testing.T, runtimeID string, capable bool) firstTurnClaim {
	t.Helper()
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	if capable {
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityCoalescedCommentsV1+","+protocol.DaemonCapabilityFirstTurnIssueV1)
	}
	req = withURLParam(req, "runtimeId", runtimeID)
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

// MUL-11514: a cold start on an issue without comments carries the issue record
// the run would read itself — the same record, through the same visibility —
// so the agent can skip its opening reads.
func TestClaimFirstTurnIssueMatchesTheRunsOwnRead(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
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
			issueID := dbfx.Issue(t, marker+" assigned issue", testutil.Cols{
				"number":      base + 1,
				"description": "Fix the `login` page <b>now</b> & keep \"quotes\"\n```\nnot a fence\n```",
				"metadata":    testutil.Raw(`'{"external_issue_url":"https://example.com/1"}'::jsonb`),
			})
			dbfx.InsertNoID(t, "issue_blocker", testutil.Cols{
				"workspace_id": testWorkspaceID, "issue_id": issueID, "blocker_issue_id": secret,
				"created_by_type": "member", "created_by_id": testUserID,
			}, "issue_id = $1 AND blocker_issue_id = $2", issueID, secret)
			dbfx.Insert(t, "attachment", testutil.Cols{
				"workspace_id": testWorkspaceID, "issue_id": issueID, "uploader_type": "member", "uploader_id": testUserID,
				"filename": "spec.txt", "url": "https://cdn.example.com/" + marker + "/spec.txt", "content_type": "text/plain", "size_bytes": 4,
			})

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
	withFeatureFlag(t, testHandler, featureflags.IssueDescriptionLive, true)
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "First turn live runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "First turn live agent")
	dbfx.Exec(t, `UPDATE issue SET description = 'Saved' WHERE id = $1`, issueID)

	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/documents/issue:"+issueID+"/flush" {
			_, _ = w.Write([]byte(`{"loaded":false}`))
			return
		}
		// The live session stores what was typed since the last save.
		if _, err := testPool.Exec(r.Context(), `UPDATE issue SET description = 'Typed live' WHERE id = $1`, issueID); err != nil {
			t.Errorf("store flushed description: %v", err)
		}
		_, _ = w.Write([]byte(`{"loaded":true}`))
	}))
	defer service.Close()
	useCollab(t, service.URL)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID})

	claim := claimFirstTurn(t, runtimeID, true)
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
