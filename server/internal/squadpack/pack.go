// Package squadpack builds deterministic, zero-secret portable Squad packages
// following the open SQUAD.md directory convention.
package squadpack

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/multica-ai/multica/server/internal/skill"
)

const (
	// MaxExtractFiles bounds directory extraction against archive bombs.
	MaxExtractFiles = 1024
	// MaxExtractBytes bounds total unpacked bytes when writing a package to disk.
	MaxExtractBytes = 32 << 20 // 32 MiB
)

// ConversationStarter mirrors the portable chat starter prompt on an agent.
type ConversationStarter struct {
	Label  string `yaml:"label"`
	Prompt string `yaml:"prompt"`
}

// SkillFile represents a supporting UTF-8 file bundled inside skills/<slug>/.
type SkillFile struct {
	Path    string
	Content string
}

// BundledSkill represents a workspace-authored skill packaged verbatim as an
// Agent Skills (SKILL.md) directory under skills/<slug>/.
type BundledSkill struct {
	Slug        string
	Name        string
	Description string
	Content     string
	Files       []SkillFile
}

// Member represents a portable roster slot (either an agent or a human role).
type Member struct {
	Kind                 string // "agent" | "human"
	Handle               string
	Role                 string
	Leader               bool
	Name                 string
	Description          string
	Avatar               string // Only "emoji:..." values; never private URLs.
	Instructions         string
	ConversationStarters []ConversationStarter
	Skills               []string // "./skills/<slug>" or external source URL.
}

// Blueprint is the complete portable, zero-secret representation of a squad.
type Blueprint struct {
	Slug         string
	Name         string
	Description  string
	HandoffMode  string // "leader" | "direct"
	Avatar       string // Only "emoji:..." values; never private URLs.
	Instructions string
	Members      []Member
	Skills       []BundledSkill
}

// FileEntry is a single UTF-8 file inside a rendered squad package.
type FileEntry struct {
	Path    string
	Content string
}

type squadFrontmatter struct {
	Name        string                `yaml:"name"`
	Description string                `yaml:"description,omitempty"`
	Mode        string                `yaml:"mode"`
	Avatar      string                `yaml:"avatar,omitempty"`
	Members     []squadMemberManifest `yaml:"members"`
}

type squadMemberManifest struct {
	Agent  string `yaml:"agent,omitempty"`
	Handle string `yaml:"handle,omitempty"`
	Human  string `yaml:"human,omitempty"`
	Role   string `yaml:"role,omitempty"`
	Leader bool   `yaml:"leader,omitempty"`
}

type agentFrontmatter struct {
	Name                 string                `yaml:"name"`
	Description          string                `yaml:"description,omitempty"`
	Avatar               string                `yaml:"avatar,omitempty"`
	Skills               []string              `yaml:"skills,omitempty"`
	ConversationStarters []ConversationStarter `yaml:"conversation_starters,omitempty"`
}

// Slugify converts a display name into a lowercase ASCII kebab-case identifier
// safe for filenames, handles, and archive paths.
func Slugify(raw, fallback string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if unicode.IsSpace(r) || r == '-' || r == '_' || r == '/' || r == '.' {
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 64 {
		slug = strings.TrimRight(slug[:64], "-")
	}
	if slug == "" {
		if fallback != "" {
			return fallback
		}
		return "item"
	}
	return slug
}

// AllocateSlug returns a unique slug within used, appending -2, -3, ... on collision.
func AllocateSlug(used map[string]struct{}, raw, fallback string) string {
	base := Slugify(raw, fallback)
	if _, exists := used[base]; !exists {
		used[base] = struct{}{}
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if _, exists := used[candidate]; !exists {
			used[candidate] = struct{}{}
			return candidate
		}
	}
}

// PortableAvatar keeps only pure emoji avatar markers ("emoji:..."), dropping
// any workspace-hosted or external URLs.
func PortableAvatar(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "emoji:") && len(trimmed) > len("emoji:") {
		return trimmed
	}
	return ""
}

