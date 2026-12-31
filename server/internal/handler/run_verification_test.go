package handler

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// protectedMachine is a machine whose runs need two-step verification, with an
// agent on it and the machine's owner, who has an authenticator app.
type protectedMachine struct {
	owner, secret      string
	daemonID           string
	runtimeID, agentID string
	outbox             *accountEmailOutbox
}

func newProtectedMachine(t *testing.T) protectedMachine {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	enableTwoFactor(t)
	withFeatureFlag(t, testHandler, featureflags.TwoFactorRuns, true)
	m := protectedMachine{outbox: captureAccountEmails(t), daemonID: "daemon-" + uuid.NewString()}
	m.owner, m.secret = newVerifiableMember(t, m.outbox)
	m.runtimeID = m.addRuntime(t, testWorkspaceID)
	m.agentID = m.addAgent(t, m.runtimeID)
	m.protect(t, 1800)
	return m
}

// newVerifiableMember is a workspace member with two-step verification on.
func newVerifiableMember(t *testing.T, outbox *accountEmailOutbox) (userID, secret string) {
	t.Helper()
	userID, _ = newTwoFactorUser(t)
	dbfx.Member(t, testWorkspaceID, userID, "member")
	secret, _ = enrollTwoFactor(t, outbox, userID)
	for _, sql := range []string{
		`DELETE FROM two_factor_policy WHERE owner_id = $1`,
		`DELETE FROM two_factor_policy_change WHERE owner_id = $1`,
		`DELETE FROM two_factor_grant WHERE user_id = $1 OR owner_id = $1`,
		`DELETE FROM inbox_item WHERE recipient_id = $1`,
	} {
		dbfx.Cleanup(t, sql, userID)
	}
	return userID, secret
}

func (m protectedMachine) addRuntime(t *testing.T, workspaceID string) string {
	t.Helper()
	return dbfx.Runtime(t, "protected "+uuid.NewString()[:8], testutil.Cols{
		"workspace_id": workspaceID, "owner_id": m.owner, "daemon_id": m.daemonID,
		"runtime_mode": "local", "visibility": "public", "provider": "test-" + uuid.NewString()[:8],
	})
}

func (m protectedMachine) addAgent(t *testing.T, runtimeID string) string {
	t.Helper()
	agentID := dbfx.Agent(t, "protected agent "+uuid.NewString()[:8], runtimeID, testutil.Cols{
		"owner_id": m.owner, "visibility": "workspace", "permission_mode": "public_to", "max_concurrent_tasks": 20,
	})
	dbfx.Exec(t, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'workspace', $2)`,
		agentID, testWorkspaceID)
	return agentID
}

func (m protectedMachine) protect(t *testing.T, windowSeconds int) {
	t.Helper()
	testutil.Call(t, testHandler.SetRunVerification, m.settingRequest(t, map[string]any{"window_seconds": windowSeconds}, m.owner, m.secret)).
		Want(http.StatusNoContent)
}

func (m protectedMachine) settingRequest(t *testing.T, body any, userID, secret string) *http.Request {
	t.Helper()
	req := newRequestAs(userID, http.MethodPut, "/api/runtimes/"+m.runtimeID+"/run-verification", body)
	return withURLParam(withProof(t, inSession(req, userID), userID, secret), "runtimeId", m.runtimeID)
}

// inSession marks a request as coming from the person's own signed-in browser.
func inSession(req *http.Request, userID string) *http.Request {
	return req.WithContext(middleware.WithPrincipal(req.Context(), middleware.Principal{
		CredentialType: middleware.CredentialSessionCookie, UserID: userID, Client: auth.SessionClientLogin,
	}))
}

// withProof adds a fresh authenticator code. An empty secret adds nothing.
func withProof(t *testing.T, req *http.Request, userID, secret string) *http.Request {
	t.Helper()
	if secret == "" {
		return req
	}
	raw, err := json.Marshal(SecondFactorRequest{Method: twoFactorMethodTOTP, Code: freshTOTP(t, userID, secret)})
	if err != nil {
		t.Fatal(err)
	}
	return testutil.WithHeaders(req, SecondFactorHeader, string(raw))
}

// verify gives the person a grant for the machine without releasing anything.
func (m protectedMachine) verify(t *testing.T, userID, secret string) {
	t.Helper()
	req := withProof(t, inSession(newRequestAs(userID, http.MethodPost, "/", nil), userID), userID, secret)
	testutil.Call(t, func(w http.ResponseWriter, r *http.Request) {
		if testHandler.requireMachineGrant(w, r, parseUUID(m.runtimeID)) {
			w.WriteHeader(http.StatusNoContent)
		}
	}, req).Want(http.StatusNoContent)
}

// mentionRun posts a comment that asks the agent for a run and returns the run.
func mentionRun(t *testing.T, req func(*http.Request) *http.Request, userID, issueID, agentID string, parentID ...string) string {
	t.Helper()
	body := map[string]any{"content": "[@Agent](mention://agent/" + agentID + ") please look " + uuid.NewString()}
	if len(parentID) > 0 {
		body["parent_id"] = parentID[0]
	}
	r := newRequestAs(userID, http.MethodPost, "/api/issues/"+issueID+"/comments", body)
	if req != nil {
		r = req(r)
	}
	var comment struct {
		ID string `json:"id"`
	}
	testutil.Call(t, testHandler.CreateComment, withURLParam(r, "id", issueID)).Want(http.StatusCreated).JSON(&comment)
	var taskID string
	dbfx.QueryRow(t, `SELECT id FROM agent_task_queue WHERE agent_id = $1 AND (trigger_comment_id = $2 OR $2 = ANY(coalesced_comment_ids))`,
		agentID, comment.ID).Scan(&taskID)
	return taskID
}

func session(userID string) func(*http.Request) *http.Request {
	return func(r *http.Request) *http.Request { return inSession(r, userID) }
}

func getTask(t *testing.T, taskID string) db.AgentTaskQueue {
	t.Helper()
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func wantHeld(t *testing.T, taskID string, held bool) {
	t.Helper()
	task := getTask(t, taskID)
	if got := service.TaskHeldForVerification(task); got != held {
		t.Fatalf("task held = %v (status %s, context %s), want %v", got, task.Status, task.Context, held)
	}
	if !held && task.Status != "queued" {
		t.Fatalf("task status = %s, want queued", task.Status)
	}
}

// claim asks for work the way the machine's daemon does and returns the run it
// was given, if any.
func (m protectedMachine) claim(t *testing.T) string {
	t.Helper()
	refreshClaimFixtureHeartbeat(t, m.runtimeID)
	req := withURLParam(newRequestAs(m.owner, http.MethodPost, "/", nil), "runtimeId", m.runtimeID)
	var resp struct {
		Task *struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK).JSON(&resp)
	if resp.Task == nil {
		return ""
	}
	return resp.Task.ID
}

func release(t *testing.T, userID, secret string, taskIDs ...string) *testutil.Response {
	t.Helper()
	req := newRequestAs(userID, http.MethodPost, "/api/run-verification/release", map[string]any{"task_ids": taskIDs})
	return testutil.Call(t, testHandler.ReleaseHeldRuns, withProof(t, inSession(req, userID), userID, secret))
}

func heldRuns(t *testing.T, userID string) []string {
	t.Helper()
	var resp RunVerificationResponse
	testutil.Call(t, testHandler.GetRunVerification, inSession(newRequestAs(userID, http.MethodGet, "/", nil), userID)).
		Want(http.StatusOK).JSON(&resp)
	ids := []string{}
	for _, run := range resp.HeldRuns {
		ids = append(ids, run.TaskID)
	}
	return ids
}

func wantCode(t *testing.T, resp *testutil.Response, status int, code string) {
	t.Helper()
	if got := resp.Want(status).Map()["code"]; got != code {
		t.Fatalf("code = %v, want %s", got, code)
	}
}

func TestRunWaitsUntilItsPersonVerifies(t *testing.T) {
	m := newProtectedMachine(t)
	issue := dbfx.Issue(t, "held run")

	taskID := mentionRun(t, session(m.owner), m.owner, issue, m.agentID)
	wantHeld(t, taskID, true)
	if got := m.claim(t); got != "" {
		t.Fatalf("daemon was given %s before anyone verified", got)
	}
	wantNotices := func(want int) {
		t.Helper()
		if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE recipient_id = $1 AND type = 'run_verification_required' AND NOT archived`, m.owner); n != want {
			t.Fatalf("notices = %d, want %d", n, want)
		}
	}
	wantNotices(1)
	if got := heldRuns(t, m.owner); !slices.Equal(got, []string{taskID}) {
		t.Fatalf("held runs = %v, want [%s]", got, taskID)
	}

	// Somebody else, verified for the same machine, cannot release it.
	other, otherSecret := newVerifiableMember(t, m.outbox)
	if got := heldRuns(t, other); len(got) != 0 {
		t.Fatalf("another member sees held runs %v", got)
	}
	var resp ReleaseHeldRunsResponse
	release(t, other, otherSecret, taskID).Want(http.StatusOK).JSON(&resp)
	if len(resp.ReleasedTaskIDs) != 0 {
		t.Fatalf("another member released %v", resp.ReleasedTaskIDs)
	}
	wantHeld(t, taskID, true)

	wantCode(t, release(t, m.owner, "", taskID), http.StatusForbidden, secondFactorRequiredCode)
	wantHeld(t, taskID, true)

	release(t, m.owner, m.secret, taskID).Want(http.StatusOK).JSON(&resp)
	if !slices.Equal(resp.ReleasedTaskIDs, []string{taskID}) {
		t.Fatalf("released = %v, want [%s]", resp.ReleasedTaskIDs, taskID)
	}
	wantHeld(t, taskID, false)
	wantNotices(0)
	if got := m.claim(t); got != taskID {
		t.Fatalf("daemon was given %q, want the released run %s", got, taskID)
	}
}

