package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// A Pi/omp run that ends with cleanup_unconfirmed fences its agent on this
// runtime: the server fails every later automatic run until someone reruns
// it manually. The cleanup often finishes moments later — a SIGKILLed process
// leaves uninterruptible I/O, or Pi hands over its cleanup verdict after the
// daemon stopped waiting. The process-cleanup ledger keeps following such a
// run after its terminal report, and when it proves every leftover process
// exited it tells the server, which lifts that run's fence. Meanwhile later
// runs of the same agent on this runtime wait here instead of failing.
//
// The server fence stays the authority. The daemon only decides when to try
// a start; a watch that ends without proof leaves the fence to fail the run
// as before, so manual recovery still applies.

const (
	// processCleanupWatchWindow bounds both the exit checks and how long later
	// runs wait for them.
	processCleanupWatchWindow   = 30 * time.Minute
	processCleanupCheckInterval = 2 * time.Second
	processCleanupRetryInterval = 5 * time.Second
)

// processCleanupEvidence collects what one task's runs left to check after
// an unconfirmed cleanup. It travels in the run context from handleTask to
// executeAndDrain.
type processCleanupEvidence struct {
	mu       sync.Mutex
	residual []agent.ProcessIdentity
	late     []<-chan agent.Result
	// unknown: some unconfirmed cleanup left nothing a later check can verify.
	unknown bool
}

type processCleanupEvidenceKey struct{}

func withProcessCleanupEvidence(ctx context.Context, evidence *processCleanupEvidence) context.Context {
	return context.WithValue(ctx, processCleanupEvidenceKey{}, evidence)
}

func processCleanupEvidenceFromContext(ctx context.Context) *processCleanupEvidence {
	evidence, _ := ctx.Value(processCleanupEvidenceKey{}).(*processCleanupEvidence)
	return evidence
}

// record keeps what a cleanup_unconfirmed result leaves to check. late is the
// session's result channel when the daemon stopped waiting before the backend
// handed over its result; the backend's own cleanup may still conclude.
func (e *processCleanupEvidence) record(result agent.Result, late <-chan agent.Result) {
	if e == nil || result.Status != "cleanup_unconfirmed" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case len(result.ResidualProcesses) > 0:
		e.residual = append(e.residual, result.ResidualProcesses...)
	case late != nil:
		e.late = append(e.late, late)
	default:
		e.unknown = true
	}
}

func (e *processCleanupEvidence) snapshot() (residual []agent.ProcessIdentity, late []<-chan agent.Result, ok bool) {
	if e == nil {
		return nil, nil, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.unknown || (len(e.residual) == 0 && len(e.late) == 0) {
		return nil, nil, false
	}
	return append([]agent.ProcessIdentity(nil), e.residual...), append([]<-chan agent.Result(nil), e.late...), true
}

// processCleanupWatch is one cleanup_unconfirmed run still being followed.
// Only fully checkable state is persisted: a pending late result cannot
// survive a daemon restart.
type processCleanupWatch struct {
	TaskID    string                  `json:"task_id"`
	AgentID   string                  `json:"agent_id"`
	RuntimeID string                  `json:"runtime_id"`
	Residual  []agent.ProcessIdentity `json:"residual"`
	Deadline  time.Time               `json:"deadline"`
}

type processCleanupLedger struct {
	logger  *slog.Logger
	dir     string // empty disables persistence
	confirm func(ctx context.Context, taskID string) (bool, error)
	exited  func([]agent.ProcessIdentity) (bool, error)
	now     func() time.Time
	check   time.Duration
	retry   time.Duration

	mu      sync.Mutex
	ctx     context.Context
	watches map[string]*processCleanupWatch
	// changed is closed and replaced whenever a watch ends.
	changed chan struct{}
}

func newProcessCleanupLedger(cfg Config, client *Client, logger *slog.Logger) *processCleanupLedger {
	l := &processCleanupLedger{
		logger:  logger,
		exited:  agent.ProcessesExited,
		now:     time.Now,
		check:   processCleanupCheckInterval,
		retry:   processCleanupRetryInterval,
		watches: make(map[string]*processCleanupWatch),
		changed: make(chan struct{}),
	}
	if client != nil {
		l.confirm = client.ConfirmTaskProcessCleanup
	}
	if strings.TrimSpace(cfg.WorkspacesRoot) != "" {
		identity := strings.TrimRight(cfg.ServerBaseURL, "/") + "\x00" + cfg.Profile + "\x00" + cfg.DaemonID
		sum := sha256.Sum256([]byte(identity))
		l.dir = filepath.Join(cfg.WorkspacesRoot, ".pending-process-cleanups", "v1", hex.EncodeToString(sum[:16]))
	}
	return l
}

// start resumes watches persisted by an earlier daemon process. Call it before
// the first claim so a resumed watch holds that agent's runs.
func (l *processCleanupLedger) start(ctx context.Context) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.ctx = ctx
	l.mu.Unlock()
	for _, w := range l.load() {
		if !l.now().Before(w.Deadline) {
			l.remove(w.TaskID)
			continue
		}
		l.logger.Info("resuming process cleanup check from an earlier daemon run", "task", w.TaskID, "processes", len(w.Residual))
		l.begin(w, nil)
	}
}

