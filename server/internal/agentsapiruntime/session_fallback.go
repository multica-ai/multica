package agentsapiruntime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

var errIssueSessionSettled = errors.New("previous issue session is terminal and its threads have ended")

type sessionFallback struct {
	Old, New  string
	TaskID    string
	Reason    string
	Completed bool
}

func (r *run) replacementScope() string {
	if r.IssueContext == nil || r.IssueContext.IssueID == "" || r.MulticaAgentID == "" {
		return ""
	}
	return r.IssueContext.IssueID + "/" + r.MulticaAgentID
}

func (b *Bridge) followIssueReplacement(ctx context.Context, r *run) (bool, error) {
	fallback, ok := b.state.SessionFallbacks[r.replacementScope()]
	if !ok || fallback.TaskID == r.TaskID {
		return true, nil
	}
	if fallback.New == "" && (r.PriorSessionID == "" || r.PriorSessionID == fallback.Old) {
		if b.run(fallback.TaskID) != nil {
			return false, nil
		}
		r.SessionID = fallback.Old
		return false, b.reject(ctx, r, "Could not confirm the replacement session. Check the previous attempt's remote session before trying again.")
	}
	if r.PriorSessionID == fallback.Old {
		if b.run(fallback.TaskID) != nil {
			return false, nil
		}
		r.PriorSessionID = fallback.New
		r.ContinuationPrompt = ""
		return true, b.persist()
	}
	return true, nil
}

func (b *Bridge) issueSessionSettled(ctx context.Context, session string) bool {
	// Archive alone can return a terminal status before physical cleanup.
	// Only an unarchived terminal Session with terminal Threads qualifies here.
	var page struct {
		Data []struct {
			Status       string
			ActiveTurnID string `json:"active_turn_id"`
		}
		HasMore bool `json:"has_more"`
	}
	err := b.remote.call(ctx, http.MethodGet, "/sessions/"+url.PathEscape(session)+"/threads?limit=100", nil, &page)
	if err != nil || page.HasMore || len(page.Data) == 0 {
		return false
	}
	for _, thread := range page.Data {
		if thread.Status != "terminated" || thread.ActiveTurnID != "" {
			return false
		}
	}
	return true
}

func (b *Bridge) reserveIssueReplacement(ctx context.Context, r *run) (bool, error) {
	old := r.PriorSessionID
	key := r.replacementScope()
	if previous, ok := b.state.SessionFallbacks[key]; ok && previous.New == old && !previous.Completed {
		r.SessionID = old
		return false, b.reject(ctx, r, "The replacement session could not complete a run. Check it before starting another session.")
	}
	if b.state.SessionFallbacks == nil {
		b.state.SessionFallbacks = make(map[string]sessionFallback)
	}
	b.state.SessionFallbacks[key] = sessionFallback{Old: old, TaskID: r.TaskID, Reason: errIssueSessionSettled.Error()}
	r.FallbackFrom, r.PriorSessionID, r.SessionID = old, "", ""
	r.ContinuationPrompt = ""
	r.Prompt = "This is a new session for an existing issue. Verify incomplete work before resuming it.\n\n" + r.Prompt
	if r.TaskToken != "" {
		task := &claimedTask{IssueID: r.IssueContext.IssueID, AuthToken: r.TaskToken}
		var history strings.Builder
		b.appendIssueComments(ctx, task, "recent=3&summary=true", &history)
		b.appendCompletedRun(ctx, r, &history)
		r.Prompt += history.String()
	}
	return true, b.persist()
}

func (b *Bridge) appendCompletedRun(ctx context.Context, r *run, out *strings.Builder) {
	taskAPI := *b.multica
	taskAPI.token = r.TaskToken
	var runs []struct {
		ID, Status string
		SessionID  string `json:"session_id"`
		AgentID    string `json:"agent_id"`
		Result     struct {
			PRURL  string `json:"pr_url"`
			Output string `json:"output"`
		}
	}
	path := "/api/issues/" + url.PathEscape(r.IssueContext.IssueID) + "/task-runs"
	if err := taskAPI.call(ctx, http.MethodGet, path, nil, &runs); err != nil {
		return
	}
	for _, previous := range runs {
		if previous.Status != "completed" || previous.AgentID != r.MulticaAgentID || previous.SessionID != r.FallbackFrom {
			continue
		}
		fmt.Fprintf(out, "\nRecorded completed run: %s\n", previous.ID)
		if previous.Result.PRURL != "" {
			fmt.Fprintf(out, "Review recorded for this run: %s\n", previous.Result.PRURL)
		}
		result := []rune(previous.Result.Output)
		if len(result) > 2000 {
			result = result[:2000]
		}
		if len(result) != 0 {
			fmt.Fprintf(out, "Prior agent report, verify any external changes:\n%s\n", string(result))
		}
		return
	}
}
