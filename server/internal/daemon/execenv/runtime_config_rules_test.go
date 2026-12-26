package execenv

import (
	"io/fs"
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
	for _, kind := range antigravityRuleFileOrder {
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
		brief, segments := buildMetaSkillSegments("", "antigravity", ctx)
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
	_, segments := buildMetaSkillSegments("", "antigravity", ctx)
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
		if file.size > antigravitySmallRuleFileMaxBytes {
			t.Errorf("%s is %d bytes; platform rule files must stay small so the budget demotes larger context files first", file.name, file.size)
		}
		rules.WriteString(file.body)
	}
	for _, want := range []string{"# Multica Agent Runtime", "## Shell Safety", "### Workflow", "## Mentions", "## Output", "## Comment Formatting"} {
		if !hasHeading(rules.String(), want) {
			t.Errorf("platform rule files are missing %q", want)
		}
	}
	for _, unwanted := range []string{"## Agent Identity", "## Available Commands"} {
		if hasHeading(rules.String(), unwanted) {
			t.Errorf("platform rule files must not carry %q", unwanted)
		}
	}

	if len(identity) == 0 {
		t.Fatal("agent identity is missing from the rule files")
	}
	for _, file := range identity {
		if file.trigger != "always_on" || file.size > antigravitySmallRuleFileMaxBytes {
			t.Errorf("%s: identity files must be small always-on rules (trigger %q, %d bytes)", file.name, file.trigger, file.size)
		}
		if !strings.Contains(file.header, "Agent Identity") {
			t.Errorf("%s: identity file description must name the Agent Identity so a demoted pointer still says what it is", file.name)
		}
	}
	for _, file := range files {
		if !strings.Contains(file.header, "\ndescription: \"") {
			t.Errorf("%s has no quoted description in its frontmatter:\n%s", file.name, file.header)
		}
	}
	if !strings.Contains(identity[len(identity)-1].body, "INSTRUCTIONS-TAIL-CANARY") {
		t.Error("agent identity lost its tail")
	}
	if len(reference) != 1 || reference[0].trigger != "model_decision" {
		t.Fatalf("command catalogue must be one model_decision rule file: %+v", reference)
	}
	for _, rule := range []string{"## Output", "`git stash`", "Git identity", "`2>&1`"} {
		if strings.Contains(reference[0].body, rule) {
			t.Errorf("command catalogue file must not carry platform rules, found %q", rule)
		}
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
	_, segments := buildMetaSkillSegments("", "antigravity", short)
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
	_, segments := buildMetaSkillSegments("", "antigravity", ctx)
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

// git run by the agent ignores the rule files, the user's own excludes still
// apply, and nothing is written into the repository that would also hide the
// files from agy's file viewer.
func TestAntigravityRuleFilesStayOutOfCommits(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	userExcludes := filepath.Join(t.TempDir(), "user-excludes")
	if err := os.WriteFile(userExcludes, []byte("secret.txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	agentEnv := map[string]string{}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = os.Environ()
		for k, v := range agentEnv {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "core.excludesFile", userExcludes)
	for _, name := range []string{"README.md", "secret.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("hi\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := InjectRuntimeConfig(dir, "antigravity", longAntigravityContext()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(antigravityRulesDir(dir), ".gitignore")); !os.IsNotExist(err) {
		t.Fatalf("no .gitignore may be written into the repository, stat err = %v", err)
	}
	if err := ExcludeRuntimeFilesFromGit(agentEnv, dir, t.TempDir(), AntigravityRuleFilesGitExcludePattern); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	if staged := git("diff", "--cached", "--name-only"); strings.TrimSpace(staged) != "README.md" {
		t.Fatalf("git add -A staged more than the user's file:\n%s", staged)
	}
}

// GIT_CONFIG_* entries already in the environment are kept.
func TestExcludeRuntimeFilesFromGitAppendsConfig(t *testing.T) {
	t.Parallel()
	agentEnv := map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "user.name", "GIT_CONFIG_VALUE_0": "x"}
	if err := ExcludeRuntimeFilesFromGit(agentEnv, t.TempDir(), t.TempDir(), AntigravityRuleFilesGitExcludePattern); err != nil {
		t.Fatal(err)
	}
	if agentEnv["GIT_CONFIG_COUNT"] != "2" || agentEnv["GIT_CONFIG_KEY_0"] != "user.name" || agentEnv["GIT_CONFIG_KEY_1"] != "core.excludesFile" {
		t.Fatalf("existing GIT_CONFIG entries must be kept: %v", agentEnv)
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

// symlinkOrSkip links link to target, skipping where the OS forbids symlinks
// (Windows without developer mode).
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// A repository can link .agents or .agents/rules to a shared directory. The
// brief reaches agy through the link, and cleanup removes only the daemon's
// files: the link and everything else behind it stay.
func TestAntigravityRuleFilesKeepLinkedDirs(t *testing.T) {
	t.Parallel()
	for _, linked := range []string{".agents", filepath.Join(".agents", "rules")} {
		t.Run(filepath.ToSlash(linked), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			shared := t.TempDir()
			userFile := filepath.Join(shared, "team.md")
			if err := os.WriteFile(userFile, []byte("team rule\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, linked)), 0o755); err != nil {
				t.Fatal(err)
			}
			symlinkOrSkip(t, shared, filepath.Join(dir, linked))

			ctx := longAntigravityContext()
			for range 2 { // the second run's pre-write cleanup must keep the link too
				if _, err := InjectRuntimeConfig(dir, "antigravity", ctx); err != nil {
					t.Fatalf("InjectRuntimeConfig: %v", err)
				}
			}
			_, segments := buildMetaSkillSegments("", "antigravity", ctx)
			if got := readAntigravityRuleFiles(t, dir); strings.TrimRight(got, "\n") != strings.TrimRight(groupedBrief(segments), "\n") {
				t.Fatal("the brief must reach agy through the link in full")
			}

			if err := CleanupRuntimeConfig(dir, "antigravity"); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(filepath.Join(dir, linked))
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("the repository's %s link must survive cleanup, lstat = %v, %v", linked, info, err)
			}
			if got, _ := os.ReadFile(userFile); string(got) != "team rule\n" {
				t.Fatalf("file behind the link changed: %q", got)
			}
			var left []string
			_ = filepath.WalkDir(shared, func(path string, d fs.DirEntry, err error) error {
				if err == nil && strings.HasPrefix(d.Name(), antigravityRuleFilePrefix) {
					left = append(left, path)
				}
				return nil
			})
			if len(left) > 0 {
				t.Fatalf("cleanup left the daemon's rule files behind the link: %v", left)
			}
		})
	}
}

// A committed .agents/rules link to another directory of the repository stays
// unchanged in git, and the rule files written behind it stay out of the
// agent's commits.
func TestAntigravityRuleFilesThroughRepositoryLinkStayOutOfCommits(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	agentEnv := map[string]string{}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = os.Environ()
		for k, v := range agentEnv {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "core.symlinks", "true")
	shared := filepath.Join(dir, ".windsurf", "rules")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "style.md"), []byte("style\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, filepath.Join("..", ".windsurf", "rules"), antigravityRulesDir(dir))
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "init")

	if _, err := InjectRuntimeConfig(dir, "antigravity", longAntigravityContext()); err != nil {
		t.Fatal(err)
	}
	if err := ExcludeRuntimeFilesFromGit(agentEnv, dir, t.TempDir(), AntigravityRuleFilesGitExcludePattern); err != nil {
		t.Fatal(err)
	}
	if status := git("status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("the agent's git must see an unchanged repository during the run:\n%s", status)
	}

	if err := CleanupRuntimeConfig(dir, "antigravity"); err != nil {
		t.Fatal(err)
	}
	agentEnv = map[string]string{}
	if status := git("status", "--porcelain", "--ignored"); strings.TrimSpace(status) != "" {
		t.Fatalf("cleanup must restore the repository exactly:\n%s", status)
	}
}
