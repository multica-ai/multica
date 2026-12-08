package execenv

import (
	"strings"
	"testing"
)

// TestClassifyTask pins the precedence rule on classifyTask. All four
// kinds plus tiebreak cases for safety.
func TestClassifyTask(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		ctx  TaskContextForEnv
		want taskKind
	}{
		{"chat", TaskContextForEnv{ChatSessionID: "c"}, kindChat},
		{"quick-create", TaskContextForEnv{QuickCreatePrompt: "p"}, kindQuickCreate},
		{"autopilot", TaskContextForEnv{AutopilotRunID: "r"}, kindAutopilotRunOnly},
		{"issue-comment-triggered", TaskContextForEnv{IssueID: "i", TriggerCommentID: "c"}, kindIssue},
		{"issue-assignment-triggered", TaskContextForEnv{IssueID: "i"}, kindIssue},
		{"issue-bare", TaskContextForEnv{}, kindIssue},
		{"tiebreak-chat-vs-quick", TaskContextForEnv{ChatSessionID: "c", QuickCreatePrompt: "p"}, kindChat},
		{"tiebreak-quick-vs-autopilot", TaskContextForEnv{QuickCreatePrompt: "p", AutopilotRunID: "r"}, kindQuickCreate},
		{"tiebreak-autopilot-vs-comment", TaskContextForEnv{AutopilotRunID: "r", IssueID: "i", TriggerCommentID: "c"}, kindAutopilotRunOnly},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyTask(tc.ctx); got != tc.want {
				t.Errorf("classifyTask: got %d, want %d", got, tc.want)
			}
		})
	}
}

// TestTaskKindHasIssueContext pins the predicate that gates Project
// Context / Sub-issue Creation in the slim dispatcher.
func TestTaskKindHasIssueContext(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind taskKind
		want bool
	}{
		{kindIssue, true},
		{kindAutopilotRunOnly, false},
		{kindQuickCreate, false},
		{kindChat, false},
	}
	for _, tc := range cases {
		if got := tc.kind.hasIssueContext(); got != tc.want {
			t.Errorf("kind=%d hasIssueContext: got %v, want %v", tc.kind, got, tc.want)
		}
	}
}

// TestBuildMetaSkillContentBriefContent pins that buildMetaSkillContent
// renders the (now sole) brief: the `issue get` one-liner is present and
// the retired legacy verbose description is not.
func TestBuildMetaSkillContentBriefContent(t *testing.T) {
	t.Parallel()

	out := buildMetaSkillContent("claude", TaskContextForEnv{
		IssueID:          "issue-1",
		TriggerCommentID: "comment-1",
		AgentName:        "Eve",
		AgentID:          "eve-1",
	})

	if !strings.Contains(out, "- `multica issue get <id> --output json` — full issue.\n") {
		t.Errorf("brief is missing the `issue get` one-liner\n---\n%s", out)
	}
	if strings.Contains(out, "Get full issue details.") {
		t.Errorf("brief still carries the retired legacy `issue get` description\n---\n%s", out)
	}
}