// Every issue with a held run gets its own inbox row, which leaves the inbox
// when nothing on that issue waits anymore.
func TestEachIssueWithAHeldRunIsAnnounced(t *testing.T) {
	m := newProtectedMachine(t)
	second := m.addAgent(t, m.runtimeID)
	one, two := dbfx.Issue(t, "first held issue"), dbfx.Issue(t, "second held issue")
	wantNotices := func(issueID string, want int) {
		t.Helper()
		if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE recipient_id = $1 AND issue_id = $2 AND type = 'run_verification_required' AND NOT archived`, m.owner, issueID); n != want {
			t.Fatalf("notices on issue %s = %d, want %d", issueID, n, want)
		}
	}

	onOne := mentionRun(t, session(m.owner), m.owner, one, m.agentID)
	// Starting another agent clears what else the inbox had on the issue.
	alsoOnOne := mentionRun(t, session(m.owner), m.owner, one, second)
	onTwo := mentionRun(t, session(m.owner), m.owner, two, m.agentID)
	wantNotices(one, 1)
	wantNotices(two, 1)

	// Put away by hand, it returns with the next held run.
	dbfx.Exec(t, `UPDATE inbox_item SET archived = true WHERE recipient_id = $1 AND issue_id = $2`, m.owner, two)
	alsoOnTwo := mentionRun(t, session(m.owner), m.owner, two, second)
	wantNotices(two, 1)

	release(t, m.owner, m.secret, onTwo, alsoOnTwo).Want(http.StatusOK)
	wantNotices(two, 0)
	wantNotices(one, 1)
	// The verification above still counts, so these take no code.
	release(t, m.owner, "", onOne).Want(http.StatusOK)
	wantNotices(one, 1)
	release(t, m.owner, "", alsoOnOne).Want(http.StatusOK)
	wantNotices(one, 0)
}

// Within the window, what the person does starts right away only in their own
// signed-in session.
func TestOnlyThePersonsOwnSessionIsCovered(t *testing.T) {
	m := newProtectedMachine(t)
	m.verify(t, m.owner, m.secret)
	credential := func(p middleware.Principal) func(*http.Request) *http.Request {
		p.UserID = m.owner
		return func(r *http.Request) *http.Request {
			return r.WithContext(middleware.WithPrincipal(r.Context(), p))
		}
	}
	for name, tc := range map[string]struct {
		as   func(*http.Request) *http.Request
		held bool
	}{
		"signed in":             {session(m.owner), false},
		"desktop session":       {credential(middleware.Principal{CredentialType: middleware.CredentialSessionBearer, Client: auth.SessionClientHandoff}), false},
		"personal access token": {credential(middleware.Principal{CredentialType: middleware.CredentialPAT}), true},
		"CLI remote login":      {credential(middleware.Principal{CredentialType: middleware.CredentialSessionBearer, Client: auth.SessionClientCLICode}), true},
		"no credential":         {nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			wantHeld(t, mentionRun(t, tc.as, m.owner, dbfx.Issue(t, name), m.agentID), tc.held)
		})
	}
	t.Run("another member", func(t *testing.T) {
		other, _ := newVerifiableMember(t, m.outbox)
		wantHeld(t, mentionRun(t, session(other), other, dbfx.Issue(t, "other"), m.agentID), true)
	})
	t.Run("after the window", func(t *testing.T) {
		dbfx.Exec(t, `UPDATE two_factor_grant SET expires_at = now() - interval '1 second' WHERE user_id = $1`, m.owner)
		wantHeld(t, mentionRun(t, session(m.owner), m.owner, dbfx.Issue(t, "late"), m.agentID), true)
	})
}

// Within the window, work an agent hands to an agent on the machine starts
// right away when the person asked for it. Every run that hands on here was
// started the way it is in the product: several kinds that start by themselves
// are stored as 'direct_human' too.
func TestWorkHandedOnWithinTheWindow(t *testing.T) {
	m := newProtectedMachine(t)
	m.verify(t, m.owner, m.secret)
	other, _ := newVerifiableMember(t, m.outbox)
	// The agents that hand work on are on a machine that asks for nothing.
	open := dbfx.Runtime(t, "unprotected "+uuid.NewString()[:8], testutil.Cols{"owner_id": m.owner, "runtime_mode": "local", "visibility": "public"})
	lead, relay := m.addAgent(t, open), m.addAgent(t, open)
	token := func(r *http.Request) *http.Request {
		return r.WithContext(middleware.WithPrincipal(r.Context(), middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: m.owner}))
	}

	running := func(t *testing.T, taskID string) string {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, taskID)
		return taskID
	}
	as := func(t *testing.T, sourceRun string) func(*http.Request) *http.Request {
		agentID := dbText(t, `SELECT agent_id FROM agent_task_queue WHERE id = $1`, sourceRun)
		return func(r *http.Request) *http.Request { return asRun(r, agentID, sourceRun) }
	}
	comment := func(t *testing.T, sourceRun, agentID string) string {
		t.Helper()
		return mentionRun(t, as(t, sourceRun), m.owner, dbfx.Issue(t, "handed on"), agentID)
	}
	assign := func(t *testing.T, sourceRun, agentID string) (taskID string) {
		t.Helper()
		// The person filed the issue, so the run's own attribution names them
		// and not the run it came from.
		issue := dbfx.Issue(t, "assigned", testutil.Cols{"creator_id": m.owner})
		testutil.Call(t, testHandler.UpdateIssue, withURLParam(as(t, sourceRun)(newRequestAs(m.owner, http.MethodPut, "/api/issues/"+issue,
			map[string]any{"assignee_type": "agent", "assignee_id": agentID})), "id", issue)).Want(http.StatusOK)
		dbfx.QueryRow(t, `SELECT id FROM agent_task_queue WHERE agent_id = $1 AND issue_id = $2`, agentID, issue).Scan(&taskID)
		return taskID
	}
	started := func(t *testing.T, by func(*http.Request) *http.Request, userID string) string {
		t.Helper()
		return running(t, mentionRun(t, by, userID, dbfx.Issue(t, "source"), lead))
	}
	// automated is a turn an autopilot or a project check-in puts into a chat.
	automated := func(t *testing.T) string {
		t.Helper()
		var task db.AgentTaskQueue
		chat := dbfx.ChatSession(t, lead, testutil.Cols{"creator_id": m.owner})
		tx, err := testPool.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(t.Context())
		task, err = testHandler.TaskService.EnqueueAutomatedChatTurnTx(t.Context(), testHandler.Queries.WithTx(tx), service.AutomatedChatTurnParams{
			ChatSessionID: parseUUID(chat), RequesterID: parseUUID(m.owner), Content: "time to check",
		})
		if err == nil {
			err = tx.Commit(t.Context())
		}
		if err != nil {
			t.Fatal(err)
		}
		testHandler.TaskService.FinalizeAutomatedChatTurnEnqueue(t.Context(), task)
		return uuidToString(task.ID)
	}
	// woken is the run the platform starts for lead when the sub-issues of an
	// issue the person filed, or their agent did, are done.
	woken := func(t *testing.T, filed testutil.Cols) (taskID string) {
		t.Helper()
		parent := dbfx.Issue(t, "parent", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": lead}, filed)
		updateChildStatus(t, dbfx.Issue(t, "child", testutil.Cols{"parent_issue_id": parent, "status": "in_progress"}), "done")
		dbfx.QueryRow(t, `SELECT id FROM agent_task_queue WHERE issue_id = $1 AND context->>'wakeup_system' = 'child_done'`, parent).Scan(&taskID)
		return running(t, taskID)
	}
	// again is a run that carries a copy of another run's context.
	again := func(t *testing.T, taskID, link string) string {
		t.Helper()
		return dbfx.Task(t, lead, testutil.Cols{
			"runtime_id": open, "issue_id": dbfx.Issue(t, "again"), "status": "running", "started_at": testutil.Raw("now()"),
			"originator_user_id": m.owner, "accountable_user_id": m.owner, "originator_source": "direct_human",
			"context": getTask(t, taskID).Context, link: taskID,
		})
	}

	for name, tc := range map[string]struct {
		source func(t *testing.T) string
		// label is how the run that hands on is stored.
		label string
		held  bool
	}{
		"a run the person started": {func(t *testing.T) string { return started(t, session(m.owner), m.owner) }, "direct_human", false},
		"two handoffs later": {func(t *testing.T) string {
			first := running(t, comment(t, started(t, session(m.owner), m.owner), relay))
			return running(t, assign(t, first, lead))
		}, "direct_human", false},
		"its automatic retry": {func(t *testing.T) string {
			return again(t, started(t, session(m.owner), m.owner), "retry_of_task_id")
		}, "direct_human", false},
		"a rerun nobody signed in for": {func(t *testing.T) string {
			return again(t, started(t, session(m.owner), m.owner), "rerun_of_task_id")
		}, "direct_human", true},
		"a run the person's token started": {func(t *testing.T) string { return started(t, token, m.owner) }, "direct_human", true},
		"two handoffs after a token": {func(t *testing.T) string {
			first := running(t, comment(t, started(t, token, m.owner), relay))
			return running(t, assign(t, first, lead))
		}, "direct_human", true},
		"an automated chat turn": {func(t *testing.T) string { return running(t, automated(t)) }, "direct_human", true},
		"a wakeup on the person's issue": {func(t *testing.T) string {
			return woken(t, testutil.Cols{"creator_id": m.owner})
		}, "direct_human", true},
		"a wakeup on an issue their agent filed": {func(t *testing.T) string {
			return woken(t, testutil.Cols{"creator_type": "agent", "creator_id": lead,
				"origin_type": "agent_create", "origin_id": started(t, session(m.owner), m.owner)})
		}, "delegation", true},
		"a schedule": {func(t *testing.T) string {
			return dbfx.Task(t, lead, testutil.Cols{
				"runtime_id": open, "issue_id": dbfx.Issue(t, "scheduled"), "status": "running", "started_at": testutil.Raw("now()"),
				"originator_user_id": m.owner, "accountable_user_id": m.owner, "originator_source": "trigger_owner",
			})
		}, "trigger_owner", true},
		"a run another member started": {func(t *testing.T) string { return started(t, session(other), other) }, "direct_human", true},
	} {
		t.Run(name, func(t *testing.T) {
			from := tc.source(t)
			if got := dbText(t, `SELECT originator_source FROM agent_task_queue WHERE id = $1`, from); got != tc.label {
				t.Fatalf("the run that hands on is stored as %q, want %q", got, tc.label)
			}
			wantHeld(t, comment(t, from, m.agentID), tc.held)
			wantHeld(t, assign(t, from, m.agentID), tc.held)
		})
	}
	t.Run("a scheduled run the person released", func(t *testing.T) {
		scheduled := dbfx.Task(t, m.agentID, testutil.Cols{
			"runtime_id": m.runtimeID, "issue_id": dbfx.Issue(t, "scheduled"),
			"originator_user_id": m.owner, "accountable_user_id": m.owner, "originator_source": "trigger_owner",
		})
		testHandler.TaskService.NotifyTaskEnqueued(t.Context(), getTask(t, scheduled))
		wantHeld(t, scheduled, true)
		release(t, m.owner, "", scheduled).Want(http.StatusOK)
		wantHeld(t, comment(t, running(t, scheduled), m.addAgent(t, m.runtimeID)), false)
	})
	t.Run("after the window", func(t *testing.T) {
		from := started(t, session(m.owner), m.owner)
		dbfx.Exec(t, `UPDATE two_factor_grant SET expires_at = now() - interval '1 second' WHERE user_id = $1`, m.owner)
		wantHeld(t, comment(t, from, m.agentID), true)
		wantHeld(t, assign(t, from, m.agentID), true)
	})
}

// One verification carries a piece of work across the agents on the machine:
// the person starts the first, it hands on, and the daemon gets both.
func TestOneVerificationCoversTheHandoffThatFollows(t *testing.T) {
	m := newProtectedMachine(t)
	second := m.addAgent(t, m.runtimeID)
	issue := dbfx.Issue(t, "handoff")

	first := mentionRun(t, session(m.owner), m.owner, issue, m.agentID)
	wantHeld(t, first, true)
	release(t, m.owner, m.secret, first).Want(http.StatusOK)
	if got := m.claim(t); got != first {
		t.Fatalf("daemon was given %q, want %s", got, first)
	}

	as := func(r *http.Request) *http.Request { return asRun(r, m.agentID, first) }
	thread := uuidToString(getTask(t, first).TriggerCommentID)
	next := mentionRun(t, as, m.owner, issue, second, thread)
	wantHeld(t, next, false)
	if joined := mentionRun(t, as, m.owner, issue, second, thread); joined != next {
		t.Fatalf("a second handoff started run %s, want it in %s", joined, next)
	}
	if got := heldRuns(t, m.owner); len(got) != 0 {
		t.Fatalf("held runs = %v, want none", got)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE recipient_id = $1 AND type = 'run_verification_required' AND NOT archived`, m.owner); n != 0 {
		t.Fatalf("notices = %d, want none", n)
	}
	if got := m.claim(t); got != next {
		t.Fatalf("daemon was given %q, want %s", got, next)
	}
}

