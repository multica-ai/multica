package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// squadMemberEnvClaimFixture wires one runtime, one agent, and one issue the
// agent is assigned to. The agent's own custom_env carries two keys so the
// overlay's precedence is visible: SHARED is the key a member overrides,
// AGENT_ONLY the key only the agent supplies.
type squadMemberEnvClaimFixture struct {
	RuntimeID string
	AgentID   string
	IssueID   string
}

const claimFixtureAgentEnv = `{"SHARED":"agent","AGENT_ONLY":"a"}`

func newSquadMemberEnvClaimFixture(t *testing.T, name string) squadMemberEnvClaimFixture {
	t.Helper()
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, name+" runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, name+" agent")
	dbfx.Exec(t, `UPDATE agent SET custom_env = $1 WHERE id = $2`, claimFixtureAgentEnv, agentID)
	return squadMemberEnvClaimFixture{RuntimeID: runtimeID, AgentID: agentID, IssueID: issueID}
}

// addSquad makes the fixture agent the leader of a new squad and seeds its
// member row with memberEnv (a JSON object literal).
func (fx squadMemberEnvClaimFixture) addSquad(t *testing.T, name, memberEnv string) string {
	t.Helper()
	squadID := dbfx.Squad(t, name, fx.AgentID)
	dbfx.SquadMember(t, squadID, "agent", fx.AgentID, testutil.Cols{
		"role":       "leader",
		"custom_env": []byte(memberEnv),
	})
	return squadID
}

// addSquadLedByAnother adds a squad whose leader is a different agent and
// makes the fixture agent a plain worker member of it with memberEnv.
func (fx squadMemberEnvClaimFixture) addSquadLedByAnother(t *testing.T, name, memberEnv string) (squadID, leaderID string) {
	t.Helper()
	leaderID = dbfx.Agent(t, name+" leader", fx.RuntimeID)
	squadID = dbfx.Squad(t, name, leaderID)
	dbfx.SquadMember(t, squadID, "agent", leaderID, testutil.Cols{"role": "leader"})
	if memberEnv != "" {
		dbfx.SquadMember(t, squadID, "agent", fx.AgentID, testutil.Cols{"custom_env": []byte(memberEnv)})
	}
	return squadID, leaderID
}

func (fx squadMemberEnvClaimFixture) assignIssueToSquad(t *testing.T, squadID string) {
	t.Helper()
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'squad', assignee_id = $1 WHERE id = $2`, squadID, fx.IssueID)
}

// markIssueCreatedByRun stamps the fixture issue as created by a run of
// creatorAgentID, the way CreateIssue records an agent-authored issue.
func (fx squadMemberEnvClaimFixture) markIssueCreatedByRun(t *testing.T, creatorAgentID string, taskCols testutil.Cols) {
	t.Helper()
	cols := testutil.Cols{
		"runtime_id": fx.RuntimeID,
		"issue_id":   fx.IssueID,
		"status":     "completed",
	}
	for col, value := range taskCols {
		cols[col] = value
	}
	originTaskID := dbfx.Task(t, creatorAgentID, cols)
	dbfx.Exec(t, `
		UPDATE issue
		SET assignee_type = 'agent', assignee_id = $1, origin_type = 'agent_create', origin_id = $2
		WHERE id = $3
	`, fx.AgentID, originTaskID, fx.IssueID)
}

func (fx squadMemberEnvClaimFixture) enqueue(t *testing.T, cols ...testutil.Cols) string {
	t.Helper()
	all := append([]testutil.Cols{{"runtime_id": fx.RuntimeID, "issue_id": fx.IssueID}}, cols...)
	return dbfx.Task(t, fx.AgentID, all...)
}

// claimSquadMemberEnvForTest claims the next queued task for the runtime and
// returns the task id, the leader flag, and the agent custom_env on the wire.
func claimSquadMemberEnvForTest(t *testing.T, runtimeID string) (taskID string, isLeader bool, customEnv map[string]string) {
	t.Helper()

	w := httptest.NewRecorder()
	req := withURLParam(
		newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil),
		"runtimeId", runtimeID,
	)
	testHandler.ClaimTaskByRuntime(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ClaimTaskByRuntime: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Task *struct {
			ID           string `json:"id"`
			IsLeaderTask bool   `json:"is_leader_task"`
			Agent        *struct {
				CustomEnv map[string]string `json:"custom_env"`
			} `json:"agent"`
		} `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode claim response: %v", err)
	}
	if resp.Task == nil || resp.Task.Agent == nil {
		t.Fatalf("no task claimed: %s", w.Body.String())
	}
	return resp.Task.ID, resp.Task.IsLeaderTask, resp.Task.Agent.CustomEnv
}

