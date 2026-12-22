package execenv

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// availableCommandsSection cuts `## Available Commands` out of a brief by its
// line-start heading, so a phrase that also appears in another section (the
// Comment Formatting rules, the Repositories checkout note) cannot satisfy an
// assertion meant for this one.
func availableCommandsSection(t *testing.T, brief string) string {
	t.Helper()
	start := strings.Index(brief, "\n## Available Commands\n")
	if start < 0 {
		t.Fatalf("brief has no ## Available Commands section:\n%s", brief)
	}
	rest := brief[start+1:]
	if end := strings.Index(rest[len("## Available Commands\n"):], "\n## "); end >= 0 {
		return rest[:len("## Available Commands\n")+end]
	}
	return rest
}

// availableCommandsKinds is every task kind that renders the full (non
// quick-create) Available Commands section. The section is shared verbatim
// across them, so a pointer it carries has to resolve in each one, not only in
// the issue brief.
var availableCommandsKinds = map[string]TaskContextForEnv{
	"issue":        {IssueID: "issue-1", AgentID: "a-1", AgentName: "Eve"},
	"issue-reply":  {IssueID: "issue-1", TriggerCommentID: "c-1", AgentID: "a-1", AgentName: "Eve"},
	"chat":         {ChatSessionID: "chat-1", AgentID: "a-1", AgentName: "Eve"},
	"chat-slack":   {ChatSessionID: "chat-1", ChatChannelType: ChannelTypeSlack, AgentID: "a-1", AgentName: "Eve"},
	"autopilot":    {AutopilotRunID: "run-1", AutopilotID: "ap-1", AgentID: "a-1", AgentName: "Eve"},
	"squad-leader": {IssueID: "issue-1", IsSquadLeader: true, AgentID: "a-1", AgentName: "Eve"},
}

// TestAvailableCommandsKeepsCompressedContracts pins what MUL-8292 kept when it
// moved command detail out of the brief and into `--help` and the
// multica-platform references. Each entry is a behaviour the agent needs at
// the moment it reaches for the command, not something it can look up after
// the fact; the removed parts (wakeup condition catalogue, PR snapshot
// mechanics, actor-filter recipe) are covered where the pointer leads.
//
// Every kind and provider is checked: chat and autopilot carry the same
// section but no Workflow or Comment Formatting, so a rule kept only as a
// pointer into those sections would silently disappear there.
func TestAvailableCommandsKeepsCompressedContracts(t *testing.T) {
	t.Parallel()
	for kind, ctx := range availableCommandsKinds {
		for _, provider := range []string{"claude", "codex"} {
			kind, ctx, provider := kind, ctx, provider
			t.Run(kind+"/"+provider, func(t *testing.T) {
				t.Parallel()
				ac := availableCommandsSection(t, buildMetaSkillContent(provider, ctx))
				for _, want := range []string{
					// wakeup: the run ends after registering; conditions beat
					// polling; last_error is scoped to the failures it reports.
					"persist an event, condition or time wakeup on this issue, then finish the current run",
					"use one `--until-*` condition so no run starts before it holds",
					"check the rule's `last_error` for missing PR links or snapshots, which are retried automatically",
					"`multica issue wakeup create --help` and the multica-platform issues reference",
					// comment list: the two bounded reads, the THREADS trap and
					// the pagination pointer.
					"scan with `--roots-only --summary`, then expand one thread with `--thread <id> --tail N`",
					"it caps THREADS, not comments",
					"paging cursors, and full flag semantics: `--help`",
					// issue create: long descriptions go through a workdir file.
					"Put agent-authored long descriptions in `--description-file <path>`",
					"heredoc stdin can swallow trailing flags, #4182",
					"write that file inside your working directory, never `/tmp` or shared paths",
					// duplicate mark: why a plain cancel is not enough.
					"`multica issue status <id> cancelled --duplicate-of <original>`",
					"a plain cancel leaves no link",
					// comment add: the file-first mandate stays at the call site.
					"Agent-authored bodies MUST use `--content-file` with a file inside your working directory",
					// repo checkout: both keep conditions, the clean-checkout
					// counter-case, and the destructive flag's limit.
					"keeps a checkout that has uncommitted or unpushed work, or is already on this task's branch, and only fetches",
					"a clean, fully pushed checkout on another branch starts over on a new branch",
					"`--fresh` discards uncommitted and untracked files",
					"push any you still need first",
				} {
					if !strings.Contains(ac, want) {
						t.Errorf("Available Commands lost %q\n---\n%s", want, ac)
					}
				}

				// Detail that now lives behind the pointers must not drift
				// back in, and the over-broad last_error claim must not return:
				// a pending check or an unmet condition fires nothing and
				// records no error.
				for _, banned := range []string{
					"--until-children-done",
					"server-side GitHub snapshots",
					"--filter-actor-id USER_ID",
					"records why in `last_error`",
					"re-running it keeps existing work and only fetches",
				} {
					if strings.Contains(ac, banned) {
						t.Errorf("Available Commands carries %q\n---\n%s", banned, ac)
					}
				}
			})
		}
	}
}

