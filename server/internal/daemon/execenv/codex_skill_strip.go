package execenv

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// stripSkillsConfigEntries removes every `[[skills.config]]` array-of-tables
// block from the given config.toml content.
//
// Background: Codex Desktop writes one `[[skills.config]]` entry per skill it
// knows about — file-backed skills get a `path = "..."` field, while
// plugin-backed skills (e.g. `name = "superpowers:brainstorming"`) only get a
// `name`. Codex CLI 0.114's TOML deserializer treats `path` as a required
// field, so it rejects the plugin entries with `missing field path` and
// refuses to start. Multica copies the user's `~/.codex/config.toml` verbatim
// into each task's isolated codex-home, which propagates the broken entries
// into the per-task config and blocks `codex thread/start`.
//
// Stripping the whole `[[skills.config]]` array sidesteps the issue: Multica
// writes the agent's currently assigned skills directly to
// `codex-home/skills/<name>/SKILL.md`, and Codex auto-discovers them from
// that directory. The user-level skill registry is irrelevant to a per-task
// run, so dropping it is both safe and the right scope of isolation.
//
// Lines outside `[[skills.config]]` blocks are preserved untouched.
func stripSkillsConfigEntries(content string) string {
	if !strings.Contains(content, "[[skills.config]]") {
		return content
	}

	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	inSkillsConfig := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// A new TOML header always closes the current `[[skills.config]]`
		// block, regardless of whether it's another entry of the same array
		// or a different table.
		if strings.HasPrefix(trimmed, "[") {
			if trimmed == "[[skills.config]]" {
				inSkillsConfig = true
				continue
			}
			inSkillsConfig = false
			out = append(out, line)
			continue
		}

		if inSkillsConfig {
			continue
		}
		out = append(out, line)
	}

	stripped := strings.Join(out, "\n")
	// Collapse the trailing blank-line cluster that the removal can leave
	// behind so repeated copies don't grow the file unboundedly.
	stripped = strings.TrimRight(stripped, "\n") + "\n"
	if strings.TrimSpace(stripped) == "" {
		return ""
	}
	return stripped
}

// sanitizeCopiedCodexConfig rewrites the per-task config.toml in place,
// dropping `[[skills.config]]` entries inherited from the shared
// `~/.codex/config.toml`. No-op if the file doesn't exist or doesn't change.
func sanitizeCopiedCodexConfig(configPath string) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read config.toml: %w", err)
	}
	stripped := stripSkillsConfigEntries(string(data))
	if stripped == string(data) {
		return nil
	}
	if err := os.WriteFile(configPath, []byte(stripped), 0o644); err != nil {
		return fmt.Errorf("write config.toml: %w", err)
	}
	return nil
}

type byteSpan struct {
	start, end int
}

func lineStartOffset(data []byte, offset int) int {
	for offset > 0 && data[offset-1] != '\n' {
		offset--
	}
	return offset
}

func lineEndOffset(data []byte, offset int) int {
	for offset < len(data) && data[offset] != '\n' {
		offset++
	}
	if offset < len(data) && data[offset] == '\n' {
		offset++
	}
	return offset
}

func isMcpServersKeyPath(path []string) bool {
	return len(path) > 0 && path[0] == "mcp_servers"
}

func isCodexPersonalInstructionKey(key string) bool {
	switch key {
	case "model_instructions_file",
		"experimental_instructions_file",
		"developer_instructions",
		"base_instructions",
		"instructions",
		"experimental_instructions":
		return true
	default:
		return false
	}
}

func isCodexPersonalInstructionPath(path []string) bool {
	if len(path) == 1 && isCodexPersonalInstructionKey(path[0]) {
		return true
	}
	return len(path) == 3 && path[0] == "profiles" && isCodexPersonalInstructionKey(path[2])
}

