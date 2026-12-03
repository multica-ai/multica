package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/taskfailure"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestClassifyDiskLevel(t *testing.T) {
	t.Parallel()
	th := diskThresholds{low: 100, critical: 20}
	cases := []struct {
		name string
		prev diskLevel
		free uint64
		want diskLevel
	}{
		{"plenty of space", diskLevelOK, 1000, diskLevelOK},
		{"below low", diskLevelOK, 99, diskLevelLow},
		{"below critical", diskLevelOK, 19, diskLevelCritical},
		{"critical easing to low", diskLevelCritical, 50, diskLevelLow},
		{"above low but inside the recovery margin stays low", diskLevelLow, 110, diskLevelLow},
		{"past the recovery margin recovers", diskLevelLow, 125, diskLevelOK},
		{"ok just above low stays ok", diskLevelOK, 101, diskLevelOK},
	}
	for _, tc := range cases {
		if got := classifyDiskLevel(tc.prev, tc.free, th); got != tc.want {
			t.Errorf("%s: classifyDiskLevel(%s, %d) = %s, want %s", tc.name, tc.prev, tc.free, got, tc.want)
		}
	}
	if got := classifyDiskLevel(diskLevelCritical, 50, diskThresholds{critical: 20}); got != diskLevelOK {
		t.Errorf("with the low level disabled, free space above critical = %s, want ok", got)
	}
	if got := classifyDiskLevel(diskLevelOK, 0, diskThresholds{}); got != diskLevelOK {
		t.Errorf("with both levels disabled = %s, want ok", got)
	}
}

func TestDiskThresholdsCapAtDiskFraction(t *testing.T) {
	t.Parallel()
	big := diskThresholdsFor(20, 5, 2000*diskGiB)
	if big.low != 20*diskGiB || big.critical != 5*diskGiB {
		t.Errorf("2000 GiB disk: thresholds = %+v, want the configured 20 GiB / 5 GiB", big)
	}
	small := diskThresholdsFor(20, 5, 50*diskGiB)
	if small.low != 5*diskGiB || small.critical != uint64(float64(50*diskGiB)*diskCriticalFreeFraction) {
		t.Errorf("50 GiB disk: thresholds = %+v, want 10%% / 3%% of the disk", small)
	}
	if off := diskThresholdsFor(0, 0, 50*diskGiB); off.low != 0 || off.critical != 0 {
		t.Errorf("disabled thresholds = %+v, want zero", off)
	}
}