// The claim gate decides whatever the enqueue path did or missed.
func TestClaimGateChecksEveryRun(t *testing.T) {
	m := newProtectedMachine(t)
	owner := testutil.Cols{"runtime_id": m.runtimeID, "originator_user_id": m.owner, "accountable_user_id": m.owner, "originator_source": "direct_human"}
	grant := func(t *testing.T) string {
		dbfx.Exec(t, `DELETE FROM two_factor_grant WHERE user_id = $1`, m.owner)
		m.verify(t, m.owner, m.secret)
		var id string
		dbfx.QueryRow(t, `SELECT id FROM two_factor_grant WHERE user_id = $1`, m.owner).Scan(&id)
		return id
	}
	// released queues a run that carries the release a person's verification
	// left on it.
	released := func(t *testing.T, over testutil.Cols) (taskID, grantID string) {
		grantID = grant(t)
		cols := testutil.Cols{"issue_id": dbfx.Issue(t, "claim gate")}
		for k, v := range owner {
			cols[k] = v
		}
		for k, v := range over {
			cols[k] = v
		}
		taskID = dbfx.Task(t, m.agentID, cols)
		tasks, err := testHandler.TaskService.ReleaseRuns(t.Context(), parseUUID(grantID), []pgtype.UUID{parseUUID(taskID)})
		if err != nil || len(tasks) != 1 {
			t.Fatalf("release = %d tasks, %v", len(tasks), err)
		}
		return taskID, grantID
	}
	wantClaimed := func(t *testing.T, taskID string) {
		t.Helper()
		if got := m.claim(t); got != taskID {
			t.Fatalf("daemon was given %q, want %s", got, taskID)
		}
	}
	wantRefused := func(t *testing.T, taskID string) {
		t.Helper()
		if got := m.claim(t); got != "" {
			t.Fatalf("daemon was given %s", got)
		}
		wantHeld(t, taskID, true)
	}

	t.Run("not released", func(t *testing.T) {
		wantRefused(t, dbfx.Task(t, m.agentID, owner, testutil.Cols{"issue_id": dbfx.Issue(t, "direct insert")}))
	})
	t.Run("nobody behind it", func(t *testing.T) {
		taskID := dbfx.Task(t, m.agentID, testutil.Cols{"runtime_id": m.runtimeID, "issue_id": dbfx.Issue(t, "unattributed")})
		if got := m.claim(t); got != "" {
			t.Fatalf("daemon was given %s", got)
		}
		if task := getTask(t, taskID); task.Status != "failed" || task.FailureReason.String != "verification_unattributed" {
			t.Fatalf("run = %s / %s, want failed / verification_unattributed", task.Status, task.FailureReason.String)
		}
	})
	t.Run("released, grant expired since", func(t *testing.T) {
		taskID, grantID := released(t, nil)
		dbfx.Exec(t, `UPDATE two_factor_grant SET expires_at = now() WHERE id = $1`, grantID)
		wantClaimed(t, taskID)
	})
	t.Run("released, grant ended by the person", func(t *testing.T) {
		taskID, _ := released(t, nil)
		testutil.Call(t, testHandler.EndRunVerification,
			withURLParam(inSession(newRequestAs(m.owner, http.MethodDelete, "/", nil), m.owner), "runtimeId", m.runtimeID)).Want(http.StatusNoContent)
		wantRefused(t, taskID)
	})
	t.Run("released, two-step verification reset since", func(t *testing.T) {
		taskID, _ := released(t, nil)
		var period string
		dbfx.QueryRow(t, `SELECT period_id FROM user_two_factor WHERE user_id = $1`, m.owner).Scan(&period)
		dbfx.Exec(t, `UPDATE user_two_factor SET period_id = gen_random_uuid() WHERE user_id = $1`, m.owner)
		wantRefused(t, taskID)
		dbfx.Exec(t, `UPDATE user_two_factor SET period_id = $2 WHERE user_id = $1`, m.owner, period)
	})
	t.Run("released a day ago", func(t *testing.T) {
		taskID, _ := released(t, nil)
		dbfx.Exec(t, `UPDATE agent_task_queue SET context = jsonb_set(context, '{two_factor_release,at}', to_jsonb(now() - interval '25 hours')) WHERE id = $1`, taskID)
		wantRefused(t, taskID)
	})
	t.Run("a copied release", func(t *testing.T) {
		parent, grantID := released(t, nil)
		wantClaimed(t, parent)
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'failed', completed_at = now() WHERE id = $1`, parent)
		copied := testutil.Cols{"issue_id": dbfx.Issue(t, "copy"), "context": getTask(t, parent).Context}
		wantRefused(t, dbfx.Task(t, m.agentID, owner, copied))
		// An automatic retry is the same piece of work: it keeps the release
		// while the grant is valid, and only then.
		retry := testutil.Cols{"issue_id": dbfx.Issue(t, "retry"), "context": getTask(t, parent).Context, "retry_of_task_id": parent}
		wantClaimed(t, dbfx.Task(t, m.agentID, owner, retry))
		dbfx.Exec(t, `UPDATE two_factor_grant SET expires_at = now() - interval '1 minute' WHERE id = $1`, grantID)
		retry["issue_id"] = dbfx.Issue(t, "late retry")
		wantRefused(t, dbfx.Task(t, m.agentID, owner, retry))
	})
	t.Run("a retry after the window was shortened", func(t *testing.T) {
		// Verified an hour ago for eight hours, on a machine that asks every
		// 30 minutes now.
		parent, grantID := released(t, nil)
		dbfx.Exec(t, `UPDATE two_factor_grant SET created_at = now() - interval '1 hour', expires_at = now() + interval '7 hours' WHERE id = $1`, grantID)
		wantClaimed(t, parent)
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'failed', completed_at = now() WHERE id = $1`, parent)
		wantRefused(t, dbfx.Task(t, m.agentID, owner, testutil.Cols{
			"issue_id": dbfx.Issue(t, "shortened"), "context": getTask(t, parent).Context, "retry_of_task_id": parent,
		}))
	})
	t.Run("feature off", func(t *testing.T) {
		withFeatureFlag(t, testHandler, featureflags.TwoFactorRuns, false)
		wantClaimed(t, dbfx.Task(t, m.agentID, owner, testutil.Cols{"issue_id": dbfx.Issue(t, "feature off")}))
	})
}

