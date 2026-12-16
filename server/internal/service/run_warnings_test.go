package service

import (
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/redact"
)

func TestRunWarningFallbackNotice(t *testing.T) {
	tests := []struct {
		name   string
		result string
		want   string
	}{
		{name: "no result"},
		{name: "no warnings", result: `{"output":"done"}`},
		{name: "unreadable", result: `{"warnings":"x"}`},
		{name: "unknown code", result: `{"warnings":[{"code":"other"}]}`},
		{
			name:   "stop without tool counts",
			result: `{"warnings":[{"code":"safeguards_interrupted","stops":1}]}`,
			want:   "> **Multica:** the model's safety classifier stopped a response during this run. The report below",
		},
		{
			name:   "dropped and interrupted calls",
			result: `{"warnings":[{"code":"safeguards_interrupted","category":"cyber","stops":2,"tool_calls_not_run":2,"tool_calls_interrupted":1}]}`,
			want:   "(category: `cyber`). 2 tool call(s) in it did not run and 1 were interrupted while running.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runWarningFallbackNotice([]byte(tt.result))
			if tt.want == "" {
				if got != "" {
					t.Fatalf("notice = %q, want none", got)
				}
				return
			}
			if !strings.Contains(got, tt.want) || !strings.HasSuffix(got, "\n\n") {
				t.Fatalf("notice = %q, want it to contain %q and end with a blank line", got, tt.want)
			}
		})
	}
}

func TestRunWarningFallbackNoticeOmitsUnsafeCategory(t *testing.T) {
	got := runWarningFallbackNotice([]byte("{\"warnings\":[{\"code\":\"safeguards_interrupted\",\"category\":\"x`).\\n\\n**forged**\"}]}"))
	if strings.Contains(got, "forged") || strings.Contains(got, "category") || strings.Count(got, "\n") != 2 {
		t.Fatalf("notice = %q", got)
	}
}

// A credential-shaped category is a valid identifier, so it reaches the note;
// the completion path redacts the note like the report it opens.
func TestRunWarningFallbackNoticeIsRedacted(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	got := redact.Text(runWarningFallbackNotice([]byte(`{"warnings":[{"code":"safeguards_interrupted","category":"` + token + `"}]}`)))
	if strings.Contains(got, token) {
		t.Fatalf("token survived redaction: %q", got)
	}
}
