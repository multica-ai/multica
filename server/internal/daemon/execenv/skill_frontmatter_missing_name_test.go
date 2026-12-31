package execenv

import (
	"math"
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

func TestEnsureSkillFrontmatterAddsNameToNullFrontmatter(t *testing.T) {
	t.Parallel()
	const body = "# Instructions\r\n\r\nKeep this body unchanged.\n"
	cases := []struct {
		name, fm, slug, want string
	}{
		{"comment only", "# TODO\n", "review", "name: review\n# TODO\n"},
		{"null", "null\n", "review", "name: review\n"},
		{"tilde", "~\n", "review", "name: review\n"},
		{"uppercase null", "NULL\n", "review", "name: review\n"},
		{"null with numeric name", "~\n", "true", "name: \"true\"\n"},
	}
	for _, tc := range cases {
		for _, eol := range []string{"\n", "\r\n"} {
			t.Run(tc.name+"/"+map[string]string{"\n": "LF", "\r\n": "CRLF"}[eol], func(t *testing.T) {
				convert := func(s string) string { return strings.ReplaceAll(s, "\n", eol) }
				input := convert("---\n"+tc.fm+"---\n") + body
				want := convert("---\n"+tc.want+"---\n") + body
				got := ensureSkillFrontmatter(input, tc.slug, "")
				if got != want {
					t.Fatalf("got  %q\nwant %q", got, want)
				}
				fm, gotBody, ok := frontmatterParts(got)
				if !ok || gotBody != body {
					t.Fatalf("frontmatter or body changed: %q", got)
				}
				var decoded map[string]any
				if err := yaml.Unmarshal([]byte(fm), &decoded); err != nil {
					t.Fatalf("invalid output: %v\n%s", err, got)
				}
				if !reflect.DeepEqual(decoded, map[string]any{"name": tc.slug}) {
					t.Errorf("frontmatter = %#v, want only name %q", decoded, tc.slug)
				}
				again := ensureSkillFrontmatter(got, tc.slug, "")
				if tc.slug == "review" && again != got {
					t.Errorf("normalization is not stable: %q", again)
				}
				_, againBody, ok := frontmatterParts(again)
				if !ok || againBody != body || !frontmatterNameIs(again, tc.slug) {
					t.Errorf("repeated normalization changed the skill: %q", again)
				}
			})
		}
	}
}

func TestEnsureSkillFrontmatterQuotesInjectedNames(t *testing.T) {
	t.Parallel()
	cases := []struct{ slug, want string }{
		{"review", "review"},
		{"123", "\"123\""},
		{"true", "\"true\""},
		{"false", "\"false\""},
		{"null", "\"null\""},
		{"2024-01-01", "\"2024-01-01\""},
		{".nan", "\".nan\""},
		{"review: changes", "\"review: changes\""},
		{"review # comment", "\"review # comment\""},
	}
	for _, tc := range cases {
		for _, eol := range []string{"\n", "\r\n"} {
			t.Run(tc.slug+"/"+map[string]string{"\n": "LF", "\r\n": "CRLF"}[eol], func(t *testing.T) {
				convert := func(s string) string { return strings.ReplaceAll(s, "\n", eol) }
				rest := convert("description: 'Review changes' # keep comment\n---\n") + "Body\r\n"
				input := "---" + eol + rest
				want := "---" + eol + "name: " + tc.want + eol + rest
				got := ensureSkillFrontmatter(input, tc.slug, "")
				if got != want {
					t.Fatalf("got  %q\nwant %q", got, want)
				}
				if !frontmatterNameIs(got, tc.slug) {
					t.Errorf("name is not the string %q: %q", tc.slug, got)
				}
			})
		}
	}
}

func TestEnsureSkillFrontmatterPreservesNaN(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, fm, want string }{
		{"block", "score: .nan\ndisable-model-invocation: true # keep\n", "name: review\nscore: .nan\ndisable-model-invocation: true # keep\n"},
		{"flow", "{score: .nan, disable-model-invocation: true}\n", "{name: review, score: .nan, disable-model-invocation: true}\n"},
		{"nested flow", "{metadata: {scores: [.nan, .inf, -.inf]}, disable-model-invocation: true}\n", "{name: review, metadata: {scores: [.nan, .inf, -.inf]}, disable-model-invocation: true}\n"},
		{"non-string map keys", "{metadata: {1: .nan, .nan: value}}\n", "{name: review, metadata: {1: .nan, .nan: value}}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ensureSkillFrontmatter("---\n"+tc.fm+"---\nBody\n", "review", "")
			want := "---\n" + tc.want + "---\nBody\n"
			if got != want {
				t.Errorf("got  %q\nwant %q", got, want)
			}
			fm, body, ok := frontmatterParts(got)
			if !ok || body != "Body\n" {
				t.Fatalf("frontmatter or body changed: %q", got)
			}
			var before, after map[string]any
			if err := yaml.Unmarshal([]byte(tc.fm), &before); err != nil {
				t.Fatal(err)
			}
			if err := yaml.Unmarshal([]byte(fm), &after); err != nil {
				t.Fatalf("invalid output: %v\n%s", err, got)
			}
			before["name"] = "review"
			if !frontmatterValuesEqual(before, after) {
				t.Errorf("metadata changed: before %#v, after %#v", before, after)
			}
		})
	}
}

func TestFrontmatterValuesEqual(t *testing.T) {
	t.Parallel()
	nan := math.NaN()
	cases := []struct {
		name string
		a, b any
		want bool
	}{
		{"nan", nan, nan, true},
		{"nan and number", nan, 1.0, false},
		{"nan and string", nan, ".nan", false},
		{"different nested values", map[string]any{"a": []any{nan, 1}}, map[string]any{"a": []any{nan, 2}}, false},
		{"missing key", map[string]any{"a": nan}, map[string]any{"b": nan}, false},
		{"nil and empty slice", []any(nil), []any{}, false},
		{"nil and empty map", map[string]any(nil), map[string]any{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := frontmatterValuesEqual(tc.a, tc.b); got != tc.want {
				t.Errorf("equal = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEnsureSkillFrontmatterReusesNodeRewriteWithComments(t *testing.T) {
	t.Parallel()
	input := "---\n# heading\n{description: Review changes, metadata: {owner: team}} # inline\n# footer\n---\nBody\n"
	got := ensureSkillFrontmatter(input, "review", "")
	fm, body, ok := frontmatterParts(got)
	if !ok || body != "Body\n" {
		t.Fatalf("frontmatter or body changed: %q", got)
	}
	var decoded map[string]any
	if err := yaml.Unmarshal([]byte(fm), &decoded); err != nil {
		t.Fatalf("invalid output: %v\n%s", err, got)
	}
	want := map[string]any{"name": "review", "description": "Review changes", "metadata": map[string]any{"owner": "team"}}
	if !reflect.DeepEqual(decoded, want) {
		t.Errorf("frontmatter = %#v, want %#v", decoded, want)
	}
	for _, comment := range []string{"# heading", "# inline", "# footer"} {
		if !strings.Contains(fm, comment) {
			t.Errorf("missing comment %q:\n%s", comment, got)
		}
	}
}
