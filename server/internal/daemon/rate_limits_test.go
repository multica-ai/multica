package daemon

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func rateLimitSnap(used float64, at time.Time) agent.RateLimitSnapshot {
	return agent.RateLimitSnapshot{
		Status:     agent.RateLimitStatusAllowed,
		Windows:    []agent.RateLimitWindow{{Kind: agent.RateLimitWindowSession, UsedPercent: &used, WindowMinutes: 300}},
		ObservedAt: at,
	}
}

func TestRateLimitReporterPostsOnlyChanges(t *testing.T) {
	var posted []agent.RateLimitSnapshot
	var failNext error
	r := &rateLimitReporter{
		log: slog.Default(),
		post: func(_ context.Context, s agent.RateLimitSnapshot) error {
			if failNext != nil {
				err := failNext
				failNext = nil
				return err
			}
			posted = append(posted, s)
			return nil
		},
	}
	ctx := context.Background()
	start := time.Now()

	r.flush(ctx) // nothing observed yet
	if len(posted) != 0 {
		t.Fatalf("posted before any observation: %v", posted)
	}

	r.observe(rateLimitSnap(10, start))
	r.flush(ctx)
	// Only ObservedAt moved: nothing a reader sees changed.
	r.observe(rateLimitSnap(10, start.Add(time.Minute)))
	r.flush(ctx)
	if len(posted) != 1 {
		t.Fatalf("posts = %d, want 1", len(posted))
	}

	// A failed post is retried by the next flush.
	r.observe(rateLimitSnap(20, start.Add(2*time.Minute)))
	failNext = errors.New("network down")
	r.flush(ctx)
	r.flush(ctx)
	if len(posted) != 2 || *posted[1].Windows[0].UsedPercent != 20 {
		t.Fatalf("posted = %+v", posted)
	}
}

func TestRateLimitReporterStopsOnOlderServer(t *testing.T) {
	calls := 0
	r := &rateLimitReporter{
		log: slog.Default(),
		post: func(context.Context, agent.RateLimitSnapshot) error {
			calls++
			return &requestError{Method: http.MethodPost, Path: "/rate-limits", StatusCode: http.StatusNotFound}
		},
	}
	r.observe(rateLimitSnap(10, time.Now()))
	r.flush(context.Background())
	r.observe(rateLimitSnap(30, time.Now()))
	r.flush(context.Background())
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (a 404 means the server has no endpoint)", calls)
	}
}

func TestProbeRateLimitsRoundDeduplicatesAcrossWorkspaces(t *testing.T) {
	var postedRuntimeIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path != "" {
			postedRuntimeIDs = append(postedRuntimeIDs, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	d := &Daemon{
		cfg: Config{
			Agents: map[string]AgentEntry{
				"antigravity": {Path: "/usr/local/bin/agy"},
			},
		},
		client: NewClient(srv.URL),
		logger: slog.Default(),
		workspaces: map[string]*workspaceState{
			"ws-1": {runtimeIDs: []string{"rt-1"}},
			"ws-2": {runtimeIDs: []string{"rt-2"}},
		},
		runtimeIndex: map[string]Runtime{
			"rt-1": {ID: "rt-1", Provider: "antigravity"},
			"rt-2": {ID: "rt-2", Provider: "antigravity"},
		},
	}

	origProbe := probeRateLimits
	t.Cleanup(func() { probeRateLimits = origProbe })
	probeCalls := 0
	probeRateLimits = func(_ context.Context, provider string, cmd agent.Command) (*agent.RateLimitSnapshot, error) {
		probeCalls++
		snap := rateLimitSnap(35, time.Now())
		return &snap, nil
	}

	state := newRateLimitProbeState()
	d.probeRateLimitsRound(context.Background(), state)
	// Same provider+binary registered in 2 workspaces should probe once and post to both runtimes.
	if probeCalls != 1 {
		t.Fatalf("probeCalls = %d, want 1", probeCalls)
	}
	if len(postedRuntimeIDs) != 2 {
		t.Fatalf("posted = %v, want 2 runtime posts", postedRuntimeIDs)
	}

	// Second round with identical snapshot skips re-posting.
	d.probeRateLimitsRound(context.Background(), state)
	if len(postedRuntimeIDs) != 2 {
		t.Fatalf("posted after unchanged snapshot = %v, want 2", postedRuntimeIDs)
	}
}

func TestProbeRateLimitsRoundPermanentSkip(t *testing.T) {
	d := &Daemon{
		cfg: Config{
			Agents: map[string]AgentEntry{
				"antigravity": {Path: "/usr/local/bin/agy"},
			},
		},
		client: NewClient("http://127.0.0.1:1"),
		logger: slog.Default(),
		workspaces: map[string]*workspaceState{
			"ws-1": {runtimeIDs: []string{"rt-1"}},
		},
		runtimeIndex: map[string]Runtime{
			"rt-1": {ID: "rt-1", Provider: "antigravity"},
		},
	}

	origProbe := probeRateLimits
	t.Cleanup(func() { probeRateLimits = origProbe })
	probeCalls := 0
	probeRateLimits = func(_ context.Context, _ string, _ agent.Command) (*agent.RateLimitSnapshot, error) {
		probeCalls++
		return nil, agent.ErrRateLimitProbePermanentSkip
	}

	state := newRateLimitProbeState()
	d.probeRateLimitsRound(context.Background(), state)
	d.probeRateLimitsRound(context.Background(), state)
	if probeCalls != 1 {
		t.Fatalf("probeCalls = %d, want 1 after permanent skip", probeCalls)
	}
}
