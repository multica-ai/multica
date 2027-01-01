package main

import (
	"errors"
	"math"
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
		// Negative counts keep the pre-existing Windows behavior.
		{"negative terminated", "old\nlatest\n", -1, ""},
		{"negative unterminated", "old\nlatest", -1, "latest"},
		{"min int terminated", "old\nlatest\n", math.MinInt, ""},
		{"min int unterminated", "old\nlatest", math.MinInt, "latest"},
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

type failingReaderAt struct{}

func (failingReaderAt) ReadAt([]byte, int64) (int, error) { return 0, errors.New("read failed") }

func TestDaemonLogTailStartReturnsReadError(t *testing.T) {
	if _, err := daemonLogTailStart(failingReaderAt{}, 10, 1); err == nil {
		t.Fatal("expected read error")
	}
}