// arm follows a task whose final result was cleanup_unconfirmed. It does
// nothing when the evidence cannot prove a later exit.
func (l *processCleanupLedger) arm(task Task, evidence *processCleanupEvidence, taskLog *slog.Logger) {
	if l == nil {
		return
	}
	residual, late, ok := evidence.snapshot()
	if !ok || task.ID == "" || task.AgentID == "" || task.RuntimeID == "" {
		return
	}
	taskLog.Info("checking whether leftover processes exit; later runs of this agent will wait",
		"processes", len(residual), "pending_results", len(late), "window", processCleanupWatchWindow.String())
	l.begin(&processCleanupWatch{
		TaskID: task.ID, AgentID: task.AgentID, RuntimeID: task.RuntimeID,
		Residual: residual, Deadline: l.now().Add(processCleanupWatchWindow),
	}, late)
}

func (l *processCleanupLedger) begin(w *processCleanupWatch, late []<-chan agent.Result) {
	l.mu.Lock()
	ctx := l.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if _, exists := l.watches[w.TaskID]; exists {
		l.mu.Unlock()
		return
	}
	l.watches[w.TaskID] = w
	l.mu.Unlock()
	if len(late) == 0 {
		l.persist(w)
	}
	go l.follow(ctx, w, late)
}

func (l *processCleanupLedger) follow(parent context.Context, w *processCleanupWatch, late []<-chan agent.Result) {
	log := l.logger.With("task", w.TaskID)
	ctx, cancel := context.WithDeadline(parent, w.Deadline)
	defer cancel()
	if l.verify(ctx, w, late, log) {
		l.report(ctx, w, log)
	} else if parent.Err() == nil {
		log.Warn("could not confirm that leftover processes exited; manual recovery still required")
	}
	// A stopping daemon keeps what it persisted for its next start.
	l.end(w.TaskID, parent.Err() == nil)
}

// verify waits for late results, then for every residual process to exit.
func (l *processCleanupLedger) verify(ctx context.Context, w *processCleanupWatch, late []<-chan agent.Result, log *slog.Logger) bool {
	for _, results := range late {
		select {
		case result, ok := <-results:
			if !ok {
				log.Info("runtime ended without a cleanup verdict")
				return false
			}
			if result.Status != "cleanup_unconfirmed" {
				continue // The backend confirmed its own cleanup after all.
			}
			if len(result.ResidualProcesses) == 0 {
				log.Info("late cleanup verdict left nothing to check")
				return false
			}
			l.mu.Lock()
			w.Residual = append(w.Residual, result.ResidualProcesses...)
			l.mu.Unlock()
		case <-ctx.Done():
			return false
		}
	}
	if len(w.Residual) == 0 {
		return true // Every verdict confirmed its own cleanup.
	}
	if len(late) > 0 {
		l.persist(w)
	}
	ticker := time.NewTicker(l.check)
	defer ticker.Stop()
	for {
		exited, err := l.exited(w.Residual)
		if err == nil && exited {
			log.Info("leftover processes exited", "processes", len(w.Residual))
			return true
		}
		if err != nil {
			log.Debug("leftover process check failed; retrying", "error", err)
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return false
		}
	}
}

// report tells the server, retrying until it answers definitively.
func (l *processCleanupLedger) report(ctx context.Context, w *processCleanupWatch, log *slog.Logger) {
	if l.confirm == nil {
		return
	}
	for {
		confirmed, err := l.confirm(ctx, w.TaskID)
		if err == nil {
			log.Info("reported process cleanup to the server", "lifted_fence", confirmed)
			return
		}
		var reqErr *requestError
		if errors.As(err, &reqErr) && reqErr.StatusCode != http.StatusConflict &&
			reqErr.StatusCode >= 400 && reqErr.StatusCode < 500 && reqErr.StatusCode != http.StatusTooManyRequests {
			// An older server or a task this daemon no longer owns.
			log.Info("server did not accept the process cleanup confirmation", "error", err)
			return
		}
		log.Debug("process cleanup confirmation not delivered; retrying", "error", err)
		select {
		case <-time.After(l.retry):
		case <-ctx.Done():
			return
		}
	}
}

func (l *processCleanupLedger) end(taskID string, forget bool) {
	if forget {
		l.remove(taskID)
	}
	l.mu.Lock()
	delete(l.watches, taskID)
	close(l.changed)
	l.changed = make(chan struct{})
	l.mu.Unlock()
}

