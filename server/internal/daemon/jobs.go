package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/wakeupcallback"
)

// A job is one command the daemon runs for an agent and reports back on when
// it ends. The agent creates a wakeup with a callback condition, hands the
// command and the wakeup's single-use token to the daemon, and ends its turn.
// The daemon keeps the command running past the turn, records how it ended
// (exit code, signal, deadline) and posts that to the server with the token,
// which wakes the chat or issue with the outcome. Nothing polls.
const (
	jobMinTimeout = time.Second
	jobMaxTimeout = 7 * 24 * time.Hour
	// jobStopGrace is how long a command that outlived its deadline gets
	// between the polite stop and the forced one.
	jobStopGrace = 10 * time.Second
	// jobLogTailBytes is how much of the end of the log goes in the report.
	jobLogTailBytes = 4096
	// jobRetention keeps finished job records and logs for a week.
	jobRetention = 7 * 24 * time.Hour
	// jobWatchInterval is how often a job inherited from an earlier daemon
	// is checked for having ended.
	jobWatchInterval = 5 * time.Second
)

// jobDeliveryBackoff spaces out report attempts when the server cannot be
// reached. A refusal (4xx) is final and is not retried.
var jobDeliveryBackoff = []time.Duration{0, 5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute}

// Job is a job as the daemon shows it. The token is never part of it.
type Job struct {
	ID          string                  `json:"id"`
	Label       string                  `json:"label"`
	Argv        []string                `json:"argv"`
	Dir         string                  `json:"dir"`
	WakeupKind  string                  `json:"wakeup_kind"`
	WakeupID    string                  `json:"wakeup_id"`
	TaskID      string                  `json:"task_id,omitempty"`
	IssueID     string                  `json:"issue_id,omitempty"`
	WorkspaceID string                  `json:"workspace_id,omitempty"`
	PID         int                     `json:"pid"`
	StartedAt   time.Time               `json:"started_at"`
	Deadline    time.Time               `json:"deadline"`
	LogPath     string                  `json:"log_path"`
	State       string                  `json:"state"` // running | ended
	EndedAt     *time.Time              `json:"ended_at,omitempty"`
	Outcome     *wakeupcallback.Outcome `json:"outcome,omitempty"`
	// Reported is set once the server accepted the outcome; ReportError
	// holds a final refusal or the last failed attempt.
	Reported    bool   `json:"reported"`
	ReportError string `json:"report_error,omitempty"`
}

type jobRecord struct {
	Job
	PGID int `json:"pgid"`
	// Token is the wakeup's callback credential. The record file is 0600 and
	// the token is dropped from it once the report is accepted or refused.
	Token string `json:"token,omitempty"`
}

// JobSpec is what a caller asks the daemon to run.
type JobSpec struct {
	Token       string
	Argv        []string
	Dir         string
	Path        string
	Timeout     time.Duration
	Label       string
	WakeupKind  string
	WakeupID    string
	TaskID      string
	IssueID     string
	WorkspaceID string
}

// jobReporter posts an outcome to the server with a callback token.
type jobReporter func(ctx context.Context, token string, outcome wakeupcallback.Outcome) error

type jobManager struct {
	dir     string
	logger  *slog.Logger
	report  jobReporter
	now     func() time.Time
	backoff []time.Duration

	mu   sync.Mutex
	jobs map[string]*jobRecord
	wg   sync.WaitGroup
	// stopping is set when the daemon begins to shut down. A service
	// manager usually stops the daemon's whole process group or cgroup, jobs
	// included, so a job killed then is reported as stopped with the daemon.
	stopping atomic.Bool
}

// MarkStopping records that the daemon is shutting down.
func (m *jobManager) MarkStopping() { m.stopping.Store(true) }

// stoppedWithDaemon reports whether a job ended by a stop signal went down
// with the daemon. The daemon and its jobs get the signal together, so the
// daemon's own shutdown may be noticed a moment later.
func (m *jobManager) stoppedWithDaemon(info wakeupcallback.ExitInfo) bool {
	if info.Status != wakeupcallback.StatusSignaled || (info.Signal != "SIGTERM" && info.Signal != "SIGINT" && info.Signal != "SIGHUP") {
		return false
	}
	for i := 0; i < 20 && !m.stopping.Load(); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	return m.stopping.Load()
}