// A chat app message with a file waits for the file first and is held after
// that. The sender is told when they send it, not when the file is there.
func TestARunWaitingForMediaAwaitsVerification(t *testing.T) {
	m := newProtectedMachine(t)
	awaits := func(t *testing.T, over testutil.Cols) bool {
		t.Helper()
		taskID := dbfx.Task(t, m.agentID, testutil.Cols{
			"runtime_id": m.runtimeID, "originator_user_id": m.owner, "accountable_user_id": m.owner, "originator_source": "direct_human",
			"chat_session_id": dbfx.ChatSession(t, m.agentID, testutil.Cols{"creator_id": m.owner}),
			"status":          "deferred", "fire_at": testutil.Raw("now() + interval '1 minute'"),
		}, over)
		awaits, err := testHandler.TaskService.TaskAwaitsVerification(t.Context(), parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		return awaits
	}
	if !awaits(t, nil) {
		t.Fatal("a run waiting for media on a protected machine does not await verification")
	}
	elsewhere := dbfx.Runtime(t, "unprotected "+uuid.NewString()[:8], testutil.Cols{"owner_id": m.owner, "runtime_mode": "local"})
	if awaits(t, testutil.Cols{"runtime_id": elsewhere}) {
		t.Fatal("a run on another machine awaits verification")
	}
}

// A daemon registers in every workspace its owner belongs to, so protection
// has to follow the machine into a new one.
func TestProtectionFollowsTheMachineIntoAnotherWorkspace(t *testing.T) {
	m := newProtectedMachine(t)
	workspaceID := dbfx.Workspace(t, "Another", "another-"+uuid.NewString()[:8])
	dbfx.Member(t, workspaceID, m.owner, "owner")
	other := m
	other.runtimeID = m.addRuntime(t, workspaceID)
	agentID := dbfx.Agent(t, "other agent", other.runtimeID, testutil.Cols{"workspace_id": workspaceID, "owner_id": m.owner})
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": other.runtimeID, "originator_user_id": m.owner, "accountable_user_id": m.owner, "originator_source": "direct_human",
		"issue_id": dbfx.Issue(t, "elsewhere", testutil.Cols{"workspace_id": workspaceID}),
	})
	if got := other.claim(t); got != "" {
		t.Fatalf("daemon was given %s in the other workspace", got)
	}
	wantHeld(t, taskID, true)

	// Another account's machine that reports the same id is not this machine.
	stranger, _ := newTwoFactorUser(t)
	dbfx.Member(t, testWorkspaceID, stranger, "member")
	theirs := protectedMachine{owner: stranger, daemonID: m.daemonID}
	theirs.runtimeID = theirs.addRuntime(t, testWorkspaceID)
	theirs.agentID = theirs.addAgent(t, theirs.runtimeID)
	wantHeld(t, mentionRun(t, session(stranger), stranger, dbfx.Issue(t, "same id"), theirs.agentID), false)
}

