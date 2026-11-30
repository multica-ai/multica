package execenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// longAntigravityContext pads the agent instructions so the brief is well past
// agy's 24,000-byte per-file cap, with multi-byte text and a canary at the end
// of the user-provided part.
func longAntigravityContext() TaskContextForEnv {
	instructions := strings.Repeat("团队说明：处理 GitHub issue 时先读完全部评论，再给出结论。\n", 600) + "INSTRUCTIONS-TAIL-CANARY\n"
	return TaskContextForEnv{IssueID: "issue-1", TriggerCommentID: "comment-1", AgentInstructions: instructions}
}

// groupedBrief is the brief regrouped the way the rule files order it.
func groupedBrief(segments []briefSegment) string {
	var b strings.Builder
	for _, kind := range []briefSegmentKind{briefSegmentRules, briefSegmentContext, briefSegmentReference} {
		for _, segment := range segments {
			if segment.kind == kind {
				b.WriteString(segment.text)
			}
		}
	}
	return b.String()
}

func TestBriefSegmentsConcatenateToBrief(t *testing.T) {
	t.Parallel()
	for _, ctx := range []TaskContextForEnv{
		longAntigravityContext(),
		{ChatSessionID: "chat-1", ProjectTitle: "P", ProjectDescription: "desc"},
		{QuickCreatePrompt: "create a task"},
	} {
		brief, segments := buildMetaSkillSegments("antigravity", ctx)
		var b strings.Builder
		for _, segment := range segments {
			b.WriteString(segment.text)
		}
		if b.String() != brief {
			t.Fatal("segments must concatenate to the brief")
		}
		if brief != buildMetaSkillContent("antigravity", ctx) {
			t.Fatal("segmenting must not change the brief")
		}
	}
}

func TestAntigravityRuleFilesCarryLongBriefUnderCap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := longAntigravityContext()

	brief, err := InjectRuntimeConfig(dir, "antigravity", ctx)
	if err != nil {
		t.Fatalf("InjectRuntimeConfig: %v", err)
	}
	if len(brief) < 2*24000 {
		t.Fatalf("fixture brief is only %d bytes; it must span several rule files", len(brief))
	}
	files := readAntigravityRuleFileList(t, dir)
	if len(files) < 3 {
		t.Fatalf("expected the brief split across several rule files, got %d", len(files))
	}
	for _, file := range files {
		if file.size > 24000 {
			t.Errorf("%s is %d bytes, over agy's 24,000-byte rule file cap", file.name, file.size)
		}
		if !utf8.ValidString(file.body) {
			t.Errorf("%s is not valid UTF-8", file.name)
		}
	}
	_, segments := buildMetaSkillSegments("antigravity", ctx)
	if got := readAntigravityRuleFiles(t, dir); strings.TrimRight(got, "\n") != strings.TrimRight(groupedBrief(segments), "\n") {
		t.Fatal("rule files together must carry every byte of the brief, grouped by role")
	}
}

// Platform rules come first in their own small always-on files, so agy's
// shared rules budget demotes the user-provided context before them; the
// command catalogue is read on demand.
func TestAntigravityRuleFilesGroupByRole(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := InjectRuntimeConfig(dir, "antigravity", longAntigravityContext()); err != nil {
		t.Fatal(err)
	}
	files := readAntigravityRuleFileList(t, dir)

	hasHeading := func(body, heading string) bool {
		return strings.HasPrefix(body, heading+"\n") || strings.Contains(body, "\n"+heading+"\n")
	}
	var platform, identity, reference []writtenRuleFile
	for i, file := range files {
		switch {
		case hasHeading(file.body, "## Available Commands"):
			reference = append(reference, file)
		case strings.Contains(file.body, "团队说明"):
			identity = append(identity, file)
		default:
			if len(identity) > 0 || len(reference) > 0 {
				t.Fatalf("%s (file %d) carries platform rules after the context files", file.name, i)
			}
			platform = append(platform, file)
		}
	}
	var rules strings.Builder
	for _, file := range platform {
		if file.trigger != "always_on" {
			t.Errorf("%s trigger = %q, want always_on", file.name, file.trigger)
		}
		if file.size > antigravityPlatformRuleFileMaxBytes {
			t.Errorf("%s is %d bytes; platform rule files must stay small so the budget demotes larger context files first", file.name, file.size)
		}
		rules.WriteString(file.body)
	}
	for _, want := range []string{"# Multica Agent Runtime", "### Workflow", "## Mentions", "## Output", "## Comment Formatting"} {
		if !hasHeading(rules.String(), want) {
			t.Errorf("platform rule files are missing %q", want)
		}
	}
	for _, unwanted := range []string{"## Agent Identity", "## Available Commands"} {
		if hasHeading(rules.String(), unwanted) {
			t.Errorf("platform rule files must not carry %q", unwanted)
		}
	}

	if len(identity) == 0 || identity[0].trigger != "always_on" {
		t.Errorf("agent identity must be in always-on rule files: %+v", identity)
	}
	if !strings.Contains(identity[len(identity)-1].body, "INSTRUCTIONS-TAIL-CANARY") {
		t.Error("agent identity lost its tail")
	}
	if len(reference) != 1 || reference[0].trigger != "model_decision" {
		t.Fatalf("command catalogue must be one model_decision rule file: %+v", reference)
	}
	if strings.Contains(reference[0].body, "## Output") {
		t.Error("command catalogue file must not carry platform rules")
	}
}