// TestBuildMetaSkillContentDocsFollowFlag pins that the `multica doc` command,
// the Docs SSOT boundary in ## Output, and the mention://doc form reach the
// brief only when the claim says the server serves Docs, so an older server
// with Docs off never points agents at it.
func TestBuildMetaSkillContentDocsFollowFlag(t *testing.T) {
	t.Parallel()

	for _, enabled := range []bool{false, true} {
		out := buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1", DocsEnabled: enabled})
		for _, line := range []string{
			"`multica doc list|search|get|edit|update|move|history|restore|comment|folder`",
			"mention://doc/<doc-id>",
			"Workspace Docs are the shared knowledge base (SSOT)",
			"Only run `multica doc create` or `multica doc folder create` when the user or task instructions (issue, comment, or autopilot prompt) explicitly ask for one",
			"Creating a doc or folder (`doc create`, `doc folder create`): follow the Workspace Docs rule under `## Output`.",
		} {
			if got := strings.Contains(out, line); got != enabled {
				t.Errorf("DocsEnabled=%v: brief contains %q = %v\n---\n%s", enabled, line, got, out)
			}
		}
		// The creation rule lives once, under ## Output; the command line only
		// points at it, so a second copy is drift waiting to happen.
		if enabled {
			if n := strings.Count(out, "Only run `multica doc create`"); n != 1 {
				t.Errorf("Docs creation rule appears %d times, want 1\n---\n%s", n, out)
			}
		}
		if got := strings.Contains(out, "deliver those in your comment on the issue instead"); got != enabled {
			t.Errorf("DocsEnabled=%v: issue Docs boundary points at the comment = %v\n---\n%s", enabled, got, out)
		}
		// MUL-10694: long deliverables stay in the comment body, where they
		// can be annotated and searched, not in a `.md` attachment.
		if strings.Contains(out, "<name>.md") {
			t.Errorf("DocsEnabled=%v: issue brief routes long output to a Markdown attachment\n---\n%s", enabled, out)
		}
	}

	// Run-only autopilot Output is text-only: its Docs boundary must stay
	// present without pointing the agent at an issue comment.
	apOut := buildMetaSkillContent("claude", TaskContextForEnv{AutopilotRunID: "run-1", DocsEnabled: true})
	if !strings.Contains(apOut, "Workspace Docs are the shared knowledge base (SSOT)") {
		t.Errorf("run-only autopilot brief missing Docs SSOT boundary\n---\n%s", apOut)
	}
	if strings.Contains(apOut, "on the issue instead") {
		t.Errorf("run-only autopilot brief must not suggest issue delivery\n---\n%s", apOut)
	}

	// The `multica doc` command line points at the Output rule, so every kind
	// that lists the command must carry the rule, pointing at its own surface.
	for name, tc := range map[string]struct {
		ctx  TaskContextForEnv
		hint string
	}{
		"chat":        {TaskContextForEnv{ChatSessionID: "c-1", DocsEnabled: true}, "deliver those in your reply in this chat instead"},
		"doc-comment": {TaskContextForEnv{DocID: "doc-1", DocsEnabled: true}, "deliver those in your reply in this discussion instead"},
	} {
		out := buildMetaSkillContent("claude", tc.ctx)
		for _, want := range []string{"Workspace Docs are the shared knowledge base (SSOT)", tc.hint} {
			if !strings.Contains(out, want) {
				t.Errorf("%s brief missing %q\n---\n%s", name, want, out)
			}
		}
	}
}

// TestBuildMetaSkillContentIssueBodyFormatting pins the shared issue-body
// hierarchy rule across every task kind that can author an issue.
func TestBuildMetaSkillContentIssueBodyFormatting(t *testing.T) {
	t.Parallel()

	fixtures := map[string]TaskContextForEnv{
		"issue":        {IssueID: "i-1"},
		"autopilot":    {AutopilotRunID: "r-1"},
		"quick-create": {QuickCreatePrompt: "create an issue"},
		"chat":         {ChatSessionID: "c-1"},
	}

	for name, ctx := range fixtures {
		name, ctx := name, ctx
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := buildMetaSkillContent("codex", ctx)
			for _, want := range []string{
				"## Issue Body Formatting",
				"An issue title already serves as its H1.",
				// The rule covers BOTH surfaces: `description` is the CLI/API
				// field name, `body` the UI term — the alias is a cross-surface
				// mapping, not prose (MUL-5442 stage-1 review).
				"do not add a Markdown H1 (`# ...`) to an issue body or description",
				"start with prose or `##` subheadings",
				"Only add an H1 when the user specifically requests one",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("brief is missing issue-body formatting guidance %q\n---\n%s", want, out)
				}
			}
		})
	}
}