// RenderFiles serializes bp into a deterministic list of UTF-8 files rooted at
// <squad-slug>/ so the output works identically as a .squad ZIP or a Git directory.
func RenderFiles(bp Blueprint) ([]FileEntry, error) {
	if strings.TrimSpace(bp.Name) == "" {
		return nil, errors.New("squad name is required")
	}
	rootSlug := bp.Slug
	if rootSlug == "" {
		rootSlug = Slugify(bp.Name, "squad")
	}
	mode := bp.HandoffMode
	if mode != "direct" {
		mode = "leader"
	}

	fm := squadFrontmatter{
		Name:        bp.Name,
		Description: strings.TrimSpace(bp.Description),
		Mode:        mode,
		Avatar:      PortableAvatar(bp.Avatar),
		Members:     make([]squadMemberManifest, 0, len(bp.Members)),
	}

	usedHandles := make(map[string]struct{}, len(bp.Members))
	var entries []FileEntry

	for _, m := range bp.Members {
		switch m.Kind {
		case "agent":
			handle := m.Handle
			if handle == "" {
				handle = AllocateSlug(usedHandles, m.Name, "agent")
			} else {
				handle = AllocateSlug(usedHandles, handle, "agent")
			}
			agentRel := "./agents/" + handle + ".md"
			fm.Members = append(fm.Members, squadMemberManifest{
				Agent:  agentRel,
				Handle: handle,
				Role:   strings.TrimSpace(m.Role),
				Leader: m.Leader,
			})
			agentDoc, err := renderAgentMarkdown(m)
			if err != nil {
				return nil, fmt.Errorf("render agent %q: %w", m.Name, err)
			}
			entries = append(entries, FileEntry{
				Path:    path.Join(rootSlug, "agents", handle+".md"),
				Content: agentDoc,
			})
		case "human":
			handle := m.Handle
			if handle == "" {
				handle = AllocateSlug(usedHandles, m.Role, "member")
			} else {
				handle = AllocateSlug(usedHandles, handle, "member")
			}
			fm.Members = append(fm.Members, squadMemberManifest{
				Human: handle,
				Role:  strings.TrimSpace(m.Role),
			})
		default:
			return nil, fmt.Errorf("unsupported member kind %q", m.Kind)
		}
	}

	squadDoc, err := renderFrontmatterDoc(fm, bp.Instructions)
	if err != nil {
		return nil, fmt.Errorf("render SQUAD.md: %w", err)
	}
	entries = append(entries, FileEntry{
		Path:    path.Join(rootSlug, "SQUAD.md"),
		Content: squadDoc,
	})

	usedSkillSlugs := make(map[string]struct{}, len(bp.Skills))
	for _, sk := range bp.Skills {
		slug := sk.Slug
		if slug == "" {
			slug = AllocateSlug(usedSkillSlugs, sk.Name, "skill")
		} else {
			slug = AllocateSlug(usedSkillSlugs, slug, "skill")
		}
		skillDir := path.Join(rootSlug, "skills", slug)
		skillMD := ensureSkillFrontmatter(sk.Content, sk.Name, sk.Description)
		entries = append(entries, FileEntry{
			Path:    path.Join(skillDir, "SKILL.md"),
			Content: skillMD,
		})

		seenPaths := map[string]struct{}{"skill.md": {}}
		for _, sf := range sk.Files {
			if !skill.IsSafeFilePath(sf.Path) {
				continue
			}
			lower := strings.ToLower(sf.Path)
			if _, dup := seenPaths[lower]; dup {
				continue
			}
			if !utf8.ValidString(sf.Content) || strings.ContainsRune(sf.Content, '\x00') {
				continue
			}
			seenPaths[lower] = struct{}{}
			entries = append(entries, FileEntry{
				Path:    path.Join(skillDir, sf.Path),
				Content: sf.Content,
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	return entries, nil
}

// PackZip writes the blueprint to an in-memory standard ZIP archive (.squad).
func PackZip(bp Blueprint) ([]byte, error) {
	var buf bytes.Buffer
	if err := WriteZip(&buf, bp); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteZip streams the blueprint as a deterministic ZIP archive to w.
func WriteZip(w io.Writer, bp Blueprint) error {
	entries, err := RenderFiles(bp)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	fixedTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, entry := range entries {
		hdr := &zip.FileHeader{
			Name:     entry.Path,
			Method:   zip.Deflate,
			Modified: fixedTime,
		}
		hdr.SetMode(0o644)
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return err
		}
		if _, err := io.WriteString(fw, entry.Content); err != nil {
			_ = zw.Close()
			return err
		}
	}
	return zw.Close()
}

// UnpackZipToDir safely extracts a .squad ZIP archive into destDir, rejecting
// zip-slip paths, symlinks, oversized payloads, and non-empty target squad
// directories (so stale files from an earlier export are never mixed in).
func UnpackZipToDir(zipBytes []byte, destDir string) error {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return fmt.Errorf("invalid squad archive: %w", err)
	}
	if len(zr.File) > MaxExtractFiles {
		return fmt.Errorf("squad archive has too many files (%d > %d)", len(zr.File), MaxExtractFiles)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}

	type stagedFile struct {
		target string
		data   []byte
	}
	staged := make([]stagedFile, 0, len(zr.File))
	targetRoots := make(map[string]struct{})

	var totalBytes int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks are not allowed in squad archive: %s", f.Name)
		}
		if !skill.IsSafeFilePath(f.Name) {
			return fmt.Errorf("unsafe path in squad archive: %s", f.Name)
		}
		target := filepath.Join(absDest, filepath.FromSlash(f.Name))
		rel, err := filepath.Rel(absDest, target)
		if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return fmt.Errorf("path escapes output directory: %s", f.Name)
		}

		// Track the top-level squad folder (or absDest itself for flat archives)
		// so we refuse to write into a non-empty target directory.
		if slash := strings.IndexByte(f.Name, '/'); slash > 0 {
			targetRoots[filepath.Join(absDest, filepath.FromSlash(f.Name[:slash]))] = struct{}{}
		} else {
			targetRoots[absDest] = struct{}{}
		}

		rc, err := f.Open()
		if err != nil {
			return err
		}
		limited := io.LimitReader(rc, MaxExtractBytes-totalBytes+1)
		data, readErr := io.ReadAll(limited)
		_ = rc.Close()
		if readErr != nil {
			return readErr
		}
		totalBytes += int64(len(data))
		if totalBytes > MaxExtractBytes {
			return fmt.Errorf("squad archive exceeds %d byte extraction limit", MaxExtractBytes)
		}
		staged = append(staged, stagedFile{target: target, data: data})
	}

	// Refuse to write into any non-empty target squad directory so stale files
	// from an earlier export are never left behind and user files stay intact.
	sortedRoots := make([]string, 0, len(targetRoots))
	for root := range targetRoots {
		sortedRoots = append(sortedRoots, root)
	}
	sort.Strings(sortedRoots)
	for _, root := range sortedRoots {
		info, statErr := os.Stat(root)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			return statErr
		}
		if !info.IsDir() {
			return fmt.Errorf("target path %q already exists and is not a directory; choose a new empty directory", root)
		}
		entries, readErr := os.ReadDir(root)
		if readErr != nil {
			return readErr
		}
		if len(entries) > 0 {
			return fmt.Errorf("target squad directory %q is not empty; choose an empty directory to avoid mixing stale files", root)
		}
	}

	if err := os.MkdirAll(absDest, 0o755); err != nil {
		return err
	}
	for _, item := range staged {
		if err := os.MkdirAll(filepath.Dir(item.target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(item.target, item.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func renderAgentMarkdown(m Member) (string, error) {
	cleanSkills := make([]string, 0, len(m.Skills))
	for _, ref := range m.Skills {
		trimmed := strings.TrimSpace(ref)
		if trimmed != "" {
			cleanSkills = append(cleanSkills, trimmed)
		}
	}
	fm := agentFrontmatter{
		Name:                 m.Name,
		Description:          strings.TrimSpace(m.Description),
		Avatar:               PortableAvatar(m.Avatar),
		Skills:               cleanSkills,
		ConversationStarters: m.ConversationStarters,
	}
	return renderFrontmatterDoc(fm, m.Instructions)
}

func renderFrontmatterDoc(frontmatter any, body string) (string, error) {
	var ybuf bytes.Buffer
	enc := yaml.NewEncoder(&ybuf)
	enc.SetIndent(2)
	if err := enc.Encode(frontmatter); err != nil {
		_ = enc.Close()
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}

	var out strings.Builder
	out.WriteString("---\n")
	out.WriteString(strings.TrimRight(ybuf.String(), "\n"))
	out.WriteString("\n---\n")

	trimmedBody := strings.TrimSpace(body)
	if trimmedBody != "" {
		out.WriteString("\n")
		out.WriteString(trimmedBody)
		out.WriteString("\n")
	}
	return out.String(), nil
}

type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description,omitempty"`
}

func ensureSkillFrontmatter(content, name, description string) string {
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "---\n") || strings.HasPrefix(trimmed, "---\r\n") {
		if existingName, _ := skill.ParseSkillFrontmatter(trimmed); existingName != "" {
			if strings.HasSuffix(content, "\n") {
				return content
			}
			return content + "\n"
		}
		if merged, ok := mergeSkillFrontmatter(strings.TrimLeftFunc(content, unicode.IsSpace), name, description); ok {
			return merged
		}
	}
	doc, err := renderFrontmatterDoc(skillFrontmatter{
		Name:        name,
		Description: strings.TrimSpace(description),
	}, content)
	if err != nil {
		return content
	}
	return doc
}

type skillFrontmatterParts struct {
	openDelim    string
	eol          string
	fmRaw        string
	closeAndBody string
}

func splitSkillFrontmatter(content string) (skillFrontmatterParts, bool) {
	var eol string
	var fmStart int
	switch {
	case strings.HasPrefix(content, "---\r\n"):
		eol, fmStart = "\r\n", 5
	case strings.HasPrefix(content, "---\n"):
		eol, fmStart = "\n", 4
	default:
		return skillFrontmatterParts{}, false
	}
	for pos := fmStart; pos < len(content); {
		nlRel := strings.IndexByte(content[pos:], '\n')
		lineEnd, nextPos := len(content), len(content)
		if nlRel >= 0 {
			lineEnd = pos + nlRel
			nextPos = lineEnd + 1
		}
		line := strings.TrimSuffix(content[pos:lineEnd], "\r")
		if strings.TrimRight(line, " \t") == "---" {
			if pos == fmStart {
				return skillFrontmatterParts{}, false
			}
			return skillFrontmatterParts{
				openDelim:    content[:fmStart],
				eol:          eol,
				fmRaw:        content[fmStart:pos],
				closeAndBody: content[pos:],
			}, true
		}
		if strings.HasPrefix(line, "---") || strings.HasPrefix(line, "...") {
			if len(line) == 3 {
				return skillFrontmatterParts{}, false
			}
			if r, _ := utf8.DecodeRuneInString(line[3:]); unicode.IsSpace(r) {
				return skillFrontmatterParts{}, false
			}
		}
		pos = nextPos
	}
	return skillFrontmatterParts{}, false
}

func mergeSkillFrontmatter(content, name, description string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	parts, ok := splitSkillFrontmatter(content)
	if !ok {
		return "", false
	}

	// Decoding into a map validates YAML, rejects duplicate keys, and resolves
	// merge keys (`<<:`) so inherited fields like description are respected.
	var before map[string]any
	if err := yaml.Unmarshal([]byte(parts.fmRaw), &before); err != nil || before == nil {
		return "", false
	}
	if !isEmptyFrontmatterValue(before["name"]) {
		return "", false
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(parts.fmRaw), &doc); err != nil ||
		len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return "", false
	}

	desc := strings.TrimSpace(description)
	needDesc := desc != "" && isEmptyFrontmatterValue(before["description"])
	mapping := doc.Content[0]

	// Fast path: when no existing top-level key needs replacement and the
	// mapping is block-style, insert only the missing field line(s) right
	// after the opening delimiter so the original YAML block (including
	// comments, formatting, and trailing block-scalar newlines), closing
	// delimiter, line endings, and body stay byte-for-byte untouched.
	if mapping.Style&yaml.FlowStyle == 0 &&
		findYAMLMappingKey(mapping, "name") < 0 &&
		(!needDesc || findYAMLMappingKey(mapping, "description") < 0) {
		prefixNodes := []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "name"},
			newYAMLStringNode(name),
		}
		if needDesc {
			prefixNodes = append(prefixNodes,
				&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "description"},
				newYAMLStringNode(desc),
			)
		}
		prefixMap := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: prefixNodes}
		if prefix, ok := encodeYAMLWithEOL(prefixMap, parts.eol); ok {
			candidate := ensureTrailingEOL(parts.openDelim+prefix+parts.fmRaw+parts.closeAndBody, parts.eol)
			if verifySkillFrontmatterMerge(candidate, before, name, desc, needDesc) {
				return candidate, true
			}
		}
	}

	return rewriteSkillFrontmatterNode(parts, &doc, before, name, desc, needDesc)
}