// nodeSpan returns the [start, end) byte range covered by a go-toml/v2/unstable
// node and all of its descendants. Container nodes (Table, ArrayTable,
// KeyValue, InlineTable, Array) leave Raw empty on the container itself, so
// walking all children gives the true byte bounds.
func nodeSpan(n *unstable.Node) (int, int, bool) {
	if !n.Valid() {
		return 0, 0, false
	}
	found := false
	var minOff, maxEnd int
	record := func(raw unstable.Range) {
		if raw.Length == 0 {
			return
		}
		start := int(raw.Offset)
		end := int(raw.Offset + raw.Length)
		if !found {
			minOff, maxEnd, found = start, end, true
			return
		}
		if start < minOff {
			minOff = start
		}
		if end > maxEnd {
			maxEnd = end
		}
	}
	var walk func(*unstable.Node)
	walk = func(cur *unstable.Node) {
		if !cur.Valid() {
			return
		}
		record(cur.Raw)
		for child := cur.Child(); child.Valid(); child = child.Next() {
			walk(child)
		}
	}
	walk(n)
	return minOff, maxEnd, found
}

// stripCodexMcpServerEntries removes every `mcp_servers` table, sub-table,
// array-of-tables, and top-level `mcp_servers` key assignment, as well as
// personal instruction keys (`model_instructions_file`,
// `experimental_instructions_file`, `developer_instructions`,
// `base_instructions`, `instructions`, `experimental_instructions` — at root
// and under `[profiles.*]`) from a Codex config.toml while preserving all
// unrelated settings (model, providers, model_catalog_json, sandbox, etc.) and
// comments outside removed tables.
//
// Uses go-toml/v2/unstable so quoted keys, multiline values/inline tables, and
// string literals that merely look like headers inside unrelated tables are
// handled accurately. Falls back to a conservative line-based stripper if the
// user's config.toml is not valid TOML.
func stripCodexMcpServerEntries(data []byte) []byte {
	if !bytes.Contains(data, []byte("mcp_servers")) && !bytes.Contains(data, []byte("instructions")) {
		return data
	}

	var parser unstable.Parser
	parser.Reset(data)

	var (
		currentPath []string
		spans       []byteSpan
		inMcpTable  bool
		tableStart  int
	)
	for parser.NextExpression() {
		expr := parser.Expression()
		switch expr.Kind {
		case unstable.Table, unstable.ArrayTable:
			path := unstableKeyPath(expr)
			isMcp := isMcpServersKeyPath(path)
			start, _, ok := nodeSpan(expr)
			if !ok {
				return []byte(stripCodexMcpServerEntriesFallback(string(data)))
			}
			headerLineStart := lineStartOffset(data, start)
			if inMcpTable && !isMcp {
				spans = append(spans, byteSpan{start: tableStart, end: headerLineStart})
				inMcpTable = false
			} else if !inMcpTable && isMcp {
				tableStart = headerLineStart
				inMcpTable = true
			}
			currentPath = path
		case unstable.KeyValue:
			if inMcpTable {
				continue
			}
			keys := unstableKeyPath(expr)
			fullPath := append(append([]string{}, currentPath...), keys...)
			if (len(currentPath) == 0 && isMcpServersKeyPath(keys)) || isCodexPersonalInstructionPath(fullPath) {
				start, end, ok := nodeSpan(expr)
				if !ok {
					return []byte(stripCodexMcpServerEntriesFallback(string(data)))
				}
				spans = append(spans, byteSpan{
					start: lineStartOffset(data, start),
					end:   lineEndOffset(data, end),
				})
			}
		}
	}
	if parser.Error() != nil {
		return []byte(stripCodexMcpServerEntriesFallback(string(data)))
	}
	if inMcpTable {
		spans = append(spans, byteSpan{start: tableStart, end: len(data)})
	}
	if len(spans) == 0 {
		return data
	}

	out := make([]byte, 0, len(data))
	cursor := 0
	for _, s := range spans {
		if s.start < cursor {
			continue
		}
		out = append(out, data[cursor:s.start]...)
		cursor = s.end
	}
	out = append(out, data[cursor:]...)
	trimmed := strings.TrimRight(string(out), "\n")
	if strings.TrimSpace(trimmed) == "" {
		return nil
	}
	return []byte(trimmed + "\n")
}

func isPersonalInstructionAssignmentLine(trimmed string) bool {
	for _, key := range []string{
		"model_instructions_file",
		"experimental_instructions_file",
		"developer_instructions",
		"base_instructions",
		"instructions",
		"experimental_instructions",
	} {
		if strings.HasPrefix(trimmed, key) {
			rest := strings.TrimSpace(trimmed[len(key):])
			if strings.HasPrefix(rest, "=") {
				return true
			}
		}
	}
	return false
}

