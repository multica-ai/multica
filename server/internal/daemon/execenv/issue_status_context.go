package execenv

import (
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/internal/issuestatus"
)

// IssueStatusContext carries the issue- and workspace-level status facts that
// used to be branched into the cached runtime brief. They now travel in the
// per-turn `## Issue Status` block so the brief stays byte-identical across
// issues, workflows, custom status catalogs and squad roles (MUL-5377).
type IssueStatusContext struct {
	HasProjectWorkflow       bool
	ProjectWorkflowStatusMap bool
	IssueStatuses            []IssueStatusForEnv
	IssueStatusesOmitted     int
	ParkedStatusKeys         *[]string
	IsSquadLeader            bool
}

// IssueStatusContextFromTaskContext pulls the status facts out of the task
// context the daemon already builds for a claim.
func IssueStatusContextFromTaskContext(ctx TaskContextForEnv) IssueStatusContext {
	return IssueStatusContext{
		HasProjectWorkflow:       ctx.HasProjectWorkflow,
		ProjectWorkflowStatusMap: ctx.ProjectWorkflowStatusMap,
		IssueStatuses:            ctx.IssueStatuses,
		IssueStatusesOmitted:     ctx.IssueStatusesOmitted,
		ParkedStatusKeys:         ctx.ParkedStatusKeys,
		IsSquadLeader:            ctx.IsSquadLeader,
	}
}

// BuildIssueStatusContextBlock renders the per-turn status block. Every
// issue-bound run gets one: a project-workflow run gets the workflow rules that
// override the brief's built-in moves, while any other run gets the workspace's
// valid status list (custom catalog or built-in enumeration), its parking
// semantics, and the leader-specific status rule.
func BuildIssueStatusContextBlock(ctx TaskContextForEnv) string {
	c := IssueStatusContextFromTaskContext(ctx)
	var b strings.Builder
	b.WriteString("## Issue Status\n\n")
	if c.HasProjectWorkflow {
		if c.ProjectWorkflowStatusMap {
			writeIssueStatusRulesForStatusMap(&b, c)
		} else {
			writeIssueStatusRulesForWorkflow(&b, c)
		}
	} else {
		writeIssueStatusCatalog(&b, c)
		if c.IsSquadLeader {
			b.WriteString("- Squad leader: dispatching members is not delivery — a dispatch turn leaves the parent `in_progress`, and it moves to `in_review` only on the later turn (a member update or stage-barrier re-trigger) where you confirm the overall goal is met.\n")
		}
	}
	writeIssueStatusParkingLine(&b, c.ParkedStatusKeys)
	return b.String()
}

// writeIssueStatusRulesForWorkflow renders the status rules for a project
// workflow whose [Project workflow] block carries per-step commands. The
// runtime brief keeps its built-in rules, so this block explicitly overrides
// them; the workflow may reject in_progress / in_review and entering a step
// that hands off reassigns the issue (MUL-8145).
func writeIssueStatusRulesForWorkflow(b *strings.Builder, c IssueStatusContext) {
	b.WriteString("**Issue status — this issue follows its project workflow** (skip any status call your Agent Identity forbids)\n\n")
	b.WriteString("This workflow replaces the built-in `in_progress` / `in_review` / `blocked` rules in the runtime brief: ignore them for this issue. `[Project workflow]` in the per-turn message is this issue's status contract: its statuses, the step it is at, and the commands that finish that step. Move this issue only with its commands.\n\n")
	b.WriteString("- You finished the work of your step → run its Step done command. Entering a step that hands off reassigns the issue and starts that handler's run.\n")
	b.WriteString("- What you received needs rework at an earlier step → run its Needs changes command, when it has one.\n")
	b.WriteString("- The issue's work continues beyond this turn — you dispatched sub-issues, or delivered one part with more underway → leave it at its current step.\n")
	b.WriteString("- You cannot proceed without something you are missing → follow its Can't proceed line, and post a comment explaining the blocker unless your Agent Identity forbids issue comments.\n")
	if c.IsSquadLeader {
		b.WriteString("- Squad leader: dispatching members is not delivery — a dispatch turn leaves the parent at its current step, and you run Step done only on the later turn (a member update or stage-barrier re-trigger) where you confirm the overall goal is met.\n")
	}
	b.WriteString(issueStatusClosedRule)
	b.WriteString(issueStatusNoWriteRule)
}

// writeIssueStatusRulesForStatusMap renders the rules for a status-map project
// workflow (MUL-9913): the [Project workflow] block says what each status means
// and who entering it hands off to, and the agent sets the one that matches
// where the issue stands.
func writeIssueStatusRulesForStatusMap(b *strings.Builder, c IssueStatusContext) {
	b.WriteString("**Issue status — this issue follows its project workflow** (skip any status call your Agent Identity forbids)\n\n")
	b.WriteString("This workflow replaces the built-in `in_progress` / `in_review` / `blocked` rules in the runtime brief: ignore them for this issue. `[Project workflow]` is this issue's status map. When your work changes where the issue stands, set the status whose meaning matches.\n\n")
	b.WriteString("- Entering a status that hands off reassigns the issue and starts its handler's run: go there only once your part is done. A status you handle starts your run by itself — add no wakeup for that. A status without a handler hands nothing off: the work stays yours until it is delivered or reaches one that does.\n")
	b.WriteString("- At a step you handle, follow its Routes line. Otherwise, delivered work goes to the status meaning delivered; leave done-category statuses to a human unless Routes leads there or the map has no delivered status.\n")
	b.WriteString(issueStatusClosedRuleStatusMap)
	b.WriteString("- Work continues beyond this turn → leave the status.\n")
	b.WriteString("- You cannot proceed without something you are missing → comment what is missing, then: at a done- or closed-category status, its send-back route if it has one; elsewhere `blocked` when the map has it, else your step's send-back route when it has one.\n")
	if c.IsSquadLeader {
		b.WriteString("- Squad leader: dispatching members is not delivery — move the parent on only on a later turn that confirms the current step's goal is met.\n")
	}
	b.WriteString(issueStatusNoWriteRule)
}

