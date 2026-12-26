package daemon

import (
	"maps"
	"slices"
	"sync"
	"time"
)

// defaultHintedTaskPollInterval is the safety-net interval of the per-task
// status poll and the idle supplement claim while the server pushes the
// matching hint (daemon:task_terminal, daemon:task_supplement_available) over a
// live WebSocket. The hint is the delivery path; the poll only bounds the delay
// when one hint is lost on a connection that still looks healthy. It is also
// the interval of the batched check that takes these polls over when the server
// supports it (taskCheckLoop). Without a live connection both loops keep their
// short base interval.
const defaultHintedTaskPollInterval = 60 * time.Second

// hintedPollDue reports whether a base tick should poll while hints are live:
// once the hinted interval has passed since the last answered poll. Half a
// base tick of slack keeps request latency and tick jitter from pushing the
// poll a whole tick past the hinted interval.
func hintedPollDue(sinceLast, base, hinted time.Duration) bool {
	return sinceLast >= hinted-base/2
}

// taskTerminalSignals routes daemon:task_terminal hints to every cancellation
// watcher of one task. Unlike taskSupplementSignals, each watcher owns its own
// one-slot channel: a pre-run wait (local directory or Codex session lock) can
// watch the same task as the run-wide watcher, and both must wake. A hint for a
// task nobody watches is dropped.
type taskTerminalSignals struct {
	mu     sync.Mutex
	byTask map[string]map[chan struct{}]struct{}
}

func (s *taskTerminalSignals) subscribe(taskID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byTask == nil {
		s.byTask = make(map[string]map[chan struct{}]struct{})
	}
	subs := s.byTask[taskID]
	if subs == nil {
		subs = make(map[chan struct{}]struct{})
		s.byTask[taskID] = subs
	}
	subs[ch] = struct{}{}
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// A task's set is only dropped once empty, so while ch is subscribed
		// the current set is the one that holds it.
		subs := s.byTask[taskID]
		delete(subs, ch)
		if len(subs) == 0 {
			delete(s.byTask, taskID)
		}
	}
}

func (s *taskTerminalSignals) notify(taskID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.byTask[taskID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *taskTerminalSignals) taskIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Collect(maps.Keys(s.byTask))
}

func (d *Daemon) effectiveHintedCancelPollInterval() time.Duration {
	if d.hintedCancelPollInterval > 0 {
		return d.hintedCancelPollInterval
	}
	return defaultHintedTaskPollInterval
}

func (d *Daemon) effectiveHintedTaskSupplementPollInterval() time.Duration {
	if d.hintedTaskSupplementPollInterval > 0 {
		return d.hintedTaskSupplementPollInterval
	}
	return defaultHintedTaskPollInterval
}