func newDiskGuardTestDaemon(t *testing.T, free *atomic.Uint64) *Daemon {
	t.Helper()
	d := New(Config{
		WorkspacesRoot:     t.TempDir(),
		GCEnabled:          true,
		DiskLowFreeGB:      20,
		DiskCriticalFreeGB: 5,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.diskSpace = func(string) (uint64, uint64, error) {
		return free.Load(), 1000 * diskGiB, nil
	}
	return d
}

func gcRequested(d *Daemon) bool {
	select {
	case <-d.gcRequests:
		return true
	default:
		return false
	}
}

func TestCheckDiskPressure_PausesClaimsRunsGCAndRecoversPastMargin(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	free.Store(100 * diskGiB)
	d := newDiskGuardTestDaemon(t, &free)
	now := time.Now()

	d.checkDiskPressure(context.Background(), now)
	if d.diskGuard.underPressure() || gcRequested(d) {
		t.Fatal("plenty of free space must neither pause claims nor request GC")
	}

	free.Store(10 * diskGiB)
	d.checkDiskPressure(context.Background(), now)
	if !d.diskGuard.underPressure() {
		t.Fatal("free space below the low threshold must pause claims")
	}
	if !gcRequested(d) {
		t.Fatal("entering low free space must request an early GC pass")
	}
	d.checkDiskPressure(context.Background(), now.Add(time.Minute))
	if gcRequested(d) {
		t.Fatal("early GC must not repeat within its interval")
	}
	d.checkDiskPressure(context.Background(), now.Add(diskEmergencyGCInterval+time.Second))
	if !gcRequested(d) {
		t.Fatal("sustained pressure must request GC again once the interval passes")
	}

	free.Store(22 * diskGiB) // above 20 GiB but inside the 25% margin
	d.checkDiskPressure(context.Background(), now)
	if !d.diskGuard.underPressure() {
		t.Fatal("claims must stay paused until free space clears the recovery margin")
	}
	free.Store(30 * diskGiB)
	d.checkDiskPressure(context.Background(), now)
	if d.diskGuard.underPressure() {
		t.Fatal("claims must resume once free space clears the recovery margin")
	}
}

func TestCheckDiskPressure_StatFailureKeepsLastState(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	free.Store(10 * diskGiB)
	d := newDiskGuardTestDaemon(t, &free)
	d.checkDiskPressure(context.Background(), time.Now())
	d.diskSpace = func(string) (uint64, uint64, error) { return 0, 0, errors.New("statfs failed") }
	d.checkDiskPressure(context.Background(), time.Now())
	if !d.diskGuard.underPressure() {
		t.Fatal("a failed free-space read must not lift the pause")
	}
}

// sparseDir creates a directory holding one sparse file of the given apparent
// size, which is what dirSizeContext counts.
func sparseDir(t *testing.T, size int64) string {
	t.Helper()
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "blob"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	return dir
}

type recordedStop struct {
	mu     sync.Mutex
	causes map[string]error
}

func (r *recordedStop) cancelFor(id string) context.CancelCauseFunc {
	return func(cause error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.causes == nil {
			r.causes = map[string]error{}
		}
		r.causes[id] = cause
	}
}

func (r *recordedStop) stopped() map[string]error {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]error{}
	for k, v := range r.causes {
		out[k] = v
	}
	return out
}

func TestStopLargestDiskConsumer_CountsAnAutopilotsRunsTogether(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	d := newDiskGuardTestDaemon(t, &free)
	var rec recordedStop
	const gib = int64(1) << 30

	// Two runs of one autopilot (one run-only, one through an issue it created)
	// each use less than the single largest issue task, but more together.
	runOnly := Task{ID: "run-only", AutopilotID: "ap-1", AutopilotRunID: "run-1"}
	created := Task{ID: "created-issue", IssueID: "issue-9", OriginAutopilotID: "ap-1"}
	plain := Task{ID: "plain-issue", IssueID: "issue-1"}
	for _, tc := range []struct {
		task Task
		size int64
	}{{runOnly, gib * 7 / 10}, {created, gib * 7 / 10}, {plain, gib}} {
		d.diskGuard.track(tc.task.ID, diskGuardTask{source: diskSourceForTask(tc.task), roots: []string{sparseDir(t, tc.size)}, cancel: rec.cancelFor(tc.task.ID)})
	}

	if !d.stopLargestDiskConsumer(context.Background(), diskGiB, 5*diskGiB) {
		t.Fatal("expected a source to be stopped")
	}
	stopped := rec.stopped()
	if len(stopped) != 2 || stopped["run-only"] == nil || stopped["created-issue"] == nil {
		t.Fatalf("stopped tasks = %v, want both runs of autopilot ap-1", stopped)
	}
	var stop *diskPressureStop
	if !errors.As(stopped["run-only"], &stop) || stop.source != (diskSource{kind: "autopilot", id: "ap-1"}) {
		t.Fatalf("cancel cause = %v, want a diskPressureStop naming autopilot ap-1", stopped["run-only"])
	}
	if !strings.Contains(stop.Error(), "autopilot ap-1") {
		t.Errorf("stop message %q should name the source", stop.Error())
	}
}

func TestStopLargestDiskConsumer_LeavesSmallSourcesRunning(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	d := newDiskGuardTestDaemon(t, &free)
	var rec recordedStop
	task := Task{ID: "small", IssueID: "issue-1"}
	d.diskGuard.track(task.ID, diskGuardTask{source: diskSourceForTask(task), roots: []string{sparseDir(t, 10<<20)}, cancel: rec.cancelFor(task.ID)})

	if d.stopLargestDiskConsumer(context.Background(), diskGiB, 5*diskGiB) {
		t.Fatal("a source using less than the minimum must not be stopped")
	}
	if len(rec.stopped()) != 0 {
		t.Fatalf("stopped = %v, want none", rec.stopped())
	}
}

func TestCheckDiskPressure_CriticalStopsOnceThenCoolsDown(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	free.Store(diskGiB)
	d := newDiskGuardTestDaemon(t, &free)
	var rec recordedStop
	for _, id := range []string{"first", "second"} {
		task := Task{ID: id, IssueID: "issue-" + id}
		d.diskGuard.track(id, diskGuardTask{source: diskSourceForTask(task), roots: []string{sparseDir(t, int64(2)<<30)}, cancel: rec.cancelFor(id)})
	}
	now := time.Now()
	d.checkDiskPressure(context.Background(), now)
	if got := len(rec.stopped()); got != 1 {
		t.Fatalf("stopped %d sources on the first critical check, want 1", got)
	}
	d.checkDiskPressure(context.Background(), now.Add(10*time.Second))
	if got := len(rec.stopped()); got != 1 {
		t.Fatalf("stopped %d sources inside the cooldown, want still 1", got)
	}
	d.checkDiskPressure(context.Background(), now.Add(diskTerminationCooldown+time.Second))
	if got := len(rec.stopped()); got != 2 {
		t.Fatalf("stopped %d sources after the cooldown, want 2", got)
	}
}

func TestHandleTask_DiskPressureStopReportsDiskFull(t *testing.T) {
	t.Parallel()

	var failBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/fail") {
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			failBody.Store(body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	d := &Daemon{
		client:             NewClient(srv.URL),
		logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		runtimeIndex:       map[string]Runtime{"rt-1": {ID: "rt-1", Provider: "codex"}},
		cancelPollInterval: time.Hour,
	}
	d.runner = taskRunnerFunc(func(runCtx context.Context, task Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		entry, ok := d.diskGuard.snapshot()[task.ID]
		if !ok {
			t.Error("running task is not tracked by the disk guard")
			return TaskResult{}, nil
		}
		if entry.source != (diskSource{kind: "autopilot", id: "ap-1"}) {
			t.Errorf("tracked source = %+v, want autopilot ap-1", entry.source)
		}
		entry.cancel(&diskPressureStop{source: entry.source, sourceBytes: 3 << 30, freeBytes: 1 << 30, criticalBytes: 5 << 30})
		<-runCtx.Done()
		return TaskResult{Status: "cancelled"}, runCtx.Err()
	})

	d.handleTask(context.Background(), Task{ID: "task-disk", RuntimeID: "rt-1", IssueID: "issue-1", OriginAutopilotID: "ap-1"}, newTestTaskSlot(0))

	body, _ := failBody.Load().(map[string]any)
	if body == nil {
		t.Fatal("a task stopped for disk pressure was never reported as failed")
	}
	if got := body["failure_reason"]; got != "runtime_disk_full" {
		t.Errorf("failure_reason = %v, want runtime_disk_full", got)
	}
	if msg, _ := body["error"].(string); !strings.Contains(msg, "disk is nearly full") {
		t.Errorf("error = %q, want the disk pressure explanation", msg)
	}
	if _, still := d.diskGuard.snapshot()["task-disk"]; still {
		t.Error("finished task is still tracked by the disk guard")
	}
}

func TestRunBatchPoller_ClaimsNothingUnderDiskPressure(t *testing.T) {
	t.Parallel()

	var claims atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/api/daemon/tasks/claim") {
			claims.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"tasks": []Task{}})
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)

	d := New(Config{ServerBaseURL: srv.URL, DaemonID: "daemon", WorkspacesRoot: t.TempDir(), PollInterval: 10 * time.Millisecond, MaxConcurrentTasks: 1}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.workspaces["workspace"] = &workspaceState{workspaceID: "workspace", runtimeIDs: []string{"local"}}
	d.runtimeIndex["local"] = Runtime{ID: "local", Provider: "codex"}
	d.diskGuard.observe(0, 100, diskThresholds{low: 1})

	ctx, cancel := context.WithCancel(context.Background())
	var taskWG sync.WaitGroup
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.runBatchPoller(ctx, ctx, newTaskSlotSemaphore(1), make(chan struct{}, 1), &taskWG)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		taskWG.Wait()
	})

	time.Sleep(150 * time.Millisecond)
	if got := claims.Load(); got != 0 {
		t.Fatalf("claims under disk pressure = %d, want 0", got)
	}

	d.diskGuard.observe(10, 100, diskThresholds{low: 1})
	deadline := time.Now().Add(5 * time.Second)
	for claims.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("poller did not resume claiming after free space recovered")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestArtifactRetentionElapsed_IgnoresRetentionUnderPressure(t *testing.T) {
	t.Parallel()
	d := &Daemon{cfg: Config{GCArtifactTTL: 12 * time.Hour}}
	recent := time.Now().Add(-time.Minute)
	if d.artifactRetentionElapsed(recent) {
		t.Fatal("a task completed a minute ago is inside the 12h retention")
	}
	d.diskGuard.observe(0, 100, diskThresholds{low: 1})
	if !d.artifactRetentionElapsed(recent) {
		t.Fatal("under disk pressure any completed task's artifacts are reclaimable")
	}
	if d.artifactRetentionElapsed(time.Time{}) {
		t.Fatal("a task with no completion time must not qualify")
	}
	d.cfg.GCArtifactTTL = 0
	if d.artifactRetentionElapsed(recent) {
		t.Fatal("MULTICA_GC_ARTIFACT_TTL=0 keeps artifacts even under pressure")
	}
}