func TestRunVerificationSettingBelongsToTheMachinesOwner(t *testing.T) {
	m := newProtectedMachine(t)
	hour := map[string]any{"window_seconds": 3600}
	window := func() (seconds int) {
		dbfx.QueryRow(t, `SELECT COALESCE((SELECT window_seconds FROM two_factor_policy WHERE owner_id = $1), 0)`, m.owner).Scan(&seconds)
		return seconds
	}

	// The workspace's owner manages the runtime, but not this.
	testutil.Call(t, testHandler.SetRunVerification, m.settingRequest(t, hour, testUserID, "")).Want(http.StatusForbidden)
	wantCode(t, testutil.Call(t, testHandler.SetRunVerification, m.settingRequest(t, hour, m.owner, "")), http.StatusForbidden, secondFactorRequiredCode)
	token := withURLParam(withProof(t, newRequestAs(m.owner, http.MethodPut, "/", hour), m.owner, m.secret), "runtimeId", m.runtimeID)
	wantCode(t, testutil.Call(t, testHandler.SetRunVerification, token), http.StatusForbidden, sessionRequiredCode)
	recovery := testutil.WithHeaders(m.settingRequest(t, hour, m.owner, ""), SecondFactorHeader, `{"method":"recovery_code","code":"aaaa-bbbb"}`)
	testutil.Call(t, testHandler.SetRunVerification, recovery).Want(http.StatusBadRequest)
	for _, seconds := range []int{299, 86401} {
		testutil.Call(t, testHandler.SetRunVerification, m.settingRequest(t, map[string]any{"window_seconds": seconds}, m.owner, "")).
			Want(http.StatusBadRequest)
	}
	if got := window(); got != 1800 {
		t.Fatalf("window = %d after refused changes, want 1800", got)
	}

	// A shorter window also shortens a verification that is already running.
	m.verify(t, m.owner, m.secret)
	dbfx.Exec(t, `UPDATE two_factor_grant SET created_at = now() - interval '10 minutes' WHERE user_id = $1`, m.owner)
	m.protect(t, 300)
	taskID := mentionRun(t, session(m.owner), m.owner, dbfx.Issue(t, "shorter"), m.agentID)
	wantHeld(t, taskID, true)

	testutil.Call(t, testHandler.SetRunVerification, m.settingRequest(t, map[string]any{"window_seconds": nil}, m.owner, m.secret)).
		Want(http.StatusNoContent)
	if got := window(); got != 0 {
		t.Fatalf("window = %d after turning it off", got)
	}
	// What was waiting has nothing left to wait for.
	wantHeld(t, taskID, false)
	if n := dbfx.Count(t, `SELECT count(*) FROM two_factor_policy_change WHERE owner_id = $1 AND changed_by = $1`, m.owner); n != 3 {
		t.Fatalf("history rows = %d, want 3", n)
	}
	if got := m.outbox.last(t); got.To != dbText(t, `SELECT email FROM "user" WHERE id = $1`, m.owner) {
		t.Fatalf("the owner was not told by email: %+v", got)
	}
}

// Turning the setting off and on again starts over: no verification given
// before counts, whoever gave it.
func TestTurningItOffEndsEveryVerification(t *testing.T) {
	m := newProtectedMachine(t)
	other := protectedMachine{owner: m.owner, secret: m.secret, outbox: m.outbox, daemonID: "daemon-" + uuid.NewString()}
	other.runtimeID = other.addRuntime(t, testWorkspaceID)
	other.agentID = other.addAgent(t, other.runtimeID)
	other.protect(t, 1800)
	other.verify(t, m.owner, m.secret)

	m.verify(t, m.owner, m.secret)
	member, memberSecret := newVerifiableMember(t, m.outbox)
	m.verify(t, member, memberSecret)
	// Let through, but its daemon has not picked it up when the window ends.
	queued := mentionRun(t, session(member), member, dbfx.Issue(t, "queued"), m.agentID)
	wantHeld(t, queued, false)
	dbfx.Exec(t, `UPDATE two_factor_grant SET expires_at = now() WHERE user_id = $1`, member)

	testutil.Call(t, testHandler.SetRunVerification, m.settingRequest(t, map[string]any{"window_seconds": nil}, m.owner, m.secret)).
		Want(http.StatusNoContent)
	m.protect(t, 1800)

	var state RunVerificationResponse
	testutil.Call(t, testHandler.GetRunVerification, inSession(newRequestAs(m.owner, http.MethodGet, "/", nil), m.owner)).
		Want(http.StatusOK).JSON(&state)
	for _, machine := range state.Machines {
		if verified := machine.VerifiedUntil != nil; verified != (machine.RuntimeID == other.runtimeID) {
			t.Errorf("runtime %s verified = %v; only the owner's other machine %s should be", machine.RuntimeID, verified, other.runtimeID)
		}
	}
	if got := m.claim(t); got != "" {
		t.Errorf("daemon was given %s, released before the setting was turned off", got)
	}
	wantHeld(t, mentionRun(t, session(m.owner), m.owner, dbfx.Issue(t, "other machine"), other.agentID), false)
	taskID := mentionRun(t, session(m.owner), m.owner, dbfx.Issue(t, "on again"), m.agentID)
	wantHeld(t, taskID, true)
	release(t, m.owner, m.secret, taskID).Want(http.StatusOK)
	wantHeld(t, taskID, false)
}