// TestClaim_SquadMemberEnv pins which runs count as "this agent acting as a
// member of that squad", and that the member's keys win over the agent's own.
func TestClaim_SquadMemberEnv(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	agentOnly := map[string]string{"SHARED": "agent", "AGENT_ONLY": "a"}
	overlay := func(squadKey, value string) map[string]string {
		return map[string]string{"SHARED": "member", "AGENT_ONLY": "a", squadKey: value}
	}

	cases := []struct {
		name       string
		arrange    func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols
		want       map[string]string
		wantLeader bool
	}{
		{
			name: "leader task layers the leader's own member env",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID := fx.addSquad(t, "leader env", `{"SQUAD_ONLY":"s1","SHARED":"member"}`)
				return []testutil.Cols{{"is_leader_task": true, "squad_id": squadID}}
			},
			want:       overlay("SQUAD_ONLY", "s1"),
			wantLeader: true,
		},
		{
			name: "delegated worker task layers the member env without the leader role",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID := fx.addSquad(t, "worker env", `{"SQUAD_ONLY":"s1","SHARED":"member"}`)
				return []testutil.Cols{{"is_leader_task": false, "squad_id": squadID}}
			},
			want:       overlay("SQUAD_ONLY", "s1"),
			wantLeader: false,
		},
		{
			name: "a plain task is not squad work even though the agent belongs to a squad",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				fx.addSquad(t, "unrelated squad", `{"SQUAD_ONLY":"s1"}`)
				return nil
			},
			want: agentOnly,
		},
		{
			name: "unstamped task on an issue assigned to the agent's squad",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID := fx.addSquad(t, "assigned squad", `{"SQUAD_ONLY":"s1","SHARED":"member"}`)
				fx.assignIssueToSquad(t, squadID)
				return nil
			},
			want: overlay("SQUAD_ONLY", "s1"),
		},
		{
			name: "unstamped task on a child issue a squad leader run handed to the member",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID, leaderID := fx.addSquadLedByAnother(t, "delegating squad", `{"SQUAD_ONLY":"s2","SHARED":"member"}`)
				fx.markIssueCreatedByRun(t, leaderID, testutil.Cols{"is_leader_task": true, "squad_id": squadID})
				return nil
			},
			want: overlay("SQUAD_ONLY", "s2"),
		},
		{
			// Where the work came from does not change with the assignee: the
			// leader-created issue is still the squad's after a human moves it
			// to another agent, so a member of that squad keeps its member env.
			name: "leader-created issue reassigned to another agent keeps supplying a member",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID, leaderID := fx.addSquadLedByAnother(t, "reassigned origin squad", `{"SQUAD_ONLY":"s2","SHARED":"member"}`)
				fx.markIssueCreatedByRun(t, leaderID, testutil.Cols{"is_leader_task": true, "squad_id": squadID})
				otherID := dbfx.Agent(t, "reassigned holder", fx.RuntimeID)
				dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $1 WHERE id = $2`, otherID, fx.IssueID)
				return nil
			},
			want: overlay("SQUAD_ONLY", "s2"),
		},
		{
			name: "child issue created by a run that was not a squad leader stays unscoped",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID, leaderID := fx.addSquadLedByAnother(t, "nonleader origin squad", `{"SQUAD_ONLY":"s2"}`)
				fx.markIssueCreatedByRun(t, leaderID, testutil.Cols{"is_leader_task": false, "squad_id": squadID})
				return nil
			},
			want: agentOnly,
		},
		{
			name: "a member of two squads gets only the squad the work belongs to",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				fx.addSquad(t, "first squad", `{"FIRST":"1","SHARED":"first"}`)
				secondSquadID, _ := fx.addSquadLedByAnother(t, "second squad", `{"SECOND":"2","SHARED":"second"}`)
				fx.assignIssueToSquad(t, secondSquadID)
				return nil
			},
			want: map[string]string{"SHARED": "second", "AGENT_ONLY": "a", "SECOND": "2"},
		},
		{
			name: "the task's own stamped squad outranks the issue's squad",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				firstSquadID := fx.addSquad(t, "stamped squad", `{"FIRST":"1","SHARED":"first"}`)
				secondSquadID, _ := fx.addSquadLedByAnother(t, "assigned squad", `{"SECOND":"2","SHARED":"second"}`)
				fx.assignIssueToSquad(t, secondSquadID)
				return []testutil.Cols{{"is_leader_task": false, "squad_id": firstSquadID}}
			},
			want: map[string]string{"SHARED": "first", "AGENT_ONLY": "a", "FIRST": "1"},
		},
		{
			name: "an issue assigned to a squad the agent is not in supplies nothing",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID, _ := fx.addSquadLedByAnother(t, "foreign squad", "")
				fx.assignIssueToSquad(t, squadID)
				return nil
			},
			want: agentOnly,
		},
		{
			name: "an archived squad retires its member env",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID := fx.addSquad(t, "archived squad", `{"SQUAD_ONLY":"s1","SHARED":"member"}`)
				fx.assignIssueToSquad(t, squadID)
				dbfx.Exec(t, `UPDATE squad SET archived_at = now() WHERE id = $1`, squadID)
				return nil
			},
			want: agentOnly,
		},
		{
			name: "a member with no env leaves the agent env untouched",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) []testutil.Cols {
				squadID := fx.addSquad(t, "empty squad", "{}")
				return []testutil.Cols{{"is_leader_task": false, "squad_id": squadID}}
			},
			want: agentOnly,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newSquadMemberEnvClaimFixture(t, "member env "+tc.name)
			wantTaskID := fx.enqueue(t, tc.arrange(t, fx)...)

			gotTaskID, gotLeader, gotEnv := claimSquadMemberEnvForTest(t, fx.RuntimeID)
			if gotTaskID != wantTaskID {
				t.Fatalf("claimed task = %s, want %s", gotTaskID, wantTaskID)
			}
			if gotLeader != tc.wantLeader {
				t.Errorf("is_leader_task = %v, want %v", gotLeader, tc.wantLeader)
			}
			if !reflect.DeepEqual(gotEnv, tc.want) {
				t.Errorf("claimed custom_env = %v, want %v", gotEnv, tc.want)
			}
		})
	}
}

// TestClaim_QuickCreateWithSquadLayersMemberEnv covers the one squad path that
// never stamps task.squad_id: quick-create routes its squad through the task
// context instead. Member env follows membership there, whoever leads the
// squad at claim time.
func TestClaim_QuickCreateWithSquadLayersMemberEnv(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	cases := []struct {
		name    string
		arrange func(t *testing.T, fx squadMemberEnvClaimFixture) string
		want    map[string]string
	}{
		{
			name: "squad picked in the modal",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) string {
				return fx.addSquad(t, "quick-create squad", `{"SQUAD_ONLY":"s1","SHARED":"member"}`)
			},
			want: map[string]string{"SHARED": "member", "AGENT_ONLY": "a", "SQUAD_ONLY": "s1"},
		},
		{
			// Quick-create is enqueued on the leader the handler resolved at
			// submit time. When leadership moved to another agent before the
			// claim, the claiming agent is still a member of the squad.
			name: "member who is not the leader",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) string {
				squadID, _ := fx.addSquadLedByAnother(t, "quick-create member squad", `{"SQUAD_ONLY":"s1","SHARED":"member"}`)
				return squadID
			},
			want: map[string]string{"SHARED": "member", "AGENT_ONLY": "a", "SQUAD_ONLY": "s1"},
		},
		{
			name: "squad archived after the modal was submitted",
			arrange: func(t *testing.T, fx squadMemberEnvClaimFixture) string {
				squadID := fx.addSquad(t, "quick-create archived squad", `{"SQUAD_ONLY":"s1"}`)
				dbfx.Exec(t, `UPDATE squad SET archived_at = now() WHERE id = $1`, squadID)
				return squadID
			},
			want: map[string]string{"SHARED": "agent", "AGENT_ONLY": "a"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newSquadMemberEnvClaimFixture(t, "quick-create env "+tc.name)
			squadID := tc.arrange(t, fx)
			quickContext, err := json.Marshal(map[string]any{
				"type":         "quick_create",
				"prompt":       "open a follow-up issue",
				"requester_id": testUserID,
				"workspace_id": testWorkspaceID,
				"squad_id":     squadID,
			})
			if err != nil {
				t.Fatalf("encode quick-create context: %v", err)
			}
			dbfx.Exec(t, `
				INSERT INTO agent_task_queue (agent_id, runtime_id, status, priority, context)
				VALUES ($1, $2, 'queued', 2, $3)
			`, fx.AgentID, fx.RuntimeID, quickContext)
			t.Cleanup(func() {
				testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE agent_id = $1`, fx.AgentID)
			})

			_, _, gotEnv := claimSquadMemberEnvForTest(t, fx.RuntimeID)
			if !reflect.DeepEqual(gotEnv, tc.want) {
				t.Errorf("claimed custom_env = %v, want %v", gotEnv, tc.want)
			}
		})
	}
}