func rewriteSkillFrontmatterNode(
	parts skillFrontmatterParts,
	doc *yaml.Node,
	before map[string]any,
	name, desc string,
	needDesc bool,
) (string, bool) {
	mapping := doc.Content[0]
	mapping.Style = 0

	set := func(key, value string) {
		replacement := newYAMLStringNode(value)
		if idx := findYAMLMappingKey(mapping, key); idx >= 0 {
			old := mapping.Content[idx+1]
			if old.Anchor != "" {
				expandYAMLAliasesOf(doc, old)
			}
			replacement.HeadComment = old.HeadComment
			replacement.LineComment = old.LineComment
			replacement.FootComment = old.FootComment
			mapping.Content[idx+1] = replacement
			return
		}
		mapping.Content = append([]*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
			replacement,
		}, mapping.Content...)
	}

	if needDesc {
		set("description", desc)
	}
	set("name", name)

	encoded, ok := encodeYAMLWithEOL(doc, parts.eol)
	if !ok {
		return "", false
	}
	candidate := ensureTrailingEOL(parts.openDelim+encoded+parts.closeAndBody, parts.eol)
	if !verifySkillFrontmatterMerge(candidate, before, name, desc, needDesc) {
		return "", false
	}
	return candidate, true
}

func verifySkillFrontmatterMerge(candidate string, before map[string]any, name, desc string, needDesc bool) bool {
	parts, ok := splitSkillFrontmatter(candidate)
	if !ok {
		return false
	}
	var after map[string]any
	if err := yaml.Unmarshal([]byte(parts.fmRaw), &after); err != nil || after == nil {
		return false
	}
	if gotName, ok := after["name"].(string); !ok || gotName != name {
		return false
	}
	if needDesc {
		if gotDesc, ok := after["description"].(string); !ok || gotDesc != desc {
			return false
		}
	}
	parsedName, parsedDesc := skill.ParseSkillFrontmatter(candidate)
	if parsedName != name || (needDesc && parsedDesc != desc) {
		return false
	}
	for k, v := range before {
		if k == "name" || (needDesc && k == "description") {
			continue
		}
		afterV, exists := after[k]
		if !exists || !reflect.DeepEqual(afterV, v) {
			return false
		}
	}
	for k := range after {
		if k == "name" || (needDesc && k == "description") {
			continue
		}
		if _, existed := before[k]; !existed {
			return false
		}
	}
	return true
}