// TestShellSafetyKeepsGitRulesOutOfTheCommandReference pins the Git rules to
// their own section in every kind that renders the full Available Commands.
// They are not `multica` flag detail: a runtime that reads Available Commands
// only on demand (Antigravity's split rule files) would never open it before
// running `git stash`, so the rules must not drift back into that section.
func TestShellSafetyKeepsGitRulesOutOfTheCommandReference(t *testing.T) {
	t.Parallel()
	for kind, ctx := range availableCommandsKinds {
		for _, provider := range []string{"claude", "codex"} {
			kind, ctx, provider := kind, ctx, provider
			t.Run(kind+"/"+provider, func(t *testing.T) {
				t.Parallel()
				brief := buildMetaSkillContent(provider, ctx)
				start := strings.Index(brief, "\n## Shell Safety\n")
				if start < 0 {
					t.Fatalf("brief has no ## Shell Safety section:\n%s", brief)
				}
				section := brief[start+1:]
				if end := strings.Index(section[len("## Shell Safety\n"):], "\n## "); end >= 0 {
					section = section[:len("## Shell Safety\n")+end]
				}
				ac := availableCommandsSection(t, brief)
				for _, want := range []string{
					// Git identity: the scoped override and the two prohibitions.
					"keep it unless asked",
					"`git config --worktree user.name` / `user.email`",
					"plain or `--local` config can leak into a shared cache",
					"never change the global identity",
					// Stash: the list is shared across checkouts (MUL-8989), so
					// the prohibition and both safe alternatives stay here.
					"share a single `git stash` list",
					"never use `git stash` / `git stash pop` there",
					"make a temporary commit",
					"keep the SHA from `git stash create` and restore it with `git stash apply <sha>`",
				} {
					if !strings.Contains(section, want) {
						t.Errorf("Shell Safety lost %q\n---\n%s", want, section)
					}
					if strings.Contains(ac, want) {
						t.Errorf("Available Commands carries Git rule %q, which on-demand readers miss", want)
					}
				}
			})
		}
	}
}

// TestManagedGitIdentityOverridesShellSafetyGitRule pins which Git identity
// rule wins in Managed Bot mode. Shell Safety lets an agent override the
// identity on request; the per-turn Managed Git Identity block forbids it. The
// brief must name that block as the override, and the block must still forbid
// the change when asked: the managed include sets author.* and committer.*,
// which outrank a later `git config --worktree user.name`, so following Shell
// Safety there would silently leave the bot author in place.
func TestManagedGitIdentityOverridesShellSafetyGitRule(t *testing.T) {
	t.Parallel()
	block := BuildGitIdentityBlock("bot", "Eve", "Alice", "alice", "MUL-1", "")
	heading := "## Managed Git Identity"
	if !strings.HasPrefix(block, heading+"\n") {
		t.Fatalf("per-turn block no longer starts with %q:\n%s", heading, block)
	}
	if !strings.Contains(block, "even when asked") {
		t.Errorf("per-turn block lost the even-when-asked prohibition:\n%s", block)
	}
	for kind, ctx := range availableCommandsKinds {
		brief := buildMetaSkillContent("claude", ctx)
		if !strings.Contains(brief, "A `"+heading+"` block in the per-turn message overrides this rule.") {
			t.Errorf("%s brief does not name %q as overriding the Git identity rule", kind, heading)
		}
	}
}

