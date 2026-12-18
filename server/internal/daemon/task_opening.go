package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const openingLimit = 16 << 10

// Only replace the two opening reads for a new assignment. Resumes and
// comment turns have separate delta, thread expansion and receipt rules.
func canPreloadAssignment(t Task) bool {
	return t.IssueID != "" && t.WorkspaceID != "" && t.AgentID != "" && t.ID != "" &&
		t.PriorSessionID == "" && !t.PriorSessionResumeUnavailable && t.PriorWorkDir == "" &&
		t.WakeupID == "" && t.TriggerCommentID == "" && t.ChatSessionID == "" &&
		t.AutopilotRunID == "" && t.DocID == "" && t.QuickCreatePrompt == "" &&
		!t.IssueStateDeltaKnown && !t.NewCommentsDeltaKnown &&
		len(t.CoalescedCommentIDs) == 0 && t.NewCommentCount == 0
}

// Use the agent's task identity, never the daemon's owner token. No redirects,
// retries, pagination or partial results: uncertainty restores the CLI workflow.
func (c *Client) assignmentOpening(ctx context.Context, t Task) string {
	token, err := taskScopedAuthToken(t)
	if err != nil || !canPreloadAssignment(t) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	client := http.Client{Transport: c.client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	read := func(suffix string) []byte {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/issues/"+url.PathEscape(t.IssueID)+suffix, nil)
		if err != nil {
			return nil
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Workspace-ID", t.WorkspaceID)
		req.Header.Set("X-Task-ID", t.ID)
		req.Header.Set("X-Agent-ID", t.AgentID)
		req.Header.Set("X-Client-Capabilities", "stable_attachment_urls")
		resp, err := client.Do(req)
		if err != nil {
			return nil
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK ||
			resp.Header.Get("X-Multica-Next-Before") != "" ||
			resp.Header.Get("X-Multica-Next-Before-Id") != "" ||
			resp.Header.Get("X-Comments-Truncated") != "" {
			return nil
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, openingLimit+1))
		if err != nil || len(data) > openingLimit {
			return nil
		}
		return data
	}
	roots := make(chan []byte, 1)
	go func() { roots <- read("/comments?roots_only=true&summary=true") }()
	data := read("?include=pinned_comments")
	var issue struct {
		ID        string            `json:"id"`
		Workspace string            `json:"workspace_id"`
		Title     string            `json:"title"`
		Status    string            `json:"status"`
		Pins      []json.RawMessage `json:"pinned_comments"`
	}
	if json.Unmarshal(data, &issue) != nil || issue.ID != t.IssueID || issue.Workspace != t.WorkspaceID ||
		issue.Title == "" || issue.Status == "" || issue.Pins == nil || len(issue.Pins) != 0 {
		cancel()
		<-roots
		return ""
	}
	var threads []json.RawMessage
	if json.Unmarshal(<-roots, &threads) != nil || threads == nil || len(threads) != 0 {
		return ""
	}
	var compact bytes.Buffer
	if json.Compact(&compact, data) != nil {
		return ""
	}
	return compact.String()
}

// The CLI only accepts files inside the workdir. Use an exclusive random
// name and only advertise the draft after both the write and close succeed.
func stageQuickCreateRequest(dir string, t Task) string {
	if dir == "" || strings.TrimSpace(t.QuickCreatePrompt) == "" || t.ParentIssueID != "" || len(t.QuickCreateSourceContext) > 0 ||
		strings.Contains(t.QuickCreatePrompt, "mention://") {
		return ""
	}
	f, err := os.CreateTemp(dir, ".multica-request-*.md")
	if err != nil {
		return ""
	}
	_, writeErr := io.WriteString(f, t.QuickCreatePrompt)
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		os.Remove(f.Name())
		return ""
	}
	return filepath.Base(f.Name())
}
