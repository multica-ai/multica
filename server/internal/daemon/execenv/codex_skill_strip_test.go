package execenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestStripSkillsConfigEntries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "no skills config — returned unchanged",
			in:   "model = \"o3\"\n",
			want: "model = \"o3\"\n",
		},
		{
			name: "drops well-formed file-backed entry",
			in: `model = "o3"

[[skills.config]]
path = "/Users/x/SKILL.md"
enabled = true
`,
			want: `model = "o3"
`,
		},
		{
			name: "drops plugin entry that lacks path",
			in: `[[skills.config]]
name = "superpowers:brainstorming"
enabled = false

[profiles.default]
model = "o3"
`,
			want: `[profiles.default]
model = "o3"
`,
		},
		{
			name: "drops a mix of consecutive entries and preserves surrounding tables",
			in: `model = "o3"

[[skills.config]]
path = "/Users/x/SKILL.md"
enabled = false

[[skills.config]]
path = "/Users/y/SKILL.md"
enabled = false

[[skills.config]]
name = "superpowers:brainstorming"
enabled = false

[profiles.default]
model = "o3"

[mcp_servers.foo]
command = "foo"
`,
			want: `model = "o3"

[profiles.default]
model = "o3"

[mcp_servers.foo]
command = "foo"
`,
		},
		{
			name: "skills.config at EOF",
			in: `model = "o3"

[[skills.config]]
name = "superpowers:dispatching-parallel-agents"
enabled = false
`,
			want: `model = "o3"
`,
		},
		{
			name: "preserves unrelated [skills] table (single brackets)",
			in: `[skills]
discovery_path = "skills"
`,
			want: `[skills]
discovery_path = "skills"
`,
		},
		{
			name: "fully empty after strip returns empty string",
			in: `[[skills.config]]
name = "x"
enabled = false
`,
			want: ``,
		},
		{
			name: "drops headers with inline comments, spacing, or quoted keys",
			in: `model = "o3"

[[skills.config]] # desktop plugin
name = "superpowers:brainstorming"

[[ skills.config ]]
name = "spaced"

[[skills."config"]]
name = "quoted"

[profiles.default]
model = "o3"
`,
			want: `model = "o3"

[profiles.default]
model = "o3"
`,
		},
		{
			name: "preserves multiline string containing literal [[skills.config]]",
			in: `model = "o3"

[model_providers.custom]
name = "custom"
note = '''
[[skills.config]]
name = "must-stay"
'''
`,
			want: `model = "o3"

[model_providers.custom]
name = "custom"
note = '''
[[skills.config]]
name = "must-stay"
'''
`,
		},
		{
			name: "drops multiline values starting with [ inside [[skills.config]]",
			in: `model = "o3"

[[skills.config]]
name = "superpowers:brainstorming"
note = """
[not_a_table]
still inside skills.config
"""
enabled = false

[profiles.default]
model = "o3"
`,
			want: `model = "o3"

[profiles.default]
model = "o3"
`,
		},
		{
			name: "drops skills.config key inside [skills] while keeping discovery_path",
			in: `[skills]
discovery_path = "skills"
config = [{ name = "superpowers:brainstorming", enabled = false }]
`,
			want: `[skills]
discovery_path = "skills"
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := stripSkillsConfigEntries(tt.in)
			if got != tt.want {
				t.Errorf("stripSkillsConfigEntries result mismatch\n--- got ---\n%s\n--- want ---\n%s", got, tt.want)
			}
		})
	}
}

func TestSanitizeCopiedCodexConfig(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	original := `model = "o3"

[[skills.config]]
name = "superpowers:brainstorming"
enabled = false

[[skills.config]]
path = "/Users/x/SKILL.md"
enabled = true

[profiles.default]
model = "o3"
`
	if err := os.WriteFile(configPath, []byte(original), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	if err := sanitizeCopiedCodexConfig(configPath); err != nil {
		t.Fatalf("sanitizeCopiedCodexConfig failed: %v", err)
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read result: %v", err)
	}
	got := string(data)
	if strings.Contains(got, "[[skills.config]]") {
		t.Errorf("expected all [[skills.config]] entries to be removed, got:\n%s", got)
	}
	if !strings.Contains(got, `[profiles.default]`) {
		t.Errorf("unrelated tables should be preserved, got:\n%s", got)
	}
	if !strings.Contains(got, `model = "o3"`) {
		t.Errorf("top-level keys should be preserved, got:\n%s", got)
	}
}

func TestSanitizeCopiedCodexConfigNoop(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	original := "model = \"o3\"\n"
	if err := os.WriteFile(configPath, []byte(original), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	infoBefore, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}

	if err := sanitizeCopiedCodexConfig(configPath); err != nil {
		t.Fatalf("sanitizeCopiedCodexConfig failed: %v", err)
	}

	infoAfter, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Errorf("file should not be rewritten when there is nothing to strip")
	}
	data, _ := os.ReadFile(configPath)
	if string(data) != original {
		t.Errorf("content drifted: got %q, want %q", data, original)
	}
}

func TestSanitizeCopiedCodexConfigMissingFile(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "does-not-exist.toml")
	if err := sanitizeCopiedCodexConfig(missing); err != nil {
		t.Errorf("missing file should be a no-op, got error: %v", err)
	}
}

func TestStripCodexMcpServerEntries(t *testing.T) {
	t.Parallel()

	in := `model = "gpt-5.4"
mcp_servers = { inline_srv = { command = "inline" } }
mcp_servers.dotted.command = "dotted"

[model_providers.custom]
name = "custom"
note = '''
[mcp_servers.fake_inside_string]
command = "must-stay"
'''

[mcp_servers.github]
command = "npx"
args = ["-y", "github-mcp"]

[mcp_servers.github.env]
GITHUB_TOKEN = "secret"

[mcp_servers."quoted.server"]
url = "https://mcp.example.com"

[profiles.default]
model = "o3"

[mcp_servers]
bare = { command = "bare-cmd" }
`

	got := string(stripCodexMcpServerEntries([]byte(in)))
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("stripped config is not valid TOML: %v\n---\n%s", err, got)
	}
	if _, hasMcp := parsed["mcp_servers"]; hasMcp {
		t.Fatalf("mcp_servers leaked after strip: %#v\n---\n%s", parsed["mcp_servers"], got)
	}
	if parsed["model"] != "gpt-5.4" {
		t.Errorf("model = %v, want gpt-5.4", parsed["model"])
	}
	if _, ok := parsed["model_providers"]; !ok {
		t.Errorf("model_providers table dropped unexpectedly\n---\n%s", got)
	}
	if _, ok := parsed["profiles"]; !ok {
		t.Errorf("profiles table dropped unexpectedly\n---\n%s", got)
	}
	if !strings.Contains(got, "[mcp_servers.fake_inside_string]") {
		t.Errorf("literal string inside unrelated table must be preserved\n---\n%s", got)
	}
}

func TestStripCodexPersonalInstructions(t *testing.T) {
	t.Parallel()

	in := `model = "gpt-5.4"
model_catalog_json = "catalog.json"
model_instructions_file = "personal-model.md"
experimental_instructions_file = "personal-legacy.md"
developer_instructions = """
Always write a 5-section plan before answering.
Never skip personal style rules.
"""
base_instructions = '''
Personal base instructions line 1
Personal base instructions line 2
'''
instructions = "legacy inline personal instructions"

[profiles.default]
model = "o3"
model_instructions_file = "profile-instructions.md"
developer_instructions = "Profile personal instructions"
`

	got := string(stripCodexMcpServerEntries([]byte(in)))
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("stripped config is not valid TOML: %v\n---\n%s", err, got)
	}
	for _, banned := range []string{
		"model_instructions_file",
		"experimental_instructions_file",
		"developer_instructions",
		"base_instructions",
		"instructions",
	} {
		if _, found := parsed[banned]; found {
			t.Errorf("root key %q leaked after strip:\n%s", banned, got)
		}
	}
	if parsed["model"] != "gpt-5.4" {
		t.Errorf("model = %v, want gpt-5.4", parsed["model"])
	}
	if parsed["model_catalog_json"] != "catalog.json" {
		t.Errorf("model_catalog_json = %v, want catalog.json", parsed["model_catalog_json"])
	}
	profiles, _ := parsed["profiles"].(map[string]any)
	defProf, _ := profiles["default"].(map[string]any)
	if defProf["model"] != "o3" {
		t.Errorf("profiles.default.model = %v, want o3", defProf["model"])
	}
	for _, banned := range []string{"model_instructions_file", "developer_instructions"} {
		if _, found := defProf[banned]; found {
			t.Errorf("profiles.default.%s leaked after strip:\n%s", banned, got)
		}
	}
}

func TestStripCodexPersonalInstructionsInlineTables(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
	}{
		{
			name: "root profiles inline table",
			in: `profile = "work"
profiles = { work = { model = "o3", model_instructions_file = "personal.md", developer_instructions = "secret dev", base_instructions = "secret base", mcp_servers = { g = { command = "x" } } }, fast = { model = "gpt-5" } }
`,
		},
		{
			name: "section [profiles] with single-line inline table entry",
			in: `profile = "work"

[profiles]
work = { model = "o3", experimental_instructions_file = "legacy.md", developer_instructions = "secret dev" }
fast = { model = "gpt-5" }
`,
		},
		{
			name: "dotted profiles.work inline table",
			in: `profile = "work"
profiles.work = { model = "o3", model_instructions_file = "personal.md", instructions = "secret inline" }
profiles.fast = { model = "gpt-5" }
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := string(stripCodexMcpServerEntries([]byte(tc.in)))
			var parsed map[string]any
			if err := toml.Unmarshal([]byte(got), &parsed); err != nil {
				t.Fatalf("stripped config is not valid TOML: %v\n---\n%s", err, got)
			}
			profiles, _ := parsed["profiles"].(map[string]any)
			work, _ := profiles["work"].(map[string]any)
			fast, _ := profiles["fast"].(map[string]any)
			if work["model"] != "o3" {
				t.Errorf("profiles.work.model = %v, want o3\n---\n%s", work["model"], got)
			}
			if fast["model"] != "gpt-5" {
				t.Errorf("profiles.fast.model = %v, want gpt-5\n---\n%s", fast["model"], got)
			}
			for _, banned := range []string{
				"model_instructions_file",
				"experimental_instructions_file",
				"developer_instructions",
				"base_instructions",
				"instructions",
				"mcp_servers",
			} {
				if _, found := work[banned]; found {
					t.Errorf("profiles.work.%s leaked after strip:\n%s", banned, got)
				}
			}
		})
	}
}
