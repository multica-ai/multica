package execenv

import (
	"strings"
	"testing"
)

// TestBriefStatusRulesPerWorkflow: a project workflow replaces the built-in
// status rules (MUL-8145). A built-in key left behind moves the issue into a
// step that hands it to someone else, and a second status list competes with
// the [Project workflow] block.
func TestBriefStatusRulesPerWorkflow(t *testing.T) {
	t.Parallel()
	catalog := []IssueStatusForEnv{{Key: "wont_fix", Name: "Won't Fix", Category: "closed"}}
	// Spelled out instead of reusing the brief's constants, so a mistyped flag
	// or a dropped rule fails here.
	const (
		duplicateCommand = "`multica issue status <id> cancelled --duplicate-of <original>`"
		duplicateRule    = "always `cancelled` with `--duplicate-of <original>`"
		closedBuiltIn    = "a status in the closed category that fits (`cancelled`"
		closedFromMap    = "a closed-category status from the map"
	)
	builtIn := []string{"`in_progress`", "`in_review`"}
	workflow := []string{"[Project workflow]"}
	// The command form names its commands; the map form lists none (MUL-9913).
	commands := []string{"Step done command", "Needs changes command", "Can't proceed line"}

	for _, tc := range []struct {
		name               string
		workflow, mapped   bool
		want, deny         []string
		withCatalog        []string
		withCatalogMissing []string
	}{
		{name: "built-in", want: append([]string{closedBuiltIn, duplicateRule}, builtIn...), deny: append(workflow, commands...),
			withCatalog: []string{"`wont_fix`", catalogBridgeBullet}},
		// The map flag means nothing without a workflow.
		{name: "map flag alone", mapped: true, want: append([]string{closedBuiltIn, duplicateRule}, builtIn...), deny: append(workflow, commands...),
			withCatalog: []string{"`wont_fix`", catalogBridgeBullet}},
		{name: "commands", workflow: true, want: append(workflow, commands...), deny: append(builtIn, closedBuiltIn, closedFromMap),
			withCatalogMissing: []string{"`wont_fix`", catalogBridgeBullet}},
		{name: "status map", workflow: true, mapped: true, want: append(workflow, closedFromMap, duplicateRule, "Routes line", "status map is in"),
			deny:               append(append(builtIn, commands...), closedBuiltIn),
			withCatalogMissing: []string{"`wont_fix`", catalogBridgeBullet}},
	} {
		for _, leader := range []bool{false, true} {
			for _, statuses := range [][]IssueStatusForEnv{nil, catalog} {
				brief := buildMetaSkillContent("claude", TaskContextForEnv{
					IssueID: "issue-1", IsSquadLeader: leader, IssueStatuses: statuses,
					HasProjectWorkflow: tc.workflow, ProjectWorkflowStatusMap: tc.mapped,
				})
				want := append([]string{"acknowledgements never touch status", "skip any status call your Agent Identity forbids", duplicateCommand}, tc.want...)
				deny := append([]string(nil), tc.deny...)
				if statuses != nil {
					want, deny = append(want, tc.withCatalog...), append(deny, tc.withCatalogMissing...)
				} else {
					deny = append(deny, catalogBridgeBullet)
				}
				// A leader that dispatched work has not delivered it.
				if dispatch := "- Squad leader: dispatching members is not delivery"; leader {
					want = append(want, dispatch)
				} else {
					deny = append(deny, dispatch)
				}
				assertBrief(t, brief, want, deny)
				if got := strings.Count(brief, "**Issue status"); got != 1 {
					t.Errorf("%d issue-status sections, want 1", got)
				}
				if t.Failed() {
					t.Fatalf("workflow=%s leader=%v catalog=%v", tc.name, leader, statuses != nil)
				}
			}
		}
	}
}

// TestSubIssueParkingFollowsTheWorkspace: a status parks a child only when the
// workspace says so. Naming one that starts the agent launches work that was
// meant to wait for review.
func TestSubIssueParkingFollowsTheWorkspace(t *testing.T) {
	t.Parallel()
	const backlogParks, parked = "`--status backlog` parks it", "parked statuses ("
	for _, tc := range []struct {
		name       string
		keys       *[]string
		want, deny []string
	}{
		{"old server", nil, []string{backlogParks}, []string{parked}},
		{"some", &[]string{"backlog", "bad key!", "icebox"}, []string{parked + "`backlog`, `icebox`)"}, []string{backlogParks, "bad key"}},
		{"none", &[]string{}, []string{"`backlog`, which auto-starts"}, []string{backlogParks, parked}},
		{"only invalid keys", &[]string{"bad key!"}, []string{"unassigned"}, []string{backlogParks, parked, "bad key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			brief := buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1", ParkedStatusKeys: tc.keys})
			assertBrief(t, briefSection(t, brief, "## Sub-issue Creation"), append(tc.want, "`--status todo`", "`--stage <N>`"), tc.deny)
		})
	}
}
