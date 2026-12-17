package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

func TestCollectRateLimitProbeTargetsSkipsUnsupportedAndUnresolvedProfiles(t *testing.T) {
	d := &Daemon{
		cfg: Config{
			Agents: map[string]AgentEntry{
				"claude":      {Path: "/usr/local/bin/claude"},
				"codex":       {Path: "/usr/local/bin/codex"},
				"antigravity": {Path: "/usr/local/bin/agy"},
				"kimi":        {Path: "/usr/local/bin/kimi"},
				"copilot":     {Path: "/usr/local/bin/copilot"},
				"grok":        {Path: "/usr/local/bin/grok"},
			},
		},
		logger: slog.Default(),
		workspaces: map[string]*workspaceState{
			"ws-1": {runtimeIDs: []string{
				"rt-claude-builtin",
				"rt-kimi-builtin",
				"rt-copilot-builtin",
				"rt-codex-builtin",
				"rt-codex-custom",
				"rt-codex-unresolved",
				"rt-agy-builtin",
				"rt-grok-builtin",
			}},
		},
		runtimeIndex: map[string]Runtime{
			"rt-claude-builtin":   {ID: "rt-claude-builtin", Provider: "claude"},
			"rt-kimi-builtin":     {ID: "rt-kimi-builtin", Provider: "kimi"},
			"rt-copilot-builtin":  {ID: "rt-copilot-builtin", Provider: "copilot"},
			"rt-codex-builtin":    {ID: "rt-codex-builtin", Provider: "codex"},
			"rt-codex-custom":     {ID: "rt-codex-custom", Provider: "codex", ProfileID: "prof-team-codex"},
			"rt-codex-unresolved": {ID: "rt-codex-unresolved", Provider: "codex", ProfileID: "prof-missing"},
			"rt-agy-builtin":      {ID: "rt-agy-builtin", Provider: "antigravity"},
			"rt-grok-builtin":     {ID: "rt-grok-builtin", Provider: "grok"},
		},
		profileLaunchSpecs: map[string]profileLaunchSpec{
			"prof-team-codex": {path: "/opt/team/codex-wrapper", fixedArgs: []string{"--profile", "team"}},
		},
	}

	targets := d.collectRateLimitProbeTargets(context.Background())
	gotIDs := map[string]bool{}
	for _, tgt := range targets {
		for _, id := range tgt.runtimeIDs {
			gotIDs[id] = true
		}
	}
	for _, skipped := range []string{"rt-claude-builtin", "rt-kimi-builtin", "rt-copilot-builtin", "rt-codex-unresolved"} {
		if gotIDs[skipped] {
			t.Fatalf("runtime %s must not be actively probed, got %v", skipped, gotIDs)
		}
	}
	for _, wanted := range []string{"rt-codex-builtin", "rt-codex-custom", "rt-agy-builtin", "rt-grok-builtin"} {
		if !gotIDs[wanted] {
			t.Fatalf("expected runtime %s to be actively probed, got %v", wanted, gotIDs)
		}
	}
}