func TestSplitBriefForRuleFilesKeepsSectionsWhole(t *testing.T) {
	t.Parallel()

	sectionA := "## A\n" + strings.Repeat("a", 50) + "\n\n"
	sectionB := "## B\n" + strings.Repeat("b", 50) + "\n\n"
	sectionC := "### C\n" + strings.Repeat("c", 50) + "\n"
	parts := splitBriefForRuleFiles(sectionA+sectionB+sectionC, 120)
	want := []string{sectionA + sectionB, sectionC}
	if len(parts) != len(want) {
		t.Fatalf("parts = %q, want %q", parts, want)
	}
	for i := range want {
		if parts[i] != want[i] {
			t.Errorf("part %d = %q, want %q", i, parts[i], want[i])
		}
	}

	// A heading inside a code fence is not a section break.
	fenced := "## A\n```\n## not a heading\n```\n"
	if got := splitBriefSections(fenced); len(got) != 1 {
		t.Errorf("fenced heading split the section: %q", got)
	}

	// A section, and even a line, over the limit is cut without breaking runes.
	long := "## Big\n" + strings.Repeat("界", 100) + "\n"
	parts = splitBriefForRuleFiles(long, 40)
	if strings.Join(parts, "") != long {
		t.Fatalf("oversized section lost bytes: %q", parts)
	}
	for _, p := range parts {
		if len(p) > 40 || !utf8.ValidString(p) {
			t.Errorf("bad part %q (%d bytes)", p, len(p))
		}
	}
}

// Re-injection replaces the parts without leaving stale ones; cleanup removes
// only the daemon's files and the dirs it emptied.
func TestAntigravityRuleFilesReinjectAndCleanup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	if _, err := InjectRuntimeConfig(dir, "antigravity", longAntigravityContext()); err != nil {
		t.Fatal(err)
	}
	short := TaskContextForEnv{IssueID: "issue-1"}
	if _, err := InjectRuntimeConfig(dir, "antigravity", short); err != nil {
		t.Fatal(err)
	}
	_, segments := buildMetaSkillSegments("antigravity", short)
	if got := readAntigravityRuleFiles(t, dir); strings.TrimRight(got, "\n") != strings.TrimRight(groupedBrief(segments), "\n") {
		t.Fatal("re-injected rule files still carry parts of the previous brief")
	}

	if err := CleanupRuntimeConfig(dir, "antigravity"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents")); !os.IsNotExist(err) {
		t.Fatalf("cleanup must remove the files and dirs it created, stat err = %v", err)
	}
}

// A repository rule that already uses one of the daemon's names is left alone:
// the brief goes to free names, in full, and cleanup keeps the repository's
// files.
func TestAntigravityRuleFilesAvoidRepositoryNames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rules := antigravityRulesDir(dir)
	if err := os.MkdirAll(rules, 0o755); err != nil {
		t.Fatal(err)
	}
	repoFiles := map[string]string{
		antigravityRuleFilePrefix + "02.md": "---\ntrigger: always_on\n---\nrepository rule\n",
		".gitignore":                        "node_modules/\n",
	}
	for name, content := range repoFiles {
		if err := os.WriteFile(filepath.Join(rules, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ctx := longAntigravityContext()
	if _, err := InjectRuntimeConfig(dir, "antigravity", ctx); err != nil {
		t.Fatalf("InjectRuntimeConfig: %v", err)
	}
	var ours int
	for _, file := range readAntigravityRuleFileList(t, dir) {
		if !strings.HasPrefix(file.name, antigravityRuleFilePrefix+"2-") {
			continue
		}
		ours++
	}
	_, segments := buildMetaSkillSegments("antigravity", ctx)
	if ours != len(antigravityRuleFiles(segments)) {
		t.Fatalf("expected every part under the free %s2-NN.md names, got %d", antigravityRuleFilePrefix, ours)
	}

	if err := CleanupRuntimeConfig(dir, "antigravity"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(repoFiles) {
		t.Fatalf("cleanup left %d entries, want only the repository's %d", len(entries), len(repoFiles))
	}
	for name, content := range repoFiles {
		if got, _ := os.ReadFile(filepath.Join(rules, name)); string(got) != content {
			t.Errorf("repository file %s changed: %q", name, got)
		}
	}
}

// The rule files, and the .gitignore that hides them, stay out of a
// `git add -A` in the user's repository.
func TestAntigravityRuleFilesStayOutOfCommits(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := InjectRuntimeConfig(dir, "antigravity", longAntigravityContext()); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	if staged := git("diff", "--cached", "--name-only"); strings.TrimSpace(staged) != "README.md" {
		t.Fatalf("git add -A staged runtime files:\n%s", staged)
	}
}

// The repository AGENTS.md is left alone, and a brief block an older daemon
// appended to it is removed so agy does not load a stale, truncated copy.
func TestAntigravityLeavesRepositoryAgentsMD(t *testing.T) {
	t.Parallel()

	const userContent = "# Repository instructions\n\nkeep me\n"
	for name, seed := range map[string]string{
		"untouched":   userContent,
		"stale block": userContent + runtimeManagedSeparator + runtimeMarkerBegin + "\nold brief\n" + runtimeMarkerEnd + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			path := filepath.Join(dir, "AGENTS.md")
			if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := InjectRuntimeConfig(dir, "antigravity", TaskContextForEnv{IssueID: "issue-1"}); err != nil {
				t.Fatalf("InjectRuntimeConfig: %v", err)
			}
			if got, _ := os.ReadFile(path); string(got) != userContent {
				t.Fatalf("AGENTS.md = %q, want repository content %q", got, userContent)
			}
		})
	}
}
