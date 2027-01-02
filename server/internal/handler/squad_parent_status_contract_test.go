package handler

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// builtInParentMoves are the built-in status moves a leader must not be told
// to make on a workflow issue: the workflow may not list them, and entering a
// step with a handler hands the parent away mid-dispatch.
var builtInParentMoves = []string{
	"multica issue status <issue-id> in_review",
	"move the parent to `in_progress`",
	"set `in_progress` FIRST",
	"moves to `in_review`",
	"always lands here",
}

// TestLeaderStatusContract checks a leader's whole instruction set. The server
// writes the squad protocol and the daemon writes the runtime brief; they never
// see each other, and each half alone looked right when the two contradicted
// each other (MUL-5156, MUL-8145).
func TestLeaderStatusContract(t *testing.T) {
	const (
		own      = "Own the parent issue status"
		inReview = "multica issue status <issue-id> in_review"
		stepDone = "Step done command"
		forbid   = "Do NOT change this issue's status"
		override = "This overrides the in_progress / in_review rules"
	)
	for _, tc := range []struct {
		name       string
		owns       bool
		workflow   leaderWorkflow
		want, deny []string
	}{
		{"owner", true, leaderNoWorkflow, []string{own, inReview, "move the parent to `in_progress`"}, []string{forbid, "[Project workflow]", stepDone}},
		{"owner, workflow commands", true, leaderWorkflowCurrentDaemon, []string{own, stepDone}, append([]string{forbid, inReview, override}, builtInParentMoves...)},
		// Statuses come from the map, which lists no commands.
		{"owner, status map", true, leaderWorkflowStatusMap, []string{own, "status the map gives"}, append([]string{forbid, stepDone, override}, builtInParentMoves...)},
		// A guest was only mentioned on someone else's issue.
		{"guest", false, leaderNoWorkflow, []string{forbid, "never run `multica issue status` on it"}, []string{own, inReview, stepDone}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			protocol := squadOperatingProtocolFor(tc.owns, tc.workflow)
			brief, err := execenv.InjectRuntimeConfig(t.TempDir(), "claude", execenv.TaskContextForEnv{
				IssueID: "issue-1", TriggerCommentID: "comment-1",
				AgentInstructions: protocol, IsSquadLeader: true,
				HasProjectWorkflow:       tc.workflow != leaderNoWorkflow,
				ProjectWorkflowStatusMap: tc.workflow == leaderWorkflowStatusMap,
			})
			if err != nil {
				t.Fatal(err)
			}
			assertInstructions(t, brief, tc.want, tc.deny)
		})
	}

	// An older daemon's brief still states the built-in moves, so only its
	// protocol has to rule them out.
	assertInstructions(t, squadOperatingProtocolFor(true, leaderWorkflowLegacyDaemon), []string{own, stepDone, override}, nil)
	// A run whose step moved on may not touch the status at all.
	assertInstructions(t, squadOperatingProtocolFor(true, leaderWorkflowStepMoved),
		[]string{"Leave the parent issue's status unchanged"}, append([]string{own, stepDone}, builtInParentMoves...))
	// A workflow never widens a guest's authority.
	for workflow := leaderNoWorkflow; workflow <= leaderWorkflowStepMoved; workflow++ {
		if squadOperatingProtocolFor(false, workflow) != squadOperatingProtocolFor(false, leaderNoWorkflow) {
			t.Errorf("guest protocol changes with workflow %d", workflow)
		}
	}
}

// assertInstructions matches on collapsed whitespace: the protocol wraps its
// sentences across source lines.
func assertInstructions(t *testing.T, text string, want, deny []string) {
	t.Helper()
	compact := strings.Join(strings.Fields(text), " ")
	for _, s := range want {
		if !strings.Contains(compact, s) {
			t.Errorf("missing %q\n---\n%s", s, text)
		}
	}
	for _, s := range deny {
		if strings.Contains(compact, s) {
			t.Errorf("must not contain %q\n---\n%s", s, text)
		}
	}
}
