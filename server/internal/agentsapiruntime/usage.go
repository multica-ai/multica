package agentsapiruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Session GET and session.usage expose the same cumulative snapshot. Platform
// credits have no model breakdown. Custom and personal usage has no price.
type sessionUsage struct {
	Credits  *string      `json:"model_credits,omitempty"`
	Complete *bool        `json:"billing_complete,omitempty"`
	Custom   *customUsage `json:"custom_model_usage,omitempty"`
}

type customUsage struct {
	Complete bool          `json:"complete"`
	Models   []modelTokens `json:"models"`
}

type modelTokens struct {
	Model  string `json:"model"`
	Input  *int64 `json:"input_tokens"`
	Output *int64 `json:"output_tokens"`
}

// Usage is optional telemetry. A malformed reading must not stall delivery
// of the user's answer or make the rest of the event page unreadable.
func (u *sessionUsage) UnmarshalJSON(data []byte) error {
	type wire sessionUsage
	var v wire
	if err := json.Unmarshal(data, &v); err != nil {
		*u = sessionUsage{}
		return nil
	}
	*u = sessionUsage(v)
	return nil
}

type usageRow struct {
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
	Credits  *int64 `json:"credits_micros,omitempty"`
	Input    int64  `json:"input_tokens,omitempty"`
	Output   int64  `json:"output_tokens,omitempty"`
}

// Parse the decimal receipt directly. Floating point rounding can lose a
// microcredit, and null, partial and malformed receipts are not free usage.
func (u *sessionUsage) micros() (int64, bool) {
	if u == nil || u.Complete == nil || !*u.Complete || u.Credits == nil {
		return 0, false
	}
	whole, fraction, dot := strings.Cut(*u.Credits, ".")
	if whole == "" || (dot && fraction == "") || len(fraction) > 6 {
		return 0, false
	}
	n, err := strconv.ParseUint(whole+fraction+"000000"[len(fraction):], 10, 63)
	if err != nil {
		return 0, false
	}
	return int64(n), true
}

func (u *sessionUsage) tokens() (map[string]modelTokens, bool) {
	if u == nil || u.Custom == nil || !u.Custom.Complete || u.Custom.Models == nil {
		return nil, false
	}
	models := make(map[string]modelTokens, len(u.Custom.Models))
	for _, m := range u.Custom.Models {
		if strings.TrimSpace(m.Model) == "" || m.Input == nil || m.Output == nil || *m.Input < 0 || *m.Output < 0 {
			return nil, false
		}
		if _, exists := models[m.Model]; exists {
			return nil, false
		}
		models[m.Model] = m
	}
	return models, true
}

// A missing bucket on a known single-source snapshot starts at zero. A
// missing snapshot, or an unsettled baseline, cannot be charged to this run.
func (u *sessionUsage) taskRows(base *sessionUsage, continued bool) []usageRow {
	if u == nil || (continued && base == nil) {
		return nil
	}
	var rows []usageRow
	prev, creditOK := base.micros()
	old, tokenOK := base.tokens()
	if amount, ok := u.micros(); ok && amount >= prev && (base == nil || creditOK || (tokenOK && base.Complete == nil && base.Credits == nil)) {
		delta := amount - prev
		rows = append(rows, usageRow{Provider: Provider, Credits: &delta})
	}
	if _, ok := u.tokens(); !ok || (base != nil && !tokenOK && !(creditOK && base.Custom == nil)) {
		return rows
	}
	for _, m := range u.Custom.Models {
		input, output := *m.Input, *m.Output
		if before, found := old[m.Model]; found {
			input -= *before.Input
			output -= *before.Output
			if input < 0 || output < 0 || input == 0 && output == 0 {
				continue
			}
		}
		rows = append(rows, usageRow{Provider: Provider, Model: m.Model, Input: input, Output: output})
	}
	return rows
}

func (r *run) advanceUsageBase(u *sessionUsage) {
	if u == nil || (u.Complete == nil && u.Custom == nil) {
		return
	}
	if old, ok := r.UsageBase.micros(); ok {
		if current, valid := u.micros(); !valid || current < old {
			return
		}
	}
	if old, ok := r.UsageBase.tokens(); ok {
		models, valid := u.tokens()
		if !valid {
			return
		}
		for name, before := range old {
			now, found := models[name]
			if !found || *now.Input < *before.Input || *now.Output < *before.Output {
				return
			}
		}
	}
	r.UsageBase = u
}