func TestSettingNeedsTwoStepVerificationOnTheAccount(t *testing.T) {
	m := newProtectedMachine(t)
	owner, _ := newTwoFactorUser(t)
	dbfx.Member(t, testWorkspaceID, owner, "member")
	theirs := protectedMachine{owner: owner, daemonID: "daemon-" + uuid.NewString()}
	theirs.runtimeID = theirs.addRuntime(t, testWorkspaceID)
	protect := func(secret string) *testutil.Response {
		return testutil.Call(t, testHandler.SetRunVerification, theirs.settingRequest(t, map[string]any{"window_seconds": 1800}, owner, secret))
	}
	wantCode(t, protect(""), http.StatusForbidden, secondFactorRequiredCode)
	wantCode(t, protect(m.secret), http.StatusConflict, twoFactorNotEnabledCode)

	// Such a member cannot start anything on somebody else's machine either.
	taskID := mentionRun(t, session(owner), owner, dbfx.Issue(t, "no 2fa"), m.agentID)
	wantHeld(t, taskID, true)
	wantCode(t, release(t, owner, m.secret, taskID), http.StatusConflict, twoFactorNotEnabledCode)
}

func dbText(t *testing.T, sql string, args ...any) (s string) {
	t.Helper()
	dbfx.QueryRow(t, sql, args...).Scan(&s)
	return s
}

// A follow-up joins the run its author already waits on. It never joins a run
// that was released before it was written, unless its author could have started
// that run now.
func TestFollowUpCommentsAndHeldRuns(t *testing.T) {
	m := newProtectedMachine(t)
	issue := dbfx.Issue(t, "follow-ups")
	thread := dbfx.Comment(t, issue, "a thread")
	first := mentionRun(t, session(m.owner), m.owner, issue, m.agentID, thread)
	if second := mentionRun(t, session(m.owner), m.owner, issue, m.agentID, thread); second != first {
		t.Fatalf("a second comment started run %s next to held run %s", second, first)
	}
	wantHeld(t, first, true)

	release(t, m.owner, m.secret, first).Want(http.StatusOK)
	if joined := mentionRun(t, session(m.owner), m.owner, issue, m.agentID, thread); joined != first {
		t.Fatalf("a verified follow-up started run %s, want it in %s", joined, first)
	}
	wantHeld(t, first, false)
	contents := getTask(t, first)
	if n := len(contents.CoalescedCommentIds); n != 2 {
		t.Fatalf("coalesced comments = %d, want 2", n)
	}

	// The same person's token is not the person.
	comment := newRequestAs(m.owner, http.MethodPost, "/", map[string]any{
		"parent_id": thread, "content": "[@Agent](mention://agent/" + m.agentID + ") from a script",
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(comment, "id", issue)).Want(http.StatusCreated)
	if after := getTask(t, first); after.TriggerCommentID != contents.TriggerCommentID || len(after.CoalescedCommentIds) != len(contents.CoalescedCommentIds) {
		t.Fatalf("an unverified comment joined a released run")
	}
}

// A comment is delivered again until a run took it, so a run that ended without
// taking it needs to count, or the comment would start it over and over.
func TestExpiredRunSettlesItsComment(t *testing.T) {
	m := newProtectedMachine(t)
	issue := dbfx.Issue(t, "expired comment", testutil.Cols{"status": "in_progress"})
	taskID := mentionRun(t, session(m.owner), m.owner, issue, m.agentID)
	dbfx.Cleanup(t, `DELETE FROM comment_delivery_obligation WHERE issue_id = $1`, issue)
	dbfx.Exec(t, `UPDATE agent_task_queue SET context = jsonb_set(context, '{two_factor_hold}', to_jsonb(now() - interval '25 hours')) WHERE id = $1`, taskID)
	if _, err := testHandler.TaskService.ExpireHeldRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := getTask(t, taskID).Status; status != "cancelled" {
		t.Fatalf("run = %s, want cancelled", status)
	}
	dbfx.Exec(t, `UPDATE comment_delivery_obligation SET next_attempt_at = '-infinity' WHERE issue_id = $1`, issue)
	if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue); n != 1 {
		t.Fatalf("runs = %d, want 1: the expired comment started another", n)
	}
}

// An autopilot that nobody verifies keeps only its newest run waiting.
func TestNewerAutopilotRunReplacesAHeldOne(t *testing.T) {
	m := newProtectedMachine(t)
	autopilotID := m.addAutopilot(t)
	fire := func() (taskID, runID string) {
		issue := dbfx.Issue(t, "scheduled")
		runID = dbfx.Insert(t, "autopilot_run", testutil.Cols{
			"autopilot_id": autopilotID, "source": "schedule", "status": "issue_created", "issue_id": issue,
		})
		taskID = dbfx.Task(t, m.agentID, testutil.Cols{
			"runtime_id": m.runtimeID, "originator_user_id": m.owner, "accountable_user_id": m.owner, "originator_source": "rule_owner", "issue_id": issue,
		})
		testHandler.TaskService.NotifyTaskEnqueued(t.Context(), getTask(t, taskID))
		return taskID, runID
	}
	first, firstRun := fire()
	wantHeld(t, first, true)
	second, _ := fire()
	wantHeld(t, second, true)
	if status := getTask(t, first).Status; status != "cancelled" {
		t.Fatalf("older run = %s, want cancelled", status)
	}
	if got := dbText(t, `SELECT status FROM autopilot_run WHERE id = $1`, firstRun); got != "skipped" {
		t.Fatalf("older autopilot run = %s, want skipped", got)
	}
}

func (m protectedMachine) addAutopilot(t *testing.T) string {
	t.Helper()
	return dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": testWorkspaceID, "title": "nightly", "assignee_id": m.agentID, "assignee_type": "agent",
		"status": "active", "execution_mode": "create_issue", "created_by_type": "member", "created_by_id": m.owner,
	})
}

func TestEnvironmentCommandsOnAProtectedMachine(t *testing.T) {
	m := newProtectedMachine(t)
	f := newEnvironmentControlFixture(t)
	f.report(t, true, webEnvironment("running"))
	envID := f.env(t, "web").ID
	dbfx.Exec(t, `UPDATE agent_runtime SET owner_id = $2, daemon_id = $3 WHERE id = $1`, f.runtimeID, m.owner, m.daemonID)
	command := func(action, secret string) *testutil.Response {
		req := inSession(newRequestAs(m.owner, http.MethodPost, "/", nil), m.owner)
		return f.command(t, withProof(t, req, m.owner, secret), action, envID)
	}
	command("logs", "").Want(http.StatusAccepted)
	wantCode(t, command("stop", ""), http.StatusForbidden, secondFactorRequiredCode)
	command("stop", m.secret).Want(http.StatusAccepted)
}

