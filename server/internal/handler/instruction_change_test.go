package handler

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// instructionEditor is an agent on an unprotected machine that its person asked
// for work, and an agent on a protected one whose instructions it edits.
type instructionEditor struct {
	protectedMachine
	editorID, runID string
}

func newInstructionEditor(t *testing.T) instructionEditor {
	t.Helper()
	e := instructionEditor{protectedMachine: newProtectedMachine(t)}
	dbfx.Cleanup(t, `DELETE FROM agent_instruction_change WHERE user_id = $1`, e.owner)
	free := dbfx.Runtime(t, "free "+uuid.NewString()[:8], testutil.Cols{
		"owner_id": e.owner, "daemon_id": "free-" + uuid.NewString(), "visibility": "public",
	})
	e.editorID = e.addAgent(t, free)
	e.runID = mentionRun(t, session(e.owner), e.owner, dbfx.Issue(t, "edit instructions"), e.editorID)
	return e
}

// edit is `multica agent update` as the run would send it.
func (e instructionEditor) edit(t *testing.T, body map[string]any, headers ...string) *testutil.Response {
	t.Helper()
	req := asRun(newRequestAs(e.owner, http.MethodPut, "/", body), e.editorID, e.runID)
	req = testutil.WithHeaders(req, append([]string{
		"X-Actor-Source", "task_token", "X-Client-Capabilities", protocol.ClientCapabilityInstructionChangesV1,
	}, headers...)...)
	return testutil.Call(t, testHandler.UpdateAgent, withURLParam(req, "id", e.agentID))
}

func (e instructionEditor) submit(t *testing.T, instructions string) (changeID string) {
	t.Helper()
	var resp SubmittedInstructionChangeResponse
	e.edit(t, map[string]any{"instructions": instructions}).Want(http.StatusAccepted).JSON(&resp)
	if resp.Status != "waiting_for_confirmation" || resp.ChangeID == "" || resp.Message == "" {
		t.Fatalf("response = %+v", resp)
	}
	return resp.ChangeID
}

func decide(t *testing.T, h http.HandlerFunc, req *http.Request, changeID string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, h, withURLParam(req, "id", changeID))
}

func (e instructionEditor) confirm(t *testing.T, changeID, secret string) *testutil.Response {
	t.Helper()
	req := inSession(newRequestAs(e.owner, http.MethodPost, "/", nil), e.owner)
	return decide(t, testHandler.ConfirmInstructionChange, withProof(t, req, e.owner, secret), changeID)
}

func (e instructionEditor) wantInstructions(t *testing.T, want string) {
	t.Helper()
	if got := dbText(t, `SELECT instructions FROM agent WHERE id = $1`, e.agentID); got != want {
		t.Fatalf("instructions = %q, want %q", got, want)
	}
}

func (e instructionEditor) wantNotices(t *testing.T, want int) {
	t.Helper()
	if n := dbfx.Count(t, `SELECT count(*) FROM inbox_item WHERE recipient_id = $1 AND type = 'instruction_change_requested' AND NOT archived`, e.owner); n != want {
		t.Fatalf("notices = %d, want %d", n, want)
	}
}

func TestARunsNewInstructionsWaitForItsPerson(t *testing.T) {
	e := newInstructionEditor(t)
	dbfx.Exec(t, `UPDATE agent SET instructions = 'before' WHERE id = $1`, e.agentID)

	first := e.submit(t, "first")
	e.wantInstructions(t, "before")
	e.wantNotices(t, 1)

	// Submitting again is a new change. The old one is gone, whoever still has
	// it on screen.
	second := e.submit(t, "second")
	e.wantNotices(t, 1)
	e.confirm(t, first, e.secret).Want(http.StatusNotFound)
	e.wantInstructions(t, "before")

	var shown InstructionChangeResponse
	decide(t, testHandler.GetInstructionChange, inSession(newRequestAs(e.owner, http.MethodGet, "/", nil), e.owner), second).
		Want(http.StatusOK).JSON(&shown)
	if shown.Before != "before" || shown.After != "second" || shown.Outdated || shown.SubmittedByAgentID != e.editorID {
		t.Fatalf("shown = %+v", shown)
	}

	wantCode(t, e.confirm(t, second, ""), http.StatusForbidden, secondFactorRequiredCode)
	e.confirm(t, second, e.secret).Want(http.StatusNoContent)
	e.wantInstructions(t, "second")
	e.wantNotices(t, 0)
	e.confirm(t, second, "").Want(http.StatusNotFound)

	// That verification started a window, so the next one takes a click.
	third := e.submit(t, "third")
	e.wantInstructions(t, "second")
	e.confirm(t, third, "").Want(http.StatusNoContent)
	e.wantInstructions(t, "third")

	rejected := e.submit(t, "rejected")
	decide(t, testHandler.RejectInstructionChange, inSession(newRequestAs(e.owner, http.MethodPost, "/", nil), e.owner), rejected).
		Want(http.StatusNoContent)
	e.confirm(t, rejected, "").Want(http.StatusNotFound)
	e.wantInstructions(t, "third")
	e.wantNotices(t, 0)
}