func newJobManager(dir string, logger *slog.Logger, report jobReporter) *jobManager {
	if logger == nil {
		logger = slog.Default()
	}
	return &jobManager{dir: dir, logger: logger, report: report, now: time.Now, backoff: jobDeliveryBackoff, jobs: map[string]*jobRecord{}}
}

// errJobInput marks a request the caller must fix.
var errJobInput = errors.New("invalid job")

func jobInputError(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errJobInput, fmt.Sprintf(format, args...))
}

// Start runs the command and returns at once. A command that cannot start is
// an error and leaves nothing behind, so the caller can withdraw its wakeup.
func (m *jobManager) Start(spec JobSpec) (Job, error) {
	switch {
	case len(spec.Argv) == 0 || strings.TrimSpace(spec.Argv[0]) == "":
		return Job{}, jobInputError("give the command to run after --")
	case !wakeupcallback.WellFormed(spec.Token):
		return Job{}, jobInputError("a job needs its wakeup's callback token")
	case spec.Timeout < jobMinTimeout || spec.Timeout > jobMaxTimeout:
		return Job{}, jobInputError("timeout must be between %s and %s", jobMinTimeout, jobMaxTimeout)
	case spec.WakeupKind != "issue" && spec.WakeupKind != "chat":
		return Job{}, jobInputError("wakeup kind must be issue or chat")
	}
	if spec.Dir == "" {
		return Job{}, jobInputError("a job needs a working directory")
	}
	if info, err := os.Stat(spec.Dir); err != nil || !info.IsDir() {
		return Job{}, jobInputError("working directory %s does not exist", spec.Dir)
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return Job{}, err
	}
	id, err := newJobID()
	if err != nil {
		return Job{}, err
	}
	logPath := filepath.Join(m.dir, id+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return Job{}, err
	}
	cmd := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir = spec.Dir
	cmd.Env = jobEnv(spec.Path, id)
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = logFile, logFile
	setJobProcessGroup(cmd)
	if spec.Path != "" && !strings.ContainsRune(spec.Argv[0], os.PathSeparator) {
		// Resolve the command on the caller's PATH, not the daemon's.
		if resolved, err := lookPathIn(spec.Argv[0], spec.Path); err == nil {
			cmd.Path = resolved
			cmd.Err = nil
		}
	}
	now := m.now()
	if err := cmd.Start(); err != nil {
		logFile.Close()
		os.Remove(logPath)
		return Job{}, jobInputError("could not start %s: %v", spec.Argv[0], err)
	}
	rec := &jobRecord{
		Job: Job{
			ID: id, Label: spec.Label, Argv: spec.Argv, Dir: spec.Dir,
			WakeupKind: spec.WakeupKind, WakeupID: spec.WakeupID,
			TaskID: spec.TaskID, IssueID: spec.IssueID, WorkspaceID: spec.WorkspaceID,
			PID: cmd.Process.Pid, StartedAt: now, Deadline: now.Add(spec.Timeout),
			LogPath: logPath, State: "running",
		},
		PGID:  jobProcessGroup(cmd.Process.Pid),
		Token: spec.Token,
	}
	m.mu.Lock()
	m.jobs[id] = rec
	m.persistLocked(rec)
	view := rec.Job
	m.mu.Unlock()
	m.logger.Info("job started", "job_id", id, "pid", rec.PID, "wakeup_kind", spec.WakeupKind, "wakeup_id", spec.WakeupID, "deadline", rec.Deadline)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.supervise(rec, cmd, logFile)
	}()
	return view, nil
}