func TestProbeRateLimitsRoundIgnoresDeletedRuntime404(t *testing.T) {
	var mu sync.Mutex
	posted := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(r.URL.Path, "/rt-deleted/") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"runtime not found"}`))
			return
		}
		posted[r.URL.Path]++
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	d := &Daemon{
		cfg: Config{
			Agents: map[string]AgentEntry{
				"codex": {Path: "/usr/local/bin/codex"},
			},
		},
		client: NewClient(srv.URL),
		logger: slog.Default(),
		workspaces: map[string]*workspaceState{
			"ws-1": {runtimeIDs: []string{"rt-deleted", "rt-healthy"}},
		},
		runtimeIndex: map[string]Runtime{
			"rt-deleted": {ID: "rt-deleted", Provider: "codex"},
			"rt-healthy": {ID: "rt-healthy", Provider: "codex"},
		},
	}

	origProbe := probeRateLimits
	t.Cleanup(func() { probeRateLimits = origProbe })
	used := 30.0
	probeRateLimits = func(_ context.Context, _ string, _ agent.Command) (*agent.RateLimitSnapshot, error) {
		snap := rateLimitSnap(used, time.Now())
		return &snap, nil
	}

	state := newRateLimitProbeState()
	d.probeRateLimitsRound(context.Background(), state)
	if state.disabled {
		t.Fatal("deleted runtime 404 must not disable daemon rate-limit probing")
	}
	used = 45.0
	d.probeRateLimitsRound(context.Background(), state)

	mu.Lock()
	healthyPosts := posted["/api/daemon/runtimes/rt-healthy/rate-limits"]
	mu.Unlock()
	if healthyPosts != 2 {
		t.Fatalf("healthy runtime posts = %d, want 2 across both rounds", healthyPosts)
	}
}

func TestProbeRateLimitsRestoresWeeklyAfterPartialTaskReport(t *testing.T) {
	var mu sync.Mutex
	var serverWindows []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RateLimits agent.RateLimitSnapshot `json:"rate_limits"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		serverWindows = append(serverWindows, len(body.RateLimits.Windows))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	d := &Daemon{
		cfg: Config{
			Agents: map[string]AgentEntry{
				"codex": {Path: "/usr/local/bin/codex"},
			},
		},
		client: NewClient(srv.URL),
		logger: slog.Default(),
		workspaces: map[string]*workspaceState{
			"ws-1": {runtimeIDs: []string{"rt-1"}},
		},
		runtimeIndex: map[string]Runtime{
			"rt-1": {ID: "rt-1", Provider: "codex"},
		},
	}

	sessionPct := 40.0
	weeklyPct := 85.0
	fullSnap := agent.RateLimitSnapshot{
		Status: agent.RateLimitStatusWarning,
		Windows: []agent.RateLimitWindow{
			{Kind: agent.RateLimitWindowSession, UsedPercent: &sessionPct, WindowMinutes: 300},
			{Kind: agent.RateLimitWindowWeekly, UsedPercent: &weeklyPct, WindowMinutes: 10080, Status: agent.RateLimitStatusWarning},
		},
		ObservedAt: time.Now(),
	}

	origProbe := probeRateLimits
	t.Cleanup(func() { probeRateLimits = origProbe })
	probeRateLimits = func(_ context.Context, _ string, _ agent.Command) (*agent.RateLimitSnapshot, error) {
		s := fullSnap
		s.ObservedAt = time.Now()
		return &s, nil
	}

	state := newRateLimitProbeState()
	// 1. Periodic probe posts [session, weekly].
	d.probeRateLimitsRound(context.Background(), state)

	// 2. Task runs and reports session-only snapshot via task endpoint.
	observe, stop := d.startRateLimitFlush(context.Background(), "task-1", "rt-1", slog.Default())
	observe(rateLimitSnap(sessionPct, time.Now()))
	stop()

	// 3. Next probe observes identical [session, weekly]; because task updated
	// shared lastPosted to [session], probe must NOT dedupe and must re-post [session, weekly].
	d.probeRateLimitsRound(context.Background(), state)

	mu.Lock()
	got := append([]int(nil), serverWindows...)
	mu.Unlock()
	if len(got) != 3 || got[0] != 2 || got[1] != 1 || got[2] != 2 {
		t.Fatalf("server window counts across [probe, task, probe] = %v, want [2 1 2]", got)
	}
}

