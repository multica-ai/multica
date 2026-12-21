package agentsapiruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/multica-ai/multica/server/internal/managedbridge"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// One journal belongs to exactly one bridge configuration and holds every
// active run, bounded by the connection's concurrency limit. Credentials are
// never persisted. Keep this directory on persistent storage.
type journal struct {
	PendingUsage     []pendingUsage             `json:"pending_usage,omitempty"`
	Binding          string                     `json:"binding"`
	RuntimeID        string                     `json:"runtime_id"`
	Cleanup          []string                   `json:"cleanup,omitempty"`
	Runs             []*run                     `json:"runs,omitempty"`
	IssueContexts    []issueContextDigest       `json:"issue_contexts,omitempty"`
	SessionFallbacks map[string]sessionFallback `json:"session_fallbacks,omitempty"`
}
type run struct {
	UsageBase          *sessionUsage `json:"usage_base,omitempty"`
	Usage              *sessionUsage `json:"usage,omitempty"`
	ReconcileUsageBase bool          `json:"reconcile_usage_base,omitempty"`
	// PriorSessionID points to this agent's previous run on the same issue or chat.
	// FallbackFrom is set only after confirming the old issue session is terminal.
	PriorSessionID     string        `json:"prior_session_id,omitempty"`
	Continued          bool          `json:"continued,omitempty"`
	FallbackFrom       string        `json:"fallback_from,omitempty"`
	FallbackNoted      bool          `json:"fallback_noted,omitempty"`
	Deadline           time.Time     `json:"deadline"`
	RunLimit           time.Duration `json:"run_limit,omitempty"`
	DeadlineExceeded   bool          `json:"deadline_exceeded,omitempty"`
	DeadlineNoted      bool          `json:"deadline_noted,omitempty"`
	SubmissionDeadline time.Time     `json:"submission_deadline,omitempty"`
	RetryAt            time.Time     `json:"retry_at,omitempty"`
	// AgentID is the selected remote Agents API Agent. MulticaAgentID and
	// AgentName identify this Multica Agent inside the remote session env.
	EnvironmentID  string `json:"environment_id,omitempty"`
	AgentID        string `json:"agent_id,omitempty"`
	MulticaAgentID string `json:"multica_agent_id,omitempty"`
	AgentName      string `json:"agent_name,omitempty"`
	// TaskToken stays in memory for opt-in session environment injection.
	TaskToken string `json:"-"`
	// Page offsets belong to a single snapshot. Only the acknowledged cursor survives upgrades.
	Page               string              `json:"history_page,omitempty"`
	PageOffset         int                 `json:"history_page_offset,omitempty"`
	FoundCursor        bool                `json:"history_found_cursor,omitempty"`
	ThreadID           string              `json:"thread_id,omitempty"`
	TaskID             string              `json:"task_id"`
	SessionID          string              `json:"session_id,omitempty"`
	Prompt             string              `json:"prompt,omitempty"`
	ContinuationPrompt string              `json:"continuation_prompt,omitempty"`
	IssueContext       *issueContextDigest `json:"issue_context,omitempty"`
	// Files are attachments uploaded to Agents API Files. An issue run uploads every
	// issue attachment again, so it never continues a session with them. A
	// chat run carries only its message's files (MountFiles), mounted one by
	// one into a continued session; MountedFiles counts those already mounted.
	// Images go into the task message.
	Files        []map[string]any    `json:"files,omitempty"`
	MountFiles   bool                `json:"mount_files,omitempty"`
	MountedFiles int                 `json:"mounted_files,omitempty"`
	Images       []map[string]string `json:"images,omitempty"`
	Previews     []steerContentBlock `json:"attachment_previews,omitempty"`
	Phase        string              `json:"phase"`
	Cursor       string              `json:"cursor,omitempty"`
	InputEventID string              `json:"input_event_id,omitempty"`
	Seq          int                 `json:"seq"`
	Started      bool                `json:"started"`
	Output       string              `json:"output,omitempty"`
	Failure      string              `json:"failure,omitempty"`
	Outcome      string              `json:"outcome,omitempty"`
	// Only ask events observed after this task's input started are actionable.
	PendingApprovals map[string]bool `json:"pending_approvals,omitempty"`

	// Preserve the provider's acceptance and confirmation across bridge restarts.
	RemoteStop protocol.AgentsAPIStop `json:"remote_stop,omitempty"`

	// Preview tracks streamed text so the final event appends only the unseen suffix.
	Preview     map[string]string `json:"preview,omitempty"`
	QuickCreate *quickCreate      `json:"quick_create,omitempty"`
	Leader      *squadLeader      `json:"leader,omitempty"`
}

func save(path string, j *journal) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".agents-api-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return managedbridge.SyncStateDir(filepath.Dir(path))
}
func readJournal(path, binding string) (*journal, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &journal{Binding: binding}, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeJournal(b, binding)
}
func decodeJournal(b []byte, binding string) (*journal, error) {
	if len(b) == 0 {
		return &journal{Binding: binding}, nil
	}
	var j journal
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, fmt.Errorf("invalid bridge journal: %w", err)
	}
	if j.Binding != binding {
		return nil, fmt.Errorf("state directory belongs to a different bridge configuration")
	}
	seen := map[string]bool{}
	for _, r := range j.Runs {
		if r == nil || r.TaskID == "" {
			return nil, fmt.Errorf("bridge journal has no task ID")
		}
		if seen[r.TaskID] {
			return nil, fmt.Errorf("bridge journal has a duplicate task")
		}
		if r.PageOffset < 0 {
			return nil, fmt.Errorf("bridge journal has an invalid event page offset")
		}
		seen[r.TaskID] = true
		switch r.Phase {
		case "prepared", "creating", "final":
		case "created", "sending", "running":
			if r.SessionID == "" {
				return nil, fmt.Errorf("bridge journal has no session ID")
			}
		default:
			return nil, fmt.Errorf("unknown bridge journal phase")
		}
	}
	return &j, nil
}

func (j *journal) remove(r *run) {
	for i, existing := range j.Runs {
		if existing == r {
			j.Runs = append(j.Runs[:i], j.Runs[i+1:]...)
			return
		}
	}
}

type persistenceError struct{ err error }

func (e *persistenceError) Error() string { return "persist bridge journal: " + e.err.Error() }
func (b *Bridge) persist() error {
	if b.cfg.SaveState != nil {
		raw, err := json.Marshal(b.state)
		if err != nil {
			return &persistenceError{err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := b.cfg.SaveState(ctx, raw); err != nil {
			return &persistenceError{err}
		}
		return nil
	}
	if err := save(b.path, b.state); err != nil {
		return &persistenceError{err}
	}
	return nil
}
