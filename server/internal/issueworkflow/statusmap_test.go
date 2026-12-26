package issueworkflow

import (
	"strings"
	"testing"
)

// reviewedWithWontFix is the MUL-9913 board: a custom closed status sits
// after the review step, before blocked / done / cancelled.
func reviewedWithWontFix() BriefInput {
	def := Definition{Name: "Delivery", Steps: stepsFor(ArrangeKeys([]string{"in_progress", "in_review", "wont_fix", "blocked"}))}
	def = withHandoffs(def, []Step{{
		StatusKey: "in_review", Handler: Handler{Type: HandlerAgent, ID: testAgentID},
		Instructions: "\n Review the PR:\ttests and scope.\nThen approve.", BackStatusKey: "in_progress",
	}})
	return BriefInput{
		Workflow: def, ProjectName: "Payments", IssueIdentifier: "MUL-7",
		StatusName: func(key string) string {
			if key == "wont_fix" {
				return "Won't Fix"
			}
			return ""
		},
		StatusDescription: func(key string) string {
			if key == "wont_fix" {
				return "Decided not to do:\nduplicate or out of scope."
			}
			return "ignored for built-ins"
		},
		StatusCategory: func(key string) string {
			if key == "wont_fix" {
				return "closed"
			}
			return ""
		},
		EffectiveStatus: func(key string) string {
			if key == "wont_fix" {
				return "cancelled"
			}
			return key
		},
		HandlerName: func(step Step) string {
			if step.HandsOff() {
				return "Sentinel"
			}
			return ""
		},
	}
}

func TestStatusMapDescribesEveryStatus(t *testing.T) {
	in := reviewedWithWontFix()
	in.StatusKey = "in_progress"
	brief := Brief(in)
	for _, want := range []string{
		// A status without a handler gets no introduction: the runtime
		// rules say its work stays with the assignee.
		"This project's workflow — Delivery (Payments)\n\nStatus map for MUL-7:\n",
		"- `todo`\n",
		"- `in_progress`   ← current\n",
		"- `in_review` — Delivered; awaiting review.\n" +
			"    Hands off to Sentinel. Their step: Review the PR: tests and scope.\n" +
			"    Routes: next `done`, send back `in_progress`.\n",
		// The custom status carries its category and catalog description, so
		// the agent can tell when it fits.
		"- `wont_fix` Won't Fix (closed) — Decided not to do: duplicate or out of scope.\n",
		"- `done` (done) — Finished and accepted.\n",
		"- `blocked`\n",
		"- `cancelled` (closed)\n",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief is missing %q:\n%s", want, brief)
		}
	}
	// No move is computed for the agent: nothing routes work into wont_fix.
	for _, unwanted := range []string{"Your moves:", "Step done", "Starting work", "`wont_fix`.", "ignored for built-ins"} {
		if strings.Contains(brief, unwanted) {
			t.Errorf("brief carries %q:\n%s", unwanted, brief)
		}
	}
}

func TestStatusMapForTheStepYouHandle(t *testing.T) {
	in := reviewedWithWontFix()
	in.StatusKey = "in_review"
	brief := Brief(in)
	for _, want := range []string{
		`You are handling the "in_review" step of MUL-7.` + "\n",
		"\nStep instructions:\n> Review the PR:\ttests and scope.\n> Then approve.\n",
		"awaiting review.   ← current\n    Hands off to Sentinel.\n",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief is missing %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "Their step:") {
		t.Errorf("the current step's instructions are already printed in full:\n%s", brief)
	}
}

