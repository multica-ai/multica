package service

import (
	"context"
	"strings"
	"testing"
)

func TestNormalizeTaskModel(t *testing.T) {
	t.Parallel()
	ptr := func(s string) *string { return &s }

	for _, tc := range []struct {
		name   string
		raw    *string
		want   string
		wantOK bool
	}{
		{name: "absent", raw: nil, want: "", wantOK: true},
		{name: "trimmed", raw: ptr("  claude-sonnet  "), want: "claude-sonnet", wantOK: true},
		{name: "blank", raw: ptr("   "), wantOK: false},
		{name: "empty", raw: ptr(""), wantOK: false},
		{name: "at limit", raw: ptr(strings.Repeat("m", MaxTaskModelLength)), want: strings.Repeat("m", MaxTaskModelLength), wantOK: true},
		{name: "over limit", raw: ptr(strings.Repeat("m", MaxTaskModelLength+1)), wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := NormalizeTaskModel(tc.raw)
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("NormalizeTaskModel = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestWithTaskModel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if got := taskModelFromContext(ctx); got != "" {
		t.Fatalf("bare context model = %q, want empty", got)
	}
	if got := taskModelFromContext(WithTaskModel(ctx, "")); got != "" {
		t.Fatalf("empty model = %q, want empty", got)
	}
	if got := taskModelFromContext(WithTaskModel(ctx, "claude-haiku")); got != "claude-haiku" {
		t.Fatalf("model = %q, want claude-haiku", got)
	}
}
