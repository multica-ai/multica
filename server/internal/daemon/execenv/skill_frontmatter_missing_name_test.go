package execenv

import (
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestEnsureSkillFrontmatterAddsMissingNameToValidMappings(t *testing.T) {
	t.Parallel()
	const body = "# Instructions\n\nKeep this body unchanged.\n"
	cases := []struct {
		name string
		fm   string
	}{
		{"block", "description: Review changes\ndisable-model-invocation: true\n"},
		{"indented block", "  description: Review changes\n  disable-model-invocation: true\n"},
		{"flow", "{description: Review changes, disable-model-invocation: true}\n"},
		{"multiline flow", "{\n  description: Review changes,\n  disable-model-invocation: true\n}\n"},
		{"tagged", "!!map\ndescription: Review changes\ndisable-model-invocation: true\n"},
		{"anchored root", "&root\ndescription: Review changes\ndisable-model-invocation: true\n"},
		{"nested name", "{description: Review changes, disable-model-invocation: true, metadata: {name: nested}}\n"},
		{"aliases and merge", "metadata: &meta {owner: team}\nother: {<<: *meta}\ndisable-model-invocation: true\n"},
		{"flow with aliases", "{metadata: &meta {owner: team}, other: *meta, disable-model-invocation: true}\n"},
	}
	for _, tc := range cases {
		for _, eol := range []string{"\n", "\r\n"} {
			t.Run(tc.name+"/"+map[string]string{"\n": "LF", "\r\n": "CRLF"}[eol], func(t *testing.T) {
				input := strings.ReplaceAll("---\n"+tc.fm+"---\n", "\n", eol) + body
				var before map[string]any
				if err := yaml.Unmarshal([]byte(tc.fm), &before); err != nil {
					t.Fatalf("invalid test input: %v", err)
				}
				got := ensureSkillFrontmatter(input, "review", "database description")
				fm, gotBody, ok := frontmatterParts(got)
				if !ok {
					t.Fatalf("missing frontmatter:\n%s", got)
				}
				var after map[string]any
				if err := yaml.Unmarshal([]byte(fm), &after); err != nil {
					t.Fatalf("rewritten frontmatter is invalid: %v\n%s", err, got)
				}
				if after["name"] != "review" {
					t.Errorf("name = %#v, want review\n%s", after["name"], got)
				}
				delete(after, "name")
				if !reflect.DeepEqual(before, after) {
					t.Errorf("metadata changed:\nbefore: %#v\nafter:  %#v", before, after)
				}
				if gotBody != body {
					t.Errorf("body = %q, want %q", gotBody, body)
				}
				if again := ensureSkillFrontmatter(got, "review", "database description"); again != got {
					t.Errorf("normalization is not stable:\nfirst:\n%s\nsecond:\n%s", got, again)
				}
			})
		}
	}
}

func TestEnsureSkillFrontmatterMissingNameKeepsPlainInjection(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, input, want string }{
		{
			"plain",
			"---\ndescription: 'Review changes' # keep comment\n---\nbody\n",
			"---\nname: review\ndescription: 'Review changes' # keep comment\n---\nbody\n",
		},
		{
			"existing name in flow",
			"---\n{name: old, description: Review changes, disable-model-invocation: true}\n---\nbody\n",
			"",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ensureSkillFrontmatter(tc.input, "review", "")
			if tc.want != "" && got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			fm, _, ok := frontmatterParts(got)
			if !ok {
				t.Fatalf("missing frontmatter:\n%s", got)
			}
			var m map[string]any
			if err := yaml.Unmarshal([]byte(fm), &m); err != nil {
				t.Fatal(err)
			}
			if m["name"] != "review" {
				t.Errorf("name = %#v", m["name"])
			}
		})
	}
}
