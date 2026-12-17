package handler

import (
	"strings"
	"testing"
)

func TestChatTitleSourceTextClipsLongMessage(t *testing.T) {
	short := "fix the login bug"
	if got := chatTitleSourceText(short); got != short {
		t.Fatalf("short message = %q, want unchanged", got)
	}

	long := strings.Repeat("长", chatTitleSourceMaxRunes+100)
	got := chatTitleSourceText(long)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("clipped message missing ellipsis")
	}
	if runes := []rune(got); len(runes) != chatTitleSourceMaxRunes+1 {
		t.Fatalf("clipped message = %d runes, want %d + ellipsis", len(runes), chatTitleSourceMaxRunes)
	}
	if !strings.HasPrefix(got, strings.Repeat("长", chatTitleSourceMaxRunes)) {
		t.Fatal("clipped message did not keep the opening text")
	}
}
