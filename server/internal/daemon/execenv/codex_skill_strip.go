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
// block (and any `skills.config` key assignment) from the given config.toml
// content.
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
// Uses go-toml/v2/unstable so inline comments, spacing, quoted keys, multiline
// values inside `[[skills.config]]`, and unrelated multiline string literals
// containing `[[skills.config]]` are handled accurately. Falls back to a
// conservative line-based stripper if the input is not valid TOML.
func stripSkillsConfigEntries(content string) string {
	if !strings.Contains(content, "skills") || !strings.Contains(content, "config") {
		return content
	}

	data := []byte(content)
	var parser unstable.Parser
	parser.Reset(data)

	var (
		currentPath    []string
		edits          []byteEdit
		inSkillsConfig bool
		tableStart     int
	)
	for parser.NextExpression() {
		expr := parser.Expression()
		switch expr.Kind {
		case unstable.Table, unstable.ArrayTable:
			path := unstableKeyPath(expr)
			isSkills := isSkillsConfigKeyPath(path)
			start, _, ok := nodeSpan(expr)
			if !ok {
				return stripSkillsConfigEntriesFallback(content)
			}
			headerLineStart := lineStartOffset(data, start)
			if inSkillsConfig && !isSkills {
				edits = append(edits, byteEdit{start: tableStart, end: headerLineStart})
				inSkillsConfig = false
			} else if !inSkillsConfig && isSkills {
				tableStart = headerLineStart
				inSkillsConfig = true
			}
			currentPath = path
		case unstable.KeyValue:
			if inSkillsConfig {
				continue
			}
			keys := unstableKeyPath(expr)
			fullPath := append(append([]string{}, currentPath...), keys...)
			if isSkillsConfigKeyPath(fullPath) {
				start, end, ok := nodeSpan(expr)
				if !ok {
					return stripSkillsConfigEntriesFallback(content)
				}
				edits = append(edits, byteEdit{
					start: lineStartOffset(data, start),
					end:   lineEndOffset(data, end),
				})
			}
		}
	}
	if parser.Error() != nil {
		return stripSkillsConfigEntriesFallback(content)
	}
	if inSkillsConfig {
		edits = append(edits, byteEdit{start: tableStart, end: len(data)})
	}
	if len(edits) == 0 {
		return content
	}

	out := make([]byte, 0, len(data))
	cursor := 0
	for _, e := range edits {
		if e.start < cursor {
			continue
		}
		out = append(out, data[cursor:e.start]...)
		if len(e.replacement) > 0 {
			out = append(out, e.replacement...)
		}
		cursor = e.end
	}
	out = append(out, data[cursor:]...)
	trimmed := strings.TrimRight(string(out), "\n")
	if strings.TrimSpace(trimmed) == "" {
		return ""
	}
	return trimmed + "\n"
}

func isSkillsConfigKeyPath(path []string) bool {
	return len(path) >= 2 && path[0] == "skills" && path[1] == "config"
}