func TestReclaimFinishedAutopilotRunRoot(t *testing.T) {
	t.Parallel()
	const runID = "run-1"

	for _, tc := range []struct {
		name     string
		statuses []string
		removed  bool
	}{
		{"terminal run is reclaimed at once", []string{"completed"}, true},
		{"run settling after the report is reclaimed on retry", []string{"running", "failed"}, true},
		{"run still in flight is left to the periodic pass", []string{"running", "running", "running"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/daemon/autopilot-runs/"+runID+"/gc-check" {
					http.NotFound(w, r)
					return
				}
				i := int(calls.Add(1)) - 1
				status := tc.statuses[min(i, len(tc.statuses)-1)]
				_ = json.NewEncoder(w).Encode(map[string]any{"status": status})
			}))
			task := Task{ID: "taskkey", WorkspaceID: "ws", AutopilotRunID: runID, AutopilotID: "ap-1"}
			root := createTaskDir(t, d.cfg.WorkspacesRoot, "ws", "run-taskkey", nil)

			d.reclaimFinishedAutopilotRunRoot(context.Background(), task, root, slog.New(slog.NewTextHandler(io.Discard, nil)))

			_, err := os.Stat(root)
			if removed := os.IsNotExist(err); removed != tc.removed {
				t.Fatalf("root removed = %v, want %v (gc-check calls: %d)", removed, tc.removed, calls.Load())
			}
		})
	}
}

