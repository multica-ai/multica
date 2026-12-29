package execenv

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Antigravity (agy) reads every rule file, AGENTS.md included, only up to
// 24,000 bytes and drops the rest, so a long brief in AGENTS.md lost its
// trailing Workflow / Mentions / Output sections (GitHub #11480). agy has no
// setting to raise the cap, but the cap is per file, so the brief is written
// as several workspace rule files under .agents/rules/, each below the cap.
//
// agy also shares a 20,000-token budget across always-on rules and, over it,
// replaces the largest files with path pointers. The brief is therefore split
// by role into small always-on files, platform rules first, then the agent's
// identity, then workspace and project context; each carries a description
// that survives demotion. The command catalogue is a model_decision rule read
// on demand.
const (
	// antigravityRuleFilePrefix namespaces the rule files the daemon owns.
	antigravityRuleFilePrefix = "multica-runtime-"
	// antigravityRuleFileMaxBytes keeps each file, frontmatter included,
	// safely under agy's 24,000-byte per-file cap.
	antigravityRuleFileMaxBytes = 23000
	// antigravitySmallRuleFileMaxBytes keeps the platform rule and identity
	// files smaller than typical repository rule files, so an over-budget
	// rule set demotes those first.
	antigravitySmallRuleFileMaxBytes = 8000
	// antigravityRuleFileMarker follows the frontmatter of every file the
	// daemon writes; cleanup only deletes files that carry it.
	antigravityRuleFileMarker = "<!-- MULTICA-RUNTIME rule file (auto-managed; do not edit) -->"
	// AntigravityRuleFilesGitExcludePattern matches the rule files at any
	// depth, since a local directory resource can be a subdirectory of the
	// repository, and under any directory name, since .agents/rules can be a
	// link to another directory of the repository that git sees the files in.
	AntigravityRuleFilesGitExcludePattern = "**/" + antigravityRuleFilePrefix + "*.md"
)

// antigravityRuleDescriptions is what agy shows for each file. It is the only
// text left when the shared rules budget replaces a file with its path, so it
// tells the model to read the file.
var antigravityRuleDescriptions = map[briefSegmentKind]string{
	briefSegmentRules:     "Multica platform rules for this task: workflow, status, comment formatting, mentions and how to deliver results. Read in full before starting.",
	briefSegmentIdentity:  "Your Agent Identity for this task: role, permissions and limits, which take priority over the Multica workflow. Read in full before starting.",
	briefSegmentContext:   "Workspace, repository and project context for this task. Read before acting on the task.",
	briefSegmentReference: "Multica CLI command reference (the Available Commands section of the Multica runtime instructions). Read it before running a `multica` command whose flags the always-on Multica rules do not spell out.",
}

// runtimeBriefInRuleFiles reports whether the provider receives the runtime
// brief as split rule files instead of its instruction file.
func runtimeBriefInRuleFiles(provider string) bool {
	return provider == "antigravity"
}

// RuntimeBriefInRuleFiles is runtimeBriefInRuleFiles for the daemon: these
// providers have no fallback copy of the brief, so a failed write must fail
// the task instead of starting an agent without its rules.
func RuntimeBriefInRuleFiles(provider string) bool {
	return runtimeBriefInRuleFiles(provider)
}

func antigravityRulesDir(workDir string) string {
	return filepath.Join(workDir, ".agents", "rules")
}

type antigravityRuleFile struct {
	header string
	body   string
}

func antigravityRuleHeader(kind briefSegmentKind) string {
	trigger := "always_on"
	if kind == briefSegmentReference {
		trigger = "model_decision"
	}
	// Quoted: the descriptions contain ": ", which a plain YAML scalar rejects.
	return "---\ntrigger: " + trigger + "\ndescription: " + strconv.Quote(antigravityRuleDescriptions[kind]) + "\n---\n" + antigravityRuleFileMarker + "\n"
}

// antigravityRuleFileOrder is the order the brief's role groups are written.
var antigravityRuleFileOrder = []briefSegmentKind{briefSegmentRules, briefSegmentIdentity, briefSegmentContext, briefSegmentReference}

