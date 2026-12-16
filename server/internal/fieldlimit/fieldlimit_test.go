package fieldlimit

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCheckIssueDescription(t *testing.T) {
	max := IssueDescriptionMaxChars
	cases := []struct {
		name    string
		next    string
		current string
		wantErr int // Actual of the expected error, 0 for none
	}{
		{name: "empty", next: ""},
		{name: "at the limit", next: strings.Repeat("a", max)},
		{name: "one over", next: strings.Repeat("a", max+1), wantErr: max + 1},
		// Counted in characters, not bytes: 65536 CJK characters take 192 KiB.
		{name: "CJK at the limit", next: strings.Repeat("界", max)},
		{name: "CJK one over", next: strings.Repeat("界", max+1), wantErr: max + 1},
		{name: "emoji at the limit", next: strings.Repeat("🙂", max)},
		// A description stored before the limit can be edited without growing.
		{name: "oversized kept", next: strings.Repeat("a", max+10), current: strings.Repeat("b", max+10)},
		{name: "oversized shrunk", next: strings.Repeat("a", max+5), current: strings.Repeat("b", max+10)},
		{name: "oversized grown", next: strings.Repeat("a", max+11), current: strings.Repeat("b", max+10), wantErr: max + 11},
		// More bytes in the stored text does not mean more characters.
		{name: "longer in bytes only", next: strings.Repeat("a", max+10), current: strings.Repeat("界", max/2), wantErr: max + 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckIssueDescription(tc.next, tc.current)
			if tc.wantErr == 0 {
				if err != nil {
					t.Fatalf("want no error, got %v", err)
				}
				return
			}
			var tooLong *TooLongError
			if !errors.As(err, &tooLong) {
				t.Fatalf("want *TooLongError, got %v", err)
			}
			if tooLong.Field != "description" || tooLong.Max != max || tooLong.Actual != tc.wantErr {
				t.Fatalf("got %+v", tooLong)
			}
		})
	}
}

func TestCheckAutopilotPrompt(t *testing.T) {
	max := AutopilotPromptMaxChars
	if err := CheckAutopilotPrompt(strings.Repeat("界", max), ""); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	var tooLong *TooLongError
	if err := CheckAutopilotPrompt(strings.Repeat("a", max+1), ""); !errors.As(err, &tooLong) || tooLong.Field != "description" || tooLong.Actual != max+1 {
		t.Fatalf("one over: %v", err)
	}
	if err := CheckAutopilotPrompt(strings.Repeat("a", max+1), strings.Repeat("b", max+2)); err != nil {
		t.Fatalf("a stored prompt over the limit can shrink: %v", err)
	}
}

func TestTooLongErrorMessage(t *testing.T) {
	got := (&TooLongError{Field: "description", Max: 65536, Actual: 70000}).Error()
	if got != "description must be at most 65536 characters (got 70000); put long content in an attachment" {
		t.Fatalf("message = %q", got)
	}
	got = (&TooLongError{Field: "description", Max: 65536}).Error()
	if got != "description must be at most 65536 characters; put long content in an attachment" {
		t.Fatalf("message without size = %q", got)
	}
}

func TestCheckCommentContent(t *testing.T) {
	max := CommentContentMaxChars
	if max != 65536 {
		t.Fatalf("CommentContentMaxChars = %d", max)
	}
	for _, s := range []string{strings.Repeat("a", max), strings.Repeat("界", max)} {
		if err := CheckCommentContent(s, ""); err != nil {
			t.Fatalf("at the limit: %v", err)
		}
	}
	for _, s := range []string{strings.Repeat("a", max+1), strings.Repeat("界", max+1)} {
		var tooLong *TooLongError
		if err := CheckCommentContent(s, ""); !errors.As(err, &tooLong) || tooLong.Field != "content" || tooLong.Max != max || tooLong.Actual != max+1 {
			t.Fatalf("one over: %v", err)
		}
	}
	if err := CheckCommentContent(strings.Repeat("a", max+1), strings.Repeat("b", max+2)); err != nil {
		t.Fatalf("a stored comment over the limit can shrink: %v", err)
	}
	if err := CheckCommentContent(strings.Repeat("a", max+3), strings.Repeat("b", max+2)); err == nil {
		t.Fatal("a stored comment over the limit cannot grow")
	}
}

func TestTruncateCommentContent(t *testing.T) {
	max := CommentContentMaxChars
	for _, s := range []string{"", "short", strings.Repeat("界", max)} {
		if got := TruncateCommentContent(s); got != s {
			t.Fatalf("content within the limit changed: %d chars", utf8.RuneCountInString(got))
		}
	}
	for _, unit := range []string{"a", "界", "🙂"} {
		got := TruncateCommentContent(strings.Repeat(unit, max+100))
		if n := utf8.RuneCountInString(got); n != max {
			t.Fatalf("%q: truncated to %d chars, want %d", unit, n, max)
		}
		if !utf8.ValidString(got) || !strings.HasSuffix(got, commentTruncatedMarker) {
			t.Fatalf("%q: truncated content must be valid UTF-8 ending in the marker", unit)
		}
		if err := CheckCommentContent(got, ""); err != nil {
			t.Fatalf("%q: truncated content is still over the limit: %v", unit, err)
		}
	}
}

func TestCheckDocContent(t *testing.T) {
	max := DocContentMaxChars
	if max != 262144 {
		t.Fatalf("DocContentMaxChars = %d", max)
	}
	if err := CheckDocContent(strings.Repeat("界", max), ""); err != nil {
		t.Fatalf("CJK at the limit: %v", err)
	}
	var tooLong *TooLongError
	if err := CheckDocContent(strings.Repeat("a", max+1), ""); !errors.As(err, &tooLong) || tooLong.Field != "content" || tooLong.Actual != max+1 {
		t.Fatalf("one over: %v", err)
	}
	if err := CheckDocContent(strings.Repeat("a", max+1), strings.Repeat("b", max+2)); err != nil {
		t.Fatalf("a stored doc over the limit can shrink: %v", err)
	}
	if err := CheckDocContent(strings.Repeat("a", max+3), strings.Repeat("b", max+2)); !errors.As(err, &tooLong) {
		t.Fatalf("a stored doc over the limit cannot grow: %v", err)
	}
}

func TestDocOverLiveLimit(t *testing.T) {
	max := DocLiveMaxChars
	if max != 65536 {
		t.Fatalf("DocLiveMaxChars = %d", max)
	}
	for _, tc := range []struct {
		content string
		want    bool
	}{
		{"", false},
		{strings.Repeat("a", max), false},
		{strings.Repeat("a", max+1), true},
		// Characters, not bytes.
		{strings.Repeat("界", max), false},
		{strings.Repeat("🙂", max+1), true},
	} {
		if got := DocOverLiveLimit(tc.content); got != tc.want {
			t.Errorf("DocOverLiveLimit(%d chars, %d bytes) = %v, want %v", utf8.RuneCountInString(tc.content), len(tc.content), got, tc.want)
		}
	}
}

func TestDocEditMaxBytes(t *testing.T) {
	if got := DocEditMaxBytes("short"); got != 4*DocContentMaxChars {
		t.Fatalf("under the limit: %d", got)
	}
	// A doc from before the limit may keep its length in four-byte characters.
	if got := DocEditMaxBytes(strings.Repeat("a", 300_000)); got != 1_200_000 {
		t.Fatalf("over the limit: %d", got)
	}
}
