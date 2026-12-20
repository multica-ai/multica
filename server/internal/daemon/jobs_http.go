package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/wakeupcallback"
)

func newDaemonJobManager(cfg Config, client *Client, logger *slog.Logger) *jobManager {
	if strings.TrimSpace(cfg.WorkspacesRoot) == "" || client == nil {
		return nil
	}
	report := func(ctx context.Context, token string, outcome wakeupcallback.Outcome) error {
		return client.postJSONWithToken(ctx, wakeupcallback.Path, token, outcome, nil)
	}
	return newJobManager(filepath.Join(cfg.WorkspacesRoot, ".jobs", "v1"), logger, report)
}

type jobStartRequest struct {
	Token          string   `json:"token"`
	Argv           []string `json:"argv"`
	Dir            string   `json:"dir"`
	Path           string   `json:"path"`
	TimeoutSeconds int64    `json:"timeout_seconds"`
	Label          string   `json:"label"`
	WakeupKind     string   `json:"wakeup_kind"`
	WakeupID       string   `json:"wakeup_id"`
}

type jobResponse struct {
	Job  *Job  `json:"job,omitempty"`
	Jobs []Job `json:"jobs,omitempty"`
}

// jobStartHandler is POST /jobs/start. Only a task running in this daemon may
// start a job, with its own task credential, like environments.
func (d *Daemon) jobStartHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if d.jobs == nil {
			http.Error(w, "jobs are not available on this daemon", http.StatusServiceUnavailable)
			return
		}
		task, result := d.activeRepoCheckoutTask(r)
		if result != repoCheckoutAuthOK {
			http.Error(w, "job commands need the credential of a task running in this daemon; run them from inside the task, while it is running", http.StatusUnauthorized)
			return
		}
		var req jobStartRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.Dir == "" {
			req.Dir = task.WorkDir
		}
		job, err := d.jobs.Start(JobSpec{
			Token: req.Token, Argv: req.Argv, Dir: req.Dir, Path: req.Path,
			Timeout: time.Duration(req.TimeoutSeconds) * time.Second, Label: req.Label,
			WakeupKind: req.WakeupKind, WakeupID: req.WakeupID,
			TaskID: task.TaskID, IssueID: task.IssueID, WorkspaceID: task.WorkspaceID,
		})
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, errJobInput) {
				status = http.StatusBadRequest
			}
			http.Error(w, err.Error(), status)
			return
		}
		writeJobResponse(w, jobResponse{Job: &job})
	}
}

// jobListHandler is POST /jobs/list: the jobs of the caller's workspace.
func (d *Daemon) jobListHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if d.jobs == nil {
			http.Error(w, "jobs are not available on this daemon", http.StatusServiceUnavailable)
			return
		}
		task, result := d.activeRepoCheckoutTask(r)
		if result != repoCheckoutAuthOK {
			http.Error(w, "job commands need the credential of a task running in this daemon", http.StatusUnauthorized)
			return
		}
		writeJobResponse(w, jobResponse{Jobs: d.jobs.List(task.WorkspaceID)})
	}
}

func writeJobResponse(w http.ResponseWriter, resp jobResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
