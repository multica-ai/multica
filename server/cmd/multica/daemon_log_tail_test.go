package main

import (
	"strings"
	"testing"
)

func TestDaemonLogTailStart(t *testing.T) {
	long := strings.Repeat("x", 8192)
	for _, tc := range []struct {
		name, log string
		lines     int
		want      string
	}{
		{"unterminated", "old\nlatest", 1, "latest"},
		{"terminated", "old\nlatest\n", 1, "latest\n"},
		{"zero lines", "old\nlatest", 0, ""},
		{"blank last line", "old\r\n\r\n", 1, "\r\n"},
		{"across chunks", "old\n" + long, 1, long},
		{"short file", "only", 2, "only"},
		{"empty", "", 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, err := daemonLogTailStart(strings.NewReader(tc.log), int64(len(tc.log)), tc.lines)
			if err != nil {
				t.Fatal(err)
			}
			if want := len(tc.log) - len(tc.want); start != int64(want) {
				t.Fatalf("start = %d, want %d", start, want)
			}
		})
	}
}