// TestAvailableCommandsReferencesResolveInEveryKind fails when the shared
// Available Commands section points at a brief section or workflow step that
// the rendering kind does not have. A pointer that resolves in the issue brief
// but not in chat or autopilot silently drops the rule it stands in for.
func TestAvailableCommandsReferencesResolveInEveryKind(t *testing.T) {
	t.Parallel()
	headingRef := regexp.MustCompile("`(##+ [^`]+)`")
	stepRef := regexp.MustCompile(`(?i)\bworkflow step \d`)
	for kind, ctx := range availableCommandsKinds {
		for _, provider := range []string{"claude", "codex"} {
			brief := buildMetaSkillContent(provider, ctx)
			ac := availableCommandsSection(t, brief)
			for _, m := range headingRef.FindAllStringSubmatch(ac, -1) {
				if !strings.HasPrefix(brief, m[1]+"\n") && !strings.Contains(brief, "\n"+m[1]+"\n") {
					t.Errorf("%s/%s: Available Commands points at %q, which this brief does not contain", kind, provider, m[1])
				}
			}
			if hasWorkflowSteps := strings.Contains(brief, "\n1. "); !hasWorkflowSteps {
				for _, m := range stepRef.FindAllString(ac, -1) {
					t.Errorf("%s/%s: Available Commands points at %q, but this brief has no numbered workflow", kind, provider, m)
				}
			}
		}
	}
}

// When the multica-platform builtin skill is installed, the brief keeps only a
// short pointer to its command catalogue instead of repeating the whole
// reference in every cached task brief.
func TestAvailableCommandsDefersToPlatformSkillReference(t *testing.T) {
	t.Parallel()

	ctx := TaskContextForEnv{
		IssueID:     "issue-1",
		AgentID:     "a-1",
		AgentName:   "Eve",
		AgentSkills: []SkillContextForEnv{platformSkillFixture()},
	}
	for _, provider := range []string{"claude", "codex"} {
		brief := buildMetaSkillContent(provider, ctx)
		ac := availableCommandsSection(t, brief)
		if !strings.Contains(ac, "`references/commands.md` in the `multica-platform` skill") {
			t.Errorf("%s Available Commands does not point at the skill reference:\n%s", provider, ac)
		}
		for _, banned := range []string{
			"multica issue wakeup",
			"multica issue comment list",
			"multica repo checkout",
			"--recent N",
		} {
			if strings.Contains(ac, banned) {
				t.Errorf("%s Available Commands still carries %q instead of deferring to the skill:\n%s", provider, banned, ac)
			}
		}
	}

	// The deferred reference must actually ship the contracts the inline
	// catalogue used to carry.
	data, err := os.ReadFile(filepath.Join("..", "..", "service", "builtin_skills", platformSkillName, "references", "commands.md"))
	if err != nil {
		t.Fatalf("read commands reference: %v", err)
	}
	reference := string(data)
	for _, want := range []string{
		"multica issue wakeup",
		"use one `--until-*` condition",
		"check the rule's `last_error` for missing PR links or snapshots",
		"scan with `--roots-only --summary`, then expand one thread with `--thread <id> --tail N`",
		"--recent N",
		"heredoc stdin can swallow trailing flags, #4182",
		"`multica issue status <id> cancelled --duplicate-of <original>`",
		"Agent-authored bodies MUST use `--content-file`",
		"`--fresh` discards uncommitted and untracked files",
		"`multica app list` / `multica app feishu",
	} {
		if !strings.Contains(reference, want) {
			t.Errorf("commands.md missing %q", want)
		}
	}
}