func TestStatusMapRoutesOnlyWhatItsAuthorOrABoardStageDecides(t *testing.T) {
	in := reviewedWithWontFix()
	in.StatusKey = "in_progress"
	// A step that hands off falls back to the next stage on the board,
	// passing over the closed status; an author's own choice is kept.
	in.Workflow = withHandoffs(in.Workflow, []Step{{StatusKey: "in_review", Handler: Handler{Type: HandlerAgent, ID: testAgentID}}})
	if brief := Brief(in); !strings.Contains(brief, "    Routes: next `done`.\n") {
		t.Errorf("board fallback must skip the closed status:\n%s", brief)
	}
	in.Workflow = withHandoffs(in.Workflow, []Step{{StatusKey: "in_review", Handler: Handler{Type: HandlerAgent, ID: testAgentID}, NextStatusKey: "wont_fix"}})
	if brief := Brief(in); !strings.Contains(brief, "    Routes: next `wont_fix`.\n") {
		t.Errorf("a configured Next must be kept:\n%s", brief)
	}
	// Statuses without a handler route nothing: their owner works on.
	if brief := Brief(in); strings.Contains(brief, "underway.   ← current\n    Routes") {
		t.Errorf("a status without a handler must not route work:\n%s", brief)
	}
}

// The map carries no command and no rule: the runtime brief states both, and
// a status without a handler reads as current with nothing more to say.
func TestStatusMapRepeatsNoRuntimeRule(t *testing.T) {
	def := Definition{Name: "Plain", Steps: stepsFor(ArrangeKeys([]string{"in_progress"}))}
	brief := Brief(BriefInput{Workflow: def, StatusKey: "todo", IssueIdentifier: "MUL-7"})
	want := "This project's workflow — Plain\n\nStatus map for MUL-7:\n" +
		"- `todo`   ← current\n- `in_progress`\n- `done` (done) — Finished and accepted.\n- `cancelled` (closed)\n"
	if brief != want {
		t.Fatalf("brief = %q, want %q", brief, want)
	}
}

func TestStatusMapForObserversAndTerminalStatuses(t *testing.T) {
	in := reviewedWithWontFix()
	in.StatusKey = "in_review"
	in.Observer = true
	in.AssigneeName = "Sentinel"
	observer := Brief(in)
	for _, want := range []string{
		`MUL-7 is at the "in_review" step and is assigned to Sentinel. You are not its assignee`,
		"\nStatus map for MUL-7:\n",
		"\nMoving the issue into a status that hands off reassigns it to that handler and starts their run.\n",
	} {
		if !strings.Contains(observer, want) {
			t.Errorf("observer brief is missing %q:\n%s", want, observer)
		}
	}
	if strings.Contains(observer, "Step instructions") {
		t.Errorf("observer brief must leave the status to the assignee:\n%s", observer)
	}

	in = reviewedWithWontFix()
	in.StatusKey = "wont_fix"
	terminal := Brief(in)
	if !strings.Contains(terminal, `MUL-7 has reached the terminal status "Won't Fix" (wont_fix). Leave the issue at this status`) ||
		!strings.Contains(terminal, "(closed) — Decided not to do: duplicate or out of scope.   ← current\n") {
		t.Errorf("terminal brief must keep the issue where it is:\n%s", terminal)
	}
}

func TestStatusMapCutsLongInstructionHints(t *testing.T) {
	in := reviewedWithWontFix()
	in.StatusKey = "in_progress"
	in.Workflow = withHandoffs(in.Workflow, []Step{{
		StatusKey: "in_review", Handler: Handler{Type: HandlerAgent, ID: testAgentID},
		Instructions: strings.Repeat("a", maxEntryHintRunes+20) + "\x01",
	}})
	brief := Brief(in)
	want := "Their step: " + strings.Repeat("a", maxEntryHintRunes-1) + "…\n"
	if !strings.Contains(brief, want) {
		t.Fatalf("hint must be cut to %d runes:\n%s", maxEntryHintRunes, brief)
	}
}

