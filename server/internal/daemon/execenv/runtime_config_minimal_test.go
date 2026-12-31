package execenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func minimalBriefIssueContext() TaskContextForEnv {
	return TaskContextForEnv{
		IssueID:           "issue-1",
		AgentID:           "agent-1",
		AgentName:         "Builder",
		AgentInstructions: "Always write tests first.",
		MinimalBrief:      true,
		Repos: []RepoContextForEnv{
			{URL: "https://example.com/acme/app", Description: "The app", Ref: "release"},
			{URL: "https://example.com/acme/lib"},
		},
	}
}

// TestMinimalBriefIsTheWholeBrief pins the minimal brief byte for byte: one
// sentence on the CLI, the agent's own instructions and the repository list.
func TestMinimalBriefIsTheWholeBrief(t *testing.T) {
	t.Parallel()
	want := "# Multica Agent Runtime\n\n" +
		"When you need to interact with Multica, use the `multica` CLI: wherever a `multica ...` command is shown, run it as `" + multicaCLICommand() + " ...`.\n\n" +
		"## Agent Identity\n\n" +
		"**You are: Builder** (ID: `agent-1`)\n\n" +
		"Always write tests first.\n\n" +
		"## Repositories\n\n" +
		"Fetch a repository with `multica repo checkout <url>`:\n\n" +
		"- https://example.com/acme/app — The app (starts from `release`)\n" +
		"- https://example.com/acme/lib\n\n"
	if got := buildMetaSkillContent("codex", minimalBriefIssueContext()); got != want {
		t.Errorf("minimal brief:\n got: %q\nwant: %q", got, want)
	}
}

// TestMinimalBriefWithoutInstructionsOrRepos: an agent with nothing of its own
// to say, in a workspace without repositories, gets the one sentence only.
func TestMinimalBriefWithoutInstructionsOrRepos(t *testing.T) {
	t.Parallel()
	ctx := TaskContextForEnv{IssueID: "issue-1", AgentID: "agent-1", AgentName: "Builder", MinimalBrief: true}
	want := "# Multica Agent Runtime\n\n" +
		"When you need to interact with Multica, use the `multica` CLI: wherever a `multica ...` command is shown, run it as `" + multicaCLICommand() + " ...`.\n\n"
	if got := buildMetaSkillContent("codex", ctx); got != want {
		t.Errorf("minimal brief:\n got: %q\nwant: %q", got, want)
	}
}

// TestMinimalBriefIsOffByDefault: the same context without the setting renders
// the full brief, and the setting changes nothing but the issue brief.
func TestMinimalBriefIsOffByDefault(t *testing.T) {
	t.Parallel()
	ctx := minimalBriefIssueContext()
	minimal := buildMetaSkillContent("codex", ctx)
	ctx.MinimalBrief = false
	full := buildMetaSkillContent("codex", ctx)
	for _, section := range []string{"### Workflow", "## Available Commands", "## Comment Formatting", "## Mentions", "## Output"} {
		if !strings.Contains(full, section) {
			t.Errorf("full brief lacks %q", section)
		}
		if strings.Contains(minimal, section) {
			t.Errorf("minimal brief still carries %q", section)
		}
	}
	if len(minimal)*10 > len(full) {
		t.Errorf("minimal brief is %d bytes against a full brief of %d; expected under a tenth", len(minimal), len(full))
	}
}

// TestMinimalBriefCoversIssueRunsOnly: chat, doc discussion, autopilot run-only
// and quick-create runs have their own contracts and keep the full brief.
func TestMinimalBriefCoversIssueRunsOnly(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]TaskContextForEnv{
		"chat":         {ChatSessionID: "chat-1"},
		"doc":          {DocID: "doc-1"},
		"autopilot":    {AutopilotRunID: "run-1"},
		"quick-create": {QuickCreatePrompt: "file a bug"},
	} {
		ctx.AgentName = "Builder"
		full := buildMetaSkillContent("codex", ctx)
		ctx.MinimalBrief = true
		if got := buildMetaSkillContent("codex", ctx); got != full {
			t.Errorf("%s: MinimalBrief changed a brief it does not cover", name)
		}
	}
}

// TestMinimalBriefSegmentsConcatenateToTheBrief keeps the split-file runtimes
// in step: the spans reported for rule files are the brief, in order.
func TestMinimalBriefSegmentsConcatenateToTheBrief(t *testing.T) {
	t.Parallel()
	brief, segments := buildMetaSkillSegments("antigravity", minimalBriefIssueContext())
	var joined strings.Builder
	kinds := make([]briefSegmentKind, 0, len(segments))
	for _, segment := range segments {
		joined.WriteString(segment.text)
		kinds = append(kinds, segment.kind)
	}
	if joined.String() != brief {
		t.Errorf("segments do not concatenate to the brief:\n got: %q\nwant: %q", joined.String(), brief)
	}
	want := []briefSegmentKind{briefSegmentRules, briefSegmentIdentity, briefSegmentContext}
	if len(kinds) != len(want) {
		t.Fatalf("segment kinds: got %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("segment kinds: got %v, want %v", kinds, want)
		}
	}
}

// TestInjectRuntimeConfigWritesMinimalBrief: the file Codex loads from the
// working directory holds the minimal brief and nothing of the full one.
func TestInjectRuntimeConfigWritesMinimalBrief(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	brief, err := InjectRuntimeConfig(dir, "codex", minimalBriefIssueContext())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), strings.TrimRight(brief, "\n")) {
		t.Errorf("AGENTS.md does not hold the returned brief:\n%s", data)
	}
	if strings.Contains(string(data), "### Workflow") {
		t.Errorf("AGENTS.md still carries the full brief's workflow:\n%s", data)
	}
}