func TestHeldRunIsCancelledAfterADay(t *testing.T) {
	m := newProtectedMachine(t)
	autopilotID := m.addAutopilot(t)
	issue := dbfx.Issue(t, "nightly run")
	runID := dbfx.Insert(t, "autopilot_run", testutil.Cols{
		"autopilot_id": autopilotID, "source": "schedule", "status": "issue_created", "issue_id": issue,
	})
	nightly := dbfx.Task(t, m.agentID, testutil.Cols{
		"runtime_id": m.runtimeID, "originator_user_id": m.owner, "accountable_user_id": m.owner, "originator_source": "rule_owner", "issue_id": issue,
	})
	recent := mentionRun(t, session(m.owner), m.owner, dbfx.Issue(t, "recent"), m.agentID)
	if got := m.claim(t); got != "" {
		t.Fatalf("daemon was given %s", got)
	}
	wantHeld(t, nightly, true)
	dbfx.Exec(t, `UPDATE agent_task_queue SET context = jsonb_set(context, '{two_factor_hold}', to_jsonb(now() - interval '25 hours')) WHERE id = $1`, nightly)

	// Too late to release it.
	release(t, m.owner, m.secret, nightly).Want(http.StatusOK)
	wantHeld(t, nightly, true)

	if _, err := testHandler.TaskService.ExpireHeldRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	if task := getTask(t, nightly); task.Status != "cancelled" || task.FailureReason.String != "verification_expired" {
		t.Fatalf("run = %s / %s, want cancelled / verification_expired", task.Status, task.FailureReason.String)
	}
	wantHeld(t, recent, true)
	// It is not a failure of the autopilot, which would count toward pausing it.
	if got := dbText(t, `SELECT status FROM autopilot_run WHERE id = $1`, runID); got != "skipped" {
		t.Fatalf("autopilot run = %s, want skipped", got)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE recipient_id = $1 AND type = 'run_verification_expired'`, m.owner); n != 1 {
		t.Fatalf("notices = %d, want 1", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue); n != 1 {
		t.Fatalf("runs on the issue = %d, want 1: an expired run must not come back", n)
	}
}

// Settings that decide what later runs do on the machine follow the window, as
// starting a run does. Moving an agent onto it asks every time.
func TestAgentSettingsOnAProtectedMachineNeedAVerification(t *testing.T) {
	m := newProtectedMachine(t)
	endWindow := func() { dbfx.Exec(t, `DELETE FROM two_factor_grant WHERE user_id = $1`, m.owner) }
	stored := map[string]any{
		"name": "renamed " + uuid.NewString()[:8], "instructions": "as before", "custom_args": []string{"--fast"},
		"runtime_config": map[string]any{"mode": "x"}, "mcp_config": map[string]any{"mcpServers": map[string]any{}}, "runtime_id": m.runtimeID,
	}
	update := func(body map[string]any, secret string) *testutil.Response {
		req := inSession(newRequestAs(m.owner, http.MethodPatch, "/", body), m.owner)
		return testutil.Call(t, testHandler.UpdateAgent, withURLParam(withProof(t, req, m.owner, secret), "id", m.agentID))
	}
	wantCode(t, update(stored, ""), http.StatusForbidden, secondFactorRequiredCode)
	update(stored, m.secret).Want(http.StatusOK)
	// An older client sends every field back.
	endWindow()
	stored["name"] = "renamed again " + uuid.NewString()[:8]
	update(stored, "").Want(http.StatusOK)

	for name, body := range map[string]map[string]any{
		"instructions":     {"instructions": "something else"},
		"custom_args":      {"custom_args": []string{"--slow"}},
		"runtime_config":   {"runtime_config": map[string]any{"mode": "y"}},
		"mcp_config":       {"mcp_config": map[string]any{"mcpServers": map[string]any{"x": map[string]any{"command": "x"}}}},
		"clear mcp_config": {"mcp_config": nil},
	} {
		t.Run(name, func(t *testing.T) {
			endWindow()
			wantCode(t, update(body, ""), http.StatusForbidden, secondFactorRequiredCode)
			m.verify(t, m.owner, m.secret)
			// The window covers the person, not their tokens.
			req := withURLParam(newRequestAs(m.owner, http.MethodPatch, "/", body), "id", m.agentID)
			wantCode(t, testutil.Call(t, testHandler.UpdateAgent, req), http.StatusForbidden, sessionRequiredCode)
			update(body, "").Want(http.StatusOK)
		})
	}
	t.Run("a save starts the window", func(t *testing.T) {
		endWindow()
		update(map[string]any{"instructions": "one"}, m.secret).Want(http.StatusOK)
		update(map[string]any{"instructions": "two"}, "").Want(http.StatusOK)
	})

	t.Run("environment variables", func(t *testing.T) {
		env := func(vars map[string]string, secret string) *testutil.Response {
			req := inSession(newRequestAs(m.owner, http.MethodPut, "/", map[string]any{"custom_env": vars}), m.owner)
			return testutil.Call(t, testHandler.UpdateAgentEnv, withURLParam(withProof(t, req, m.owner, secret), "id", m.agentID))
		}
		endWindow()
		wantCode(t, env(map[string]string{"A": "1"}, ""), http.StatusForbidden, secondFactorRequiredCode)
		env(map[string]string{"A": "1"}, m.secret).Want(http.StatusOK)
		env(map[string]string{"A": "2"}, "").Want(http.StatusOK)
		batch := func(dryRun bool) *testutil.Response {
			return testutil.Call(t, testHandler.BatchUpdateAgentEnv, inSession(newRequestAs(m.owner, http.MethodPost, "/", map[string]any{
				"agent_ids": []string{m.agentID}, "set": map[string]string{"B": "2"}, "dry_run": dryRun,
			}), m.owner))
		}
		batch(false).Want(http.StatusOK)
		endWindow()
		batch(true).Want(http.StatusOK)
		wantCode(t, batch(false), http.StatusForbidden, secondFactorRequiredCode)
	})

	t.Run("moving machines", func(t *testing.T) {
		free := dbfx.Runtime(t, "unprotected", testutil.Cols{"owner_id": m.owner, "daemon_id": "free-" + uuid.NewString(), "visibility": "public"})
		sibling := m.addRuntime(t, testWorkspaceID)
		held := mentionRun(t, nil, m.owner, dbfx.Issue(t, "moves"), m.agentID)
		wantHeld(t, held, true)
		update(map[string]any{"runtime_id": sibling}, "").Want(http.StatusOK)
		wantHeld(t, held, true)
		update(map[string]any{"runtime_id": free}, "").Want(http.StatusOK)
		wantHeld(t, held, false)
		m.verify(t, m.owner, m.secret)
		wantCode(t, update(map[string]any{"runtime_id": m.runtimeID}, ""), http.StatusForbidden, secondFactorRequiredCode)
		update(map[string]any{"runtime_id": m.runtimeID}, m.secret).Want(http.StatusOK)
	})
}

func TestRuntimeProfilesAndMcpServersOnAProtectedMachine(t *testing.T) {
	m := newProtectedMachine(t)
	dbfx.Exec(t, `UPDATE member SET role = 'admin' WHERE user_id = $1 AND workspace_id = $2`, m.owner, testWorkspaceID)
	call := func(h http.HandlerFunc, method string, body any, secret string, params ...string) *testutil.Response {
		req := inSession(newRequestAs(m.owner, method, "/", body), m.owner)
		return testutil.Call(t, h, withURLParams(withProof(t, req, m.owner, secret), append([]string{"id", testWorkspaceID}, params...)...))
	}

	t.Run("runtime profile", func(t *testing.T) {
		// Asks every time, inside the window too.
		m.verify(t, m.owner, m.secret)
		body := map[string]any{"display_name": "wrapped " + uuid.NewString()[:8], "protocol_family": "codex", "command_name": "codex-wrapped", "daemon_id": m.daemonID}
		wantCode(t, call(testHandler.CreateRuntimeProfile, http.MethodPost, body, ""), http.StatusForbidden, secondFactorRequiredCode)
		var profile struct {
			ID string `json:"id"`
		}
		call(testHandler.CreateRuntimeProfile, http.MethodPost, body, m.secret).Want(http.StatusCreated).JSON(&profile)
		dbfx.Cleanup(t, `DELETE FROM runtime_profile WHERE id = $1`, profile.ID)
		call(testHandler.UpdateRuntimeProfile, http.MethodPatch, map[string]any{"description": "note", "command_name": "codex-wrapped"}, "", "profileId", profile.ID).
			Want(http.StatusOK)
		wantCode(t, call(testHandler.UpdateRuntimeProfile, http.MethodPatch, map[string]any{"command_name": "other"}, "", "profileId", profile.ID),
			http.StatusForbidden, secondFactorRequiredCode)
		wantCode(t, call(testHandler.DeleteRuntimeProfile, http.MethodDelete, nil, "", "profileId", profile.ID),
			http.StatusForbidden, secondFactorRequiredCode)
	})

	t.Run("workspace MCP server", func(t *testing.T) {
		server := map[string]any{"name": "srv" + uuid.NewString()[:8], "config": map[string]any{"command": "x"}}
		var created struct {
			ID string `json:"id"`
		}
		call(testHandler.CreateWorkspaceMcpServer, http.MethodPost, server, "").Want(http.StatusCreated).JSON(&created)
		dbfx.Cleanup(t, `DELETE FROM workspace_mcp_server WHERE id = $1`, created.ID)
		dbfx.Cleanup(t, `DELETE FROM agent_mcp_server WHERE server_id = $1`, created.ID)
		// Nobody on the machine uses it yet.
		call(testHandler.UpdateWorkspaceMcpServer, http.MethodPatch, server, "", "serverId", created.ID).Want(http.StatusOK)

		add := func(secret string) *testutil.Response {
			req := inSession(newRequestAs(m.owner, http.MethodPost, "/", map[string]any{"server_id": created.ID}), m.owner)
			return testutil.Call(t, testHandler.AddAgentMcpServer, withURLParam(withProof(t, req, m.owner, secret), "id", m.agentID))
		}
		endWindow := func() { dbfx.Exec(t, `DELETE FROM two_factor_grant WHERE user_id = $1`, m.owner) }
		endWindow()
		wantCode(t, add(""), http.StatusForbidden, secondFactorRequiredCode)
		add(m.secret).WantOneOf(http.StatusOK, http.StatusCreated)
		call(testHandler.UpdateWorkspaceMcpServer, http.MethodPatch, server, "", "serverId", created.ID).Want(http.StatusOK)
		endWindow()
		wantCode(t, call(testHandler.UpdateWorkspaceMcpServer, http.MethodPatch, server, "", "serverId", created.ID),
			http.StatusForbidden, secondFactorRequiredCode)
		toggle := func(enabled bool) *testutil.Response {
			req := inSession(newRequestAs(m.owner, http.MethodPatch, "/", map[string]any{"enabled": enabled}), m.owner)
			return testutil.Call(t, testHandler.SetAgentMcpServerEnabled, withURLParams(req, "id", m.agentID, "serverId", created.ID))
		}
		toggle(false).Want(http.StatusOK)
		wantCode(t, toggle(true), http.StatusForbidden, secondFactorRequiredCode)
		m.verify(t, m.owner, m.secret)
		toggle(true).Want(http.StatusOK)
	})
}

// Input for a run that is already going needs the person's own session and a
// running verification.
func TestReachingARunningTaskNeedsAGrant(t *testing.T) {
	m := newProtectedMachine(t)
	taskID := dbfx.Task(t, m.agentID, testutil.Cols{"runtime_id": m.runtimeID, "status": "running", "started_at": testutil.Raw("now()")})
	may := func(req *http.Request) bool {
		return testHandler.TaskService.MayReachTask(req.Context(), parseUUID(m.owner), parseUUID(taskID))
	}
	signedIn := inSession(newRequestAs(m.owner, http.MethodPost, "/", nil), m.owner)
	if may(signedIn) {
		t.Fatal("reached the machine without a verification")
	}
	m.verify(t, m.owner, m.secret)
	if !may(signedIn) {
		t.Fatal("a verified person cannot reach their run")
	}
	if may(newRequestAs(m.owner, http.MethodPost, "/", nil)) {
		t.Fatal("a token reached the machine on the person's verification")
	}
}

// inWorkspace adds what the workspace middleware puts on a chat request.
func inWorkspace(t *testing.T, req *http.Request, userID string) *http.Request {
	t.Helper()
	member, err := testHandler.Queries.GetMemberByUserAndWorkspace(t.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: parseUUID(userID), WorkspaceID: parseUUID(testWorkspaceID),
	})
	if err != nil {
		t.Fatal(err)
	}
	return req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, member))
}

func TestHeldChatMessage(t *testing.T) {
	m := newProtectedMachine(t)
	sessionID := dbfx.ChatSession(t, m.agentID, testutil.Cols{"creator_id": m.owner, "explicitly_created_at": testutil.Raw("now()")})
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE chat_session_id = $1`, sessionID)
	send := func() string {
		req := inSession(newRequestAs(m.owner, http.MethodPost, "/", map[string]any{"content": "hello " + uuid.NewString()}), m.owner)
		var sent struct {
			TaskID string `json:"task_id"`
		}
		testutil.Call(t, testHandler.SendChatMessage, inWorkspace(t, withURLParam(req, "sessionId", sessionID), m.owner)).
			Want(http.StatusCreated).JSON(&sent)
		return sent.TaskID
	}
	pending := func() (resp PendingChatTaskResponse) {
		req := inSession(newRequestAs(m.owner, http.MethodGet, "/", nil), m.owner)
		testutil.Call(t, testHandler.GetPendingChatTask, inWorkspace(t, withURLParam(req, "sessionId", sessionID), m.owner)).
			Want(http.StatusOK).JSON(&resp)
		return resp
	}
	// The chat list and launcher show these as work going on.
	working := func() []PendingChatTaskItem {
		var resp PendingChatTasksResponse
		testutil.Call(t, testHandler.ListPendingChatTasks, inWorkspace(t, newRequestAs(m.owner, http.MethodGet, "/", nil), m.owner)).
			Want(http.StatusOK).JSON(&resp)
		return resp.Tasks
	}
	taskID := send()
	wantHeld(t, taskID, true)
	if got := working(); len(got) != 0 {
		t.Fatalf("a held chat shows as working: %+v", got)
	}
	if got := pending(); got.TaskID != taskID || got.NeedsVerificationFrom != m.owner {
		t.Fatalf("pending = %+v, want the held run to say who it waits for", got)
	}
	release(t, m.owner, m.secret, taskID).Want(http.StatusOK)
	if got := pending(); got.TaskID != taskID || got.NeedsVerificationFrom != "" || got.Status != "queued" {
		t.Fatalf("pending after the release = %+v", got)
	}
	if got := working(); len(got) != 1 || got[0].TaskID != taskID {
		t.Fatalf("working chats after the release = %+v, want %s", got, taskID)
	}
	// Within the window the next message goes straight through.
	if next := send(); next != taskID {
		wantHeld(t, next, false)
	}
}

