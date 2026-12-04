package fieldlimit

import (
	"errors"
	"strings"
	"testing"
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