func TestReclaimFinishedAutopilotRunRoot_SkipsActiveRootAndOtherKinds(t *testing.T) {
	t.Parallel()
	d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed"})
	}))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	active := createTaskDir(t, d.cfg.WorkspacesRoot, "ws", "run-active", nil)
	release := d.markActiveEnvRoot(active)
	d.reclaimFinishedAutopilotRunRoot(context.Background(), Task{ID: "active", WorkspaceID: "ws", AutopilotRunID: "run-1"}, active, logger)
	release()
	if _, err := os.Stat(active); err != nil {
		t.Fatalf("an env root still in use was removed: %v", err)
	}

	issueRoot := createTaskDir(t, d.cfg.WorkspacesRoot, "ws", "issue-taskkey", &execenv.GCMeta{Kind: execenv.GCKindIssue, IssueID: "issue-1", WorkspaceID: "ws"})
	d.reclaimFinishedAutopilotRunRoot(context.Background(), Task{ID: "taskkey", WorkspaceID: "ws", IssueID: "issue-1", OriginAutopilotID: "ap-1"}, issueRoot, logger)
	if _, err := os.Stat(issueRoot); err != nil {
		t.Fatalf("an issue task's env root was removed at task end: %v", err)
	}
}

// A run that cannot start because the daemon's own write found the disk full
// is the same condition the disk guard stops runs for, and needs the same
// "free up disk space" guidance rather than the generic agent error copy.
func TestTaskRunFailureReasonLabelsDiskFull(t *testing.T) {
	t.Parallel()
	enospc := &os.PathError{Op: "mkdir", Path: "/root/multica_workspaces/.task_roots/.pending-1", Err: diskFullErrno}
	cases := map[string]error{
		"task root record": fmt.Errorf("resolve stable task env root: %w", fmt.Errorf("execenv: create task root record: %w", enospc)),
		"helper process text": asEnvironmentSetupFailure(fmt.Errorf("prepare execution environment: %w",
			errors.New("execenv: mkdir /home/u/multica_workspaces/ws: no space left on device"))),
		"windows helper text": asEnvironmentSetupFailure(fmt.Errorf("prepare execution environment: %w",
			errors.New(`execenv: write C:\ws\.gc_meta.json: There is not enough space on the disk.`))),
	}
	for name, err := range cases {
		if got := taskRunFailureReason(err); got != taskfailure.ReasonRuntimeDiskFull.String() {
			t.Errorf("%s: taskRunFailureReason = %q, want runtime_disk_full", name, got)
		}
	}

	// The same words in agent output are the agent's report, not the daemon's.
	if got := taskRunFailureReason(errors.New("tool failed: write out.bin: no space left on device")); got == taskfailure.ReasonRuntimeDiskFull.String() {
		t.Errorf("agent output quoting the OS text was classified as %q", got)
	}
}