// TestBuildMetaSkillContentSlimKindMatrix locks in which sections the
// slim brief emits per task kind, machine-checking the matrix documented
// on `buildMetaSkillContentSlim`. Heading is matched as a discrete line
// (preceded by newline + followed by newline) so inline references like
// "see ## Comment Formatting" do not trip the absence assertions.
func TestBuildMetaSkillContentSlimKindMatrix(t *testing.T) {

	baseRepo := []RepoContextForEnv{{URL: "https://example.com/x.git", Description: "x"}}
	baseSkill := []SkillContextForEnv{{Name: "skill-x", Description: "x"}}

	type sectionCheck struct {
		heading  string
		mustHave map[taskKind]bool
	}
	allKinds := map[taskKind]bool{
		kindIssue: true, kindAutopilotRunOnly: true,
		kindQuickCreate: true, kindChat: true,
	}
	issueKinds := map[taskKind]bool{kindIssue: true}
	checks := []sectionCheck{
		{"# Multica Agent Runtime", allKinds},
		{"## Background Task Safety", allKinds},
		{"## Agent Identity", allKinds},
		{"## Available Commands", allKinds},
		{"## Issue Body Formatting", allKinds},
		{"### Workflow", allKinds},
		{"## Important: Always Use the `multica` CLI", allKinds},
		{"## Output", allKinds},
		{"## Comment Formatting", issueKinds},
		{"## Repositories", map[taskKind]bool{
			kindIssue: true, kindAutopilotRunOnly: true, kindChat: true,
		}},
		{"## Instruction Precedence", issueKinds},
		{"## Sub-issue Creation", issueKinds},
		// Quick-create included: it used to be skipped here and carry its own
		// copy in issue_context.md, which nothing read. One index, one place.
		{"## Skills", allKinds},
		{"## Mentions", issueKinds},
		{"## Attachments", issueKinds},
	}

	fixtures := map[taskKind]TaskContextForEnv{
		kindChat: {ChatSessionID: "c-1", AgentName: "Eve", AgentID: "eve-1",
			Repos: baseRepo, AgentSkills: baseSkill},
		kindQuickCreate: {QuickCreatePrompt: "p", AgentName: "Eve", AgentID: "eve-1",
			Repos: baseRepo, AgentSkills: baseSkill},
		kindAutopilotRunOnly: {AutopilotRunID: "r-1", AgentName: "Eve", AgentID: "eve-1",
			Repos: baseRepo, AgentSkills: baseSkill},
		kindIssue: {IssueID: "i-1", AgentName: "Eve", AgentID: "eve-1",
			Repos: baseRepo, AgentSkills: baseSkill},
	}

	for kind, ctx := range fixtures {
		out := buildMetaSkillContent("claude", ctx)
		for _, c := range checks {
			needle := "\n" + c.heading + "\n"
			firstLine := c.heading + "\n"
			present := strings.HasPrefix(out, firstLine) || strings.Contains(out, needle)
			want := c.mustHave[kind]
			if want && !present {
				t.Errorf("kind=%d: expected heading %q in slim brief", kind, c.heading)
			}
			if !want && present {
				t.Errorf("kind=%d: heading %q should NOT be in slim brief (matrix gating regression)", kind, c.heading)
			}
		}
	}
}

// TestBriefDueDateTeachesCalendarDayFormat pins the --due-date synopsis to
// the calendar-day format the server canonically accepts
// (util.ParseCalendarDate: YYYY-MM-DD; an RFC3339 value passes only at exact
// UTC midnight). MUL-5696 found the brief teaching `<RFC3339>` while the CLI
// help and the projects skill say YYYY-MM-DD, steering agents that computed a
// natural timestamp into 400s.
func TestBriefDueDateTeachesCalendarDayFormat(t *testing.T) {
	for name, ctx := range map[string]TaskContextForEnv{
		"issue":        {IssueID: "issue-1"},
		"quick-create": {QuickCreatePrompt: "create an issue"},
	} {
		out := buildMetaSkillContent("claude", ctx)
		if !strings.Contains(out, "--due-date <YYYY-MM-DD>") {
			t.Errorf("%s brief missing the calendar-day --due-date synopsis", name)
		}
		if strings.Contains(out, "--due-date <RFC3339>") {
			t.Errorf("%s brief still teaches --due-date <RFC3339>, which the server rejects except at UTC midnight (MUL-5696)", name)
		}
	}
}