// A terminal status's handler routes only where its author said: nothing on
// the board follows it, and the fallback would file "won't do" as done
// (MUL-9746).
func TestStatusMapRoutesATerminalStatusOnlyAsConfigured(t *testing.T) {
	in := reviewedWithWontFix()
	in.StatusKey = "wont_fix"
	in.Workflow = withHandoffs(in.Workflow, []Step{{
		StatusKey: "wont_fix", Handler: Handler{Type: HandlerAgent, ID: testAgentID},
		Instructions: "Confirm it should be dropped.", BackStatusKey: "in_progress",
	}})
	brief := Brief(in)
	entry := brief[strings.Index(brief, "- `wont_fix`"):]
	entry = entry[:strings.Index(entry, "\n- `blocked`")]
	if !strings.Contains(entry, "    Routes: send back `in_progress`.") || strings.Contains(entry, "next `") {
		t.Fatalf("terminal status must route only its configured send-back:\n%s", brief)
	}
	in.Workflow = withHandoffs(in.Workflow, []Step{{
		StatusKey: "wont_fix", Handler: Handler{Type: HandlerAgent, ID: testAgentID}, NextStatusKey: "done",
	}})
	if brief := Brief(in); !strings.Contains(brief, "    Routes: next `done`.") {
		t.Fatalf("a configured Next at a terminal status must be kept:\n%s", brief)
	}
}

// routedByInstructions is a review step whose instructions pick the next
// status, naming two of them by reference (MUL-11131).
func routedByInstructions() BriefInput {
	def := Definition{Name: "Delivery", Steps: stepsFor(ArrangeKeys([]string{"in_progress", "in_review", "qa", "blocked"}))}
	def = withHandoffs(def, []Step{
		{StatusKey: "in_progress", Handler: Handler{Type: HandlerAgent, ID: testAgentID}, Instructions: "Build it.", RouteByInstructions: true},
		{
			StatusKey: "in_review", Handler: Handler{Type: HandlerAgent, ID: testAgentID}, RouteByInstructions: true,
			Instructions: "Send blocking issues back to {{status:in_progress}}.\nUI changes go to {{status:qa}}; the rest to {{status:done}}.",
		},
	})
	return BriefInput{
		Workflow: def, IssueIdentifier: "MUL-7",
		StatusName: func(key string) string {
			if key == "qa" {
				return "QA"
			}
			return ""
		},
		HandlerName: func(step Step) string {
			if step.HandsOff() {
				return "Sentinel"
			}
			return ""
		},
	}
}

func TestStatusMapLeavesRoutingToTheInstructions(t *testing.T) {
	in := routedByInstructions()
	in.StatusKey = "in_review"
	brief := Brief(in)
	for _, want := range []string{
		// References read as the map names statuses: key, then name.
		"> Send blocking issues back to `in_progress`.\n> UI changes go to `qa` (QA); the rest to `done`.\n",
		"- `in_review` — Delivered; awaiting review.   ← current\n" +
			"    Hands off to Sentinel.\n" +
			"    Routes: Follow the step instructions for this outcome. If they don't cover it, choose the listed status that best fits the issue. Referenced statuses are suggestions.\n",
		"- `in_progress`\n    Hands off to Sentinel. Their step: Build it.\n    Routes: by its step instructions.\n",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief is missing %q:\n%s", want, brief)
		}
	}
	// Nothing defaults to the next column.
	for _, unwanted := range []string{"next `qa`", "next `in_review`", "{{status:"} {
		if strings.Contains(brief, unwanted) {
			t.Errorf("brief carries %q:\n%s", unwanted, brief)
		}
	}
}

func TestStepCommandsLeaveRoutingToTheInstructions(t *testing.T) {
	in := routedByInstructions()
	in.StatusKey = "in_review"
	brief := stepCommandsBrief(in)
	want := "Step done      → multica issue status MUL-7 <status>. Follow the step instructions for this outcome. If they don't cover it, choose the listed status that best fits the issue. Referenced statuses are suggestions.\n"
	if !strings.Contains(brief, want) {
		t.Fatalf("brief is missing %q:\n%s", want, brief)
	}
	if strings.Contains(brief, "issue status MUL-7 qa") {
		t.Fatalf("brief defaults to the next column:\n%s", brief)
	}
}