func TestProbeRateLimitsRestoresWeeklyAfterOutOfOrderTaskReport(t *testing.T) {
	probe1Stored := make(chan struct{})
	probe1Release := make(chan struct{})

	var (
		mu             sync.Mutex
		serverWindows  []int
		storedSnapshot agent.RateLimitSnapshot
		probePosts     int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RateLimits agent.RateLimitSnapshot `json:"rate_limits"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		isFirstProbe := strings.Contains(r.URL.Path, "/runtimes/") && probePosts == 0
		if strings.Contains(r.URL.Path, "/runtimes/") {
			probePosts++
		}
		// Simulate server UpsertRuntimeRateLimit: newest ObservedAt wins.
		if storedSnapshot.ObservedAt.IsZero() || !body.RateLimits.ObservedAt.Before(storedSnapshot.ObservedAt) {
			storedSnapshot = body.RateLimits
		}
		serverWindows = append(serverWindows, len(body.RateLimits.Windows))
		mu.Unlock()

		if isFirstProbe {
			close(probe1Stored)
			<-probe1Release
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	d := &Daemon{
		cfg: Config{
			Agents: map[string]AgentEntry{
				"codex": {Path: "/usr/local/bin/codex"},
			},
		},
		client: NewClient(srv.URL),
		logger: slog.Default(),
		workspaces: map[string]*workspaceState{
			"ws-1": {runtimeIDs: []string{"rt-1"}},
		},
		runtimeIndex: map[string]Runtime{
			"rt-1": {ID: "rt-1", Provider: "codex"},
		},
	}

	t1 := time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Second)
	t3 := t1.Add(10 * time.Second)

	sessionPct := 40.0
	weeklyPct := 97.0
	makeTwoWindow := func(at time.Time) agent.RateLimitSnapshot {
		return agent.RateLimitSnapshot{
			Status: agent.RateLimitStatusWarning,
			Windows: []agent.RateLimitWindow{
				{Kind: agent.RateLimitWindowSession, UsedPercent: &sessionPct, WindowMinutes: 300},
				{Kind: agent.RateLimitWindowWeekly, UsedPercent: &weeklyPct, WindowMinutes: 10080, Status: agent.RateLimitStatusWarning},
			},
			ObservedAt: at,
		}
	}

	origProbe := probeRateLimits
	t.Cleanup(func() { probeRateLimits = origProbe })
	probeCall := 0
	probeRateLimits = func(_ context.Context, _ string, _ agent.Command) (*agent.RateLimitSnapshot, error) {
		probeCall++
		at := t1
		if probeCall >= 2 {
			at = t3
		}
		s := makeTwoWindow(at)
		return &s, nil
	}

	state := newRateLimitProbeState()

	// 1. Start probe 1 (t1, 2 windows); server stores it and delays the response.
	probe1Done := make(chan struct{})
	go func() {
		defer close(probe1Done)
		d.probeRateLimitsRound(context.Background(), state)
	}()
	<-probe1Stored

	// 2. Newer task report (t2 > t1, session-only 1 window) completes FIRST.
	observe, stop := d.startRateLimitFlush(context.Background(), "task-1", "rt-1", slog.Default())
	observe(rateLimitSnap(sessionPct, t2))
	stop()

	// 3. Delayed probe 1 response (t1 < t2) now arrives; daemon must NOT roll
	// back lastPosted from t2 (1 window) to t1 (2 windows).
	close(probe1Release)
	<-probe1Done

	// 4. Next probe (t3 > t2, same 2 windows) must NOT be deduped and must
	// re-upload both windows so the 3%-remaining weekly alert is restored.
	d.probeRateLimitsRound(context.Background(), state)

	mu.Lock()
	got := append([]int(nil), serverWindows...)
	finalWins := len(storedSnapshot.Windows)
	mu.Unlock()
	if len(got) != 3 || got[0] != 2 || got[1] != 1 || got[2] != 2 {
		t.Fatalf("server window counts after out-of-order response = %v, want [2 1 2]", got)
	}
	if finalWins != 2 {
		t.Fatalf("final stored window count = %d, want 2 (weekly alert restored)", finalWins)
	}
}

func TestProbeRateLimitsRound_CustomAntigravitySkipsLegacyPromptAndKeepsNativeUsage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env/wrapper shell script test")
	}

	// Build a fake `agy` whose version is configurable, logs any `-p` call,
	// and serves valid JSON for `usage --output-format json`.
	setupCase := func(t *testing.T, version string) (d *Daemon, postedByRuntime func() map[string]int, promptLog string) {
		t.Helper()
		daemonHome := t.TempDir()
		t.Setenv("HOME", daemonHome)

		// Case 1: `env HOME=<isolated> agy` where ONLY isolated HOME disables slash commands.
		isolatedHome := t.TempDir()
		isoSettingsDir := filepath.Join(isolatedHome, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(isoSettingsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(isoSettingsDir, "settings.json"), []byte(`{"disableSlashCommands":true}`), 0o600); err != nil {
			t.Fatal(err)
		}

		binDir := t.TempDir()
		promptLog = filepath.Join(t.TempDir(), "prompt-calls.log")
		usageJSON := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.8}]}]}}}`
		realAgy := filepath.Join(binDir, "agy")
		realAgyBody := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    --version)
      echo "agy %s"
      exit 0
      ;;
    -p)
      printf 'PROMPT_CALLED HOME=%%s ARGS=%%s\n' "$HOME" "$*" >> '%s'
      printf '{"status":"SUCCESS","num_turns":1}\n'
      exit 0
      ;;
    usage)
      printf '%%s\n' '%s'
      exit 0
      ;;
  esac
