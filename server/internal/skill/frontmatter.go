// Package skill provides shared utilities for working with SKILL.md files.
package skill

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Keeping the trailing newline inside group 1 matters: yaml.v3's `|` clip
// chomping only preserves a final newline when the input itself contains one.
var frontmatterPattern = regexp.MustCompile(`(?s)\A---\r?\n(.*?\r?\n)---`)

// ParseSkillFrontmatter extracts name and description from the YAML frontmatter
// block of a SKILL.md file. Returns empty strings when the frontmatter is
// absent or malformed so callers can keep treating missing metadata as a
// non-fatal condition, matching the behaviour of the legacy line-based parser.
//
// Values are decoded into a generic map and coerced per key (scalars via their
// literal form, sequences/mappings via JSON) rather than unmarshalled into a
// string struct. This means a structured value in one field never discards a
// valid sibling key, and the coercion mirrors the TS parseFrontmatter in
// packages/core/skills/frontmatter.ts so both sides agree on the same input.
func ParseSkillFrontmatter(content string) (name, description string) {
	if !strings.HasPrefix(content, "---") {
		return "", ""
	}
	match := frontmatterPattern.FindStringSubmatch(content)
	if match == nil {
		return "", ""
	}

	var fm map[string]any
	if err := yaml.Unmarshal([]byte(match[1]), &fm); err != nil {
		return "", ""
	}
	// Trimmed because both fields are single-line labels wherever they are
	// consumed, while YAML block scalars (`description: |`, `description: >`)
	// carry a trailing newline by clip chomping. Storing that newline made the
	// imported skill differ from its own trimmed form, which the skill detail
	// page read as an unsaved edit (MUL-5645). Normalize at the parse seam so
	// no import path has to remember to.
	return strings.TrimSpace(coerceFrontmatterValue(fm["name"])),
		strings.TrimSpace(coerceFrontmatterValue(fm["description"]))
}

// coerceFrontmatterValue renders a decoded YAML value as a string, mirroring the
// TS side: nil becomes empty, strings pass through, other scalars use their
// literal form, and structured values (sequences/mappings) are JSON-encoded.
func coerceFrontmatterValue(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case bool:
		return strconv.FormatBool(val)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case uint64:
		return strconv.FormatUint(val, 10)
	case float64:
		return strconv.FormatFloat(val, 'g', -1, 64)
	default:
		encoded, err := json.Marshal(val)
		if err != nil {
			return ""
		}
		return string(encoded)
	}
}

// SyncFrontmatter returns content as a self-contained SKILL.md whose
// frontmatter carries the skill's description, which Multica edits separately
// from the body. A missing frontmatter block or name is added. A name that is
// already there is kept: the workspace name may differ from the source only
// because an import was renamed to avoid a clash. Content that needs no change,
// or whose frontmatter is not a YAML mapping, is returned untouched.
func SyncFrontmatter(content, name, description string) string {
	description = strings.TrimSpace(description)
	match := frontmatterPattern.FindStringSubmatchIndex(content)
	if match == nil {
		block := &yaml.Node{Kind: yaml.MappingNode}
		setYAMLString(block, "name", name)
		if description != "" {
			setYAMLString(block, "description", description)
		}
		rendered, err := encodeYAML(block)
		if err != nil {
			return content
		}
		return "---\n" + rendered + "---\n\n" + content
	}

	currentName, currentDescription := ParseSkillFrontmatter(content)
	if currentName != "" && (description == "" || description == currentDescription) {
		return content
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content[match[2]:match[3]]), &doc); err != nil ||
		len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return content
	}
	if currentName == "" {
		setYAMLString(doc.Content[0], "name", name)
	}
	if description != "" && description != currentDescription {
		setYAMLString(doc.Content[0], "description", description)
	}
	rendered, err := encodeYAML(&doc)
	if err != nil {
		return content
	}
	return content[:match[2]] + rendered + content[match[3]:]
}

func setYAMLString(mapping *yaml.Node, key, value string) {
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = node
			return
		}
	}
	mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node)
}

func encodeYAML(node *yaml.Node) (string, error) {
	var out strings.Builder
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return out.String(), nil
}
