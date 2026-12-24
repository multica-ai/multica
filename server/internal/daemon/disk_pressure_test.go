package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

const testGiB = int64(1) << 30

func TestEffectiveDiskLowWatermark(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                        string
		configured, critical, total int64
		want                        int64
	}{
		{"large volume keeps the configured level", 30 * testGiB, 5 * testGiB, 1000 * testGiB, 30 * testGiB},
		{"small volume is bounded by its size", 30 * testGiB, 5 * testGiB, 100 * testGiB, 15 * testGiB},
		{"the size bound stops at the critical level", 30 * testGiB, 5 * testGiB, 30 * testGiB, 5 * testGiB},
		{"a level configured below critical is raised to it", 3 * testGiB, 5 * testGiB, 1000 * testGiB, 5 * testGiB},
		{"without a critical level only the size bounds it", 30 * testGiB, 0, 100 * testGiB, 15 * testGiB},
		{"unknown volume size keeps the configured level", 30 * testGiB, 5 * testGiB, 0, 30 * testGiB},
		{"zero disables", 0, 5 * testGiB, 1000 * testGiB, 0},
	} {
		if got := effectiveDiskLowWatermark(tc.configured, tc.critical, tc.total); got != tc.want {
			t.Errorf("%s: low watermark = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// diskPressureTestDaemon is a GC test daemon whose volume reports whatever
// *free holds, on a disk large enough that the configured low watermark applies.
func diskPressureTestDaemon(t *testing.T, handler http.Handler, free *int64) *Daemon {
	t.Helper()
	d := newGCTestDaemon(t, handler)
	d.cfg.GCDiskLowWatermark = 30 * testGiB
	d.cfg.GCDiskCriticalWatermark = 5 * testGiB
	d.diskSpaceProbe = func(string) (int64, int64, error) { return *free, 1000 * testGiB, nil }
	return d
}

func TestCheckDiskPressurePausesClaimsOnlyWhileCritical(t *testing.T) {
	t.Parallel()
	free := 100 * testGiB
	d := diskPressureTestDaemon(t, http.NewServeMux(), &free)
	now := time.Now()

	d.checkDiskPressure(context.Background(), now, time.Time{})
	if reason := d.claimsPausedForDisk(); reason != "" {
		t.Fatalf("claims paused with plenty of space: %q", reason)
	}

	free = 4 * testGiB
	d.checkDiskPressure(context.Background(), now, time.Time{})
	reason := d.claimsPausedForDisk()
	if !strings.Contains(reason, "4.0 GiB free") || !strings.Contains(reason, "5.0 GiB") {
		t.Fatalf("pause reason = %q, want it to name the free space and the minimum", reason)
	}
	if strings.Contains(reason, d.cfg.WorkspacesRoot) {
		t.Fatalf("pause reason leaks a local path: %q", reason)
	}

	free = 6 * testGiB
	d.checkDiskPressure(context.Background(), now, time.Time{})
	if reason := d.claimsPausedForDisk(); reason != "" {
		t.Fatalf("claims still paused after space came back: %q", reason)
	}
}

func TestCheckDiskPressureLeavesStateAloneWhenVolumeIsUnreadable(t *testing.T) {
	t.Parallel()
	free := 4 * testGiB
	d := diskPressureTestDaemon(t, http.NewServeMux(), &free)
	now := time.Now()
	d.checkDiskPressure(context.Background(), now, time.Time{})
	if d.claimsPausedForDisk() == "" {
		t.Fatal("fixture did not pause claims")
	}

	d.diskSpaceProbe = func(string) (int64, int64, error) { return 0, 0, errors.New("statfs failed") }
	notBefore := now.Add(time.Hour)
	if got := d.checkDiskPressure(context.Background(), now, notBefore); !got.Equal(notBefore) {
		t.Fatalf("an unreadable volume rescheduled the pressure cycle to %v", got)
	}
	if d.claimsPausedForDisk() == "" {
		t.Fatal("an unreadable volume was read as recovered space")
	}
}

func TestCheckDiskPressureReclaimsBuildCacheAtOnceAndPacesItself(t *testing.T) {
	t.Parallel()
	free := 29 * testGiB
	d := diskPressureTestDaemon(t, http.NewServeMux(), &free)
	d.cfg.GCGoCacheMaxBytes = 100 * testGiB
	d.goCacheDir = t.TempDir()
	stale := writeGoCacheEntry(t, d.goCacheDir, "0a", "aaaa-d", 4096, 30*time.Hour)
	now := time.Now()

	// Not yet due: a cycle that just ran is not repeated every minute.
	notBefore := now.Add(5 * time.Minute)
	if got := d.checkDiskPressure(context.Background(), now, notBefore); !got.Equal(notBefore) || !pathExists(t, stale) {
		t.Fatalf("a pressure cycle ran before it was due (next = %v)", got)
	}

	// Due and 1 GiB short: the cache is far below its own cap, and is trimmed anyway.
	next := d.checkDiskPressure(context.Background(), now, time.Time{})
	if pathExists(t, stale) {
		t.Fatal("a low disk did not reclaim the idle build cache entry")
	}
	if want := now.Add(diskPressureGCMinInterval); !next.Equal(want) {
		t.Fatalf("next pressure cycle = %v, want %v after a cycle that freed space", next, want)
	}

	// Still low with nothing left to free: wait for the regular cycle instead.
	next = d.checkDiskPressure(context.Background(), now, time.Time{})
	if want := now.Add(d.cfg.GCInterval); !next.Equal(want) {
		t.Fatalf("next pressure cycle = %v, want %v after a cycle that freed nothing", next, want)
	}
}

// A low watermark configured below the critical one must not let claiming stop
// without the daemon also reclaiming what it can.
func TestCheckDiskPressureReclaimsWheneverClaimsArePaused(t *testing.T) {
	t.Parallel()
	free := 48 * testGiB / 10
	d := diskPressureTestDaemon(t, http.NewServeMux(), &free)
	d.cfg.GCDiskLowWatermark = 3 * testGiB
	d.cfg.GCGoCacheMaxBytes = 20 * testGiB
	d.goCacheDir = t.TempDir()
	stale := writeGoCacheEntry(t, d.goCacheDir, "0a", "aaaa-d", 4096, 30*time.Hour)

	d.checkDiskPressure(context.Background(), time.Now(), time.Time{})

	if d.claimsPausedForDisk() == "" {
		t.Fatal("fixture did not pause claims")
	}
	if pathExists(t, stale) {
		t.Fatal("claims are paused but nothing was reclaimed")
	}
}

// The default critical watermark is more than half of an 8 GiB cloud disk, and
// more than all of a 4 GiB volume, where claiming could never resume.
func TestCheckDiskPressureKeepsClaimingOnASmallVolumeWithRoom(t *testing.T) {
	t.Parallel()
	var free, total int64
	d := diskPressureTestDaemon(t, http.NewServeMux(), &free)
	d.diskSpaceProbe = func(string) (int64, int64, error) { return free, total, nil }

	for _, tc := range []struct {
		name        string
		free, total int64
		paused      bool
	}{
		{"8 GiB disk half full", 4 * testGiB, 8 * testGiB, false},
		{"empty 4 GiB volume", 4 * testGiB, 4 * testGiB, false},
		{"8 GiB disk nearly full", testGiB / 2, 8 * testGiB, true},
		{"space back on the 8 GiB disk", testGiB, 8 * testGiB, false},
	} {
		free, total = tc.free, tc.total
		d.checkDiskPressure(context.Background(), time.Now(), time.Time{})
		if reason := d.claimsPausedForDisk(); (reason != "") != tc.paused {
			t.Errorf("%s: pause reason = %q, want paused = %v", tc.name, reason, tc.paused)
		}
	}
}

func TestCheckDiskPressureDoesNotWaitOutABackoffOnceClaimsPause(t *testing.T) {
	t.Parallel()
	free := 29 * testGiB
	d := diskPressureTestDaemon(t, http.NewServeMux(), &free)
	d.cfg.GCGoCacheMaxBytes = 100 * testGiB
	d.goCacheDir = t.TempDir()
	now := time.Now()

	// Low with nothing to free: wait for the regular interval.
	next := d.checkDiskPressure(context.Background(), now, time.Time{})
	if want := now.Add(d.cfg.GCInterval); !next.Equal(want) {
		t.Fatalf("next pressure cycle = %v, want %v", next, want)
	}

	// Space falls below critical during that wait, with an entry now idle.
	stale := writeGoCacheEntry(t, d.goCacheDir, "0a", "aaaa-d", 4096, 30*time.Hour)
	free = 4 * testGiB
	now = now.Add(time.Minute)
	next = d.checkDiskPressure(context.Background(), now, next)
	if pathExists(t, stale) {
		t.Fatal("claims paused, but reclaiming waited out the earlier backoff")
	}

	// Still paused with nothing left: keep trying at the short interval, not every minute.
	now = next
	next = d.checkDiskPressure(context.Background(), now, next)
	if want := now.Add(diskPressureGCMinInterval); !next.Equal(want) {
		t.Fatalf("next pressure cycle while paused = %v, want %v", next, want)
	}
}

func TestCheckDiskPressureDoesNothingAboveTheLowWatermark(t *testing.T) {
	t.Parallel()
	free := 31 * testGiB
	d := diskPressureTestDaemon(t, http.NewServeMux(), &free)
	d.cfg.GCGoCacheMaxBytes = 100 * testGiB
	d.goCacheDir = t.TempDir()
	stale := writeGoCacheEntry(t, d.goCacheDir, "0a", "aaaa-d", 4096, 30*time.Hour)

	if got := d.checkDiskPressure(context.Background(), time.Now(), time.Time{}); !got.IsZero() {
		t.Fatalf("a pressure cycle was scheduled (%v) with space above the watermark", got)
	}
	if !pathExists(t, stale) {
		t.Fatal("the build cache was trimmed below its cap without disk pressure")
	}
}

// A workspaces root far below its quota is left alone by a regular cycle. On a
// low disk the same quota tiers reclaim from it, and only while the quota is on.
func TestDiskShortfallTightensWorkspaceQuota(t *testing.T) {
	t.Parallel()
	const wsID = "ws-pressure"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/daemon/workspaces/"+wsID+"/issues/gc-check", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			IssueIDs []string `json:"issue_ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		results := make([]map[string]any, 0, len(req.IssueIDs))
		for _, id := range req.IssueIDs {
			results = append(results, map[string]any{
				"id": id, "found": true, "status": "done", "category": "done",
				// Inside GCTTL, so only the quota can remove the directory.
				"updated_at": time.Now().Add(-time.Hour),
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issues": results})
	})

	for _, tc := range []struct {
		name        string
		maxBytes    int64
		shortfall   int64
		wantEvicted bool
	}{
		{"regular cycle under quota", testGiB, 0, false},
		{"low disk under quota", testGiB, 1024, true},
		{"low disk with the quota disabled", 0, 1024, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := newGCTestDaemon(t, mux)
			d.cfg.GCTTL = 24 * time.Hour
			d.cfg.GCCompletedTaskTTL = 14 * 24 * time.Hour
			d.cfg.GCMaxBytes = tc.maxBytes
			taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, wsID, "t-11111111", &execenv.GCMeta{
				Kind:        execenv.GCKindIssue,
				IssueID:     "iss-done",
				WorkspaceID: wsID,
				TaskID:      "11111111",
				CompletedAt: time.Now().Add(-time.Hour),
			})
			writeFile(t, filepath.Join(taskDir, "payload.bin"), 8192)

			rc := newGCRunContext(false, d.cfg.GCMaxBytes, nil)
			rc.diskShortfall = tc.shortfall
			d.runGCWithContext(context.Background(), rc)

			if evicted := !pathExists(t, taskDir); evicted != tc.wantEvicted {
				t.Fatalf("terminal task directory evicted = %v, want %v", evicted, tc.wantEvicted)
			}
		})
	}
}

func TestRunBatchPollerClaimsNothingWhileDiskIsCritical(t *testing.T) {
	t.Parallel()

	var claimAttempts atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/claim") {
			claimAttempts.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tasks":[]}`))
	}))
	defer srv.Close()

	d := New(Config{
		ServerBaseURL:           srv.URL,
		HeartbeatInterval:       time.Hour,
		PollInterval:            20 * time.Millisecond,
		MaxConcurrentTasks:      1,
		GCDiskCriticalWatermark: 5 * testGiB,
	}, slog.New(slog.NewTextHandler(noopWriter{}, nil)))
	d.workspaces["ws-1"] = &workspaceState{workspaceID: "ws-1", runtimeIDs: []string{"rt-1"}}
	d.updateDiskClaimPause(testGiB, 1000*testGiB)

	var taskWG sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.runBatchPoller(ctx, ctx, newTaskSlotSemaphore(d.cfg.MaxConcurrentTasks), make(chan struct{}, 1), &taskWG)

	time.Sleep(200 * time.Millisecond)
	if got := claimAttempts.Load(); got != 0 {
		t.Fatalf("batch poller claimed %d times on a critically full disk; want 0", got)
	}

	d.updateDiskClaimPause(10*testGiB, 1000*testGiB)
	deadline := time.Now().Add(10 * time.Second)
	for claimAttempts.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("batch poller did not resume claiming after space came back")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