func isEmptyFrontmatterValue(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) == ""
}

func findYAMLMappingKey(mapping *yaml.Node, key string) int {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		k := mapping.Content[i]
		if k.Kind == yaml.AliasNode && k.Alias != nil {
			k = k.Alias
		}
		if k.Kind == yaml.ScalarNode && k.Tag == "!!str" && k.Value == key {
			return i
		}
	}
	return -1
}

func newYAMLStringNode(value string) *yaml.Node {
	var n yaml.Node
	n.SetString(value)
	if strings.ContainsAny(value, "\r\n") {
		n.Style = yaml.DoubleQuotedStyle
	}
	return &n
}

func encodeYAMLWithEOL(node *yaml.Node, eol string) (string, bool) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		_ = enc.Close()
		return "", false
	}
	if err := enc.Close(); err != nil {
		return "", false
	}
	out := buf.String()
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	if eol == "\r\n" {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return out, true
}

func expandYAMLAliasesOf(n, target *yaml.Node) {
	for i, child := range n.Content {
		if child.Kind == yaml.AliasNode && child.Alias == target {
			expanded := cloneYAMLNode(target)
			expanded.HeadComment = child.HeadComment
			expanded.LineComment = child.LineComment
			expanded.FootComment = child.FootComment
			n.Content[i] = expanded
			continue
		}
		expandYAMLAliasesOf(child, target)
	}
}

func cloneYAMLNode(n *yaml.Node) *yaml.Node {
	clone := *n
	clone.Anchor = ""
	clone.Alias = nil
	if len(n.Content) > 0 {
		clone.Content = make([]*yaml.Node, len(n.Content))
		for i, child := range n.Content {
			clone.Content[i] = cloneYAMLNode(child)
		}
	}
	return &clone
}

func ensureTrailingEOL(s, eol string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	if eol == "\r\n" && strings.HasSuffix(s, "\r") {
		return s + "\n"
	}
	return s + eol
}
