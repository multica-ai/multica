package handler

import (
	"strings"
	"testing"
)

func TestChatTitleSourceTextKeepsMessagesWithinBudget(t *testing.T) {
	for _, msg := range []string{
		"",
		"fix the login bug",
		strings.Repeat("长", chatTitleSourceMaxRunes),
	} {
		if got := chatTitleSourceText(msg); got != msg {
			t.Fatalf("message of %d runes was changed", len([]rune(msg)))
		}
	}
}

func TestChatTitleSourceTextKeepsHeadAndTail(t *testing.T) {
	head := strings.Repeat("头", chatTitleSourceHeadRunes)
	tail := strings.Repeat("尾", chatTitleSourceTailRunes)

	for _, middle := range []string{
		"中",                       // 2001 runes: the smallest message that gets cut
		strings.Repeat("中", 5000), // a long pasted log
	} {
		got := chatTitleSourceText(head + middle + tail)
		want := head + chatTitleSourceSeparator + tail
		if got != want {
			t.Fatalf("middle of %d runes: got %d runes, want head + separator + tail (%d runes)",
				len([]rune(middle)), len([]rune(got)), len([]rune(want)))
		}
	}
}