// antigravityRuleFiles groups the brief's segments by role, in
// antigravityRuleFileOrder, and splits each group under its per-file cap.
func antigravityRuleFiles(segments []briefSegment) []antigravityRuleFile {
	var files []antigravityRuleFile
	for _, kind := range antigravityRuleFileOrder {
		var group strings.Builder
		for _, segment := range segments {
			if segment.kind == kind {
				group.WriteString(segment.text)
			}
		}
		if strings.TrimSpace(group.String()) == "" {
			continue
		}
		header := antigravityRuleHeader(kind)
		maxBytes := antigravityRuleFileMaxBytes
		if kind == briefSegmentRules || kind == briefSegmentIdentity {
			maxBytes = antigravitySmallRuleFileMaxBytes
		}
		for _, part := range splitBriefForRuleFiles(group.String(), maxBytes-len(header)-1) {
			files = append(files, antigravityRuleFile{header: header, body: part})
		}
	}
	return files
}

// writeAntigravityRuleFiles writes the brief's rule files under names no
// existing file uses. Callers remove earlier files first
// (cleanupAntigravityRuleFiles), so a shorter brief leaves no stale part. On
// any failure the files written so far are removed: the agent gets every part
// or none.
func writeAntigravityRuleFiles(workDir string, segments []briefSegment) (err error) {
	dir := antigravityRulesDir(workDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create antigravity rules dir: %w", err)
	}
	files := antigravityRuleFiles(segments)
	names, err := freeAntigravityRuleNames(dir, len(files))
	if err != nil {
		return err
	}
	var written []string
	defer func() {
		if err != nil {
			for _, path := range written {
				_ = os.Remove(path)
			}
		}
	}()
	for i, file := range files {
		path := filepath.Join(dir, names[i])
		content := file.header + file.body
		if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return fmt.Errorf("write antigravity rule file: %w", err)
		}
		written = append(written, path)
	}
	return nil
}

// freeAntigravityRuleNames picks n file names in dir that no existing file
// uses: multica-runtime-NN.md, or multica-runtime-<k>-NN.md when a repository
// rule already takes one of those.
func freeAntigravityRuleNames(dir string, n int) ([]string, error) {
	for variant := 1; variant <= 100; variant++ {
		prefix := antigravityRuleFilePrefix
		if variant > 1 {
			prefix = fmt.Sprintf("%s%d-", antigravityRuleFilePrefix, variant)
		}
		names := make([]string, n)
		free := true
		for i := range names {
			names[i] = fmt.Sprintf("%s%02d.md", prefix, i+1)
			if _, err := os.Lstat(filepath.Join(dir, names[i])); !errors.Is(err, fs.ErrNotExist) {
				free = false
				break
			}
		}
		if free {
			return names, nil
		}
	}
	return nil, fmt.Errorf("no free %s*.md names left in %s", antigravityRuleFilePrefix, dir)
}

// cleanupAntigravityRuleFiles deletes the files the daemon wrote, then the
// rules dir and its .agents parent if that left them empty. A repository can
// make either directory a link, to share rules between tools or checkouts;
// writes follow the link like they do for AGENTS.md and .agents/skills, and
// cleanup removes only the files behind it, never the link itself.
func cleanupAntigravityRuleFiles(workDir string) error {
	dir := antigravityRulesDir(workDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read antigravity rules dir: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() {
			continue
		}
		if !strings.HasPrefix(name, antigravityRuleFilePrefix) || !strings.HasSuffix(name, ".md") {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read antigravity rule file: %w", err)
		}
		if !isAntigravityRuleFile(string(data)) {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove antigravity rule file: %w", err)
		}
	}
	// rmdir fails on a non-empty dir, which keeps anything the user put there.
	// os.Remove also unlinks a symlink or junction whatever it points to, so
	// only plain directories are removed.
	if isPlainDir(dir) && os.Remove(dir) == nil {
		if parent := filepath.Dir(dir); isPlainDir(parent) {
			_ = os.Remove(parent)
		}
	}
	return nil
}

// isPlainDir reports whether path is a directory itself, not a symlink or a
// Windows junction (which Lstat reports as an irregular directory).
func isPlainDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().Type() == fs.ModeDir
}

// isAntigravityRuleFile reports whether content is a rule file the daemon
// wrote: frontmatter followed by the marker line.
func isAntigravityRuleFile(content string) bool {
	if !strings.HasPrefix(content, "---\n") {
		return false
	}
	end := strings.Index(content[len("---\n"):], "\n---\n")
	if end < 0 {
		return false
	}
	return strings.HasPrefix(content[len("---\n")+end+len("\n---\n"):], antigravityRuleFileMarker+"\n")
}