// TestBriefOwnsAutopilotIssueCommandsGuard pins the guard's single emission
// point: the autopilot brief carries AutopilotIssueCommandsGuard, and the
// per-turn prompt defers to it (daemon.TestBuildPromptAutopilotRunOnly pins
// the deferral side). MUL-5696.
func TestBriefOwnsAutopilotIssueCommandsGuard(t *testing.T) {
	out := buildMetaSkillContent("claude", TaskContextForEnv{AutopilotRunID: "run-1"})
	if !strings.Contains(out, AutopilotIssueCommandsGuard) {
		t.Errorf("autopilot brief missing AutopilotIssueCommandsGuard — the per-turn prompt defers to this single emission point")
	}
}

// TestQuickCreateBriefOwnsRunAndOutputRules pins the brief as the single
// statement of how a quick-create run executes and what it prints (MUL-6984).
//
// The same five rules used to be written three times — the brief's Workflow
// section, the brief's ## Output section, and the per-turn prompt's "Output
// format" block — with two of the three copies in this very file. The brief is
// the copy that survives, because its own contract is that these guardrails
// hold "even if the user message is missing"; the per-turn message now renders
// only the field VALUES the modal picked.
func TestQuickCreateBriefOwnsRunAndOutputRules(t *testing.T) {
	t.Parallel()

	out := buildMetaSkillContent("claude", TaskContextForEnv{
		QuickCreatePrompt: "create an issue about flaky tests",
		AgentName:         "Eve", AgentID: "eve-1",
	})

	for _, want := range []string{
		// exactly one create, no retry — a retry would duplicate the issue
		"Run exactly one `" + multicaCLICommand() + " issue create --output json` invocation",
		"Do not retry for any reason",
		// no issue to query, transition, or comment on
		"Do NOT call `multica issue get`, `multica issue status`, or `multica issue comment add`",
		// the success line, and the reason it must not be scraped or
		// prefix-guessed: workspaces set their own issue prefix, so a
		// successful create must not read as failed
		"`identifier` (preferred) or `id` (fallback)",
		"Created <identifier-or-id>: <title>",
		"never assume a workspace issue prefix such as `MUL-`",
		// failure path
		"exit with that error as the only output",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("quick-create brief missing rule %q\n---\n%s", want, out)
		}
	}

	// ## Output states where the output goes and how a FILE is delivered; the
	// rules themselves are stated once, above. A second copy here is what this
	// change removed.
	outputIdx := strings.Index(out, "## Output")
	if outputIdx < 0 {
		t.Fatalf("quick-create brief has no ## Output section\n---\n%s", out)
	}
	outputSection := out[outputIdx:]
	if !strings.Contains(outputSection, "**Delivering files here:**") {
		t.Errorf("## Output lost the file-delivery channel\n---\n%s", outputSection)
	}
	for _, banned := range []string{
		"Created <identifier-or-id>: <title>",
		"Do NOT call `multica issue comment add`",
	} {
		if strings.Contains(outputSection, banned) {
			t.Errorf("## Output restates workflow rule %q\n---\n%s", banned, outputSection)
		}
	}
}

// TestSlimQuickCreateAvailableCommands locks the minimal-variant content
// for quick-create's Available Commands: `issue create` present, every
// other Core command absent (the hard guardrails forbid the call).
func TestSlimQuickCreateAvailableCommands(t *testing.T) {

	out := buildMetaSkillContent("codex", TaskContextForEnv{
		QuickCreatePrompt: "create an issue about flaky tests",
		AgentName:         "Eve", AgentID: "eve-1",
	})

	for _, want := range []string{
		"## Available Commands",
		"multica issue create --title",
		"`multica --help`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("quick_create slim Available Commands missing %q", want)
		}
	}

	for _, banned := range []string{
		"multica issue get <id>",
		"multica issue comment list <issue-id>",
		"multica issue update <id>",
		"multica issue status <id> <status>",
		"multica issue comment add <issue-id>",
		"multica issue children <id>",
		"multica repo checkout <url>",
		"### Squad maintenance",
		"multica squad member set-role",
	} {
		if strings.Contains(out, banned) {
			t.Errorf("quick_create slim Available Commands should NOT advertise %q (hard guardrails forbid the call)", banned)
		}
	}
}