func TestNormalizeHandoffKeepsRoutingOnlyForAgents(t *testing.T) {
	for _, typ := range []string{HandlerAgent, HandlerSquad} {
		got := NormalizeHandoff(Step{
			StatusKey: "a", Handler: Handler{Type: typ, ID: testAgentID},
			NextStatusKey: "b", BackStatusKey: "c", RouteByInstructions: true,
		})
		if !got.RouteByInstructions || got.NextStatusKey != "" || got.BackStatusKey != "" {
			t.Fatalf("%s handoff = %+v, want routing kept and next/back cleared", typ, got)
		}
	}
	agent := NormalizeHandoff(Step{StatusKey: "a", Handler: Handler{Type: HandlerAgent, ID: testAgentID}, RouteByInstructions: true})
	member := NormalizeHandoff(Step{StatusKey: "a", Handler: Handler{Type: HandlerMember, ID: testAgentID}, RouteByInstructions: true})
	if member.RouteByInstructions {
		t.Fatalf("member handoff = %+v, want no routing", member)
	}
	for _, typ := range []string{HandlerProjectLead, HandlerCreator, HandlerNone} {
		if got := NormalizeHandoff(Step{StatusKey: "a", Handler: Handler{Type: typ}, RouteByInstructions: true}); got.RouteByInstructions {
			t.Fatalf("%s handoff = %+v, want no routing", typ, got)
		}
	}
	raw, err := EncodeSteps([]Step{agent, member})
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeSteps(raw)
	if err != nil || !got[0].RouteByInstructions || got[1].RouteByInstructions {
		t.Fatalf("DecodeSteps(%s) = %+v, %v", raw, got, err)
	}
}

// Only the handler who moves the issue on is told how to pick its next
// status; an observer, a run whose step was moved, and a terminal status all
// leave the status alone (MUL-11131).
func TestStatusMapGivesTheRoutingRuleOnlyToWhoeverMovesTheIssue(t *testing.T) {
	for name, edit := range map[string]func(*BriefInput){
		"observer":   func(in *BriefInput) { in.Observer = true },
		"step moved": func(in *BriefInput) { in.BoundStep = "in_progress" },
		"terminal": func(in *BriefInput) {
			in.EffectiveStatus = func(key string) string {
				if key == "in_review" {
					return "cancelled"
				}
				return key
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := routedByInstructions()
			in.StatusKey = "in_review"
			edit(&in)
			brief := Brief(in)
			if strings.Contains(brief, routeByInstructionsRule) {
				t.Fatalf("brief tells a reader who must not move the issue how to route it:\n%s", brief)
			}
			if !strings.Contains(brief, "    Routes: by its step instructions.\n") {
				t.Fatalf("brief is missing the step's routing:\n%s", brief)
			}
		})
	}
}

func TestBriefMarksAReferenceTheWorkflowDropped(t *testing.T) {
	in := routedByInstructions()
	in.StatusKey = "in_review"
	for i, s := range in.Workflow.Steps {
		if s.StatusKey == "in_review" {
			in.Workflow.Steps[i].Instructions = "UI changes go to {{status:design}}."
		}
	}
	if brief := Brief(in); !strings.Contains(brief, "> UI changes go to `design` (not in this workflow, unavailable).\n") {
		t.Fatalf("brief does not mark the dropped status:\n%s", brief)
	}
}

func TestValidateHandoffRejectsAReferenceOutsideTheWorkflow(t *testing.T) {
	def := routedByInstructions().Workflow
	step := Step{StatusKey: "in_review", Handler: Handler{Type: HandlerAgent, ID: testAgentID}, Instructions: "Go to {{status:design}}."}
	if err := ValidateHandoff(step, def); err == nil || !strings.Contains(err.Error(), `"design"`) {
		t.Fatalf("ValidateHandoff = %v, want the dropped reference named", err)
	}
	step.Instructions = "Go to {{status:qa}}."
	if err := ValidateHandoff(step, def); err != nil {
		t.Fatalf("ValidateHandoff = %v, want a listed reference accepted", err)
	}
}