// writeIssueStatusCatalog renders the status command with this workspace's
// valid statuses. The brief carries only a stable pointer; the catalog itself
// moved here because its custom entries are workspace configuration and would
// otherwise split the cached brief prefix across workspaces.
//
// Each line leads with the category name as PLAIN TEXT, not a code token.
// Three of the four category names — unstarted, started, closed — are not
// status keys at all: ValidateKey reserves them, so no catalog row can hold
// one, and Resolve returns ErrUnknownStatus. `done` is the exception, being
// both a lifecycle category and a built-in key (MUL-7379).
//
// Name/description are user-authored and pass through sanitizeNameForBriefMarkdown;
// keys pass sanitizeBriefCodeToken as defense-in-depth, and an entry whose key
// fails it is dropped rather than rendered mangled.
func writeIssueStatusCatalog(b *strings.Builder, c IssueStatusContext) {
	if len(c.IssueStatuses) == 0 {
		b.WriteString(builtInIssueStatusLine)
		return
	}
	byCategory := make(map[string][]IssueStatusForEnv, len(briefStatusCategoryOrder))
	unknownCategories := 0
	for _, s := range c.IssueStatuses {
		if sanitizeBriefCodeToken(s.Key) == "" {
			continue
		}
		category, ok := issuestatus.ParseCategory(s.Category)
		if !ok {
			unknownCategories++
			continue
		}
		byCategory[category] = append(byCategory[category], s)
	}
	b.WriteString("- `multica issue status <id> <status>` — flip status. Available statuses by lifecycle category:\n")
	for _, category := range briefStatusCategoryOrder {
		customs := byCategory[category]
		fmt.Fprintf(b, "  - %s category: `%s` (built-in)", category, strings.Join(issuestatus.BehaviorsForCategory(category), "`, `"))
		for _, s := range customs {
			name := sanitizeNameForBriefMarkdown(s.Name)
			desc := sanitizeNameForBriefMarkdown(s.Description)
			fmt.Fprintf(b, ", `%s`", sanitizeBriefCodeToken(s.Key))
			parkedTag := ""
			if s.ParksAgent {
				parkedTag = " [parked]"
			}
			switch {
			case name != "" && desc != "":
				fmt.Fprintf(b, " (%s — %s)%s", name, desc, parkedTag)
			case name != "":
				fmt.Fprintf(b, " (%s)%s", name, parkedTag)
			case parkedTag != "":
				b.WriteString(parkedTag)
			}
		}
		b.WriteString("\n")
	}
	// Count only otherwise renderable entries, without echoing untrusted
	// category values or conflating these omissions with the server's cap.
	if unknownCategories > 0 {
		fmt.Fprintf(b, "  - Custom statuses omitted due to unrecognized categories: %d.\n", unknownCategories)
	}
	if c.IssueStatusesOmitted > 0 {
		fmt.Fprintf(b, "  - …and %d more custom statuses not listed; an invalid status errors with the full valid list.\n", c.IssueStatusesOmitted)
	}
}

// issueStatusCatalogBridgeRule distinguishes exact built-in keys from lifecycle
// categories. It is emitted once in every brief now (it is true with or without
// a custom catalog) so the brief cannot split on whether custom statuses exist.
const issueStatusCatalogBridgeRule = "- The status keys named in the rules above are exact built-in keys, not lifecycle categories. Custom statuses share lifecycle semantics only, not built-in automation behavior.\n"

// writeIssueStatusParkingLine renders this workspace's sub-issue parking
// semantics in the per-turn status block so the brief's Sub-issue Creation
// section stays byte-identical across workspaces (MUL-11419).
func writeIssueStatusParkingLine(b *strings.Builder, parked *[]string) {
	if parked == nil {
		b.WriteString("- Sub-issue parking: `--status backlog` parks a child for later promotion.\n")
		return
	}
	if len(*parked) == 0 {
		b.WriteString("- Sub-issue parking: no status parks agents (`backlog` auto-starts in this workspace); `--no-start` only suppresses the current write.\n")
		return
	}
	sanitized := make([]string, 0, len(*parked))
	for _, k := range *parked {
		if tok := sanitizeBriefCodeToken(k); tok != "" {
			sanitized = append(sanitized, "`"+tok+"`")
		}
	}
	if len(sanitized) == 0 {
		b.WriteString("- Sub-issue parking: no valid parked status is configured; `--no-start` only suppresses the current write.\n")
		return
	}
	fmt.Fprintf(b, "- Sub-issue parking: parked statuses (%s) hold a child for parent review before promotion; `--no-start` only suppresses the current write, not later stage/blocker unblocks.\n", strings.Join(sanitized, ", "))
}
