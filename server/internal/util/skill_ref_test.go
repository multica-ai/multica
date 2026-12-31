package util

import "testing"

func TestExtractActiveSkillRefs(t *testing.T) {
	t.Run("accepts both slash and dollar labels", func(t *testing.T) {
		refs := ExtractActiveSkillRefs("Run [/pr-review](slash://skill/id-1) and [$ui-mocks](slash://skill/id-2)")
		if len(refs) != 2 {
			t.Fatalf("got %d refs, want 2: %+v", len(refs), refs)
		}
		if refs[0].ID != "id-1" || refs[0].Label != "pr-review" {
			t.Errorf("refs[0] = %+v", refs[0])
		}
		if refs[1].ID != "id-2" || refs[1].Label != "ui-mocks" {
			t.Errorf("refs[1] = %+v", refs[1])
		}
	})

	t.Run("deduplicates by ID in first-seen order", func(t *testing.T) {
		refs := ExtractActiveSkillRefs("[$a](slash://skill/same) and [/b](slash://skill/same) and [$c](slash://skill/other)")
		if len(refs) != 2 || refs[0].ID != "same" || refs[1].ID != "other" {
			t.Fatalf("unexpected refs: %+v", refs)
		}
	})

	t.Run("ignores code spans, fenced blocks, and blockquotes", func(t *testing.T) {
		cases := []string{
			"`[/review](slash://skill/id-1)`",
			"`[$review](slash://skill/id-1)`",
			"```md\n[$review](slash://skill/id-1)\n```",
			"> [/review](slash://skill/id-1)",
			"> [$review](slash://skill/id-1)",
			"![$review](slash://skill/id-1)",
		}
		for _, md := range cases {
			if HasActiveSkillRef(md) {
				t.Errorf("expected inactive skill ref for %q", md)
			}
		}
	})

	t.Run("mixed active and quoted returns only active", func(t *testing.T) {
		md := "> [/quoted](slash://skill/quoted)\n\nPlease run [$live](slash://skill/live) and ignore `[$code](slash://skill/code)`"
		refs := ExtractActiveSkillRefs(md)
		if len(refs) != 1 || refs[0].ID != "live" {
			t.Fatalf("got %+v, want only live", refs)
		}
	})
}

func TestPlainSkillRefs(t *testing.T) {
	got := PlainSkillRefs("Run [$deploy](slash://skill/id-1), then [/review](slash://skill/id-2) the [docs](https://example.com).")
	if want := "Run deploy, then review the [docs](https://example.com)."; got != want {
		t.Errorf("PlainSkillRefs() = %q, want %q", got, want)
	}
	if refs := ExtractActiveSkillRefs(got); len(refs) != 0 {
		t.Errorf("still invokes %+v", refs)
	}
}