// Only the person behind the run decides, signed in as themselves. That holds
// inside their window and after the machine stopped asking for verification.
func TestOnlyThePersonDecidesOnNewInstructions(t *testing.T) {
	e := newInstructionEditor(t)
	e.verify(t, e.owner, e.secret)
	other, _ := newVerifiableMember(t, e.outbox)
	dbfx.Exec(t, `UPDATE member SET role = 'admin' WHERE user_id = $1`, other)
	id := e.submit(t, "new")

	as := func(p middleware.Principal) *http.Request {
		p.UserID = e.owner
		req := newRequestAs(e.owner, http.MethodPost, "/", nil)
		return req.WithContext(middleware.WithPrincipal(req.Context(), p))
	}
	run := func() *http.Request {
		return testutil.WithHeaders(asRun(newRequestAs(e.owner, http.MethodPost, "/", nil), e.editorID, e.runID), "X-Actor-Source", "task_token")
	}
	check := func(t *testing.T) {
		for name, tc := range map[string]struct {
			req    func() *http.Request
			status int
		}{
			"the run":               {run, http.StatusForbidden},
			"MCP":                   {func() *http.Request { return testutil.WithHeaders(as(middleware.Principal{}), "X-Actor-Source", "mcp") }, http.StatusForbidden},
			"personal access token": {func() *http.Request { return as(middleware.Principal{CredentialType: middleware.CredentialPAT}) }, http.StatusForbidden},
			"CLI remote login": {func() *http.Request {
				return as(middleware.Principal{CredentialType: middleware.CredentialSessionBearer, Client: auth.SessionClientCLICode})
			}, http.StatusForbidden},
			"another admin": {func() *http.Request { return inSession(newRequestAs(other, http.MethodPost, "/", nil), other) }, http.StatusNotFound},
		} {
			t.Run(name, func(t *testing.T) {
				for _, h := range []http.HandlerFunc{testHandler.ConfirmInstructionChange, testHandler.RejectInstructionChange} {
					decide(t, h, tc.req(), id).Want(tc.status)
				}
				e.wantInstructions(t, "")
				e.wantNotices(t, 1)
			})
		}
	}
	check(t)
	dbfx.Exec(t, `DELETE FROM two_factor_policy WHERE owner_id = $1`, e.owner)
	t.Run("protection turned off", func(t *testing.T) {
		check(t)
		e.confirm(t, id, "").Want(http.StatusNoContent)
		e.wantInstructions(t, "new")
	})
}