func (r *run) recordUsage(u *sessionUsage) {
	if r.InputEventID != "" && !r.Started {
		r.advanceUsageBase(u)
		return
	}
	// The last event before idle is the turn snapshot. Intermediate receipts
	// can describe only a prefix, even if complete at the time they were sent.
	r.Usage = u
}

func (b *Bridge) postUsage(ctx context.Context, r *run, u *sessionUsage) error {
	rows := u.taskRows(r.UsageBase, r.Continued)
	if len(rows) == 0 {
		return nil
	}
	return b.taskCall(ctx, r, "/usage", map[string]any{"usage": rows, "snapshot": true}, nil)
}

// Late receipts follow session.status_idle. Persist only the accounting
// boundary, never the prompt or task credential. Rechecking does not hold a
// run slot or replay any part of a completed task.
type pendingUsage struct {
	TaskID    string        `json:"task_id"`
	SessionID string        `json:"session_id"`
	IdleID    string        `json:"idle_id"`
	LastID    string        `json:"last_usage_id,omitempty"`
	Base      *sessionUsage `json:"base,omitempty"`
	Continued bool          `json:"continued,omitempty"`
	RetryAt   time.Time     `json:"retry_at"`
	Expires   time.Time     `json:"expires"`
}

func (u *sessionUsage) pending() bool {
	return u != nil && ((u.Complete != nil && !*u.Complete) || (u.Custom != nil && !u.Custom.Complete))
}

func (b *Bridge) finishUsage(ctx context.Context, r *run, idle string) error {
	if err := b.postUsage(ctx, r, r.Usage); err != nil {
		return err
	}
	// Idle can still be committed when usage projection fails. A subsequent
	// receipt may be the only usage event for this turn.
	if idle != "" && (r.Usage.pending() || (r.Started && r.Usage == nil)) {
		now := time.Now()
		b.state.PendingUsage = append(b.state.PendingUsage, pendingUsage{
			TaskID: r.TaskID, SessionID: r.SessionID, IdleID: idle,
			Base: r.UsageBase, Continued: r.Continued,
			RetryAt: now.Add(3 * time.Second), Expires: now.Add(time.Hour),
		})
	}
	return nil
}

func (b *Bridge) reconcileUsage(ctx context.Context) error {
	// At most one bounded lookup per cycle, behind normal work and heartbeats.
	now := time.Now()
	for i, p := range b.state.PendingUsage {
		if now.Before(p.RetryAt) {
			continue
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		done := !now.Before(p.Expires)
		if !done {
			var err error
			done, err = b.readReceipt(ctx, &p)
			if err != nil && b.log != nil {
				b.log.WarnContext(ctx, "usage reconciliation failed", "task_id", p.TaskID, "error", err)
			}
		}
		b.state.PendingUsage = append(b.state.PendingUsage[:i], b.state.PendingUsage[i+1:]...)
		if !done {
			p.RetryAt = now.Add(30 * time.Second)
			b.state.PendingUsage = append(b.state.PendingUsage, p)
		}
		return b.persist()
	}
	return nil
}

func (b *Bridge) readReceipt(ctx context.Context, p *pendingUsage) (bool, error) {
	// Read backwards, keeping only the newest receipt between this idle
	// and the next input. A new turn may have started before we polled.
	q := url.Values{"types[]": {"session.usage", "session.status_idle", "session.input_status"}, "sort_order": {"desc"}, "limit": {"100"}}
	var latest *event
	var superseded bool
	for range 4 {
		var page eventPage
		if err := b.remote.call(ctx, http.MethodGet, sessionEventsPath(p.SessionID)+"?"+q.Encode(), nil, &page); err != nil {
			return definitelyRejected(err), err
		}
		for _, e := range page.Data {
			if e.ID == p.IdleID && e.Type == "session.status_idle" {
				if latest == nil || latest.Usage == nil || latest.ID == p.LastID {
					return superseded, nil
				}
				if err := b.postUsage(ctx, &run{TaskID: p.TaskID, UsageBase: p.Base, Continued: p.Continued}, latest.Usage); err != nil {
					return false, err
				}
				p.LastID = latest.ID
				return superseded || !latest.Usage.pending(), nil
			}
			if e.Type != "session.usage" {
				latest, superseded = nil, true
			} else if latest == nil {
				latest = &e
			}
		}
		if !page.HasMore || page.NextPage == "" {
			break
		}
		q.Set("page", page.NextPage)
	}
	return false, nil
}
