package execenv

import (
	"strings"
	"testing"
)

// The built-in status rules a project workflow replaces stay in the cached
// brief, because they are global platform rules; the per-turn `## Issue Status`
// block carries the workflow-specific override.
var builtInStatusRules = []string{
	"set `in_progress` FIRST",
	"always lands here",
	"→ `in_review`",
	"5. Before exiting, confirm the status still matches where things actually stand.",
}

// TestBriefIsByteIdenticalAcrossIssueStatusVariants pins MUL-5377 for the
// issue-level status/workflow/squad switches: the same agent on different
// issues must render the same cached brief. The variants now travel in the
// per-turn context block.
func TestBriefIsByteIdenticalAcrossIssueStatusVariants(t *testing.T) {
	t.Parallel()
	catalog := []IssueStatusForEnv{{Key: "code_review", Name: "Code review", Category: "in_review"}}
	base := TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve"}
	variants := map[string]TaskContextForEnv{
		"no workflow":        base,
		"workflow":           withWorkflow(base),
		"status map":         withWorkflowMap(base),
		"squad leader":       func() TaskContextForEnv { c := base; c.IsSquadLeader = true; return c }(),
		"custom catalog":     func() TaskContextForEnv { c := base; c.IssueStatuses = catalog; return c }(),
		"parked keys":        func() TaskContextForEnv { c := base; k := []string{"backlog"}; c.ParkedStatusKeys = &k; return c }(),
		"workflow + leader":  withWorkflowMap(func() TaskContextForEnv { c := base; c.IsSquadLeader = true; return c }()),
		"workflow + catalog": withWorkflow(func() TaskContextForEnv { c := base; c.IssueStatuses = catalog; return c }()),
		"comment-triggered":  func() TaskContextForEnv { c := base; c.TriggerCommentID = "c-1"; return c }(),
	}
	want := buildMetaSkillContent("claude", base)
	for name, ctx := range variants {
		if got := buildMetaSkillContent("claude", ctx); got != want {
			t.Errorf("%s brief differs from the base brief — issue-level state leaked into messages[0]:\n%s", name, firstBriefDiff(want, got))
		}
	}
}

func withWorkflow(c TaskContextForEnv) TaskContextForEnv {
	c.HasProjectWorkflow = true
	return c
}

func withWorkflowMap(c TaskContextForEnv) TaskContextForEnv {
	c.HasProjectWorkflow = true
	c.ProjectWorkflowStatusMap = true
	return c
}