// supervise waits for the command, stops it at its deadline, and reports.
func (m *jobManager) supervise(rec *jobRecord, cmd *exec.Cmd, logFile *os.File) {
	done := make(chan struct{})
	var timedOut bool
	var tmu sync.Mutex
	go func() {
		wait := time.Until(rec.Deadline)
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-done:
			return
		case <-timer.C:
		}
		tmu.Lock()
		timedOut = true
		tmu.Unlock()
		m.logger.Info("job passed its deadline; stopping it", "job_id", rec.ID, "pid", rec.PID)
		stopJob(cmd.Process, rec.PGID, false)
		select {
		case <-done:
		case <-time.After(jobStopGrace):
			stopJob(cmd.Process, rec.PGID, true)
		}
	}()
	err := cmd.Wait()
	close(done)
	logFile.Close()
	ended := m.now()
	var info wakeupcallback.ExitInfo
	var exitErr *exec.ExitError
	switch {
	case err == nil || errors.As(err, &exitErr):
		info = wakeupcallback.FromProcessState(cmd.ProcessState)
	default:
		info = wakeupcallback.ExitInfo{Status: wakeupcallback.StatusLost}
	}
	tmu.Lock()
	expired := timedOut
	tmu.Unlock()
	outcome := m.outcome(rec, ended)
	info.Apply(&outcome)
	outcome.Summary = info.Describe()
	if info.Status == wakeupcallback.StatusLost {
		outcome.Summary = "the daemon lost track of the command: " + err.Error()
	}
	if !expired && m.stoppedWithDaemon(info) {
		outcome.Summary = info.Describe() + ", sent when the daemon was stopping (a restart or shutdown stops its jobs too)"
	}
	if expired {
		outcome.Status = wakeupcallback.StatusTimedOut
		f := false
		outcome.Success = &f
		outcome.Summary = fmt.Sprintf("stopped after its %s deadline; %s", rec.Deadline.Sub(rec.StartedAt).Round(time.Second), info.Describe())
	}
	m.finish(rec, outcome)
}

// outcome fills the facts every report carries.
func (m *jobManager) outcome(rec *jobRecord, ended time.Time) wakeupcallback.Outcome {
	started := rec.StartedAt
	duration := ended.Sub(started).Seconds()
	tail := ""
	if data, err := readTail(rec.LogPath, jobLogTailBytes); err == nil {
		tail = data
	}
	return wakeupcallback.Outcome{
		Command: shellJoin(rec.Argv), JobID: rec.ID, OS: runtime.GOOS,
		StartedAt: &started, EndedAt: &ended, DurationSeconds: &duration,
		LogPath: rec.LogPath, LogTail: tail,
	}
}

// finish records the outcome and reports it.
func (m *jobManager) finish(rec *jobRecord, outcome wakeupcallback.Outcome) {
	if err := outcome.Normalize(); err != nil {
		m.logger.Warn("job outcome did not validate", "job_id", rec.ID, "error", err)
	}
	ended := m.now()
	m.mu.Lock()
	rec.State = "ended"
	rec.EndedAt = &ended
	rec.Outcome = &outcome
	m.persistLocked(rec)
	m.mu.Unlock()
	m.logger.Info("job ended", "job_id", rec.ID, "status", outcome.Status, "summary", outcome.Summary)
	m.deliver(rec)
}