done
exit 1
`, version, promptLog, usageJSON)
		if err := os.WriteFile(realAgy, []byte(realAgyBody), 0o755); err != nil {
			t.Fatal(err)
		}

		// Case 2: wrapper script injecting `--disable-slash-commands` internally.
		wrapperScript := filepath.Join(t.TempDir(), "agy-wrapper")
		wrapperBody := fmt.Sprintf("#!/bin/sh\nexec '%s' --disable-slash-commands \"$@\"\n", realAgy)
		if err := os.WriteFile(wrapperScript, []byte(wrapperBody), 0o755); err != nil {
			t.Fatal(err)
		}

		var (
			mu     sync.Mutex
			posted = map[string]int{}
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			posted[r.URL.Path]++
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(srv.Close)

		d = &Daemon{
			client: NewClient(srv.URL),
			logger: slog.Default(),
			workspaces: map[string]*workspaceState{
				"ws-1": {runtimeIDs: []string{"rt-env-home", "rt-wrapper"}},
			},
			runtimeIndex: map[string]Runtime{
				"rt-env-home": {ID: "rt-env-home", Provider: "antigravity", ProfileID: "prof-env-home"},
				"rt-wrapper":  {ID: "rt-wrapper", Provider: "antigravity", ProfileID: "prof-wrapper"},
			},
			profileLaunchSpecs: map[string]profileLaunchSpec{
				"prof-env-home": {path: "/usr/bin/env", fixedArgs: []string{"HOME=" + isolatedHome, realAgy}},
				"prof-wrapper":  {path: wrapperScript},
			},
		}
		return d, func() map[string]int {
			mu.Lock()
			defer mu.Unlock()
			cp := make(map[string]int, len(posted))
			for k, v := range posted {
				cp[k] = v
			}
			return cp
		}, promptLog
	}

	// Legacy versions (1.2.11 and 1.5.21): ZERO `-p` invocations from round 1 onward.
	for _, ver := range []string{"1.2.11", "1.5.21"} {
		t.Run("legacy_"+ver+"_zero_prompt_calls", func(t *testing.T) {
			d, getPosted, promptLog := setupCase(t, ver)
			state := newRateLimitProbeState()
			d.probeRateLimitsRound(context.Background(), state)
			d.probeRateLimitsRound(context.Background(), state)

			if data, err := os.ReadFile(promptLog); err == nil {
				t.Fatalf("legacy custom agy %s invoked -p /usage:\n%s", ver, string(data))
			}
			if got := getPosted(); len(got) != 0 {
				t.Fatalf("legacy custom agy %s unexpectedly posted snapshots: %v", ver, got)
			}
		})
	}

	// Modern version (1.5.22+): both custom profiles succeed via native `agy usage` with zero `-p`.
	t.Run("modern_1.5.22_uses_native_usage", func(t *testing.T) {
		d, getPosted, promptLog := setupCase(t, "1.5.22")
		state := newRateLimitProbeState()
		d.probeRateLimitsRound(context.Background(), state)

		if data, err := os.ReadFile(promptLog); err == nil {
			t.Fatalf("modern custom agy 1.5.22 invoked -p:\n%s", string(data))
		}
		got := getPosted()
		if got["/api/daemon/runtimes/rt-env-home/rate-limits"] != 1 || got["/api/daemon/runtimes/rt-wrapper/rate-limits"] != 1 {
			t.Fatalf("modern custom agy 1.5.22 posts = %v, want 1 for both rt-env-home and rt-wrapper", got)
		}
	})
}