// A daemon that comes back under a new id is the same machine.
func TestLegacyDaemonMergeKeepsProtection(t *testing.T) {
	m := newProtectedMachine(t)
	dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'claude', status = 'offline' WHERE id = $1`, m.runtimeID)
	newID := uuid.NewString()
	var resp struct {
		Runtimes []struct {
			ID string `json:"id"`
		} `json:"runtimes"`
	}
	testutil.Call(t, testHandler.DaemonRegister, newRequestAs(m.owner, http.MethodPost, "/api/daemon/register", map[string]any{
		"workspace_id": testWorkspaceID, "daemon_id": newID, "legacy_daemon_ids": []string{m.daemonID}, "device_name": "renamed",
		"runtimes": []map[string]any{{"name": "renamed", "type": "claude", "version": "1.0.0", "status": "online"}},
	})).Want(http.StatusOK).JSON(&resp)
	m.runtimeID = resp.Runtimes[0].ID
	dbfx.Cleanup(t, testutil.DeleteRuntimeByID, m.runtimeID)

	if got := dbText(t, `SELECT window_seconds::text FROM two_factor_policy WHERE owner_id = $1 AND target_id = $2`, m.owner, newID); got != "1800" {
		t.Fatalf("window under the new id = %s, want 1800", got)
	}
	wantHeld(t, mentionRun(t, session(m.owner), m.owner, dbfx.Issue(t, "after the merge"), m.agentID), true)
}