func stripSkillsConfigEntriesFallback(content string) string {
	if !strings.Contains(content, "[[skills.config]]") {
		return content
	}

	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	inSkillsConfig := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "[") {
			header := trimmed
			if idx := strings.IndexByte(header, '#'); idx >= 0 {
				header = strings.TrimSpace(header[:idx])
			}
			if header == "[[skills.config]]" {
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

type byteEdit struct {
	start, end  int
	replacement []byte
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
	if len(path) > 0 && path[0] == "mcp_servers" {
		return true
	}
	return len(path) >= 3 && path[0] == "profiles" && path[2] == "mcp_servers"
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

func keyBounds(keyOwner *unstable.Node) (int, int, bool) {
	found := false
	var minOff, maxEnd int
	for it := keyOwner.Key(); it.Next(); {
		raw := it.Node().Raw
		if raw.Length == 0 {
			continue
		}
		start := int(raw.Offset)
		end := int(raw.Offset + raw.Length)
		if !found {
			minOff, maxEnd, found = start, end, true
			continue
		}
		if start < minOff {
			minOff = start
		}
		if end > maxEnd {
			maxEnd = end
		}
	}
	return minOff, maxEnd, found
}

// advanceTomlString advances past a TOML string literal starting at data[i]
// (basic `"..."`, multiline basic `"""..."""`, literal `'...'`, or multiline
// literal `”'...”'`) and returns the index immediately after its closing
// delimiter.
func advanceTomlString(data []byte, i int) (int, bool) {
	n := len(data)
	if i >= n {
		return i, false
	}
	q := data[i]
	if q != '"' && q != '\'' {
		return i, false
	}
	if i+2 < n && data[i+1] == q && data[i+2] == q {
		delim := []byte{q, q, q}
		j := i + 3
		for j < n {
			if q == '"' && data[j] == '\\' {
				j += 2
				continue
			}
			if bytes.HasPrefix(data[j:], delim) {
				// TOML allows up to 2 extra quotes at the end of a multiline string.
				end := j + 3
				for end < n && data[end] == q && end-j < 5 {
					end++
				}
				return end, true
			}
			j++
		}
		return n, false
	}
	j := i + 1
	for j < n {
		if q == '"' && data[j] == '\\' {
			j += 2
			continue
		}
		if data[j] == q {
			return j + 1, true
		}
		j++
	}
	return n, false
}

// findInlineTableBraces locates the `{` and matching `}` of a KeyValue whose
// value is an InlineTable, starting right after keyEnd.
func findInlineTableBraces(data []byte, keyEnd int) (int, int, bool) {
	i := keyEnd
	n := len(data)
	for i < n && (data[i] == ' ' || data[i] == '\t' || data[i] == '=') {
		i++
	}
	if i >= n || data[i] != '{' {
		return 0, 0, false
	}
	openIdx := i
	depth := 0
	for i < n {
		switch data[i] {
		case '"', '\'':
			next, ok := advanceTomlString(data, i)
			if !ok {
				return 0, 0, false
			}
			i = next
			continue
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return openIdx, i, true
			}
		}
		i++
	}
	return 0, 0, false
}

// findInlineEntryEnd scans from keyEnd inside an inline table bounded by
// closeBrace until the top-level comma or closeBrace that ends this entry.
func findInlineEntryEnd(data []byte, keyEnd, closeBrace int) int {
	braceDepth := 0
	bracketDepth := 0
	for i := keyEnd; i < closeBrace; {
		switch data[i] {
		case '"', '\'':
			next, ok := advanceTomlString(data, i)
			if !ok || next > closeBrace {
				return closeBrace
			}
			i = next
			continue
		case '{':
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case ',':
			if braceDepth == 0 && bracketDepth == 0 {
				return i
			}
		}
		i++
	}
	return closeBrace
}

// rewriteCodexInlineTable recursively strips personal instruction keys and
// mcp_servers entries from an inline TOML table while keeping every other
// entry byte-for-byte intact.
func rewriteCodexInlineTable(data []byte, tbl *unstable.Node, openBrace, closeBrace int, path []string) ([]byte, bool, bool) {
	var kept [][]byte
	changed := false
	for child := tbl.Child(); child.Valid(); child = child.Next() {
		if child.Kind != unstable.KeyValue {
			continue
		}
		childKeys := unstableKeyPath(child)
		childPath := append(append([]string{}, path...), childKeys...)
		if isMcpServersKeyPath(childPath) || isCodexPersonalInstructionPath(childPath) {
			changed = true
			continue
		}
		keyStart, keyEnd, ok := keyBounds(child)
		if !ok {
			return nil, false, false
		}
		val := child.Child()
		if val.Valid() && val.Kind == unstable.InlineTable {
			subOpen, subClose, ok := findInlineTableBraces(data, keyEnd)
			if !ok || subClose > closeBrace {
				return nil, false, false
			}
			subBytes, subChanged, subOk := rewriteCodexInlineTable(data, val, subOpen, subClose, childPath)
			if !subOk {
				return nil, false, false
			}
			if subChanged {
				changed = true
				entry := make([]byte, 0, (keyEnd-keyStart)+3+len(subBytes))
				entry = append(entry, bytes.TrimSpace(data[keyStart:keyEnd])...)
				entry = append(entry, " = "...)
				entry = append(entry, subBytes...)
				kept = append(kept, entry)
			} else {
				kept = append(kept, bytes.TrimSpace(data[keyStart:subClose+1]))
			}
			continue
		}
		entryEnd := findInlineEntryEnd(data, keyEnd, closeBrace)
		kept = append(kept, bytes.TrimSpace(data[keyStart:entryEnd]))
	}
	if !changed {
		return nil, false, true
	}
	if len(kept) == 0 {
		return []byte("{}"), true, true
	}
	var out bytes.Buffer
	out.WriteString("{ ")
	for i, entry := range kept {
		if i > 0 {
			out.WriteString(", ")
		}
		out.Write(entry)
	}
	out.WriteString(" }")
	return out.Bytes(), true, true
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
// `base_instructions`, `instructions`, `experimental_instructions` — at root,
// under `[profiles.*]`, dotted keys, and single-line inline tables) from a
// Codex config.toml while preserving all unrelated settings (model, providers,
// model_catalog_json, sandbox, etc.) and comments outside removed tables.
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
		edits       []byteEdit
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
				edits = append(edits, byteEdit{start: tableStart, end: headerLineStart})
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
			if isMcpServersKeyPath(fullPath) || isCodexPersonalInstructionPath(fullPath) {
				start, end, ok := nodeSpan(expr)
				if !ok {
					return []byte(stripCodexMcpServerEntriesFallback(string(data)))
				}
				edits = append(edits, byteEdit{
					start: lineStartOffset(data, start),
					end:   lineEndOffset(data, end),
				})
				continue
			}
			val := expr.Child()
			if val.Valid() && val.Kind == unstable.InlineTable && len(fullPath) > 0 && fullPath[0] == "profiles" {
				_, keyEnd, ok := keyBounds(expr)
				if !ok {
					return []byte(stripCodexMcpServerEntriesFallback(string(data)))
				}
				openBrace, closeBrace, ok := findInlineTableBraces(data, keyEnd)
				if !ok {
					return []byte(stripCodexMcpServerEntriesFallback(string(data)))
				}
				rewritten, changed, ok := rewriteCodexInlineTable(data, val, openBrace, closeBrace, fullPath)
				if !ok {
					return []byte(stripCodexMcpServerEntriesFallback(string(data)))
				}
				if changed {
					edits = append(edits, byteEdit{
						start:       openBrace,
						end:         closeBrace + 1,
						replacement: rewritten,
					})
				}
			}
		}
	}
	if parser.Error() != nil {
		return []byte(stripCodexMcpServerEntriesFallback(string(data)))
	}
	if inMcpTable {
		edits = append(edits, byteEdit{start: tableStart, end: len(data)})
	}
	if len(edits) == 0 {
		return data
	}

	out := make([]byte, 0, len(data))
	cursor := 0
	for _, e := range edits {
		if e.start < cursor {
			continue
		}
		out = append(out, data[cursor:e.start]...)
		if len(e.replacement) > 0 {
			out = append(out, e.replacement...)
		}
		cursor = e.end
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