func TestConfirmingNewInstructionsChecksAgain(t *testing.T) {
	t.Run("the instructions changed since", func(t *testing.T) {
		e := newInstructionEditor(t)
		e.verify(t, e.owner, e.secret)
		id := e.submit(t, "new")
		dbfx.Exec(t, `UPDATE agent SET instructions = 'edited by hand' WHERE id = $1`, e.agentID)
		var shown InstructionChangeResponse
		decide(t, testHandler.GetInstructionChange, inSession(newRequestAs(e.owner, http.MethodGet, "/", nil), e.owner), id).
			Want(http.StatusOK).JSON(&shown)
		if !shown.Outdated {
			t.Fatal("not shown as outdated")
		}
		wantCode(t, e.confirm(t, id, ""), http.StatusConflict, instructionsChangedCode)
		e.wantInstructions(t, "edited by hand")
		// It can still be turned down.
		e.wantNotices(t, 1)
	})
	t.Run("the person can no longer manage the agent", func(t *testing.T) {
		e := newInstructionEditor(t)
		e.verify(t, e.owner, e.secret)
		id := e.submit(t, "new")
		other, _ := newVerifiableMember(t, e.outbox)
		dbfx.Exec(t, `UPDATE agent SET owner_id = $2 WHERE id = $1`, e.agentID, other)
		e.confirm(t, id, "").Want(http.StatusForbidden)
		e.wantInstructions(t, "")
	})
	t.Run("the agent moved to another protected machine", func(t *testing.T) {
		e := newInstructionEditor(t)
		e.verify(t, e.owner, e.secret)
		id := e.submit(t, "new")
		elsewhere := e.protectedMachine
		elsewhere.daemonID = "daemon-" + uuid.NewString()
		elsewhere.runtimeID = elsewhere.addRuntime(t, testWorkspaceID)
		elsewhere.protect(t, 1800)
		dbfx.Exec(t, `UPDATE agent SET runtime_id = $2 WHERE id = $1`, e.agentID, elsewhere.runtimeID)
		// Back before the runtime it moved to is deleted, which it would block.
		dbfx.Cleanup(t, `UPDATE agent SET runtime_id = $2 WHERE id = $1`, e.agentID, e.runtimeID)
		wantCode(t, e.confirm(t, id, ""), http.StatusForbidden, secondFactorRequiredCode)
		e.wantInstructions(t, "")
	})
	t.Run("a day later", func(t *testing.T) {
		e := newInstructionEditor(t)
		e.verify(t, e.owner, e.secret)
		id := e.submit(t, "new")
		dbfx.Exec(t, `UPDATE agent_instruction_change SET created_at = now() - interval '25 hours' WHERE id = $1`, id)
		e.confirm(t, id, "").Want(http.StatusNotFound)
		e.wantInstructions(t, "")
		if _, err := testHandler.TaskService.ExpireInstructionChanges(t.Context()); err != nil {
			t.Fatal(err)
		}
		e.wantNotices(t, 0)
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_instruction_change WHERE id = $1`, id); n != 0 {
			t.Fatal("the expired change is still stored")
		}
	})
	t.Run("feature off", func(t *testing.T) {
		e := newInstructionEditor(t)
		id := e.submit(t, "new")
		withFeatureFlag(t, testHandler, featureflags.TwoFactorRuns, false)
		e.confirm(t, id, "").Want(http.StatusNotFound)
	})
}

// Updates that are refused rather than stored.
func TestARunsUpdateThatCannotWait(t *testing.T) {
	e := newInstructionEditor(t)
	// The person's window does not make a run's change take effect.
	e.verify(t, e.owner, e.secret)
	refused := func(t *testing.T, resp *testutil.Response) {
		t.Helper()
		wantCode(t, resp, http.StatusForbidden, sessionRequiredCode)
		e.wantInstructions(t, "")
		e.wantNotices(t, 0)
	}
	instructions := map[string]any{"instructions": "new"}

	t.Run("a CLI that would report it as done", func(t *testing.T) {
		refused(t, e.edit(t, instructions, "X-Client-Capabilities", "stable_attachment_urls,workspace-guests-v1"))
	})
	t.Run("together with something else", func(t *testing.T) {
		refused(t, e.edit(t, map[string]any{"instructions": "new", "description": "also this"}))
	})
	t.Run("another setting", func(t *testing.T) {
		refused(t, e.edit(t, map[string]any{"runtime_config": map[string]any{"mode": "y"}}))
	})
	t.Run("a personal access token", func(t *testing.T) {
		req := newRequestAs(e.owner, http.MethodPut, "/", instructions)
		req = req.WithContext(middleware.WithPrincipal(req.Context(), middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: e.owner}))
		req = testutil.WithHeaders(req, "X-Client-Capabilities", protocol.ClientCapabilityInstructionChangesV1)
		refused(t, testutil.Call(t, testHandler.UpdateAgent, withURLParam(req, "id", e.agentID)))
	})
	t.Run("a person who cannot manage the agent", func(t *testing.T) {
		// The runtime owner whose token it is can, the person behind it cannot.
		dbfx.Exec(t, `UPDATE member SET role = 'admin' WHERE user_id = $1`, e.owner)
		other, _ := newVerifiableMember(t, e.outbox)
		dbfx.Exec(t, `UPDATE agent_task_queue SET originator_user_id = $2, accountable_user_id = $2 WHERE id = $1`, e.runID, other)
		refused(t, e.edit(t, instructions))
	})
	t.Run("nobody behind the run", func(t *testing.T) {
		dbfx.Exec(t, `UPDATE agent_task_queue SET originator_user_id = NULL WHERE id = $1`, e.runID)
		refused(t, e.edit(t, instructions))
	})
	t.Run("the run ended", func(t *testing.T) {
		dbfx.Exec(t, `UPDATE agent_task_queue SET originator_user_id = $2, accountable_user_id = $2, status = 'completed', completed_at = now() WHERE id = $1`, e.runID, e.owner)
		refused(t, e.edit(t, instructions))
	})
}

// Elsewhere a run edits instructions as before.
func TestARunsNewInstructionsOnAnUnprotectedMachine(t *testing.T) {
	e := newInstructionEditor(t)
	dbfx.Exec(t, `DELETE FROM two_factor_policy WHERE owner_id = $1`, e.owner)
	e.edit(t, map[string]any{"instructions": "new"}).Want(http.StatusOK)
	e.wantInstructions(t, "new")
	e.wantNotices(t, 0)
}
