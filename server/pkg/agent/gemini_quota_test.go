package agent

import (
	"testing"
	"time"
)

func TestGeminiQuota(t *testing.T) {
	now := time.Now()
	future := now.Add(time.Hour)
	s := RateLimitSnapshot{ObservedAt: now, Windows: []RateLimitWindow{
		{Label: "Claude and GPT models", Status: RateLimitStatusRejected},
		{Label: "Gemini Models · 5h", ResetsAt: &now},
		{Label: "Gemini Models · weekly", ResetsAt: &future},
	}}
	got, reason := GeminiQuota(s, now)
	if reason != "reported" {
		t.Fatal(reason)
	}
	if len(got.Windows) != 1 || got.Windows[0].Label != s.Windows[2].Label || got.ObservedAt != now {
		t.Fatal("expected the current weekly Gemini window only")
	}
	if s.Windows[0].Label != "Claude and GPT models" {
		t.Fatal("changed another runtime's report")
	}
	if expired, state := GeminiQuota(s, future); len(expired.Windows) != 0 || state != "reset" {
		t.Fatal("expired windows should clear the previous report")
	}
	s.Windows[0].Label = "Gemini Models"
	if selected, _ := GeminiQuota(s, now); len(selected.Windows) != 2 {
		t.Fatal("missing single-bucket label")
	}
}
