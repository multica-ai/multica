package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/wakeupcallback"
)

type fakeJobReporter struct {
	mu       sync.Mutex
	got      []wakeupcallback.Outcome
	tokens   []string
	failures []error
}

func (f *fakeJobReporter) report(_ context.Context, token string, o wakeupcallback.Outcome) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = append(f.tokens, token)
	if len(f.failures) > 0 {
		err := f.failures[0]
		f.failures = f.failures[1:]
		return err
	}
	f.got = append(f.got, o)
	return nil
}

func (f *fakeJobReporter) outcomes() []wakeupcallback.Outcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wakeupcallback.Outcome(nil), f.got...)
}

func testJobToken(t *testing.T) string {
	t.Helper()
	token, _, err := wakeupcallback.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func newTestJobManager(t *testing.T, rep *fakeJobReporter) *jobManager {
	t.Helper()
	m := newJobManager(filepath.Join(t.TempDir(), "jobs"), nil, rep.report)
	m.backoff = []time.Duration{0, 10 * time.Millisecond, 10 * time.Millisecond}
	return m
}

func runTestJob(t *testing.T, m *jobManager, timeout time.Duration, argv ...string) Job {
	t.Helper()
	job, err := m.Start(JobSpec{Token: testJobToken(t), Argv: argv, Dir: t.TempDir(), Path: os.Getenv("PATH"), Timeout: timeout, WakeupKind: "issue", WakeupID: "w1"})
	if err != nil {
		t.Fatal(err)
	}
	m.Wait()
	return job
}

func readJobRecord(t *testing.T, m *jobManager, id string) jobRecord {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(m.dir, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec jobRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestJobReportsExitCodes(t *testing.T) {
	requireShell(t)
	for _, tc := range []struct {
		script  string
		code    int64
		success bool
	}{
		{"echo building; exit 0", 0, true},
		{"echo broken >&2; exit 1", 1, false},
		{"exit 3", 3, false},
	} {
		rep := &fakeJobReporter{}
		m := newTestJobManager(t, rep)
		job := runTestJob(t, m, time.Minute, "sh", "-c", tc.script)
		got := rep.outcomes()
		if len(got) != 1 {
			t.Fatalf("%q: %d reports", tc.script, len(got))
		}
		o := got[0]
		if o.Status != wakeupcallback.StatusExited || o.ExitCode == nil || *o.ExitCode != tc.code || *o.Success != tc.success {
			t.Errorf("%q: outcome %+v", tc.script, o)
		}
		if o.JobID != job.ID || o.LogPath != job.LogPath || o.Command != "sh -c '"+tc.script+"'" || o.DurationSeconds == nil {
			t.Errorf("%q: facts %+v", tc.script, o)
		}
		rec := readJobRecord(t, m, job.ID)
		if rec.Token != "" || !rec.Reported || rec.State != "ended" {
			t.Errorf("%q: the record must drop the token once reported: %+v", tc.script, rec)
		}
		if info, err := os.Stat(filepath.Join(m.dir, job.ID+".json")); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("record mode: %v %v", info.Mode(), err)
		}
	}
}

func TestJobLogTailIsReported(t *testing.T) {
	requireShell(t)
	rep := &fakeJobReporter{}
	m := newTestJobManager(t, rep)
	runTestJob(t, m, time.Minute, "sh", "-c", "i=0; while [ $i -lt 3000 ]; do echo line $i; i=$((i+1)); done; echo last line")
	o := rep.outcomes()[0]
	if !strings.HasSuffix(o.LogTail, "last line\n") || len(o.LogTail) > jobLogTailBytes || strings.Contains(o.LogTail, "line 0\n") {
		t.Errorf("log tail: %d bytes, ends %q", len(o.LogTail), o.LogTail[max(0, len(o.LogTail)-20):])
	}
}

func TestJobStopsAtDeadline(t *testing.T) {
	requireShell(t)
	rep := &fakeJobReporter{}
	m := newTestJobManager(t, rep)
	start := time.Now()
	runTestJob(t, m, time.Second, "sleep", "30")
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("the deadline did not stop the job (%s)", took)
	}
	o := rep.outcomes()[0]
	if o.Status != wakeupcallback.StatusTimedOut || *o.Success || !strings.Contains(o.Summary, "deadline") {
		t.Errorf("outcome %+v", o)
	}
}

func TestJobStartRefusals(t *testing.T) {
	rep := &fakeJobReporter{}
	m := newTestJobManager(t, rep)
	dir := t.TempDir()
	for name, spec := range map[string]JobSpec{
		"no command": {Token: testJobToken(t), Dir: dir, Timeout: time.Minute, WakeupKind: "issue"},
		"no token":   {Argv: []string{"true"}, Dir: dir, Timeout: time.Minute, WakeupKind: "issue"},
		"timeout":    {Token: testJobToken(t), Argv: []string{"true"}, Dir: dir, Timeout: 8 * 24 * time.Hour, WakeupKind: "issue"},
		"kind":       {Token: testJobToken(t), Argv: []string{"true"}, Dir: dir, Timeout: time.Minute, WakeupKind: "doc"},
		"dir":        {Token: testJobToken(t), Argv: []string{"true"}, Dir: filepath.Join(dir, "missing"), Timeout: time.Minute, WakeupKind: "issue"},
		"not found":  {Token: testJobToken(t), Argv: []string{"no-such-command-xyz"}, Dir: dir, Path: dir, Timeout: time.Minute, WakeupKind: "chat"},
	} {
		if _, err := m.Start(spec); !errors.Is(err, errJobInput) {
			t.Errorf("%s: want errJobInput, got %v", name, err)
		}
	}
	if entries, _ := os.ReadDir(m.dir); len(entries) != 0 {
		t.Errorf("a refused job left %d files", len(entries))
	}
	if len(rep.outcomes()) != 0 {
		t.Error("a refused job must not report")
	}
}

func TestJobReportRefusalIsFinalAndOutagesRetry(t *testing.T) {
	requireShell(t)
	rep := &fakeJobReporter{failures: []error{errors.New("connection refused"), &requestError{StatusCode: http.StatusBadGateway}}}
	m := newTestJobManager(t, rep)
	job := runTestJob(t, m, time.Minute, "true")
	if len(rep.outcomes()) != 1 || len(rep.tokens) != 3 {
		t.Fatalf("outages must be retried: %d reports, %d attempts", len(rep.outcomes()), len(rep.tokens))
	}
	if rec := readJobRecord(t, m, job.ID); !rec.Reported {
		t.Errorf("record %+v", rec)
	}

	rep = &fakeJobReporter{failures: []error{&requestError{StatusCode: http.StatusConflict, Body: "already used"}}}
	m = newTestJobManager(t, rep)
	job = runTestJob(t, m, time.Minute, "true")
	if len(rep.tokens) != 1 {
		t.Fatalf("a refusal must not be retried: %d attempts", len(rep.tokens))
	}
	rec := readJobRecord(t, m, job.ID)
	if rec.Reported || rec.Token != "" || !strings.Contains(rec.ReportError, "409") {
		t.Errorf("record after refusal %+v", rec)
	}
}

// A daemon that restarts cannot wait on a child of its predecessor. A job
// that ended meanwhile is reported as lost, never silently dropped, and a
// report that never went out is sent again.
func TestJobLoadReportsJobsOfAnEarlierDaemon(t *testing.T) {
	rep := &fakeJobReporter{}
	m := newTestJobManager(t, rep)
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-time.Minute)
	ended := time.Now().Add(-30 * time.Second)
	exit := int64(0)
	ok := true
	write := func(rec jobRecord) {
		data, _ := json.Marshal(rec)
		if err := os.WriteFile(filepath.Join(m.dir, rec.ID+".json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gone := jobRecord{Job: Job{ID: "job_gone", Argv: []string{"make", "test"}, StartedAt: started, Deadline: started.Add(time.Hour), State: "running", PID: 999999999, LogPath: filepath.Join(m.dir, "job_gone.log")}, PGID: 999999999, Token: testJobToken(t)}
	unsent := jobRecord{Job: Job{ID: "job_unsent", Argv: []string{"true"}, StartedAt: started, State: "ended", EndedAt: &ended, Outcome: &wakeupcallback.Outcome{Status: "exited", ExitCode: &exit, Success: &ok}}, Token: testJobToken(t)}
	done := jobRecord{Job: Job{ID: "job_done", Argv: []string{"true"}, StartedAt: started, State: "ended", EndedAt: &ended, Reported: true}}
	write(gone)
	write(unsent)
	write(done)
	if err := m.Load(); err != nil {
		t.Fatal(err)
	}
	m.Wait()
	got := map[string]wakeupcallback.Outcome{}
	for _, o := range rep.outcomes() {
		got[o.JobID] = o
	}
	if len(rep.outcomes()) != 2 {
		t.Fatalf("want 2 reports, got %+v", rep.outcomes())
	}
	if o := got["job_gone"]; o.Status != wakeupcallback.StatusLost || *o.Success || !strings.Contains(o.Summary, "restarted") {
		t.Errorf("lost job: %+v", o)
	}
	if rec := readJobRecord(t, m, "job_unsent"); !rec.Reported || rec.Token != "" {
		t.Errorf("resent job: %+v", rec)
	}
}

func TestJobEnvDropsDaemonSettings(t *testing.T) {
	t.Setenv("MULTICA_TOKEN", "should-not-leak")
	env := strings.Join(jobEnv("/opt/bin", "job_1"), "\n")
	if strings.Contains(env, "should-not-leak") || !strings.Contains(env, "PATH=/opt/bin") || !strings.Contains(env, "MULTICA_JOB_ID=job_1") {
		t.Errorf("env: %s", env)
	}
}