// splitBriefForRuleFiles cuts text into parts of at most maxBytes, breaking
// at Markdown headings so each section stays whole where it fits, then at line
// boundaries, and only as a last resort inside a line.
func splitBriefForRuleFiles(text string, maxBytes int) []string {
	var parts []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			parts = append(parts, cur.String())
			cur.Reset()
		}
	}
	for _, section := range splitBriefSections(text) {
		if cur.Len()+len(section) <= maxBytes {
			cur.WriteString(section)
			continue
		}
		flush()
		if len(section) <= maxBytes {
			cur.WriteString(section)
			continue
		}
		for _, line := range strings.SplitAfter(section, "\n") {
			for len(line) > maxBytes {
				flush()
				cut := maxBytes
				for cut > 0 && !utf8.RuneStart(line[cut]) {
					cut--
				}
				parts = append(parts, line[:cut])
				line = line[cut:]
			}
			if cur.Len()+len(line) > maxBytes {
				flush()
			}
			cur.WriteString(line)
		}
	}
	flush()
	return parts
}

// splitBriefSections splits text before every `#`, `##` or `###` heading line
// outside a fenced code block.
func splitBriefSections(text string) []string {
	var sections []string
	var cur strings.Builder
	inFence := false
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " "), "```") {
			inFence = !inFence
		}
		if !inFence && cur.Len() > 0 && (strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### ")) {
			sections = append(sections, cur.String())
			cur.Reset()
		}
		cur.WriteString(line)
	}
	if cur.Len() > 0 {
		sections = append(sections, cur.String())
	}
	return sections
}

// ExcludeRuntimeFilesFromGit keeps files the daemon places in the workdir —
// the rule files, a steering hooks file, a local worktree's sidecars — out of
// the agent's commits when the workdir is the user's repository. patterns are
// gitignore patterns. It adds a core.excludesFile to agentEnv through
// GIT_CONFIG_COUNT (git 2.31+), so only git run by the agent sees it. A
// .gitignore or .git/info/exclude would also hide the files from agy's own file
// viewer, which honors git ignore files but not configuration passed in the
// environment; the agent must still be able to open the on-demand and demoted
// rule files.
//
// The override replaces whatever core.excludesFile the user configured, so the
// new file, written under envRoot, starts with that file's patterns.
func ExcludeRuntimeFilesFromGit(agentEnv map[string]string, workDir, envRoot string, patterns ...string) error {
	env := os.Environ()
	for k, v := range agentEnv {
		env = append(env, k+"="+v)
	}
	var content strings.Builder
	if base := userGitExcludesFile(workDir, env); base != "" {
		// A file the daemon cannot read is one the agent's git cannot read
		// either; git goes on without it, so its absence must not fail the run.
		data, _ := os.ReadFile(base)
		content.Write(data)
		if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
			content.WriteString("\n")
		}
	}
	for _, pattern := range patterns {
		content.WriteString(pattern + "\n")
	}
	path := filepath.Join(envRoot, "multica-git-excludes")
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		return fmt.Errorf("write git excludes file: %w", err)
	}

	count := 0
	if v, ok := agentEnv["GIT_CONFIG_COUNT"]; ok {
		count, _ = strconv.Atoi(v)
	} else if v := os.Getenv("GIT_CONFIG_COUNT"); v != "" {
		count, _ = strconv.Atoi(v)
	}
	agentEnv[fmt.Sprintf("GIT_CONFIG_KEY_%d", count)] = "core.excludesFile"
	agentEnv[fmt.Sprintf("GIT_CONFIG_VALUE_%d", count)] = path
	agentEnv["GIT_CONFIG_COUNT"] = strconv.Itoa(count + 1)
	return nil
}

// userGitExcludesFile returns the excludes file git would use in workDir
// under env: core.excludesFile, else git's XDG default.
func userGitExcludesFile(workDir string, env []string) string {
	cmd := exec.Command("git", "-C", workDir, "config", "--get", "core.excludesFile")
	cmd.Env = env
	if out, err := cmd.Output(); err == nil {
		if path := strings.TrimSpace(string(out)); path != "" {
			return expandHome(path)
		}
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "git", "ignore")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "git", "ignore")
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}