// holding returns a watched run of this agent on this runtime, if any.
func (l *processCleanupLedger) holding(agentID, runtimeID string) (string, bool) {
	if l == nil {
		return "", false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, w := range l.watches {
		if w.AgentID == agentID && w.RuntimeID == runtimeID {
			return w.TaskID, true
		}
	}
	return "", false
}

// wait returns once no watched run of this agent on this runtime remains.
func (l *processCleanupLedger) wait(ctx context.Context, agentID, runtimeID string) error {
	for {
		l.mu.Lock()
		changed := l.changed
		l.mu.Unlock()
		if _, held := l.holding(agentID, runtimeID); !held {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func processCleanupFileName(taskID string) string {
	sum := sha256.Sum256([]byte(taskID))
	return hex.EncodeToString(sum[:]) + ".json"
}

func (l *processCleanupLedger) persist(w *processCleanupWatch) {
	if l.dir == "" {
		return
	}
	l.mu.Lock()
	body, err := json.Marshal(w)
	l.mu.Unlock()
	if err == nil {
		err = writeProcessCleanupFile(l.dir, processCleanupFileName(w.TaskID), body)
	}
	if err != nil {
		// The in-memory watch still works; only a restart loses it.
		l.logger.Warn("could not persist process cleanup check", "task", w.TaskID, "error", err)
	}
}

func writeProcessCleanupFile(dir, name string, body []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+strings.TrimSuffix(name, ".json")+"-*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(body)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func (l *processCleanupLedger) remove(taskID string) {
	if l.dir == "" {
		return
	}
	if err := os.Remove(filepath.Join(l.dir, processCleanupFileName(taskID))); err != nil && !errors.Is(err, os.ErrNotExist) {
		l.logger.Warn("could not remove process cleanup check", "task", taskID, "error", err)
	}
}

func (l *processCleanupLedger) load() []*processCleanupWatch {
	if l.dir == "" {
		return nil
	}
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			l.logger.Warn("could not read process cleanup checks", "error", err)
		}
		return nil
	}
	var watches []*processCleanupWatch
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(l.dir, name)
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(name, ".tmp") {
			_ = os.Remove(path)
			continue
		}
		body, err := os.ReadFile(path)
		var w processCleanupWatch
		if err == nil {
			err = json.Unmarshal(body, &w)
		}
		if err == nil && (w.TaskID == "" || w.AgentID == "" || w.RuntimeID == "" || len(w.Residual) == 0 || processCleanupFileName(w.TaskID) != name) {
			err = fmt.Errorf("incomplete record")
		}
		if err != nil {
			// Without valid evidence the server fence simply stays.
			l.logger.Warn("discarding unreadable process cleanup check", "file", name, "error", err)
			_ = os.Remove(path)
			continue
		}
		watches = append(watches, &w)
	}
	return watches
}

// waitForEarlierProcessCleanup holds a claimed task while an earlier run of
// the same agent on this runtime is still being checked. Starting it now would
// only make the server fail it as cleanup_blocked. The task returns its
// execution slot while it waits and keeps its claim alive. abort reports that
// the task must not continue (it was cancelled, or the daemon is stopping and
// the failure has been reported).
func (d *Daemon) waitForEarlierProcessCleanup(ctx context.Context, task Task, provider string, taskLog *slog.Logger, slot *taskSlotLease) (abort bool) {
	if task.ManualRerun || (provider != "pi" && provider != "omp") {
		return false
	}
	holder, held := d.processCleanups.holding(task.AgentID, task.RuntimeID)
	if !held {
		return false
	}
	taskLog.Info("waiting for an earlier run's leftover processes to exit before starting", "earlier_task", holder)
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if slot != nil {
		slot.release()
	}
	stopLease := d.startTaskPrepareLeaseExtender(waitCtx, task, taskLog)
	defer stopLease()
	pollInterval := d.cancelPollInterval
	if pollInterval == 0 {
		pollInterval = 5 * time.Second
	}
	cancelledByPoll := d.watchTaskCancellation(waitCtx, task.ID, pollInterval, taskLog)
	go func() {
		select {
		case <-cancelledByPoll:
			cancel()
		case <-waitCtx.Done():
		}
	}()
	err := d.processCleanups.wait(waitCtx, task.AgentID, task.RuntimeID)
	if err == nil && slot != nil {
		err = slot.acquire(waitCtx)
	}
	if err == nil {
		taskLog.Info("earlier run's process check ended; starting")
		return false
	}
	select {
	case <-cancelledByPoll:
		taskLog.Info("task ended on the server while waiting for an earlier run's process cleanup")
		return true
	default:
	}
	// Only daemon shutdown is left. Honor a server-side terminal state first,
	// then hand the task back for automatic retry, as the local-directory wait
	// does.
	finalCtx, finalCancel := context.WithTimeout(context.WithoutCancel(ctx), terminalTaskReportTimeout)
	defer finalCancel()
	if status, statusErr := d.client.GetTaskStatus(finalCtx, task.ID); shouldInterruptAgent(status, statusErr) {
		return true
	}
	if failErr := d.reportTerminalTask(ctx, terminalTaskReport{
		kind:          terminalTaskReportFail,
		taskID:        task.ID,
		errorMessage:  "daemon shut down while task was waiting for an earlier run's process cleanup",
		failureReason: taskfailure.ReasonRuntimeRecovery.String(),
	}); failErr != nil {
		taskLog.Error("fail task after process cleanup wait was interrupted", "error", failErr)
	}
	return true
}
