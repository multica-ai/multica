package connectedapps

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateKeepsValidUTF8(t *testing.T) {
	// 200 three-byte characters: a 500-byte cut lands inside one of them.
	summary := strings.Repeat("审", 200)

	got := truncate(summary, 500)

	if !utf8.ValidString(got) {
		t.Fatalf("truncate returned invalid UTF-8: %q", got[len(got)-8:])
	}
	if want := strings.Repeat("审", 166) + "…"; got != want {
		t.Fatalf("truncate = %d bytes, want %d bytes", len(got), len(want))
	}
}

func TestTruncateLeavesShortStringsAlone(t *testing.T) {
	if got := truncate("审批", 6); got != "审批" {
		t.Fatalf("truncate = %q, want unchanged", got)
	}
	if got := truncate("abcdef", 3); got != "abc…" {
		t.Fatalf("truncate = %q, want %q", got, "abc…")
	}
}