func TestAntigravityBackgroundTaskSafetyAllKinds(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]TaskContextForEnv{
		"comment":      {IssueID: "i", TriggerCommentID: "c"},
		"assignment":   {IssueID: "i"},
		"autopilot":    {AutopilotRunID: "r"},
		"quick-create": {QuickCreatePrompt: "p"},
		"chat":         {ChatSessionID: "c"},
	} {
		t.Run(name, func(t *testing.T) {
			agy := buildMetaSkillContent("antigravity", ctx)
			if !strings.Contains(agy, "yield the model subturn while waiting") ||
				strings.Contains(agy, "whatever a tool response promises") || strings.Contains(agy, "Never background-and-yield") {
				t.Fatal("Antigravity model-subturn contract missing or contradicted")
			}
			for _, provider := range []string{"claude", "codex", "codebuddy", "hermes"} {
				other := buildMetaSkillContent(provider, ctx)
				if !strings.Contains(other, "Never background-and-yield") || strings.Contains(other, "yield the model subturn") {
					t.Fatalf("%s inherited Antigravity's exception", provider)
				}
			}
		})
	}
}

// TestBackgroundTaskSafetySlimHardPins asserts the slim brief carries the
// same hardened Background Task Safety pins as the legacy brief (MUL-4140).
// The verbose path is covered by
// TestInjectRuntimeConfigBackgroundTaskSafetyProviderAgnostic; this locks
// the compressed slim path so a future slim-brief trim can't quietly drop
// the no-background-and-yield / no-"standing by" guardrails that address
// the MUL-4091 mechanism.
func TestBackgroundTaskSafetySlimHardPins(t *testing.T) {

	out := buildMetaSkillContent("claude", TaskContextForEnv{
		IssueID: "i-1", TriggerCommentID: "tc-1",
		AgentName: "Eve", AgentID: "eve-1",
	})

	for _, want := range []string{
		"## Background Task Safety",
		// MUL-5442 judgment rewrite (owner-authorized pin renegotiation): the
		// section now states the one platform fact, the external-systems/CI
		// boundary with its single exception, and the review-locked
		// persistent-service contract. Enforcement-detail pins that only
		// restated derivations of the platform fact were retired with the
		// prose. What stays pinned: the fact, each boundary, each exception,
		// and the handoff triple — the things an agent cannot infer.
		"any run-owned work still active is orphaned",
		"no background-completion wakeup",
		"whatever a tool response promises",
		"Never background-and-yield",
		"foreground tool calls that block",
		"run unobservable work synchronously",
		"standing by",
		"are not run-owned: do not wait",
		// The full compound ban, not its first item — MUL-5223 made this a
		// non-derivable boundary, so no member may be silently dropped.
		"do not run `gh pr checks --watch`, `gh run watch`, or sleep/retry polls",
		"GitHub Actions after a successful push",
		"NOT your delivery acceptance criteria",
		"CI running: <PR link>",
		"The one exception",
		"ONE foreground blocking call (`gh pr checks <pr> --watch`)",
		"persistent service handoff",
		"running service itself is the requested deliverable",
		"durable logs",
		"cleanup handle such as PID/profile",
		"verify readiness",
		"URL, logs, and stop instructions",
		"survival as best-effort, not guaranteed",
		"Never terminate `multica` or `multica.exe` by executable name",
		"exact child PID you started",
		"`multica daemon status --output json`",
		"never kill it if it is the reported daemon PID",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("slim Background Task Safety missing hardened pin %q\n---\n%s", want, out)
		}
	}
	// Exactly one exception (see the execenv provider-agnostic test for
	// the incident this guards).
	if got := strings.Count(out, "The one exception"); got != 1 {
		t.Errorf("slim brief must state the CI exception exactly once, got %d\n---\n%s", got, out)
	}
	// `gh run watch` may only appear as a banned command, never as the
	// section's example of how to wait properly.
	if strings.Contains(out, "e.g. `gh run watch`") {
		t.Errorf("slim Background Task Safety should not suggest waiting for external GitHub CI\n---\n%s", out)
	}
	// MUL-5274 review: with the persistent-service exception in the list, a
	// "The rules above ..." scoping sentence would sweep in work that is
	// precisely no longer run-owned after handoff.
	if strings.Contains(out, "The rules above") {
		t.Errorf("slim Background Task Safety must not reintroduce the ambiguous \"The rules above\" scoping sentence\n---\n%s", out)
	}
}

