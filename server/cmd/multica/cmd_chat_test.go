package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestChatReadPaginationHint(t *testing.T) {
	for _, tc := range []struct {
		name, output, cursor string
		overview             bool
		wantHint             bool
	}{
		{"history", "table", "2026-01-01T00:00:00Z|abc", true, true},
		{"thread", "table", "123.456", false, true},
		{"last page", "table", "", true, false},
		{"json", "json", "123.456", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.Flags().String("output", tc.output, "")
			var stderr bytes.Buffer
			cmd.SetErr(&stderr)
			resp := map[string]any{"messages": []any{map[string]any{"text": "hello"}}}
			if tc.cursor != "" {
				resp["next_cursor"] = tc.cursor
			}
			out, err := captureStdout(t, func() error { return renderChatRead(cmd, resp, tc.overview) })
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "hello") || strings.Contains(out, "--before") {
				t.Fatalf("unexpected stdout: %q", out)
			}
			if tc.wantHint {
				if !strings.Contains(stderr.String(), `--before "`+tc.cursor+`"`) {
					t.Fatalf("missing cursor hint on stderr: %q", stderr.String())
				}
			} else if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr: %q", stderr.String())
			}
			if tc.output == "json" && !strings.Contains(out, tc.cursor) {
				t.Fatalf("missing JSON cursor: %q", out)
			}
		})
	}
}
