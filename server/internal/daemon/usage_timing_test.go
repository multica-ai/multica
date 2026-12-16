package daemon

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestUsageTiming(t *testing.T) {
	const sec = time.Second
	text := agent.Message{Type: agent.MessageText, Content: "delta"}
	tool := agent.Message{Type: agent.MessageToolUse}
	result := agent.Message{Type: agent.MessageToolResult}
	start := func() *usageTiming {
		s := &usageTiming{}
		s.begin(0)
		s.observe(text, sec)
		s.observe(text, 2*sec)
		s.observe(tool, 3*sec)
		s.observe(result, 33*sec)
		return s
	}
	s := start()
	s.observe(text, 35*sec)
	s.observe(text, 38*sec)
	rows := []TaskUsageEntry{{OutputTokens: 500}}
	s.attach(rows)
	got := rows[0].Timing
	if got == nil || got.GenerationDurationMs != 5000 || got.TTFTMsSum != 3000 || got.TTFTSampleCount != 2 {
		t.Fatalf("timing = %+v, want 5s decode and 3s wait across 2 turns", got)
	}
	mixed := []TaskUsageEntry{{OutputTokens: 300}, {OutputTokens: 200}}
	s.attach(mixed)
	if mixed[0].Timing != nil || mixed[1].Timing != nil {
		t.Fatal("assigned a shared duration twice")
	}
	for _, delay := range []time.Duration{0, time.Millisecond, 300 * time.Millisecond} {
		s := start()
		s.observe(text, 40*sec)
		if delay > 0 {
			s.observe(text, 40*sec+delay)
		}
		rows := []TaskUsageEntry{{OutputTokens: 500}}
		s.attach(rows)
		if rows[0].Timing != nil {
			t.Fatalf("included a partial sample with a %v tail", delay)
		}
	}
}
