package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

const (
	// Ended environments stay listed this long so the sidebar can show what ran.
	issueEnvironmentHistoryWindow   = 7 * 24 * time.Hour
	maxIssueEnvironmentsPerSnapshot = 50
	maxIssueEnvironmentExcerpt      = 600
)

var issueEnvironmentSources = map[string]bool{"config": true, "detected": true}

var issueEnvironmentStates = map[string]bool{"starting": true, "running": true, "exited": true, "stopped": true}

// A server is reached at its URL; an app is a desktop window that only the
// machine running it can bring forward.
const (
	issueEnvironmentKindServer = "server"
	issueEnvironmentKindApp    = "app"
)

// IssueEnvironmentReport is one environment in a daemon's per-task snapshot.
type IssueEnvironmentReport struct {
	Key    string `json:"key"`
	Source string `json:"source"`
	Kind   string `json:"kind"`
	// Repo is the checkout directory a declared environment runs from.
	Repo      string     `json:"repo,omitempty"`
	Name      string     `json:"name"`
	Label     string     `json:"label"`
	URL       string     `json:"url"`
	Port      int        `json:"port"`
	State     string     `json:"state"`
	Detail    string     `json:"detail"`
	StartedAt time.Time  `json:"started_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	// Excerpt is the last lines a crashed environment printed.
	Excerpt string `json:"excerpt,omitempty"`
}

type ReportTaskEnvironmentsRequest struct {
	Environments []IssueEnvironmentReport `json:"environments"`
	// Controllable is set by daemons that claim environment commands.
	Controllable bool `json:"controllable,omitempty"`
}

type ReportTaskEnvironmentsResponse struct {
	Accepted int `json:"accepted"`
	// ChangesOnly tells the daemon that a live environment is shown as
	// unreachable from its runtime's heartbeat, so an unchanged snapshot need
	// not be sent again. Servers before it omit the field, and the daemon
	// keeps re-sending every snapshot as a heartbeat for them.
	ChangesOnly bool `json:"changes_only"`
}

type IssueEnvironmentResponse struct {
	ID        string  `json:"id"`
	IssueID   string  `json:"issue_id"`
	TaskID    string  `json:"task_id"`
	RuntimeID *string `json:"runtime_id"`
	AgentID   *string `json:"agent_id"`
	// LocalKey is how the daemon that reported the environment names it, so
	// Desktop on that machine can ask the daemon to act on it.
	LocalKey     string  `json:"local_key"`
	Source       string  `json:"source"`
	Kind         string  `json:"kind"`
	Repo         string  `json:"repo"`
	Name         string  `json:"name"`
	Label        string  `json:"label"`
	URL          string  `json:"url"`
	Port         *int32  `json:"port"`
	State        string  `json:"state"`
	Detail       string  `json:"detail"`
	Excerpt      string  `json:"excerpt"`
	StartedAt    string  `json:"started_at"`
	ExpiresAt    *string `json:"expires_at"`
	LastSeenAt   string  `json:"last_seen_at"`
	EndedAt      *string `json:"ended_at"`
	Controllable bool    `json:"controllable"`
	// CanControl says whether the caller may stop or restart it.
	CanControl bool `json:"can_control"`
	// PendingAction is a stop or restart the machine has not finished yet.
	PendingAction *IssueEnvironmentActionResponse `json:"pending_action"`
	// LastAction is the most recent finished stop or restart of this row.
	LastAction *IssueEnvironmentActionResponse `json:"last_action"`
	// Origin is the sidebar start or restart that created this row.
	Origin *IssueEnvironmentActionResponse `json:"origin"`
}

type IssueEnvironmentsResponse struct {
	Environments []IssueEnvironmentResponse `json:"environments"`
	// Configs lists, per machine, what the latest run's repositories declare.
	Configs []IssueEnvironmentConfigResponse `json:"configs"`
	// PendingStarts are sidebar starts whose environment has not appeared yet.
	PendingStarts []IssueEnvironmentActionResponse `json:"pending_starts"`
	// FailedStarts are recent sidebar starts that failed or were never
	// answered, and have not been started again since.
	FailedStarts []IssueEnvironmentActionResponse `json:"failed_starts"`
}

// validateIssueEnvironmentReport normalizes one reported environment and
// returns a reason when it cannot be stored.
func validateIssueEnvironmentReport(env *IssueEnvironmentReport, now time.Time) string {
	env.Key = strings.TrimSpace(env.Key)
	env.Name = strings.TrimSpace(env.Name)
	env.Label = strings.TrimSpace(env.Label)
	env.URL = strings.TrimSpace(env.URL)
	env.Repo = strings.TrimSpace(env.Repo)
	if env.Source != "config" {
		env.Repo = ""
	}
	// A daemon older than kinds sends none, and one newer than this server may
	// send a kind it does not know; both are shown as a server.
	if env.Kind != issueEnvironmentKindApp {
		env.Kind = issueEnvironmentKindServer
	}
	switch {
	case env.Key == "" || len(env.Key) > 128:
		return "key must be 1-128 characters"
	case !issueEnvironmentSources[env.Source]:
		return "unknown source"
	case !issueEnvironmentStates[env.State]:
		return "unknown state"
	case env.Name == "" || utf8.RuneCountInString(env.Name) > 64:
		return "name must be 1-64 characters"
	case utf8.RuneCountInString(env.Label) > 120:
		return "label must be at most 120 characters"
	case len(env.Repo) > maxDeclaredEnvironmentRepoLen:
		return "repo too long"
	case env.Port < 0 || env.Port > 65535:
		return "port out of range"
	}
	if env.URL != "" {
		u, err := url.Parse(env.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(env.URL) > 2048 {
			return "url must be an http(s) URL"
		}
	}
	if utf8.RuneCountInString(env.Detail) > 500 {
		env.Detail = string([]rune(env.Detail)[:500])
	}
	env.Excerpt = redact.Text(strings.TrimSpace(util.SanitizeTextForPostgres(env.Excerpt)))
	if utf8.RuneCountInString(env.Excerpt) > maxIssueEnvironmentExcerpt {
		env.Excerpt = string([]rune(env.Excerpt)[:maxIssueEnvironmentExcerpt])
	}
	if env.State != "exited" {
		env.Excerpt = ""
	}
	if env.StartedAt.IsZero() {
		env.StartedAt = now
	}
	return ""
}

// ReportTaskEnvironments replaces the daemon's view of one task's environments.
// The snapshot is complete: an environment the task reported before and omits
// now has ended.
func (h *Handler) ReportTaskEnvironments(w http.ResponseWriter, r *http.Request) {
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var req ReportTaskEnvironmentsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Environments) > maxIssueEnvironmentsPerSnapshot {
		writeError(w, http.StatusBadRequest, "too many environments")
		return
	}
	now := time.Now()
	seen := make(map[string]bool, len(req.Environments))
	for i := range req.Environments {
		if reason := validateIssueEnvironmentReport(&req.Environments[i], now); reason != "" {
			writeError(w, http.StatusBadRequest, "environment "+req.Environments[i].Key+": "+reason)
			return
		}
		if seen[req.Environments[i].Key] {
			writeError(w, http.StatusBadRequest, "duplicate environment key "+req.Environments[i].Key)
			return
		}
		seen[req.Environments[i].Key] = true
	}
	// Environments are an issue-sidebar surface; other task kinds have nowhere
	// to show them.
	if !task.IssueID.Valid {
		writeJSON(w, http.StatusOK, ReportTaskEnvironmentsResponse{ChangesOnly: true})
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	before, err := h.Queries.ListOpenIssueEnvironmentsByTask(r.Context(), task.ID)
	if err != nil {
		slog.Warn("list task environments failed", "task_id", uuidToString(task.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to report environments")
		return
	}
	open := make(map[string]db.IssueEnvironment, len(before))
	for _, row := range before {
		open[row.LocalKey] = row
	}
	accepted := ReportTaskEnvironmentsResponse{Accepted: len(req.Environments), ChangesOnly: true}
	// Daemons that predate changes_only re-send an unchanged snapshot every
	// minute as a heartbeat. Liveness comes from the runtime, so storing it
	// again would change nothing anyone reads.
	if issueEnvironmentSnapshotStored(open, req.Environments, req.Controllable) {
		writeJSON(w, http.StatusOK, accepted)
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to report environments")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	changed := false
	keep := make([]string, 0, len(req.Environments))
	for _, env := range req.Environments {
		keep = append(keep, env.Key)
		params := db.UpsertIssueEnvironmentParams{
			WorkspaceID:  wsUUID,
			IssueID:      task.IssueID,
			TaskID:       task.ID,
			RuntimeID:    task.RuntimeID,
			AgentID:      task.AgentID,
			LocalKey:     env.Key,
			Source:       env.Source,
			Kind:         env.Kind,
			Repo:         env.Repo,
			Name:         env.Name,
			Label:        env.Label,
			Url:          env.URL,
			State:        env.State,
			Detail:       env.Detail,
			Excerpt:      env.Excerpt,
			Controllable: req.Controllable,
			StartedAt:    pgtype.Timestamptz{Time: env.StartedAt, Valid: true},
		}
		if env.Port > 0 {
			params.Port = pgtype.Int4{Int32: int32(env.Port), Valid: true}
		}
		if env.ExpiresAt != nil {
			params.ExpiresAt = pgtype.Timestamptz{Time: *env.ExpiresAt, Valid: true}
		}
		if _, err := qtx.UpsertIssueEnvironment(r.Context(), params); err != nil {
			slog.Warn("upsert task environment failed", "task_id", uuidToString(task.ID), "key", env.Key, "error", err)
			writeError(w, http.StatusInternalServerError, "failed to report environments")
			return
		}
		prev, wasOpen := open[env.Key]
		if !wasOpen || prev.State != env.State || prev.Kind != env.Kind || prev.Repo != env.Repo || prev.Url != env.URL || prev.Label != env.Label || prev.Detail != env.Detail ||
			prev.Excerpt != env.Excerpt || prev.Controllable != req.Controllable {
			changed = true
		}
	}
	for key := range open {
		if !seen[key] {
			changed = true
		}
	}
	if err := qtx.EndIssueEnvironmentsMissingFromSnapshot(r.Context(), db.EndIssueEnvironmentsMissingFromSnapshotParams{
		TaskID:   task.ID,
		KeepKeys: keep,
	}); err != nil {
		slog.Warn("end task environments failed", "task_id", uuidToString(task.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to report environments")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to report environments")
		return
	}
	// A heartbeat that only refreshes last_seen_at changes nothing a reader
	// sees, so it stays off the realtime channel.
	if changed {
		h.publish(protocol.EventEnvironmentChanged, workspaceID, "system", "", map[string]string{
			"issue_id": uuidToString(task.IssueID),
		})
	}
	writeJSON(w, http.StatusOK, accepted)
}

// issueEnvironmentSnapshotStored reports whether storing the snapshot would
// leave the task's rows as they are: the same environments are open, and each
// already holds what the report says.
func issueEnvironmentSnapshotStored(open map[string]db.IssueEnvironment, envs []IssueEnvironmentReport, controllable bool) bool {
	// Report keys are unique, so equal counts plus every key found means the
	// same set: nothing to insert, and nothing left to end.
	if len(open) != len(envs) {
		return false
	}
	for _, env := range envs {
		row, ok := open[env.Key]
		if !ok || row.Source != env.Source || row.Kind != env.Kind || row.Repo != env.Repo || row.Name != env.Name ||
			row.Label != env.Label || row.Url != env.URL || row.State != env.State || row.Detail != env.Detail ||
			row.Excerpt != env.Excerpt || row.Controllable != controllable {
			return false
		}
		if row.Port.Valid != (env.Port > 0) || (env.Port > 0 && row.Port.Int32 != int32(env.Port)) {
			return false
		}
		if !row.StartedAt.Valid || !sameStoredInstant(row.StartedAt.Time, env.StartedAt) {
			return false
		}
		if row.ExpiresAt.Valid != (env.ExpiresAt != nil) || (env.ExpiresAt != nil && !sameStoredInstant(row.ExpiresAt.Time, *env.ExpiresAt)) {
			return false
		}
	}
	return true
}

// sameStoredInstant compares a stored timestamp with a reported one. Postgres
// keeps microseconds, so a reported time with nanoseconds reads back within
// one microsecond of itself.
func sameStoredInstant(stored, reported time.Time) bool {
	d := stored.Sub(reported)
	return d > -time.Microsecond && d < time.Microsecond
}

// ListIssueEnvironments returns the issue's live environments and those that
// ended recently.
func (h *Handler) ListIssueEnvironments(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	now := time.Now()
	rows, err := h.Queries.ListIssueEnvironments(r.Context(), db.ListIssueEnvironmentsParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
		EndedAfter:  pgtype.Timestamptz{Time: now.Add(-issueEnvironmentHistoryWindow), Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list environments")
		return
	}
	controls, err := h.Queries.ListIssueEnvironmentControls(r.Context(), db.ListIssueEnvironmentControlsParams{
		IssueID:      issue.ID,
		WorkspaceID:  issue.WorkspaceID,
		CreatedAfter: pgtype.Timestamptz{Time: now.Add(-issueEnvironmentHistoryWindow), Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list environments")
		return
	}
	configs, err := h.Queries.ListLatestIssueEnvironmentConfigs(r.Context(), db.ListLatestIssueEnvironmentConfigsParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list environments")
		return
	}
	// A live environment is reachable while the machine that reported it is
	// online, which its runtime heartbeat already tracks.
	var runtimes map[string]db.AgentRuntime
	if ids := liveIssueEnvironmentRuntimeIDs(rows); len(ids) > 0 {
		runtimes, err = h.getAgentRuntimes(r.Context(), obsmetrics.RuntimeLookupSourceIssue, ids)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list environments")
			return
		}
	}
	canControl := h.environmentControlChecker(r, issue, runtimes)

	// controls is newest first, so the first match per key wins.
	pending := make(map[string]*IssueEnvironmentActionResponse)
	last := make(map[string]*IssueEnvironmentActionResponse)
	origin := make(map[string]*IssueEnvironmentActionResponse)
	pendingStarts := []IssueEnvironmentActionResponse{}
	failedStarts := []IssueEnvironmentActionResponse{}
	// Only the newest start of each declared environment says how it went.
	seenStart := make(map[string]bool)
	for _, c := range controls {
		action := issueEnvironmentActionToResponse(c, now)
		envID := uuidToString(c.EnvironmentID)
		if c.ResultKey != "" && action.Status == "succeeded" {
			if _, ok := origin[c.ResultKey]; !ok {
				origin[c.ResultKey] = &action
			}
		}
		switch {
		case c.Action == "start":
			startKey := uuidToString(c.RuntimeID) + "\x00" + c.Repo + "\x00" + c.Name
			if seenStart[startKey] {
				break
			}
			seenStart[startKey] = true
			switch action.Status {
			case "pending":
				pendingStarts = append(pendingStarts, action)
			case "failed", "expired":
				if now.Sub(startEndedAt(c)) < environmentStartFailureWindow {
					failedStarts = append(failedStarts, action)
				}
			}
		case !c.EnvironmentID.Valid:
		case action.Status == "pending":
			if _, ok := pending[envID]; !ok {
				pending[envID] = &action
			}
		default:
			if _, ok := last[envID]; !ok {
				last[envID] = &action
			}
		}
	}

	out := make([]IssueEnvironmentResponse, 0, len(rows))
	for _, row := range rows {
		resp := issueEnvironmentToResponse(row, runtimes)
		resp.CanControl = row.Controllable && canControl(row.RuntimeID)
		resp.PendingAction = pending[resp.ID]
		resp.LastAction = last[resp.ID]
		resp.Origin = origin[row.LocalKey]
		out = append(out, resp)
	}
	configOut := make([]IssueEnvironmentConfigResponse, 0, len(configs))
	for _, cfg := range configs {
		var envs []DeclaredEnvironment
		if err := json.Unmarshal(cfg.Environments, &envs); err != nil {
			continue
		}
		configOut = append(configOut, IssueEnvironmentConfigResponse{
			RuntimeID:    uuidToString(cfg.RuntimeID),
			TaskID:       uuidToString(cfg.TaskID),
			ReportedAt:   timestampToString(cfg.ReportedAt),
			CanControl:   canControl(cfg.RuntimeID),
			Environments: envs,
		})
	}
	writeJSON(w, http.StatusOK, IssueEnvironmentsResponse{
		Environments: out, Configs: configOut, PendingStarts: pendingStarts, FailedStarts: failedStarts,
	})
}

// startEndedAt is when a start stopped being pending: its answer, or for one
// never answered, the end of its pending window.
func startEndedAt(c db.ListIssueEnvironmentControlsRow) time.Time {
	if c.CompletedAt.Valid {
		return c.CompletedAt.Time
	}
	if c.ClaimedAt.Valid {
		return c.ClaimedAt.Time.Add(environmentCommandClaimedWindow)
	}
	return c.CreatedAt.Time.Add(environmentCommandPendingWindow)
}

// liveIssueEnvironmentRuntimeIDs lists the machines that reported the rows
// still open, once each.
func liveIssueEnvironmentRuntimeIDs(rows []db.IssueEnvironment) []pgtype.UUID {
	seen := make(map[string]bool)
	var ids []pgtype.UUID
	for _, row := range rows {
		key := uuidToString(row.RuntimeID)
		if row.EndedAt.Valid || !row.RuntimeID.Valid || seen[key] {
			continue
		}
		seen[key] = true
		ids = append(ids, row.RuntimeID)
	}
	return ids
}

// issueEnvironmentToResponse shows a live environment as unreachable while
// the runtime that reported it is offline or gone. runtimes holds the
// runtimes of the open rows, keyed by id.
func issueEnvironmentToResponse(row db.IssueEnvironment, runtimes map[string]db.AgentRuntime) IssueEnvironmentResponse {
	state := row.State
	lastSeen := row.LastSeenAt
	if !row.EndedAt.Valid {
		rt, ok := runtimes[uuidToString(row.RuntimeID)]
		if !ok || rt.Status != "online" {
			state = "unreachable"
		}
		// A daemon only reports an environment when it changes, so its
		// runtime's heartbeat is the later sign of life.
		if ok && rt.LastSeenAt.Valid && rt.LastSeenAt.Time.After(lastSeen.Time) {
			lastSeen = rt.LastSeenAt
		}
	}
	resp := IssueEnvironmentResponse{
		ID:           uuidToString(row.ID),
		IssueID:      uuidToString(row.IssueID),
		TaskID:       uuidToString(row.TaskID),
		RuntimeID:    uuidToPtr(row.RuntimeID),
		AgentID:      uuidToPtr(row.AgentID),
		LocalKey:     row.LocalKey,
		Source:       row.Source,
		Kind:         row.Kind,
		Repo:         row.Repo,
		Name:         row.Name,
		Label:        row.Label,
		URL:          row.Url,
		State:        state,
		Detail:       row.Detail,
		Excerpt:      row.Excerpt,
		StartedAt:    timestampToString(row.StartedAt),
		ExpiresAt:    timestampToPtr(row.ExpiresAt),
		LastSeenAt:   timestampToString(lastSeen),
		EndedAt:      timestampToPtr(row.EndedAt),
		Controllable: row.Controllable,
	}
	if row.Port.Valid {
		port := row.Port.Int32
		resp.Port = &port
	}
	return resp
}
