package execenv

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
// by role: platform rules come first in their own small always-on files, the
// agent's identity and project context follow in separate always-on files,
// and the command catalogue is a model_decision rule read on demand.
const (
	// antigravityRuleFilePrefix namespaces the rule files the daemon owns.
	antigravityRuleFilePrefix = "multica-runtime-"
	// antigravityRuleFileMaxBytes keeps each file, frontmatter included,
	// safely under agy's 24,000-byte per-file cap.
	antigravityRuleFileMaxBytes = 23000
	// antigravityPlatformRuleFileMaxBytes keeps the platform rule files
	// smaller than typical context and repository rule files, so an
	// over-budget rule set demotes those first.
	antigravityPlatformRuleFileMaxBytes = 8000
	// antigravityRuleFileMarker follows the frontmatter of every file the
	// daemon writes; cleanup only deletes files that carry it.
	antigravityRuleFileMarker = "<!-- MULTICA-RUNTIME rule file (auto-managed; do not edit) -->"
	// antigravityReferenceDescription is what agy shows the model for the
	// on-demand command catalogue.
	antigravityReferenceDescription = "Multica CLI command reference (the Available Commands section of the Multica runtime instructions). Read it before running a `multica` command whose flags the always-on Multica rules do not spell out."
	// antigravityRulesGitignore keeps the rule files, and itself, out of
	// `git add -A` when the workdir is the user's repository.
	antigravityRulesGitignore = "# MULTICA-RUNTIME rule files (auto-managed; do not edit)\n/" + antigravityRuleFilePrefix + "*.md\n/.gitignore\n"
)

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
	if kind == briefSegmentReference {
		return "---\ntrigger: model_decision\ndescription: " + antigravityReferenceDescription + "\n---\n" + antigravityRuleFileMarker + "\n"
	}
	return "---\ntrigger: always_on\n---\n" + antigravityRuleFileMarker + "\n"
}

// antigravityRuleFiles groups the brief's segments by role, in the order
// rules, context, reference, and splits each group under the per-file cap.
func antigravityRuleFiles(segments []briefSegment) []antigravityRuleFile {
	var files []antigravityRuleFile
	for _, kind := range []briefSegmentKind{briefSegmentRules, briefSegmentContext, briefSegmentReference} {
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
		if kind == briefSegmentRules {
			maxBytes = antigravityPlatformRuleFileMaxBytes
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
	gitignore := filepath.Join(dir, ".gitignore")
	if _, statErr := os.Lstat(gitignore); errors.Is(statErr, fs.ErrNotExist) {
		if err := os.WriteFile(gitignore, []byte(antigravityRulesGitignore), 0o644); err != nil {
			return fmt.Errorf("write antigravity rules .gitignore: %w", err)
		}
		written = append(written, gitignore)
	}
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
// rules dir and its .agents parent if that left them empty.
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
		isRule := strings.HasPrefix(name, antigravityRuleFilePrefix) && strings.HasSuffix(name, ".md")
		if !isRule && name != ".gitignore" {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read antigravity rule file: %w", err)
		}
		if isRule && !isAntigravityRuleFile(string(data)) || !isRule && string(data) != antigravityRulesGitignore {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove antigravity rule file: %w", err)
		}
	}
	// rmdir fails on a non-empty dir, which keeps anything the user put there.
	if os.Remove(dir) == nil {
		_ = os.Remove(filepath.Dir(dir))
	}
	return nil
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