// TestBriefReuseBeforeRewriting pins the section that turns "make it like X"
// into "render X's component" and names `multica look` as the way to compare
// the result. It is issue-scoped: a chat turn can ask for UI work too, but the
// brief is byte-sensitive and this rule earns its place where the review loop
// actually repeated (nine rounds on one header).
func TestBriefReuseBeforeRewriting(t *testing.T) {
	issue := buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1"})
	if !strings.Contains(issue, "## Reuse Before Rewriting") {
		t.Fatal("issue brief is missing the reuse-before-rewriting section")
	}
	if !strings.Contains(issue, "multica look") {
		t.Fatal("the section must name the command that does the comparison")
	}
	chat := buildMetaSkillContent("claude", TaskContextForEnv{ChatSessionID: "chat-1"})
	if strings.Contains(chat, "## Reuse Before Rewriting") {
		t.Fatal("chat brief must not carry the issue-scoped section")
	}
}

// TestBriefVerificationRules pins the two rules that keep a verification loop
// cheaper than the change it verifies, plus the editing rule that keeps file
// rewrites out of the transcript. Each one is measured: split check commands
// cost a turn each, full-screen captures put megabytes in the transcript and
// stay there, and a shell-script rewrite costs several times a replacement.
func TestBriefVerificationRules(t *testing.T) {
	for name, ctx := range map[string]TaskContextForEnv{
		"issue": {IssueID: "issue-1"},
		"chat":  {ChatSessionID: "chat-1"},
	} {
		out := buildMetaSkillContent("claude", ctx)
		if !strings.Contains(out, "## Verification") {
			t.Errorf("%s brief is missing the verification section", name)
		}
		if !strings.Contains(out, "multica look") {
			t.Errorf("%s brief does not name the command that captures a region", name)
		}
		if !strings.Contains(out, "one command per iteration") {
			t.Errorf("%s brief does not require the checks to run as one command", name)
		}
		if !strings.Contains(out, "Change files with the editing tool") {
			t.Errorf("%s brief does not steer file changes to the editing tool", name)
		}
		if !strings.Contains(out, "Read a range with the read tool") {
			t.Errorf("%s brief does not steer file reads to the read tool", name)
		}
		// Independent lookups in one turn are what keep a run's cost linear in
		// round-trips: one measured run issued a single tool call in 90% of its
		// 270 turns.
		if !strings.Contains(out, "Gather in parallel") {
			t.Errorf("%s brief does not ask for independent lookups in one turn", name)
		}
		// The other half of the same cost: re-deriving state the resumed
		// conversation already holds.
		if !strings.Contains(out, "Do not pay twice for what the conversation already holds") {
			t.Errorf("%s brief does not say resumed context already holds prior reads", name)
		}
	}

	// A quick-create run only calls `issue create`: it edits no files and runs
	// no checks, so both sections stay out.
	quick := buildMetaSkillContent("claude", TaskContextForEnv{QuickCreatePrompt: "create an issue"})
	if strings.Contains(quick, "## Verification") {
		t.Error("quick-create brief must not carry the verification section")
	}
	if strings.Contains(quick, "Change files with the editing tool") {
		t.Error("quick-create brief must not carry the editing rule")
	}
}