func stripCodexMcpServerEntriesFallback(content string) string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	skipping := false
	inRoot := true
	inProfile := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			inRoot = false
			header := strings.TrimSpace(strings.TrimLeft(trimmed, "["))
			inProfile = strings.HasPrefix(header, "profiles.")
			if strings.HasPrefix(header, "mcp_servers]") ||
				strings.HasPrefix(header, "mcp_servers ") ||
				strings.HasPrefix(header, "mcp_servers.") ||
				strings.HasPrefix(header, `"mcp_servers"`) ||
				strings.HasPrefix(header, `'mcp_servers'`) {
				skipping = true
				continue
			}
			skipping = false
			out = append(out, line)
			continue
		}
		if skipping {
			continue
		}
		if inRoot && (strings.HasPrefix(trimmed, "mcp_servers ") ||
			strings.HasPrefix(trimmed, "mcp_servers=") ||
			strings.HasPrefix(trimmed, "mcp_servers.")) {
			continue
		}
		if (inRoot || inProfile) && isPersonalInstructionAssignmentLine(trimmed) {
			continue
		}
		out = append(out, line)
	}
	stripped := strings.TrimRight(strings.Join(out, "\n"), "\n")
	if strings.TrimSpace(stripped) == "" {
		return ""
	}
	return stripped + "\n"
}

// collectCodexInstructionFileRefs returns relative instruction file paths named
// by `model_instructions_file` or `experimental_instructions_file` (root or
// `[profiles.*]`) so quick-create reuse can remove stale task-local copies
// without touching reserved Codex files or anything outside codexHome.
func collectCodexInstructionFileRefs(data []byte) []string {
	var cfg struct {
		ModelInstructionsFile        string `toml:"model_instructions_file"`
		ExperimentalInstructionsFile string `toml:"experimental_instructions_file"`
		Profiles                     map[string]struct {
			ModelInstructionsFile        string `toml:"model_instructions_file"`
			ExperimentalInstructionsFile string `toml:"experimental_instructions_file"`
		} `toml:"profiles"`
	}
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil
	}
	var refs []string
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		if p == "" || filepath.IsAbs(p) || strings.HasPrefix(p, "~") {
			return
		}
		clean := filepath.Clean(p)
		if !filepath.IsLocal(clean) {
			return
		}
		switch strings.ToLower(clean) {
		case ".", "config.toml", "config.json", "auth.json", "hooks.json", codexHooksMarker, codexModelsCacheFile, codexModelsCacheBindingFile:
			return
		}
		refs = append(refs, clean)
	}
	add(cfg.ModelInstructionsFile)
	add(cfg.ExperimentalInstructionsFile)
	for _, prof := range cfg.Profiles {
		add(prof.ModelInstructionsFile)
		add(prof.ExperimentalInstructionsFile)
	}
	return refs
}

// stripCopiedCodexUserMcp removes inherited `mcp_servers` definitions and
// personal instruction settings (`model_instructions_file`,
// `experimental_instructions_file`, `developer_instructions`,
// `base_instructions`, `instructions`) from the per-task config.toml in place,
// and cleans any stale task-local relative copies of stripped instruction
// files. Used by quick-create runs so personal Codex tools and personal
// instructions are never exposed during issue creation while normal execution
// runs keep inheriting them.
func stripCopiedCodexUserMcp(configPath string) error {
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read config.toml: %w", err)
	}
	if refs := collectCodexInstructionFileRefs(data); len(refs) > 0 {
		root, err := os.OpenRoot(filepath.Dir(configPath))
		if err != nil {
			return fmt.Errorf("open codex home root: %w", err)
		}
		defer root.Close()
		for _, rel := range refs {
			if err := root.Remove(rel); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove stale copied instruction file %s: %w", rel, err)
			}
		}
	}
	stripped := stripCodexMcpServerEntries(data)
	if bytes.Equal(stripped, data) {
		return nil
	}
	if err := os.WriteFile(configPath, stripped, 0o600); err != nil {
		return fmt.Errorf("write config.toml: %w", err)
	}
	return nil
}
