package daemon

import (
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type usageTimingKey struct{}

// A task may have multiple attempts. The message drain and terminal reporter
// share this observer, never the text or tool arguments.
type usageTiming struct {
	mu                     sync.Mutex
	ready, first, last     time.Duration
	elapsed, waits         time.Duration
	samples, chunks, tools int
	invalid                bool
}

func (s *usageTiming) begin(now time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishTurn()
	s.ready = now
	s.tools = 0
}

func (s *usageTiming) observe(msg agent.Message, now time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.invalid {
		return
	}
	switch msg.Type {
	case agent.MessageText, agent.MessageThinking:
		if msg.Content == "" {
			return
		}
		if s.tools > 0 {
			// Interleaved tool and text streams have no distinct decode window.
			s.invalid = true
			return
		}
		if s.chunks == 0 {
			s.first = now
		}
		s.last = now
		s.chunks++
	case agent.MessageToolUse:
		if s.chunks > 0 {
			s.last = now
			s.finishTurn()
		} else if s.tools == 0 {
			// There is no first delta for a tool-only turn. Its output tokens
			// are in the run total, so the other turns cannot be used alone.
			s.invalid = true
		}
		s.tools++
	case agent.MessageToolResult:
		if s.tools > 0 {
			s.tools--
			if s.tools == 0 {
				s.ready = now
			}
		}
	case agent.MessageError:
		s.finishTurn()
	}
}

func (s *usageTiming) finishTurn() {
	if s.chunks == 0 {
		return
	}
	elapsed, wait := s.last-s.first, s.first-s.ready
	// One flush or a short burst after a long wait is often buffered output.
	// We have no per-turn token count to subtract if part of the run is missing.
	if s.chunks < 2 || wait < 0 || elapsed < 100*time.Millisecond ||
		(elapsed < time.Second && wait > 4*elapsed) {
		s.invalid = true
	}
	s.elapsed += elapsed
	s.waits += wait
	s.samples++
	s.chunks = 0
}

func (s *usageTiming) attach(rows []TaskUsageEntry) {
	// Elapsed time cannot be assigned to individual models on a mixed run.
	if len(rows) != 1 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishTurn()
	timing := &protocol.UsageTiming{
		GenerationDurationMs: s.elapsed.Milliseconds(),
		TTFTMsSum:            s.waits.Milliseconds(),
		TTFTSampleCount:      int64(s.samples),
	}
	if !s.invalid && timing.Usable(rows[0].OutputTokens) {
		rows[0].Timing = timing
	}
}