// deliver posts the outcome with the token, retrying while the server cannot
// be reached. A refusal is final: the token was used, or the wakeup ended.
func (m *jobManager) deliver(rec *jobRecord) {
	m.mu.Lock()
	token, outcome := rec.Token, rec.Outcome
	m.mu.Unlock()
	if token == "" || outcome == nil {
		return
	}
	var last error
	for _, wait := range m.backoff {
		if wait > 0 {
			time.Sleep(wait)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := m.report(ctx, token, *outcome)
		cancel()
		if err == nil {
			m.settle(rec, true, "")
			m.logger.Info("job reported", "job_id", rec.ID, "wakeup_id", rec.WakeupID)
			return
		}
		last = err
		var reqErr *requestError
		if errors.As(err, &reqErr) && reqErr.StatusCode >= 400 && reqErr.StatusCode < 500 && reqErr.StatusCode != http.StatusTooManyRequests {
			m.settle(rec, false, err.Error())
			m.logger.Warn("job report refused", "job_id", rec.ID, "status", reqErr.StatusCode, "error", err)
			return
		}
		m.logger.Warn("job report failed; will retry", "job_id", rec.ID, "error", err)
	}
	m.mu.Lock()
	rec.ReportError = last.Error()
	m.persistLocked(rec)
	m.mu.Unlock()
}

func (m *jobManager) settle(rec *jobRecord, reported bool, reportErr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.Reported, rec.ReportError, rec.Token = reported, reportErr, ""
	m.persistLocked(rec)
}

// Load picks up the jobs an earlier daemon started. A child of another
// process cannot be waited on, so how it ended is not known: one already gone
// is reported as lost, and one still running is watched until it ends (and
// stopped at its deadline), then reported as lost too. Reports that never
// went out are sent again.
func (m *jobManager) Load() error {
	entries, err := os.ReadDir(m.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	now := m.now()
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		path := filepath.Join(m.dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec jobRecord
		if json.Unmarshal(data, &rec) != nil || rec.ID == "" {
			continue
		}
		if rec.State == "ended" && rec.EndedAt != nil && now.Sub(*rec.EndedAt) > jobRetention {
			os.Remove(path)
			os.Remove(rec.LogPath)
			continue
		}
		r := &rec
		m.mu.Lock()
		m.jobs[r.ID] = r
		m.mu.Unlock()
		switch {
		case r.State != "ended":
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				m.adopt(r)
			}()
		case r.Token != "":
			m.wg.Add(1)
			go func() {
				defer m.wg.Done()
				m.deliver(r)
			}()
		}
	}
	return nil
}

// adopt watches a job an earlier daemon started until it is gone.
func (m *jobManager) adopt(rec *jobRecord) {
	stopped := false
	for jobAlive(rec.PID, rec.PGID) {
		if !stopped && !m.now().Before(rec.Deadline) {
			stopped = true
			stopJob(nil, rec.PGID, false)
			time.Sleep(jobStopGrace)
			stopJob(nil, rec.PGID, true)
			continue
		}
		time.Sleep(jobWatchInterval)
	}
	outcome := m.outcome(rec, m.now())
	f := false
	outcome.Success = &f
	if stopped {
		outcome.Status = wakeupcallback.StatusTimedOut
		outcome.Summary = "the daemon restarted while the command ran; it was stopped at its deadline, and its exit code was not observed"
	} else {
		outcome.Status = wakeupcallback.StatusLost
		outcome.Summary = "the daemon restarted while the command ran, so its exit code was not observed; check the log"
	}
	m.finish(rec, outcome)
}

// List returns the jobs started for one issue or chat task's workspace, or
// every job when workspaceID is empty, newest first.
func (m *jobManager) List(workspaceID string) []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Job{}
	for _, rec := range m.jobs {
		if workspaceID == "" || rec.WorkspaceID == workspaceID {
			out = append(out, rec.Job)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// Wait blocks until every supervision goroutine has returned. Tests use it.
func (m *jobManager) Wait() { m.wg.Wait() }

func (m *jobManager) persistLocked(rec *jobRecord) {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return
	}
	path := filepath.Join(m.dir, rec.ID+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		m.logger.Warn("job record not saved", "job_id", rec.ID, "error", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		m.logger.Warn("job record not saved", "job_id", rec.ID, "error", err)
	}
}

func newJobID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "job_" + hex.EncodeToString(b), nil
}

// jobEnv is the daemon's environment without its own Multica settings (the
// job is not a task and holds no task credential), with the caller's PATH.
func jobEnv(pathEnv, id string) []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "MULTICA_") || (pathEnv != "" && strings.EqualFold(key, "PATH")) {
			continue
		}
		env = append(env, kv)
	}
	if pathEnv != "" {
		env = append(env, "PATH="+pathEnv)
	}
	return append(env, "MULTICA_JOB_ID="+id)
}

// lookPathIn finds an executable on the given PATH.
func lookPathIn(file, pathEnv string) (string, error) {
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		for _, candidate := range executableCandidates(filepath.Join(dir, file)) {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() && isExecutable(info) {
				return candidate, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

func readTail(path string, max int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	start := info.Size() - max
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return wakeupcallback.TailBytes(string(data), int(max)), nil
}

// shellJoin renders argv for display.
func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && !strings.ContainsAny(a, " \t\n'\"\\$`*?[]{}()<>|&;#~") {
			parts[i] = a
			continue
		}
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}
