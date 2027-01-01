package substratebridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// daemonClient is the bridge's client for the Multica daemon API — the
// same HTTP boundary local daemons use (internal/daemon/client.go paths).
// It is intentionally minimal: the bridge claims, starts, streams messages,
// and completes or fails one task at a time.
type daemonClient struct {
	baseURL string
	token   string
	http    *http.Client
}

func newDaemonClient(serverURL, token string) *daemonClient {
	// W10: a client-level timeout bounds initialize/session/request-style
	// HTTP calls so a stalled daemon cannot wedge a run slot; contexts
	// still propagate cancellation (NewRequestWithContext).
	return &daemonClient{
		baseURL: strings.TrimRight(serverURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

type claimedTask struct {
	ID              string          `json:"id"`
	IssueID         string          `json:"issue_id"`
	IssueIdentifier string          `json:"issue_identifier,omitempty"`
	IssueTitle      string          `json:"issue_title,omitempty"`
	WorkspaceID     string          `json:"workspace_id"`
	Attempt         int32           `json:"attempt"`
	PriorSessionID  string          `json:"prior_session_id,omitempty"`
	Agent           *agentPayload   `json:"agent,omitempty"`
	Repos           []repoPayload   `json:"repos,omitempty"`
	TriggerContent  string          `json:"trigger_comment_content,omitempty"`
	ThreadName      string          `json:"thread_name,omitempty"`
	RemoteMCP       json.RawMessage `json:"remote_mcp_connections,omitempty"`
}

type agentPayload struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Instructions  string            `json:"instructions"`
	CustomEnv     map[string]string `json:"custom_env,omitempty"`
	CustomArgs    []string          `json:"custom_args,omitempty"`
	Model         string            `json:"model,omitempty"`
	ThinkingLevel string            `json:"thinking_level,omitempty"`
	ServiceTier   string            `json:"service_tier,omitempty"`
	SkillRefs     []skillRefPayload `json:"skill_refs,omitempty"`
}

type skillRefPayload struct {
	Name string `json:"name"`
}

type repoPayload struct {
	URL string `json:"url"`
	Ref string `json:"ref,omitempty"`
}

type claimResponse struct {
	Tasks []claimedTask `json:"tasks"`
}

// claim fetches the next runnable task for the runtime. An empty response
// means nothing to do.
func (c *daemonClient) claim(ctx context.Context, runtimeID string) (*claimedTask, error) {
	var resp claimResponse
	if err := c.post(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/tasks/claim", runtimeID), map[string]any{}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Tasks) == 0 {
		return nil, nil
	}
	t := resp.Tasks[0]
	return &t, nil
}

// start marks the task started (the substrate run occupies the run slot).
func (c *daemonClient) start(ctx context.Context, taskID string) error {
	return c.post(ctx, fmt.Sprintf("/api/daemon/tasks/%s/start", taskID), map[string]any{"status": "in_progress"}, nil)
}

// reportMessages streams run messages (agent text, tool calls, results) to
// the daemon. Mirrors ReportTaskMessages semantics.
func (c *daemonClient) reportMessages(ctx context.Context, taskID string, msgs []map[string]any) error {
	return c.post(ctx, fmt.Sprintf("/api/daemon/tasks/%s/messages", taskID), map[string]any{"messages": msgs}, nil)
}

// complete reports a successful run with its output.
func (c *daemonClient) complete(ctx context.Context, taskID, output string) error {
	return c.post(ctx, fmt.Sprintf("/api/daemon/tasks/%s/complete", taskID), map[string]any{"output": output}, nil)
}

// fail reports a failed run with the canonical failure reason; the server
// classifies it (pkg/taskfailure) and applies retry semantics.
func (c *daemonClient) fail(ctx context.Context, taskID, reason, message string) error {
	return c.post(ctx, fmt.Sprintf("/api/daemon/tasks/%s/fail", taskID), map[string]any{
		"failure_reason":  reason,
		"failure_message": message,
	}, nil)
}

// status fetches the task status (used for cancellation polling).
func (c *daemonClient) status(ctx context.Context, taskID string) (string, error) {
	var resp struct {
		Status string `json:"status"`
	}
	if err := c.get(ctx, fmt.Sprintf("/api/daemon/tasks/%s/status", taskID), &resp); err != nil {
		return "", err
	}
	return resp.Status, nil
}

// cancelAck acknowledges cancellation so the daemon stops the retry loop.
func (c *daemonClient) cancelAck(ctx context.Context, taskID string) error {
	return c.post(ctx, fmt.Sprintf("/api/daemon/tasks/%s/cancel-ack", taskID), map[string]any{}, nil)
}

func (c *daemonClient) post(ctx context.Context, path string, body any, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("daemon %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (c *daemonClient) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return fmt.Errorf("daemon %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// daemonRetryable reports whether a daemon-API error is a transient
// network/5xx class (worth surfacing as runtime_offline) versus a
// request-level error (permanent). Typed net errors are checked first
// (W7); string matching is a fallback for the wrapped error bodies the
// daemon client produces ("status 503", "connection refused", ...).
func daemonRetryable(err error) bool {
	if err == nil {
		return false
	}
	if transportRetryable(err) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "status 5") ||
		strings.Contains(msg, "context deadline") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "timeout")
}