func TestDiskGuardHealthReportsLastReading(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	free.Store(10 * diskGiB)
	d := newDiskGuardTestDaemon(t, &free)
	if got := d.diskGuard.health(); got != nil {
		t.Fatalf("health before the first check = %+v, want nil", got)
	}

	d.checkDiskPressure(context.Background(), time.Now())
	want := HealthDisk{Level: "low", FreeBytes: 10 * diskGiB, TotalBytes: 1000 * diskGiB, LowThresholdBytes: 20 * diskGiB, CriticalThresholdBytes: 5 * diskGiB}
	if got := d.diskGuard.health(); got == nil || *got != want {
		t.Fatalf("health after a low reading = %+v, want %+v", got, want)
	}

	d.diskSpace = func(string) (uint64, uint64, error) { return 0, 0, errors.New("stat failed") }
	d.checkDiskPressure(context.Background(), time.Now())
	want.StatFailed = true
	if got := d.diskGuard.health(); got == nil || *got != want {
		t.Fatalf("health after a failed check = %+v, want the previous reading marked stale %+v", got, want)
	}
}

func TestDiskGuardHeartbeatReport(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	free.Store(100 * diskGiB)
	d := newDiskGuardTestDaemon(t, &free)
	if got := d.diskGuard.heartbeatReport(); got != nil {
		t.Fatalf("report before the first check = %+v, want nil", got)
	}

	d.checkDiskPressure(context.Background(), time.Now())
	ok := protocol.DaemonDiskStatus{Level: protocol.DaemonDiskLevelOK, LowThresholdBytes: 20 * diskGiB, CriticalThresholdBytes: 5 * diskGiB}
	if got := d.diskGuard.heartbeatReport(); got == nil || *got != ok {
		t.Fatalf("ok report = %+v, want %+v without free space", got, ok)
	}

	free.Store(10*diskGiB + 123)
	d.checkDiskPressure(context.Background(), time.Now())
	step := protocol.DaemonDiskFreeReportGranularity
	low := protocol.DaemonDiskStatus{Level: protocol.DaemonDiskLevelLow, FreeBytes: 10 * diskGiB / step * step, TotalBytes: 1000 * diskGiB, LowThresholdBytes: 20 * diskGiB, CriticalThresholdBytes: 5 * diskGiB}
	if got := d.diskGuard.heartbeatReport(); got == nil || *got != low {
		t.Fatalf("low report = %+v, want %+v with free space rounded down", got, low)
	}
}