// TestWorkflowStatusBlockOverridesBuiltInRules pins the other half: the
// built-in rules remain in the brief, and the per-turn block explicitly tells a
// workflow issue to ignore them and follow [Project workflow].
func TestWorkflowStatusBlockOverridesBuiltInRules(t *testing.T) {
	t.Parallel()
	catalog := []IssueStatusForEnv{{Key: "code_review", Name: "Code review", Category: "in_review"}}
	for name, ctx := range map[string]TaskContextForEnv{
		"agent":                withWorkflow(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve"}),
		"squad leader":         withWorkflow(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve", IsSquadLeader: true}),
		"custom catalog":       withWorkflow(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve", IssueStatuses: catalog}),
		"comment-triggered":    withWorkflow(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve", TriggerCommentID: "c-1"}),
		"leader with comments": withWorkflow(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve", IsSquadLeader: true, TriggerCommentID: "c-1"}),
	} {
		out := BuildIssueStatusContextBlock(ctx)
		for _, want := range []string{
			"## Issue Status",
			"**Issue status — this issue follows its project workflow**",
			"replaces the built-in `in_progress` / `in_review` / `blocked` rules in the runtime brief: ignore them for this issue",
			"Move this issue only with its commands.",
			"run its Step done command",
			"--duplicate-of",
			"questions, discussion, and acknowledgements never touch status",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: workflow status block missing %q\n---\n%s", name, want, out)
			}
		}
		// No status key list competes with [Project workflow]: neither the
		// built-in line nor the custom catalog.
		for _, list := range []string{"(todo / in_progress", "Available statuses by lifecycle category", "`later`", "`code_review`"} {
			if strings.Contains(out, list) {
				t.Errorf("%s: workflow status block still lists statuses (%q)", name, list)
			}
		}
		if got := strings.Count(out, "**Issue status"); got != 1 {
			t.Errorf("%s: status block has %d issue-status sections, want 1", name, got)
		}
	}
}

func TestWorkflowStatusBlockKeepsSquadLeaderDispatchRule(t *testing.T) {
	t.Parallel()
	leader := BuildIssueStatusContextBlock(withWorkflow(TaskContextForEnv{IssueID: "issue-1", IsSquadLeader: true}))
	if !strings.Contains(leader, "a dispatch turn leaves the parent at its current step, and you run Step done only on the later turn") {
		t.Errorf("leader workflow status block must keep dispatch-is-not-delivery in workflow terms\n---\n%s", leader)
	}
	member := BuildIssueStatusContextBlock(withWorkflow(TaskContextForEnv{IssueID: "issue-1"}))
	if strings.Contains(member, "Squad leader:") {
		t.Errorf("non-leader workflow status block must not carry the squad leader bullet")
	}
}

// The built-in brief rules remain without a workflow; the per-turn status
// block lists the issue's actual catalog instead of replacing the brief.
func TestBriefWithoutProjectWorkflowKeepsBuiltInStatusRules(t *testing.T) {
	t.Parallel()
	out := buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve"})
	for _, want := range []string{"set `in_progress` FIRST", "always lands here", "5. Before exiting, confirm the status still matches where things actually stand."} {
		if !strings.Contains(out, want) {
			t.Errorf("brief without a workflow lost built-in rule %q", want)
		}
	}
	for _, leak := range []string{"[Project workflow]", "follows its project workflow"} {
		if strings.Contains(out, leak) {
			t.Errorf("brief without a workflow must not mention %q", leak)
		}
	}
}

// A status-map [Project workflow] block lists no commands (MUL-9913): the
// per-turn block states how to choose from the map instead and overrides the
// brief's built-in moves.
func TestStatusMapBlockStatesTheMapRules(t *testing.T) {
	t.Parallel()
	catalog := []IssueStatusForEnv{{Key: "wont_fix", Name: "Won't Fix", Category: "closed"}}
	for name, ctx := range map[string]TaskContextForEnv{
		"squad leader":   withWorkflowMap(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve", IsSquadLeader: true}),
		"custom catalog": withWorkflowMap(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve", IssueStatuses: catalog}),
		"agent":          withWorkflowMap(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve"}),
	} {
		out := BuildIssueStatusContextBlock(ctx)
		for _, want := range []string{
			"## Issue Status",
			"**Issue status — this issue follows its project workflow**",
			"replaces the built-in `in_progress` / `in_review` / `blocked` rules in the runtime brief: ignore them for this issue",
			"`[Project workflow]` is this issue's status map.",
			"Entering a status that hands off reassigns the issue and starts its handler's run",
			"A status without a handler hands nothing off: the work stays yours",
			"At a step you handle, follow its Routes line.",
			"leave done-category statuses to a human unless Routes leads there",
			"comment why first, then a closed-category status from the map that fits.",
			"A duplicate → the same comment, then always `cancelled` with `--duplicate-of <original>`",
			"add no wakeup for that",
			"at a done- or closed-category status, its send-back route if it has one; elsewhere `blocked` when the map has it, else your step's send-back route when it has one",
			"--duplicate-of",
			"questions, discussion, and acknowledgements never touch status",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: status-map block missing %q\n---\n%s", name, want, out)
			}
		}
		// The command form's wording would point at lines the map lacks.
		// The map is the only status list, and no built-in key is named.
		for _, stale := range []string{
			"Step done", "Needs changes", "Can't proceed  →", "Move this issue only with its commands", "statuses and commands are in",
			"`wont_fix`", "when there are no custom statuses",
		} {
			if strings.Contains(out, stale) {
				t.Errorf("%s: status-map block carries %q", name, stale)
			}
		}
		if got := strings.Count(out, "**Issue status"); got != 1 {
			t.Errorf("%s: status block has %d issue-status sections, want 1", name, got)
		}
	}
	leader := BuildIssueStatusContextBlock(withWorkflowMap(TaskContextForEnv{IssueID: "issue-1", IsSquadLeader: true}))
	if !strings.Contains(leader, "dispatching members is not delivery — move the parent on only on a later turn") {
		t.Errorf("leader status-map block must keep dispatch-is-not-delivery\n---\n%s", leader)
	}
}

// The status map flag only applies with a workflow block, and an issue
// without one picks closed statuses by the catalog form of the rule.
func TestStatusMapFlagNeedsAWorkflowAndKeepsTheClosedRule(t *testing.T) {
	t.Parallel()
	plain := buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1", ProjectWorkflowStatusMap: true})
	if plain != buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1"}) {
		t.Fatal("the status map flag must not change a brief without a project workflow")
	}
	if !strings.Contains(plain, issueStatusClosedRule) {
		t.Errorf("brief without a workflow must carry the closed-status rule\n---\n%s", plain)
	}
	if block := BuildIssueStatusContextBlock(TaskContextForEnv{IssueID: "issue-1", ProjectWorkflowStatusMap: true}); strings.Contains(block, "status map") {
		t.Errorf("status map flag without a workflow must not render map rules:\n%s", block)
	}
}

// TestBriefWithProjectWorkflowKeepsBuiltInRulesButStatusBlockOverrides pins the
// split: the brief keeps the global built-in rules (no byte split on workflow),
// while the per-turn block explicitly overrides them for this issue.
func TestBriefWithProjectWorkflowKeepsBuiltInRulesButStatusBlockOverrides(t *testing.T) {
	t.Parallel()
	ctx := withWorkflow(TaskContextForEnv{IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve"})
	brief := buildMetaSkillContent("claude", ctx)
	for _, rule := range builtInStatusRules {
		if !strings.Contains(brief, rule) {
			t.Errorf("workflow brief lost the global built-in rule %q", rule)
		}
	}
	for _, workflowOnly := range []string{"**Issue status — this issue follows its project workflow**", "Move this issue only with its commands."} {
		if strings.Contains(brief, workflowOnly) {
			t.Errorf("workflow brief leaked per-issue workflow text %q", workflowOnly)
		}
	}
}
