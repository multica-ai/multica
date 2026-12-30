package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentconfig"
	"github.com/multica-ai/multica/server/internal/entitlement"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type AgentRuntimeResponse struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	DaemonID    *string `json:"daemon_id"`
	Name        string  `json:"name"`
	// CustomName is the user-set display override (MUL-4217); null when the
	// runtime still uses its daemon-proposed Name. Clients show
	// CustomName ?? Name and seed the rename field from this raw value.
	CustomName   *string `json:"custom_name"`
	RuntimeMode  string  `json:"runtime_mode"`
	Provider     string  `json:"provider"`
	LaunchHeader string  `json:"launch_header"`
	Status       string  `json:"status"`
	DeviceInfo   string  `json:"device_info"`
	Metadata     any     `json:"metadata"`
	OwnerID      *string `json:"owner_id"`
	// Visibility is "private" (owner plus explicit SharedWith grants) or
	// "public" (any workspace member can). See migration 083 and
	// canUseRuntimeForAgent.
	Visibility string   `json:"visibility"`
	SharedWith []string `json:"shared_with"`
	// ProfileID is set when this runtime is an instance of a custom
	// runtime_profile (MUL-3284); null for built-in runtimes.
	ProfileID *string `json:"profile_id"`
	// MaxConcurrentTasks caps tasks running at once across every agent bound
	// to this runtime (GitHub #9626); null means no runtime-wide cap.
	MaxConcurrentTasks *int32  `json:"max_concurrent_tasks"`
	LastSeenAt         *string `json:"last_seen_at"`
	CreatedAt          string  `json:"created_at"`
	UpdatedAt          string  `json:"updated_at"`
}

func runtimeToResponse(rt db.AgentRuntime) AgentRuntimeResponse {
	var metadata any
	if rt.Metadata != nil {
		json.Unmarshal(rt.Metadata, &metadata)
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	normalizeRuntimeCLIToolsMetadata(metadata, time.Now())

	return AgentRuntimeResponse{
		ID:                 uuidToString(rt.ID),
		WorkspaceID:        uuidToString(rt.WorkspaceID),
		DaemonID:           textToPtr(rt.DaemonID),
		Name:               rt.Name,
		CustomName:         textToPtr(rt.CustomName),
		RuntimeMode:        rt.RuntimeMode,
		Provider:           rt.Provider,
		LaunchHeader:       agent.LaunchHeader(rt.Provider),
		Status:             rt.Status,
		DeviceInfo:         rt.DeviceInfo,
		Metadata:           metadata,
		OwnerID:            uuidToPtr(rt.OwnerID),
		Visibility:         rt.Visibility,
		SharedWith:         runtimeSharedWithStrings(rt.SharedWith),
		ProfileID:          uuidToPtr(rt.ProfileID),
		MaxConcurrentTasks: int4ToPtr(rt.MaxConcurrentTasks),
		LastSeenAt:         timestampToPtr(rt.LastSeenAt),
		CreatedAt:          timestampToString(rt.CreatedAt),
		UpdatedAt:          timestampToString(rt.UpdatedAt),
	}
}

// Runtime Usage

type RuntimeUsageResponse struct {
	RuntimeID        string `json:"runtime_id"`
	Date             string `json:"date"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	// Cost split: `CostUSDTicks` is what the provider itself charged for the
	// rows behind this aggregate (1e-10 USD), and the `Uncosted*` token
	// counts are the tokens from rows the provider did NOT price. The client
	// reports authoritative + estimate(uncosted), so a window mixing both
	// kinds of row stays whole. See migration 213.
	CostUSDTicks int64 `json:"cost_usd_ticks"`
	// CreditsMicros is the provider's own credit charge (millionths) summed
	// over the bucket. Absent means no run in the bucket reported credits;
	// a reported zero survives as 0. Never derived from tokens.
	CreditsMicros            *int64 `json:"credits_micros,omitempty"`
	UncostedInputTokens      int64  `json:"uncosted_input_tokens"`
	UncostedOutputTokens     int64  `json:"uncosted_output_tokens"`
	UncostedCacheReadTokens  int64  `json:"uncosted_cache_read_tokens"`
	UncostedCacheWriteTokens int64  `json:"uncosted_cache_write_tokens"`
}

// GetRuntimeUsage returns daily token usage for a runtime, aggregated from
// per-task usage records captured by the daemon. This is scoped to
// Daemon-executed tasks only (i.e. excludes users' local CLI usage of the
// same tool).
func (h *Handler) GetRuntimeUsage(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, _, ok := h.requireRuntimeReadAccess(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeID)
	if !ok {
		return
	}

	// All runtime reports render in the viewer's tz.
	viewTZ := h.resolveViewingTZ(r)
	since := parseSinceParamInTZ(r, 90, viewTZ)

	resp, err := h.listRuntimeUsage(r.Context(), rt, viewTZ, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list usage")
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

// Credits can arrive before the hourly token rollup. Include those buckets immediately.
func (h *Handler) listRuntimeUsage(ctx context.Context, runtime db.AgentRuntime, tz string, since pgtype.Timestamptz) ([]RuntimeUsageResponse, error) {
	runtimeID := runtime.ID
	resolvedRuntimeID := uuidToString(runtimeID)
	rows, err := h.Queries.ListRuntimeUsage(ctx, db.ListRuntimeUsageParams{
		RuntimeID: runtimeID,
		Since:     since,
		Tz:        tz,
	})
	if err != nil {
		return nil, err
	}
	resp := make([]RuntimeUsageResponse, len(rows))
	for i, row := range rows {
		resp[i] = RuntimeUsageResponse{
			RuntimeID:                resolvedRuntimeID,
			Date:                     row.Date.Time.Format("2006-01-02"),
			Provider:                 row.Provider,
			Model:                    row.Model,
			InputTokens:              row.InputTokens,
			OutputTokens:             row.OutputTokens,
			CacheReadTokens:          row.CacheReadTokens,
			CacheWriteTokens:         row.CacheWriteTokens,
			CostUSDTicks:             row.CostUsdTicks,
			UncostedInputTokens:      row.UncostedInputTokens,
			UncostedOutputTokens:     row.UncostedOutputTokens,
			UncostedCacheReadTokens:  row.UncostedCacheReadTokens,
			UncostedCacheWriteTokens: row.UncostedCacheWriteTokens,
		}
	}

	creditRows, err := h.Queries.ListRuntimeUsageCredits(ctx, db.ListRuntimeUsageCreditsParams{
		RuntimeID: runtimeID,
		Since:     since,
		Tz:        tz,
	})
	if err != nil {
		return nil, err
	}
	positions := make(map[dailyCreditsKey]int, len(resp))
	for i, row := range resp {
		positions[dailyCreditsKey{row.Date, row.Provider, row.Model}] = i
	}
	for _, row := range creditRows {
		date := row.Date.Time.Format("2006-01-02")
		key := dailyCreditsKey{date, row.Provider, row.Model}
		if i, ok := positions[key]; ok {
			resp[i].CreditsMicros = &row.CreditsMicros
		} else {
			resp = append(resp, RuntimeUsageResponse{RuntimeID: resolvedRuntimeID, Date: date, Provider: row.Provider, Model: row.Model, CreditsMicros: &row.CreditsMicros})
		}
	}
	return resp, nil
}

// GetRuntimeTaskActivity returns hourly task activity distribution for a runtime.
func (h *Handler) GetRuntimeTaskActivity(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, _, ok := h.requireRuntimeReadAccess(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeID)
	if !ok {
		return
	}

	viewTZ := h.resolveViewingTZ(r)
	rows, err := h.Queries.GetRuntimeTaskHourlyActivity(r.Context(), db.GetRuntimeTaskHourlyActivityParams{
		RuntimeID: rt.ID,
		Tz:        viewTZ,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get task activity")
		return
	}

	type HourlyActivity struct {
		Hour  int `json:"hour"`
		Count int `json:"count"`
	}

	resp := make([]HourlyActivity, len(rows))
	for i, row := range rows {
		resp[i] = HourlyActivity{Hour: int(row.Hour), Count: int(row.Count)}
	}

	writeJSON(w, http.StatusOK, resp)
}

// RuntimeUsageByAgentResponse is one (agent, provider, model) row of "Cost by
// agent". provider + model stay on the wire because cost is computed
// client-side from a model pricing table (intentionally not stored server-side
// so pricing changes don't require a back-fill); provider disambiguates bare
// model ids that collide across providers. The client groups by agent_id and sums.
type RuntimeUsageByAgentResponse struct {
	AgentID          string `json:"agent_id"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	// Cost split: `CostUSDTicks` is what the provider itself charged for the
	// rows behind this aggregate (1e-10 USD), and the `Uncosted*` token
	// counts are the tokens from rows the provider did NOT price. The client
	// reports authoritative + estimate(uncosted), so a window mixing both
	// kinds of row stays whole. See migration 213.
	CostUSDTicks int64 `json:"cost_usd_ticks"`
	// CreditsMicros is the provider's own credit charge (millionths) summed
	// over the bucket. Absent means no run behind the bucket reported credits;
	// a reported zero survives as 0. Never derived from tokens.
	CreditsMicros            *int64 `json:"credits_micros,omitempty"`
	UncostedInputTokens      int64  `json:"uncosted_input_tokens"`
	UncostedOutputTokens     int64  `json:"uncosted_output_tokens"`
	UncostedCacheReadTokens  int64  `json:"uncosted_cache_read_tokens"`
	UncostedCacheWriteTokens int64  `json:"uncosted_cache_write_tokens"`
	TaskCount                int32  `json:"task_count"`
}

// GetRuntimeUsageByAgent returns per-agent token aggregates for a runtime
// since the cutoff window. Drives the runtime-detail "Cost by agent" tab.
func (h *Handler) GetRuntimeUsageByAgent(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, _, ok := h.requireRuntimeReadAccess(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeID)
	if !ok {
		return
	}

	// No date bucketing — tz only sets the cutoff boundary so "last 30
	// days" means 30 of the viewer's days. Without a date column the client
	// cannot trim the extra day, so the window closes here.
	viewTZ := h.resolveViewingTZ(r)
	since := parseExactSinceParamInTZ(r, 30, viewTZ)

	rows, err := h.Queries.ListRuntimeUsageByAgent(r.Context(), db.ListRuntimeUsageByAgentParams{
		RuntimeID: rt.ID,
		Since:     since,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list usage by agent")
		return
	}

	resp := make([]RuntimeUsageByAgentResponse, len(rows))
	for i, row := range rows {
		// Only surface a credit figure when at least one run behind the
		// bucket reported one; an all-unreported bucket stays nil so the
		// client can render "—" rather than a fabricated zero.
		var credits *int64
		if row.CreditsReported > 0 {
			v := row.CreditsMicros
			credits = &v
		}
		resp[i] = RuntimeUsageByAgentResponse{
			AgentID:                  uuidToString(row.AgentID),
			Provider:                 row.Provider,
			Model:                    row.Model,
			InputTokens:              row.InputTokens,
			OutputTokens:             row.OutputTokens,
			CacheReadTokens:          row.CacheReadTokens,
			CacheWriteTokens:         row.CacheWriteTokens,
			CostUSDTicks:             row.CostUsdTicks,
			CreditsMicros:            credits,
			UncostedInputTokens:      row.UncostedInputTokens,
			UncostedOutputTokens:     row.UncostedOutputTokens,
			UncostedCacheReadTokens:  row.UncostedCacheReadTokens,
			UncostedCacheWriteTokens: row.UncostedCacheWriteTokens,
			TaskCount:                row.TaskCount,
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// RuntimeUsageByHourResponse is one (hour, model) row. Hours with zero
// activity are omitted by the SQL — clients fill the gap to render a
// continuous 0..23 axis. Model is preserved for client-side cost math.
type RuntimeUsageByHourResponse struct {
	Hour             int    `json:"hour"`
	Model            string `json:"model"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	// Cost split: `CostUSDTicks` is what the provider itself charged for the
	// rows behind this aggregate (1e-10 USD), and the `Uncosted*` token
	// counts are the tokens from rows the provider did NOT price. The client
	// reports authoritative + estimate(uncosted), so a window mixing both
	// kinds of row stays whole. See migration 213.
	CostUSDTicks             int64 `json:"cost_usd_ticks"`
	UncostedInputTokens      int64 `json:"uncosted_input_tokens"`
	UncostedOutputTokens     int64 `json:"uncosted_output_tokens"`
	UncostedCacheReadTokens  int64 `json:"uncosted_cache_read_tokens"`
	UncostedCacheWriteTokens int64 `json:"uncosted_cache_write_tokens"`
	TaskCount                int32 `json:"task_count"`
}

// GetRuntimeUsageByHour returns hourly (0..23) token aggregates for a
// runtime since the cutoff window. Drives the "By hour" tab.
//
// The hour-of-day axis is bucketed in the viewer's tz like every other
// report — the same timezone resolved by resolveViewingTZ from the request's
// `?tz=` param or the authenticated user's stored user.timezone.
func (h *Handler) GetRuntimeUsageByHour(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, _, ok := h.requireRuntimeReadAccess(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeID)
	if !ok {
		return
	}

	viewTZ := h.resolveViewingTZ(r)
	since := parseSinceParamInTZ(r, 30, viewTZ)

	rows, err := h.Queries.GetRuntimeUsageByHour(r.Context(), db.GetRuntimeUsageByHourParams{
		RuntimeID: rt.ID,
		Since:     since,
		Tz:        viewTZ,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to get usage by hour")
		return
	}

	resp := make([]RuntimeUsageByHourResponse, len(rows))
	for i, row := range rows {
		resp[i] = RuntimeUsageByHourResponse{
			Hour:                     int(row.Hour),
			Model:                    row.Model,
			InputTokens:              row.InputTokens,
			OutputTokens:             row.OutputTokens,
			CacheReadTokens:          row.CacheReadTokens,
			CacheWriteTokens:         row.CacheWriteTokens,
			CostUSDTicks:             row.CostUsdTicks,
			UncostedInputTokens:      row.UncostedInputTokens,
			UncostedOutputTokens:     row.UncostedOutputTokens,
			UncostedCacheReadTokens:  row.UncostedCacheReadTokens,
			UncostedCacheWriteTokens: row.UncostedCacheWriteTokens,
			TaskCount:                row.TaskCount,
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// sinceFromDays is the pure, now-injectable core of parseSinceParamInTZ.
// Given the current instant, a day count and an IANA location, it returns
// the instant of local midnight `days` days before `now`'s local calendar
// day. `now` is a parameter so the DST boundary maths can be tested at
// pinned dates (see TestSinceFromDays).
//
// The cutoff yields N+1 calendar buckets (today-days … today inclusive).
// The extra day versus a naive "-(days-1)" is deliberate headroom, not an
// off-by-one: date-bucketed clients (runtime detail's sliceWindow, the
// workspace dashboard) trim to -(days-1) themselves. Responses without a date
// column cannot be trimmed and should use parseExactSinceParamInTZ instead.
func sinceFromDays(now time.Time, days int, loc *time.Location) time.Time {
	local := now.In(loc)
	startOfToday := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	return startOfToday.AddDate(0, 0, -days)
}

// parseSinceParamInTZ parses the "days" query parameter into a cutoff
// timestamptz. Anchors the cutoff to start-of-day-(N) in the supplied IANA zone so that
// `days=N` returns full N+1 calendar buckets in that zone (today's partial
// bucket + N prior full days). If tzName is empty or unparseable, falls back
// to UTC — never returns an error so handlers stay simple.
func parseSinceParamInTZ(r *http.Request, defaultDays int, tzName string) pgtype.Timestamptz {
	return parseDaysCutoff(r, defaultDays, tzName, 0, maxDaysParam)
}

// parseExactSinceParamInTZ is parseSinceParamInTZ without the extra day of
// headroom: `days=N` yields exactly N calendar buckets (today's partial
// bucket + N-1 prior full days), which is the window the runtime detail page
// and workspace dashboard actually display.
//
// Date-bucketed clients trim the surplus client-side with `-(days-1)`. A
// response with NO date dimension cannot be trimmed that way, so an aggregate
// served off the N+1 cutoff silently covers one more day than the chart beside
// it. Endpoints whose rows carry no date should use this variant instead.
func parseExactSinceParamInTZ(r *http.Request, defaultDays int, tzName string) pgtype.Timestamptz {
	return parseDaysCutoff(r, defaultDays, tzName, 1, maxDaysParam)
}

// maxDaysParam is the largest `days` the runtime usage endpoints accept.
const maxDaysParam = 365

// parseDaysParam reads `?days=N`. A missing, malformed, non-positive or
// larger-than-maxDays value falls back to defaultDays rather than erroring.
func parseDaysParam(r *http.Request, defaultDays, maxDays int) int {
	if d := r.URL.Query().Get("days"); d != "" {
		if parsed, err := strconv.Atoi(d); err == nil && parsed > 0 && parsed <= maxDays {
			return parsed
		}
	}
	return defaultDays
}

// loadViewingLocation resolves an IANA zone name, falling back to UTC.
func loadViewingLocation(tzName string) *time.Location {
	loc, err := time.LoadLocation(tzName)
	if err != nil || loc == nil {
		return time.UTC
	}
	return loc
}

// dayWindowNow is the clock every `days=N` cutoff reads.
//
// A variable so a test can pin it. Without one, a fixture and the cutoff that
// has to contain it read the wall clock at two different moments — the fixture
// when it is built, the cutoff when the request is handled, with inserts and a
// rollup in between. A suite that crosses midnight in that gap builds its run
// in one day and then asks for the next day's window, and the row it just
// wrote is excluded. Production always reads the real clock.
var dayWindowNow = time.Now

// parseDaysCutoff is the shared body of the two cutoff parsers. `trimDays`
// pulls the cutoff forward, so 0 keeps the N+1 headroom and 1 closes the
// window to exactly N calendar days.
func parseDaysCutoff(
	r *http.Request,
	defaultDays int,
	tzName string,
	trimDays int,
	maxDays int,
) pgtype.Timestamptz {
	days := parseDaysParam(r, defaultDays, maxDays)
	loc := loadViewingLocation(tzName)
	// Guard the floor: days is already >= 1 here, and trimming a 1-day
	// window by one would put the cutoff at start-of-today+0 — still correct
	// ("today only"), which is exactly what days=1 means.
	return pgtype.Timestamptz{
		Time:  sinceFromDays(dayWindowNow(), days-trimDays, loc),
		Valid: true,
	}
}

// resolveViewingTZ resolves the IANA tz to render the response in:
// `?tz=` query param, else the authenticated user's stored
// user.timezone, else "UTC". Invalid values fall through rather than
// erroring — tz is a display concern.
//
// The browser app always sends `?tz=` (resolved client-side by
// useViewingTimezone), so the `GetUser` lookup below is a COLD fallback
// hit only by API clients / older builds that omit the param — it is not
// a hot path. Do not replicate this DB-read pattern into a handler that
// runs without a `?tz=`-supplying client in front of it.
func (h *Handler) resolveViewingTZ(r *http.Request) string {
	if tz := strings.TrimSpace(r.URL.Query().Get("tz")); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil && loc != nil {
			return tz
		}
	}
	if userID := requestUserID(r); userID != "" {
		uid, err := util.ParseUUID(userID)
		if err != nil {
			slog.Warn("resolveViewingTZ: malformed X-User-ID, falling back to UTC",
				"path", r.URL.Path, "user_id", userID)
		}
		if err == nil {
			slog.Debug("resolveViewingTZ cold path: ?tz= missing, reading user.timezone",
				"path", r.URL.Path, "user_id", userID)
			if user, err := h.Queries.GetUser(r.Context(), uid); err == nil && user.Timezone.Valid {
				stored := strings.TrimSpace(user.Timezone.String)
				if stored != "" {
					if loc, err := time.LoadLocation(stored); err == nil && loc != nil {
						return stored
					}
				}
			}
		}
	}
	return "UTC"
}

// UpdateAgentRuntimeRequest is the JSON body accepted by PATCH /api/runtimes/:id.
// Only fields users may legitimately edit are listed; other runtime metadata
// (provider, daemon_id, status…) flows in from the daemon and is read-only here.
type UpdateAgentRuntimeRequest struct {
	// Visibility selects "private" (owner plus SharedWith grants) or
	// "public" (any workspace member can). Runtime owner
	// only, gated by canSetRuntimeVisibility — narrower than the rest of this
	// request, which admins may also send.
	Visibility *string `json:"visibility,omitempty"`
	// SharedWith replaces explicit workspace user grants while visibility is private.
	SharedWith    *[]string `json:"shared_with,omitempty"`
	sharedWithIDs []pgtype.UUID
	// CustomName sets or clears a user-facing display override (MUL-4217).
	// An empty / whitespace-only string clears it (revert to the
	// daemon-proposed name). Owner / workspace admin only.
	CustomName *string `json:"custom_name,omitempty"`
	// ApplyToMachine, when true alongside CustomName, applies the name to
	// every runtime sharing this runtime's daemon_id (a machine hosts one
	// runtime per provider) instead of just this one. Ignored when the
	// runtime has no daemon_id.
	ApplyToMachine bool `json:"apply_to_machine,omitempty"`
	// MaxConcurrentTasks sets the runtime-wide concurrency cap (GitHub
	// #9626): an integer in the agent limit range, or null to remove the
	// cap. Absent leaves it unchanged. Owner / workspace admin only.
	MaxConcurrentTasks json.RawMessage `json:"max_concurrent_tasks,omitempty"`
	maxConcurrentTasks pgtype.Int4
}

// parseRuntimeMaxConcurrentTasks decodes the tri-state PATCH field: JSON null
// clears the cap, an integer within the agent limit range sets it.
func parseRuntimeMaxConcurrentTasks(raw json.RawMessage) (pgtype.Int4, error) {
	if strings.TrimSpace(string(raw)) == "null" {
		return pgtype.Int4{}, nil
	}
	var v int32
	if err := json.Unmarshal(raw, &v); err != nil {
		return pgtype.Int4{}, errors.New("max_concurrent_tasks must be an integer or null")
	}
	if err := agentconfig.ValidateMaxConcurrentTasks(v); err != nil {
		return pgtype.Int4{}, fmt.Errorf("max_concurrent_tasks %w", err)
	}
	return pgtype.Int4{Int32: v, Valid: true}, nil
}

// maxRuntimeCustomNameLen caps a runtime's custom name. Default names are
// short (e.g. "Claude (host.local)"); 100 chars is generous headroom while
// keeping the picker rows and machine headers from overflowing.
const maxRuntimeCustomNameLen = 100

// UpdateAgentRuntime handles PATCH /api/runtimes/:id. Currently visibility
// is editable; the request shape is open-ended so future fields (display
// name, description) can be added without a route change.
// Workspace-membership-checked; write access is gated by canEditRuntime, and
// `visibility` carries the narrower owner-only gate on top (MUL-6126).
func (h *Handler) UpdateAgentRuntime(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, member, ok := h.loadRuntimeForRequest(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeID)
	if !ok {
		return
	}
	runtimeUUID := rt.ID
	if !h.canEditRuntime(r, member, rt) {
		writeError(w, http.StatusForbidden, "you can only edit your own runtimes")
		return
	}

	var req UpdateAgentRuntimeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	if req.SharedWith != nil {
		req.sharedWithIDs, ok = parseRuntimeSharedWith(w, *req.SharedWith)
		if !ok {
			return
		}
	}

	// Validate every field before any mutation so a bad value in one field
	// can't leave a partially-applied PATCH.
	if req.Visibility != nil && *req.Visibility != "private" && *req.Visibility != "public" {
		writeError(w, http.StatusBadRequest, "visibility must be 'private' or 'public'")
		return
	}
	if req.CustomName != nil {
		if len([]rune(strings.TrimSpace(*req.CustomName))) > maxRuntimeCustomNameLen {
			writeError(w, http.StatusBadRequest, "custom name is too long")
			return
		}
	}
	if req.MaxConcurrentTasks != nil {
		var err error
		req.maxConcurrentTasks, err = parseRuntimeMaxConcurrentTasks(req.MaxConcurrentTasks)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	changed := false

	if req.Visibility != nil || req.SharedWith != nil {
		// Read the paid feature before the runtime row is locked; the addition
		// itself is decided against the locked row.
		var sharing paidFeature
		if runtimeShareRequestMayAdd(req) {
			sharing = h.paidFeature(r.Context(), rt.WorkspaceID, entitlement.FeatureRuntimeMemberSharing)
		}
		updated, plan, didChange, admission, err := h.updateRuntimeAccessIfNoDependencies(r.Context(), rt, member, h.requestIsUser(r, member.UserID), req, sharing)
		if err != nil {
			if writeRuntimeRevocationBusy(w, err) {
				return
			}
			if errors.Is(err, errRuntimeFeatureLocked) {
				writeFeatureLocked(w, entitlement.FeatureRuntimeMemberSharing)
			} else if errors.Is(err, errRuntimeOwnerChanged) {
				writeError(w, http.StatusForbidden, "only the runtime owner can change its visibility")
			} else if errors.Is(err, errRuntimeManagedByConnection) {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "a connection-managed runtime is always shared with the workspace", "code": "runtime_managed_by_connection"})
			} else if errors.Is(err, errInvalidRuntimeShare) {
				writeError(w, http.StatusBadRequest, err.Error())
			} else {
				slog.Error("update runtime access failed", "error", err, "runtime_id", runtimeID)
				writeError(w, http.StatusInternalServerError, "failed to update runtime access")
			}
			return
		}
		if plan.hasDependencies() {
			writeJSON(w, http.StatusConflict, h.runtimeWorkspaceAccessRevocationResponse(plan, "runtime_has_nonowner_dependents"))
			return
		}
		admission.admitted(r.Context())
		rt = updated
		changed = didChange
	}

	if req.CustomName != nil {
		// An empty / whitespace-only name clears the override (NULL), so the
		// runtime falls back to its daemon-proposed Name.
		trimmed := strings.TrimSpace(*req.CustomName)
		customName := pgtype.Text{String: trimmed, Valid: trimmed != ""}

		if req.ApplyToMachine && rt.DaemonID.Valid {
			// Non-admins may only relabel their own runtimes on the machine;
			// owners/admins rename every runtime sharing the daemon_id. A NULL
			// owner filter means "all runtimes on this machine".
			var ownerFilter pgtype.UUID
			if !roleAllowed(member.Role, "owner", "admin") {
				ownerFilter = member.UserID
			}
			rows, err := h.Queries.UpdateAgentRuntimeCustomNameByDaemon(r.Context(), db.UpdateAgentRuntimeCustomNameByDaemonParams{
				CustomName:  customName,
				WorkspaceID: rt.WorkspaceID,
				DaemonID:    rt.DaemonID,
				OwnerID:     ownerFilter,
			})
			if err != nil {
				slog.Error("UpdateAgentRuntimeCustomNameByDaemon failed", "error", err, "runtime_id", runtimeID)
				writeError(w, http.StatusInternalServerError, "failed to update runtime")
				return
			}
			// The actor always owns (or admins) the runtime addressed by :id,
			// so it is among the updated rows — surface it in the response.
			for _, row := range rows {
				if uuidToString(row.ID) == uuidToString(runtimeUUID) {
					rt = row
					break
				}
			}
			changed = true
		} else {
			updated, err := h.Queries.UpdateAgentRuntimeCustomName(r.Context(), db.UpdateAgentRuntimeCustomNameParams{
				CustomName: customName,
				ID:         runtimeUUID,
			})
			if err != nil {
				slog.Error("UpdateAgentRuntimeCustomName failed", "error", err, "runtime_id", runtimeID)
				writeError(w, http.StatusInternalServerError, "failed to update runtime")
				return
			}
			rt = updated
			changed = true
		}
	}

	if req.MaxConcurrentTasks != nil {
		updated, err := h.updateRuntimeMaxConcurrentTasks(r.Context(), runtimeUUID, req.maxConcurrentTasks)
		if err != nil {
			slog.Error("UpdateAgentRuntimeMaxConcurrentTasks failed", "error", err, "runtime_id", runtimeID)
			writeError(w, http.StatusInternalServerError, "failed to update runtime")
			return
		}
		rt = updated
		changed = true
		// Raising or removing the cap can make queued work claimable right
		// away; nudge the runtime's daemon instead of waiting for its next
		// poll.
		if h.TaskService != nil {
			h.TaskService.NotifyRuntimeCapacityChanged(rt.ID)
		}
	}

	if changed {
		// Notify connected clients that runtime metadata changed so the
		// list/detail pages refresh — matches the pattern used by
		// DeleteAgentRuntime.
		h.publish(protocol.EventDaemonRegister, uuidToString(rt.WorkspaceID), "member", uuidToString(member.UserID), map[string]any{
			"action": "update",
		})
	}

	writeJSON(w, http.StatusOK, runtimeToResponse(rt))
}

// updateRuntimeMaxConcurrentTasks writes the runtime-wide cap and then waits
// on the runtime claim lock before committing. Claims read the cap only after
// taking that lock, so once this returns no claim can still commit against
// the old value (a claim queued behind the lock reads the new one). The row
// is updated before the lock is taken; see LockRuntimeClaimCapacity for why
// that order cannot deadlock with claims or runtime teardown.
func (h *Handler) updateRuntimeMaxConcurrentTasks(ctx context.Context, runtimeID pgtype.UUID, limit pgtype.Int4) (db.AgentRuntime, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.AgentRuntime{}, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	updated, err := qtx.UpdateAgentRuntimeMaxConcurrentTasks(ctx, db.UpdateAgentRuntimeMaxConcurrentTasksParams{
		MaxConcurrentTasks: limit,
		ID:                 runtimeID,
	})
	if err != nil {
		return db.AgentRuntime{}, err
	}
	if err := qtx.LockRuntimeClaimCapacity(ctx, runtimeID); err != nil {
		return db.AgentRuntime{}, fmt.Errorf("lock runtime claim capacity: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return db.AgentRuntime{}, fmt.Errorf("commit: %w", err)
	}
	return updated, nil
}

func (h *Handler) canEditRuntime(r *http.Request, member db.Member, rt db.AgentRuntime) bool {
	if roleAllowed(member.Role, "owner", "admin") {
		return true
	}
	return rt.OwnerID.Valid && rt.OwnerID == member.UserID && h.requestIsUser(r, rt.OwnerID)
}

// getAgentRuntime reads one agent_runtime row by id and attributes the read to
// source, which labels multica_agent_runtime_lookup_total (MUL-6884). Pick the
// obsmetrics.RuntimeLookupSource* constant that names the product behaviour
// driving the read, not the file the call happens to live in: a poll loop
// counted as generic API traffic is exactly the confusion the metric exists to
// remove.
func (h *Handler) getAgentRuntime(ctx context.Context, source string, id pgtype.UUID) (db.AgentRuntime, error) {
	return h.runtimeLookup(source).Get(ctx, id)
}

// getAgentRuntimes is the batch sibling of getAgentRuntime: one query for many
// ids, attributed to source the same way (MUL-6788). It returns the rows keyed
// by canonical UUID string and surfaces the read error so batch callers fail
// closed instead of treating a failed read as "no rows exist".
func (h *Handler) getAgentRuntimes(ctx context.Context, source string, ids []pgtype.UUID) (map[string]db.AgentRuntime, error) {
	return h.runtimeLookup(source).GetMany(ctx, ids)
}

// runtimeLookup is the same reader, unexecuted, for handlers that hand it to a
// shared readiness helper instead of reading the row themselves.
func (h *Handler) runtimeLookup(source string) service.RuntimeLookup {
	return service.RuntimeLookup{Queries: h.Queries, Metrics: h.Metrics, Source: source}
}

// runtimeWorkspaceAccessRevocationPlan is the owner-visible snapshot of work
// that an access restriction must revoke. It intentionally excludes
// the runtime owner's agents. Hidden Builder agents owned by teammates also
// represent work borrowing the owner's machine and must lose access.
type runtimeWorkspaceAccessRevocationPlan struct {
	Agents []db.Agent
	Tasks  []db.AgentTaskQueue
}

var errRuntimeOwnerChanged = errors.New("runtime owner changed during request")

func writeRuntimeRevocationBusy(w http.ResponseWriter, err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"code":  "runtime_access_revocation_busy",
		"error": "runtime work is changing; retry to review the current plan.",
	})
	return true
}

func (p runtimeWorkspaceAccessRevocationPlan) hasDependencies() bool {
	return len(p.Agents) > 0 || len(p.Tasks) > 0
}

// updateRuntimeAccessIfNoDependencies applies grants without disrupting work.
// Binding writers take the same runtime lock and recheck access.
//
// A non-empty plan is deliberately returned without committing. The caller
// turns it into the same confirmation response used by the disruptive path;
// the confirmed endpoint will take a fresh locked snapshot before revoking.
//
// sharing is runtime_member_sharing read before the lock. An addition is
// decided against the locked row, after the owner check; an admitted one is
// returned for the caller to record once committed. actsAsMember is whether
// the request acts as member alone (requestIsUser); an agent run another
// person triggered never changes its runtime owner's consent.
func (h *Handler) updateRuntimeAccessIfNoDependencies(ctx context.Context, rt db.AgentRuntime, member db.Member, actsAsMember bool, req UpdateAgentRuntimeRequest, sharing paidFeature) (db.AgentRuntime, runtimeWorkspaceAccessRevocationPlan, bool, featureAdmission, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	lockedRuntime, err := qtx.LockAgentRuntimeForAccessChange(ctx, rt.ID)
	if err != nil {
		return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, fmt.Errorf("lock runtime: %w", err)
	}
	next, err := resolveRuntimeAccess(ctx, qtx, lockedRuntime, req)
	if err != nil {
		return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, err
	}
	if sameRuntimeAccess(lockedRuntime, next) {
		return lockedRuntime, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, nil
	}
	if !actsAsMember || !lockedRuntime.OwnerID.Valid || lockedRuntime.OwnerID != member.UserID {
		return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, errRuntimeOwnerChanged
	}
	managed, err := connectionManagesRuntime(ctx, tx, lockedRuntime)
	if err != nil {
		return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, err
	}
	if managed {
		return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, errRuntimeManagedByConnection
	}
	var admission featureAdmission
	if runtimeMemberSharingAdds(lockedRuntime, next) {
		var ok bool
		if admission, ok = sharing.decide(runtimeSharingOpAddMembers); !ok {
			_ = tx.Rollback(ctx)
			admission.rejected(ctx)
			return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, errRuntimeFeatureLocked
		}
	}

	if runtimeAccessNarrows(lockedRuntime, next) {
		agents, err := qtx.ListNonOwnerAgentsByRuntime(ctx, db.ListNonOwnerAgentsByRuntimeParams{
			RuntimeID:      lockedRuntime.ID,
			RuntimeOwnerID: lockedRuntime.OwnerID,
			SharedWith:     next.SharedWith,
		})
		if err != nil {
			return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, fmt.Errorf("list non-owner agents: %w", err)
		}
		tasks, err := qtx.ListNonOwnerActiveTasksByRuntime(ctx, db.ListNonOwnerActiveTasksByRuntimeParams{
			RuntimeID:      lockedRuntime.ID,
			RuntimeOwnerID: lockedRuntime.OwnerID,
			SharedWith:     next.SharedWith,
		})
		if err != nil {
			return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, fmt.Errorf("list non-owner tasks: %w", err)
		}
		plan := runtimeWorkspaceAccessRevocationPlan{Agents: agents, Tasks: tasks}
		if plan.hasDependencies() {
			return lockedRuntime, plan, false, featureAdmission{}, nil
		}
	}

	updated, err := qtx.UpdateAgentRuntimeVisibility(ctx, db.UpdateAgentRuntimeVisibilityParams{
		ID:         lockedRuntime.ID,
		Visibility: next.Visibility,
		SharedWith: next.SharedWith,
	})
	if err != nil {
		return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, fmt.Errorf("update runtime visibility: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return db.AgentRuntime{}, runtimeWorkspaceAccessRevocationPlan{}, false, featureAdmission{}, fmt.Errorf("commit transaction: %w", err)
	}
	return updated, runtimeWorkspaceAccessRevocationPlan{}, true, admission, nil
}

// runtimeWorkspaceAccessRevocationResponse is returned for both the initial
// confirmation requirement and a stale confirmation plan. Task IDs are not
// rendered by the UI, but carrying the precise set lets the confirmed request
// fail closed if a dispatcher adds, finishes, or claims work while the dialog
// is open.
func (h *Handler) runtimeWorkspaceAccessRevocationResponse(plan runtimeWorkspaceAccessRevocationPlan, code string) map[string]any {
	// Runtime ownership does not grant access to a teammate's private agent
	// configuration. Only expose the identity needed to review the impact.
	type affectedAgent struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	agents := make([]affectedAgent, len(plan.Agents))
	for i, agent := range plan.Agents {
		agents[i] = affectedAgent{ID: uuidToString(agent.ID), Name: agent.Name}
	}
	taskIDs := make([]string, len(plan.Tasks))
	for i, task := range plan.Tasks {
		taskIDs[i] = uuidToString(task.ID)
	}
	return map[string]any{
		"error":           "restricting runtime access will unbind affected agents, cancel their active runs, and pause their active autopilots; review and confirm first.",
		"code":            code,
		"nonowner_agents": agents,
		"active_task_ids": taskIDs,
	}
}

// loadRuntimeForRequest parses runtimeID and delegates to
// loadRuntimeByUUIDForRequest.
func (h *Handler) loadRuntimeForRequest(w http.ResponseWriter, r *http.Request, source, runtimeID string) (db.AgentRuntime, db.Member, bool) {
	runtimeUUID, ok := parseUUIDOrBadRequest(w, runtimeID, "runtime_id")
	if !ok {
		return db.AgentRuntime{}, db.Member{}, false
	}
	return h.loadRuntimeByUUIDForRequest(w, r, source, runtimeUUID)
}

// loadRuntimeByUUIDForRequest loads a runtime by ID and authorizes the caller
// in the runtime's workspace. When the request is already scoped to a
// workspace by middleware (ctxWorkspaceID) or by a task token
// (requireWorkspaceMember), a runtime belonging to any other workspace answers
// 404 so cross-workspace runtime IDs are neither reachable nor enumerable.
func (h *Handler) loadRuntimeByUUIDForRequest(w http.ResponseWriter, r *http.Request, source string, runtimeUUID pgtype.UUID) (db.AgentRuntime, db.Member, bool) {
	rt, err := h.getAgentRuntime(r.Context(), source, runtimeUUID)
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return db.AgentRuntime{}, db.Member{}, false
		}
		writeError(w, http.StatusNotFound, "runtime not found")
		return db.AgentRuntime{}, db.Member{}, false
	}

	wsID := uuidToString(rt.WorkspaceID)
	if reqWS := ctxWorkspaceID(r.Context()); reqWS != "" && reqWS != wsID {
		writeError(w, http.StatusNotFound, "runtime not found")
		return db.AgentRuntime{}, db.Member{}, false
	}

	member, ok := h.requireWorkspaceMember(w, r, wsID, "runtime not found")
	if !ok {
		return db.AgentRuntime{}, db.Member{}, false
	}
	return rt, member, true
}

// requireRuntimeReadAccess protects runtime data and machine-triggering
// capabilities. Governance access is deliberately separate: workspace owners
// and admins may list, rename, or delete another member's private runtime,
// but a private machine is readable or usable only with its owner's consent. Returning
// 404 for that case prevents a known runtime ID from becoming an oracle.
//
// source names the product behaviour behind the read for
// multica_agent_runtime_lookup_total (MUL-6884). It matters here more than
// anywhere else: this one gate serves both a rarely-opened usage tab and
// several 500ms browser poll loops, and counting them together would hide the
// polling the metric exists to measure.
func (h *Handler) requireRuntimeReadAccess(w http.ResponseWriter, r *http.Request, source, runtimeID string) (db.AgentRuntime, db.Member, bool) {
	rt, member, ok := h.loadRuntimeForRequest(w, r, source, runtimeID)
	if !ok {
		return db.AgentRuntime{}, db.Member{}, false
	}
	if !h.canUseRuntimeForAgent(r, member, rt) {
		writeError(w, http.StatusNotFound, "runtime not found")
		return db.AgentRuntime{}, db.Member{}, false
	}

	return rt, member, true
}

// runtimeLiveProfile returns the custom runtime profile that owns rt, if that
// profile still exists in the same workspace. A profile-backed instance whose
// profile is gone is an orphan and stays directly deletable (MUL-4158).
//
// The profile row itself — not just "one exists" — is what the caller needs:
// the refusal it writes names the profile, so the user can tell which shared
// definition they would be reaching for if they followed the old advice.
func runtimeLiveProfile(ctx context.Context, q *db.Queries, rt db.AgentRuntime) (db.RuntimeProfile, bool, error) {
	if !rt.ProfileID.Valid {
		return db.RuntimeProfile{}, false, nil
	}
	profile, err := q.GetRuntimeProfileForWorkspace(ctx, db.GetRuntimeProfileForWorkspaceParams{
		ID:          rt.ProfileID,
		WorkspaceID: rt.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return db.RuntimeProfile{}, false, nil
		}
		return db.RuntimeProfile{}, false, err
	}
	return profile, true, nil
}

// writeProfileInstanceDeleteRefusal explains why one instance of a live custom
// runtime profile was not removed, and what would remove it. cascade reports
// which request was refused: a confirmed cascade (or a CLI --cascade preflight)
// is never available for these instances, while the strict delete retires the
// instance once it is offline and drained. The strict path passes its
// transaction so the guidance describes the state that actually blocked it.
func writeProfileInstanceDeleteRefusal(w http.ResponseWriter, ctx context.Context, q *db.Queries, rt db.AgentRuntime, profile db.RuntimeProfile, cascade bool) {
	blockers := profileInstanceRefusalBlockers(ctx, q, rt.ID)
	known := blockers.known
	ttlDays := service.OfflineRuntimeTTLDays()
	keepsLegacyAnchor := !profile.DaemonID.Valid && profile.CreatedBy.Valid && profile.CreatedBy == rt.OwnerID
	name := rt.Name
	if rt.CustomName.Valid && strings.TrimSpace(rt.CustomName.String) != "" {
		name = rt.CustomName.String
	}
	retireCmd := "multica runtime delete " + uuidToString(rt.ID)

	var lead string
	if cascade {
		lead = fmt.Sprintf(
			"cascade deletion is unavailable for %q: it is registered from the custom runtime profile %q, so its agents are never unbound and its tasks never cancelled through it.",
			name, profile.DisplayName,
		)
	} else {
		lead = fmt.Sprintf(
			"cannot delete %q yet: it is registered from the custom runtime profile %q.",
			name, profile.DisplayName,
		)
	}
	scope := "Deleting the profile instead would remove this runtime on every machine that registered it, not just this one."
	whenDrained := fmt.Sprintf(
		"Once it is offline with no active agents and no unfinished tasks, a workspace owner or admin can retire it with %s. Automatic cleanup waits for the same conditions, then removes it after %d days offline.",
		retireCmd, ttlDays,
	)
	blocked := known && (len(blockers.agents) > 0 || blockers.undrainedTasks > 0 || blockers.systemTasksElsewhere > 0)

	parts := []string{lead}
	switch {
	case keepsLegacyAnchor:
		parts = append(parts, "Edit this custom runtime and choose the machine that should keep it. Unused copies on other machines are removed when the binding is saved; move or archive their agents and finish pending tasks first. Until then, this legacy instance is kept so the machine can reconnect.")
	case rt.Status == "online" || blocked || !known:
		// State and blockers are reported independently: an online runtime
		// can be held by agents and tasks too, and the user has to clear all
		// of it before either retirement or automatic cleanup can happen.
		if rt.Status == "online" {
			parts = append(parts, "It is still online, so its daemon would register it again. Stop that daemon first.")
		}
		if blocked {
			// Name every blocker. Naming only the agents would send a user who
			// clears them straight back here, still waiting on a task nothing
			// told them about — a deferred run left behind when its agent was
			// rebound elsewhere is the ordinary way this happens.
			var holds []string
			if n := len(blockers.agents); n > 0 {
				holds = append(holds, fmt.Sprintf("%d agent(s) are still bound to it", n))
			}
			if n := blockers.undrainedTasks; n > 0 {
				holds = append(holds, fmt.Sprintf("%d unfinished task(s) belong to it or to agents bound to it", n))
			}
			if n := blockers.systemTasksElsewhere; n > 0 {
				holds = append(holds, fmt.Sprintf("%d unfinished task(s) of its built-in agents are pinned to another runtime", n))
			}
			parts = append(parts, fmt.Sprintf("It is held in place because %s.", strings.Join(holds, " and ")))
			parts = append(parts, blockingAgentRemedies(blockingAgentClassesFromAgents(blockers.agents), blockingAgentScopeInstance)...)
			if blockers.undrainedTasks > 0 || blockers.systemTasksElsewhere > 0 {
				parts = append(parts, "Let those tasks finish, or cancel them — one can be running on a different machine if its agent was moved there.")
			}
		}
		parts = append(parts, whenDrained)
	case cascade:
		parts = append(parts, fmt.Sprintf(
			"It is offline with nothing holding it, so a workspace owner or admin can retire it now with %s (without --cascade). Otherwise Multica removes it automatically after %d days offline.",
			retireCmd, ttlDays,
		))
	default:
		// The strict delete saw a blocker that is gone by the time this
		// guidance re-read the state, for example a task that just finished.
		parts = append(parts, fmt.Sprintf(
			"It was busy when Multica checked it and nothing holds it now, so run %s again.",
			retireCmd,
		))
	}
	parts = append(parts, scope)

	msg := strings.Join(parts, " ")

	resp := map[string]any{
		"error": msg,
		"code":  "runtime_profile_instance_delete_unsupported",
		// Structured companions to the sentence above so a client can render
		// its own localized copy instead of echoing the English (see
		// writeErrorCode's rationale). The sentence stays the fallback.
		"profile_id":              uuidToString(profile.ID),
		"profile_name":            profile.DisplayName,
		"runtime_status":          rt.Status,
		"last_seen_at":            timestampToPtr(rt.LastSeenAt),
		"auto_cleanup_after_days": ttlDays,
	}
	if keepsLegacyAnchor {
		resp["auto_cleanup_after_days"] = 0
		resp["requires_machine_binding"] = true
	}
	if known {
		resp["active_agent_count"] = len(blockers.agents)
		resp["undrained_task_count"] = blockers.undrainedTasks + blockers.systemTasksElsewhere
	}
	writeJSON(w, http.StatusConflict, resp)
}

// profileInstanceBlockers is everything retention GC checks before it will
// reclaim an offline runtime, which is more than its candidate query asks for:
// the candidate scan wants no non-archived user agent and no runtime-owned task
// with completed_at NULL, and then gcRuntime re-checks the drain across every
// user agent bound to the runtime, archived ones included. Reporting any subset
// of that promises a cleanup the sweeper then skips.
type profileInstanceBlockers struct {
	agents         []db.Agent
	undrainedTasks int64
	// systemTasksElsewhere counts unfinished runs of this runtime's system
	// agents pinned to another runtime. GC does not count them, but retirement
	// refuses on them (LockRuntimeRetirementTasks), so the guidance must too.
	systemTasksElsewhere int64
	known                bool
}

// profileInstanceRefusalBlockers reads what would stop retention GC from
// reclaiming this runtime. A read failure is not worth failing the request
// over: it only costs the refusal its most specific sentence, so report it as
// unknown and let the caller fall back to the cautious wording.
//
// Already bounded — a single runtime's bound agents, unlike a profile's, are
// capped by what one machine can host.
func profileInstanceRefusalBlockers(ctx context.Context, q *db.Queries, runtimeID pgtype.UUID) profileInstanceBlockers {
	agents, err := q.ListActiveAgentsByRuntime(ctx, runtimeID)
	if err != nil {
		slog.Warn("profile instance refusal: active agent lookup failed",
			"runtime_id", uuidToString(runtimeID), "error", err)
		return profileInstanceBlockers{}
	}
	// The same drain gate gcRuntime applies, and deliberately not just the
	// candidate query's runtime-owned predicate: gcRuntime widens it to every
	// user agent bound to this runtime, archived included, and skips the delete
	// when any of them still owns a non-terminal task. That task can sit on a
	// different machine — an agent moved away leaves its deferred run behind —
	// so a check scoped to this runtime's own rows reports a row as reclaimable
	// that the sweeper will pass over every hour.
	agentIDs, err := q.ListUserAgentIDsByRuntime(ctx, runtimeID)
	if err != nil {
		slog.Warn("profile instance refusal: bound agent id lookup failed",
			"runtime_id", uuidToString(runtimeID), "error", err)
		return profileInstanceBlockers{}
	}
	tasks, err := q.CountUndrainedTasksByRuntimeOrAgent(ctx, db.CountUndrainedTasksByRuntimeOrAgentParams{
		RuntimeIds: []pgtype.UUID{runtimeID},
		AgentIds:   agentIDs,
	})
	if err != nil {
		slog.Warn("profile instance refusal: undrained task lookup failed",
			"runtime_id", uuidToString(runtimeID), "error", err)
		return profileInstanceBlockers{}
	}
	elsewhere, err := q.CountUnfinishedSystemAgentTasksElsewhere(ctx, runtimeID)
	if err != nil {
		slog.Warn("profile instance refusal: system task lookup failed",
			"runtime_id", uuidToString(runtimeID), "error", err)
		return profileInstanceBlockers{}
	}
	return profileInstanceBlockers{agents: agents, undrainedTasks: tasks, systemTasksElsewhere: elsewhere, known: true}
}

// canUseRuntimeForAgent checks runtime-owner consent after workspace membership.
// Private runtimes admit their owner and SharedWith recipients; public runtimes
// admit every workspace member. Workspace roles never override this decision.
// An ownerless runtime cannot mint task tokens and remains unusable. An agent
// run acting as its runtime owner needs the consent of every person behind it.
func (h *Handler) canUseRuntimeForAgent(r *http.Request, member db.Member, rt db.AgentRuntime) bool {
	if !service.RuntimeAllowsUser(rt, member.UserID) {
		return false
	}
	run, ok := h.taskRun(r)
	if !ok || run.RuntimeOwnerID != member.UserID {
		return true
	}
	for _, person := range run.People() {
		if !service.RuntimeAllowsUser(rt, person) {
			return false
		}
	}
	return true
}

// canSetRuntimeVisibility reports whether a member may flip this runtime
// between `private`, selected members, and `public`. Deliberately narrower than
// canEditRuntime: visibility is the owner's consent to lend their machine to
// the workspace, so an admin who could flip it would still hold the override
// canUseRuntimeForAgent removed. Admins keep canEditRuntime for the
// organisational actions — rename, delete — that do not hand anyone else's
// credentials out.
func (h *Handler) canSetRuntimeVisibility(r *http.Request, member db.Member, rt db.AgentRuntime) bool {
	return rt.OwnerID.Valid && rt.OwnerID == member.UserID && h.requestIsUser(r, rt.OwnerID)
}

type revokeRuntimeWorkspaceAccessRequest struct {
	ExpectedNonownerAgentIDs []string `json:"expected_nonowner_agent_ids"`
	ExpectedTaskIDs          []string `json:"expected_task_ids"`
	SharedWith               []string `json:"shared_with"`
}

// RevokeRuntimeWorkspaceAccess confirms a restriction to private or selected
// members. Omitted shared_with preserves the old owner-only request contract. The normal PATCH endpoint remains a direct
// update when no teammate is using the runtime; otherwise it returns a
// structured 409 and this endpoint applies the reviewed plan atomically.
//
// Server-side cancellation is authoritative even while the daemon is offline.
// A connected daemon observes its cancelled task through its existing polling
// path; a disconnected machine cannot receive a stop signal until it returns,
// but it cannot claim new work after the database transition commits.
func (h *Handler) RevokeRuntimeWorkspaceAccess(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	runtimeUUID, ok := parseUUIDOrBadRequest(w, runtimeID, "runtime_id")
	if !ok {
		return
	}

	var req revokeRuntimeWorkspaceAccessRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	sharedWithIDs, ok := parseRuntimeSharedWith(w, req.SharedWith)
	if !ok {
		return
	}

	expectedAgents, ok := parseExpectedUUIDIDs(req.ExpectedNonownerAgentIDs)
	if !ok {
		writeError(w, http.StatusBadRequest, "expected_nonowner_agent_ids must be a list of valid UUIDs")
		return
	}
	expectedTasks, ok := parseExpectedUUIDIDs(req.ExpectedTaskIDs)
	if !ok {
		writeError(w, http.StatusBadRequest, "expected_task_ids must be a list of valid UUIDs")
		return
	}

	rt, member, ok := h.loadRuntimeByUUIDForRequest(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeUUID)
	if !ok {
		return
	}
	wsID := uuidToString(rt.WorkspaceID)
	if !h.canSetRuntimeVisibility(r, member, rt) {
		writeError(w, http.StatusForbidden, "only the runtime owner can change its visibility")
		return
	}

	// Read the paid feature before the runtime row is locked; the addition
	// itself is decided against the locked row.
	var sharing paidFeature
	if len(sharedWithIDs) > 0 {
		sharing = h.paidFeature(r.Context(), rt.WorkspaceID, entitlement.FeatureRuntimeMemberSharing)
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	// Bindings take the same access-change lock; claim and delivery revalidate
	// authorization before executing work. Do not rely on FK checks for access.
	lockedRuntime, err := qtx.LockAgentRuntimeForAccessChange(r.Context(), rt.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock runtime")
		return
	}
	if !h.canSetRuntimeVisibility(r, member, lockedRuntime) {
		writeError(w, http.StatusForbidden, "only the runtime owner can change its visibility")
		return
	}
	private := "private"
	next, err := resolveRuntimeAccess(r.Context(), qtx, lockedRuntime, UpdateAgentRuntimeRequest{Visibility: &private, SharedWith: &req.SharedWith, sharedWithIDs: sharedWithIDs})
	if err != nil {
		if writeRuntimeRevocationBusy(w, err) {
			return
		}
		if errors.Is(err, errInvalidRuntimeShare) {
			writeError(w, http.StatusBadRequest, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, "failed to validate runtime access")
		}
		return
	}
	if refuseConnectionManagedRuntime(w, r.Context(), tx, lockedRuntime, "a connection-managed runtime is always shared with the workspace") {
		return
	}
	if sameRuntimeAccess(lockedRuntime, next) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "runtime access already matches; refresh before trying again.",
			"code":  "runtime_access_revocation_not_required",
		})
		return
	}
	var admission featureAdmission
	if runtimeMemberSharingAdds(lockedRuntime, next) {
		if admission, ok = sharing.decide(runtimeSharingOpAddMembers); !ok {
			_ = tx.Rollback(r.Context())
			admission.rejected(r.Context())
			writeFeatureLocked(w, entitlement.FeatureRuntimeMemberSharing)
			return
		}
	}

	plan, err := lockRuntimeRevocationPlan(r.Context(), qtx, next)
	if err != nil {
		if !writeRuntimeRevocationBusy(w, err) {
			writeError(w, http.StatusInternalServerError, "failed to lock runtime dependencies")
		}
		return
	}

	if !agentSetMatches(plan.Agents, expectedAgents) || !taskSetMatches(plan.Tasks, expectedTasks) {
		body := h.runtimeWorkspaceAccessRevocationResponse(plan, "runtime_access_revocation_plan_changed")
		body["error"] = "the runtime access plan changed; please review and confirm again."
		writeJSON(w, http.StatusConflict, body)
		return
	}

	updated, result, readyChats, err := applyRuntimeAccessRevocation(r.Context(), qtx, next)
	if err != nil {
		slog.Error("revoke runtime access failed", "error", err, "runtime_id", runtimeID)
		writeError(w, http.StatusInternalServerError, "failed to revoke runtime access")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit runtime privacy change")
		return
	}
	admission.admitted(r.Context())

	h.PublishRuntimeTeardown(r.Context(), result, wsID, "member", uuidToString(member.UserID), "update", true)
	for _, taskID := range readyChats {
		h.TaskService.FinalizeDeferredCancelledChat(r.Context(), taskID)
	}
	slog.Info("runtime made private and workspace access revoked",
		"runtime_id", runtimeID,
		"changed_by", uuidToString(member.UserID),
		"agents_unbound", len(result.UnboundAgents),
		"tasks_cancelled", len(result.CancelledTasks),
		"autopilots_paused", len(result.PausedAutopilots),
	)

	writeJSON(w, http.StatusOK, map[string]any{
		"runtime":           runtimeToResponse(updated),
		"agents_unbound":    len(result.UnboundAgents),
		"tasks_cancelled":   len(result.CancelledTasks),
		"autopilots_paused": len(result.PausedAutopilots),
	})
}

func (h *Handler) ListAgentRuntimes(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	member, ok := h.requireWorkspaceMember(w, r, workspaceID, "workspace not found")
	if !ok {
		return
	}

	var runtimes []db.AgentRuntime
	var err error

	if ownerFilter := r.URL.Query().Get("owner"); ownerFilter == "me" {
		runtimes, err = h.Queries.ListAgentRuntimesByOwner(r.Context(), db.ListAgentRuntimesByOwnerParams{
			WorkspaceID: parseUUID(workspaceID),
			OwnerID:     parseUUID(userID),
		})
	} else if roleAllowed(member.Role, "owner", "admin") {
		// Governance visibility preserves the existing owner/admin contract:
		// admins can find a private runtime to rename or delete it, but the
		// per-runtime read gate still denies data and machine access.
		runtimes, err = h.Queries.ListAgentRuntimes(r.Context(), parseUUID(workspaceID))
	} else {
		runtimes, err = h.Queries.ListVisibleAgentRuntimes(r.Context(), db.ListVisibleAgentRuntimesParams{
			WorkspaceID: parseUUID(workspaceID),
			OwnerID:     parseUUID(userID),
		})
	}

	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list runtimes")
		return
	}

	resp := make([]AgentRuntimeResponse, len(runtimes))
	for i, rt := range runtimes {
		resp[i] = runtimeToResponse(rt)
	}

	writeJSON(w, http.StatusOK, resp)
}

// DeleteAgentRuntime deletes a runtime after permission and dependency checks.
//
// The strict variant: refuses with 409 + structured `runtime_has_active_agents`
// when any non-archived agent is still bound to the runtime, and returns the
// blocking agent list in the response body so the front-end can pivot to the
// confirm dialog without an extra round-trip. The confirmed variant lives at
// POST /api/runtimes/:id/unbind-agents-and-delete (UnbindAgentsAndDeleteRuntime
// below) and runs the multi-write teardown inside a single transaction.
// PublishRuntimeTeardown fans out a committed teardown. The caller controls
// actor metadata and whether to append a runtime-list refresh so automatic GC
// can deduplicate that refresh once per workspace and batch.
func (h *Handler) PublishRuntimeTeardown(ctx context.Context, res service.RuntimeTeardownResult, wsID, actorType, actorID, action string, publishRuntimeRefresh bool) {
	if h.TaskService != nil && len(res.CancelledTasks) > 0 {
		// The teardown deletes the runtime's system agents, and a system agent's
		// chat sessions go with it, so the workspace of a cancelled chat task is
		// no longer resolvable from the task row. It is this workspace.
		h.TaskService.BroadcastCancelledTasks(ctx, wsID, res.CancelledTasks)
	}
	// The system agents' conversations were deleted with them through the
	// same cleanup as a chat delete, so finish it the same way.
	if chats := res.DeletedChats; len(chats.Cancelled) > 0 && h.TaskService != nil {
		h.TaskService.BroadcastCancelledTasks(ctx, wsID, chats.Cancelled, chats.ReactionTargets)
	}
	if h.ConnectedApps != nil && len(res.DeletedChats.CancelledAppRequests) > 0 {
		h.ConnectedApps.RequestsCancelled(ctx, res.DeletedChats.CancelledAppRequests...)
	}
	h.deleteS3Objects(ctx, res.DeletedChats.AttachmentURLs)
	for _, a := range res.UnboundAgents {
		// agent:status is the generic "this agent changed" broadcast the agent
		// update path already uses; subscribers refresh the row and see
		// runtime_bound=false. No agent:archived here — nothing was archived.
		h.publish(protocol.EventAgentStatus, wsID, actorType, actorID, map[string]any{
			"agent": broadcastAgentResponse(h.agentToResponse(a)),
		})
	}
	for _, a := range res.PausedAutopilots {
		h.publish(protocol.EventAutopilotUpdated, wsID, actorType, actorID, map[string]any{
			"autopilot": autopilotToResponse(a, nil),
		})
	}
	if publishRuntimeRefresh {
		h.PublishRuntimeRefresh(wsID, actorType, actorID, action)
	}
}

func writeRuntimeTeardownBusy(w http.ResponseWriter, err error) bool {
	if !isRetryableLockFailure(err) {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"code":  "runtime_delete_busy",
		"error": "the runtime is busy with another operation. Please try again.",
	})
	return true
}

// PublishRuntimeRefresh asks connected clients to refetch runtime state.
func (h *Handler) PublishRuntimeRefresh(wsID, actorType, actorID, action string) {
	h.publish(protocol.EventDaemonRegister, wsID, actorType, actorID, map[string]any{"action": action})
}

func (h *Handler) publishRuntimeTeardown(ctx context.Context, res service.RuntimeTeardownResult, wsID, userID string) {
	h.PublishRuntimeTeardown(ctx, res, wsID, "member", userID, "delete", true)
}

// The caller already holds the exclusive runtime lock, fencing new bindings
// and task ownership. Existing writers may hold a dependent row before they
// need that runtime, so acquire those rows without waiting before teardown.
func lockProfileInstanceForRetirement(ctx context.Context, q *db.Queries, rt db.AgentRuntime, member db.Member) (db.RuntimeProfile, error) {
	profile, err := q.LockProfileForInstanceRetirement(ctx, db.LockProfileForInstanceRetirementParams{
		ProfileID: rt.ProfileID, WorkspaceID: rt.WorkspaceID, UserID: member.UserID,
	})
	if err != nil {
		return profile, err
	}
	return profile, service.LockRuntimeDependenciesNoWait(ctx, q, rt.ID)
}

func (h *Handler) DeleteAgentRuntime(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	rt, member, ok := h.loadRuntimeForRequest(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeID)
	if !ok {
		return
	}
	wsID := uuidToString(rt.WorkspaceID)

	// Permission: owner/admin can delete any runtime; members can only delete their own.
	if !h.canEditRuntime(r, member, rt) {
		writeError(w, http.StatusForbidden, "you can only delete your own runtimes")
		return
	}
	if refuseConnectionManagedRuntime(w, r.Context(), h.DB, rt, "disconnect the provider to remove its runtime") {
		return
	}
	userID := uuidToString(member.UserID)

	profile, hasLiveProfile, err := runtimeLiveProfile(r.Context(), h.Queries, rt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check runtime profile")
		return
	}
	if hasLiveProfile {
		cascade := r.URL.Query().Get("cascade_preflight") == "true"
		if rt.Status != "offline" || cascade {
			writeProfileInstanceDeleteRefusal(w, r.Context(), h.Queries, rt, profile, cascade)
			return
		}
		// Retirement is a workspace-admin action, like deleting the profile:
		// a task or daemon credential must not borrow its owner's role.
		if isMachineCredentialActor(r) {
			writeError(w, http.StatusForbidden, humanActorOnlyMessage)
			return
		}
		if !roleAllowed(member.Role, "owner", "admin") {
			writeError(w, http.StatusForbidden, "only workspace owners and admins can retire a custom runtime instance")
			return
		}
	} else {
		if rt.ProfileID.Valid {
			slog.Warn("deleting orphaned profile-backed runtime instance",
				"runtime_id", uuidToString(rt.ID),
				"profile_id", uuidToString(rt.ProfileID),
				"workspace_id", wsID,
				"deleted_by", userID)
		}

		// Check if any active (non-archived) agents are bound to this runtime.
		// Surface them on the 409 so the dialog can render the cascade plan
		// directly from this response — saves a second round-trip when the
		// user clicked Delete from a stale list page.
		activeAgents, err := h.Queries.ListActiveAgentsByRuntime(r.Context(), rt.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to check runtime dependencies")
			return
		}
		// Refuse before any teardown-side effects while active agents are still
		// bound. The user confirms the plan through
		// POST /runtimes/:id/unbind-agents-and-delete, which reuses the same
		// teardown once the confirmed set is verified.
		if len(activeAgents) > 0 {
			writeJSON(w, http.StatusConflict, h.runtimeHasActiveAgentsResponse(activeAgents))
			return
		}
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete runtime")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	var target service.RuntimeTeardown
	var locked db.AgentRuntime
	if hasLiveProfile {
		// Retirement keeps the immediate NOWAIT drain gate below.
		locked, err = qtx.LockAgentRuntime(r.Context(), rt.ID)
	} else {
		// Explicit deletion lets existing enqueues finish before fencing
		// new references and validating the final dependency set.
		target, err = service.LockRuntimeTeardown(r.Context(), qtx, rt.ID)
		locked = target.Runtime
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "runtime not found")
			return
		}
		if !writeRuntimeTeardownBusy(w, err) {
			writeError(w, http.StatusInternalServerError, "failed to lock runtime dependencies")
		}
		return
	}
	if locked.WorkspaceID != rt.WorkspaceID || locked.ProfileID != rt.ProfileID || locked.OwnerID != rt.OwnerID || locked.Provider != rt.Provider {
		writeError(w, http.StatusConflict, "runtime registration changed. Refresh and retry")
		return
	}
	if hasLiveProfile {
		profile, err = lockProfileInstanceForRetirement(r.Context(), qtx, locked, member)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusConflict, "runtime profile or workspace permissions changed. Refresh and retry")
			} else if errors.Is(err, service.ErrRuntimeNotDrained) {
				writeProfileInstanceDeleteRefusal(w, r.Context(), qtx, locked, profile, false)
			} else if isRetryableLockFailure(err) {
				writeError(w, http.StatusConflict, "retry when runtime work is idle")
			} else {
				slog.Error("lock profile instance for retirement", "runtime_id", runtimeID, "error", err)
				writeError(w, http.StatusInternalServerError, "failed to check runtime dependencies")
			}
			return
		}
		eligible, err := qtx.IsAgentRuntimeEligibleForGC(r.Context(), db.IsAgentRuntimeEligibleForGCParams{
			ID: locked.ID, SkipRetentionPeriod: true,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to check runtime eligibility")
			return
		}
		if !eligible {
			writeProfileInstanceDeleteRefusal(w, r.Context(), qtx, locked, profile, false)
			return
		}
		agents, err := qtx.ListUserAgentsByRuntimeForUpdate(r.Context(), locked.ID)
		if err != nil {
			if isRetryableLockFailure(err) {
				writeError(w, http.StatusConflict, "retry when runtime work is idle")
			} else {
				writeError(w, http.StatusInternalServerError, "failed to check runtime dependencies")
			}
			return
		}
		target = service.RuntimeTeardown{Runtime: locked, UserAgents: agents}
	} else {
		if locked.ProfileID.Valid {
			_, nowLive, err := runtimeLiveProfile(r.Context(), qtx, locked)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to check runtime profile")
				return
			}
			if nowLive {
				writeError(w, http.StatusConflict, "runtime profile changed. Refresh and retry")
				return
			}
		}
		activeAgents, err := qtx.ListActiveAgentsByRuntime(r.Context(), rt.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to check runtime dependencies")
			return
		}
		if len(activeAgents) > 0 {
			writeJSON(w, http.StatusConflict, h.runtimeHasActiveAgentsResponse(activeAgents))
			return
		}
	}

	teardown, err := service.TeardownRuntime(r.Context(), qtx, target, service.RuntimeTeardownOptions{
		CancelNonTerminalTasks:   !hasLiveProfile,
		KeepBuilderConversations: hasLiveProfile,
	})
	if err != nil {
		if errors.Is(err, service.ErrRuntimeNotDrained) {
			if hasLiveProfile {
				writeProfileInstanceDeleteRefusal(w, r.Context(), qtx, locked, profile, false)
				return
			}
			slog.Error("runtime delete aborted: tasks not drained",
				"runtime_id", uuidToString(rt.ID), "error", err)
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": "the runtime still has tasks in flight; retry in a moment.",
				"code":  "runtime_delete_not_drained",
			})
			return
		}
		if errors.Is(err, service.ErrRuntimeWorkspaceMismatch) {
			slog.Error("runtime delete aborted: agent workspace mismatch",
				"runtime_id", uuidToString(rt.ID), "error", err)
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": "the runtime has an invalid cross-workspace agent binding.",
				"code":  "runtime_delete_workspace_mismatch",
			})
			return
		}
		slog.Error("runtime delete teardown failed", "runtime_id", uuidToString(rt.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to delete runtime")
		return
	}

	if err := service.DeleteAgentRuntime(r.Context(), qtx, rt.ID); err != nil {
		slog.Error("runtime delete failed", "runtime_id", uuidToString(rt.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to delete runtime")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete runtime")
		return
	}
	h.NotifyRuntimeGone(uuidToString(rt.ID))

	slog.Info("runtime deleted",
		"runtime_id", uuidToString(rt.ID),
		"deleted_by", userID,
		"agents_unbound", len(teardown.UnboundAgents),
		"tasks_cancelled", len(teardown.CancelledTasks),
		"autopilots_paused", len(teardown.PausedAutopilots),
	)

	h.publishRuntimeTeardown(r.Context(), teardown, wsID, userID)

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// runtimeHasActiveAgentsResponse builds the structured 409 body shared by
// DeleteAgentRuntime (light-mode block) and UnbindAgentsAndDeleteRuntime
// (cascade-plan-changed). The shape is:
//
//	{
//	  "error": "...",
//	  "code":  "runtime_has_active_agents" | "runtime_delete_plan_changed",
//	  "active_agents": [AgentResponse, ...]
//	}
//
// Front-end branches on `code`. The caller picks which code to send; this
// helper just normalises the agent serialisation and the error string.
func (h *Handler) runtimeHasActiveAgentsResponse(agents []db.Agent) map[string]any {
	resp := make([]AgentResponse, len(agents))
	for i, a := range agents {
		// Owning a runtime does not grant access to a teammate's agent
		// secrets; the dialog only needs the agents' identity.
		resp[i] = broadcastAgentResponse(h.agentToResponse(a))
	}
	return map[string]any{
		"error":         "cannot delete runtime: it has active agents bound to it. Reassign them or confirm unbinding them first.",
		"code":          "runtime_has_active_agents",
		"active_agents": resp,
	}
}

// unbindAgentsAndDeleteRuntimeRequest is the wire shape for the confirmed
// delete endpoint. expected_active_agent_ids is the snapshot the user just
// confirmed in the dialog — the server compares it to the live set inside the
// transaction and refuses with runtime_delete_plan_changed if anything moved
// between dialog open and confirm. That guarantees the user is approving the
// exact agent set that will be unbound, even if a teammate adds or archives an
// agent in the same window.
//
// The compared set is deliberately still "active agents on this runtime": it is
// what installed clients send, and widening it would make every older client's
// request mismatch and 409 forever, leaving the runtime undeletable. Extra
// information for the dialog belongs in read-only fields, not in this set.
type unbindAgentsAndDeleteRuntimeRequest struct {
	ExpectedActiveAgentIDs []string `json:"expected_active_agent_ids"`
}

// UnbindAgentsAndDeleteRuntime is the confirmed delete entry point: unbind every
// user agent bound to the runtime, pause affected Autopilots, cancel active
// tasks, detach task history, hard-delete only the system agents, and finally
// delete the runtime row — all inside a single transaction so a partial failure
// never leaves a runtime half-torn-down.
//
// Before MUL-5559 this archived those agents and then hard-deleted the rows,
// destroying every conversation with them; the dialog said "archive", so what
// the user agreed to was not what happened. Now nothing of the user's is
// destroyed: the agents survive unbound and need a new runtime to run again.
//
// Transaction order follows the reference revoke flow in
// revokeAndRemoveMember (workspace_revoke.go) so the two paths share the same
// race-safety properties: the dispatcher can't claim a task whose runtime is
// about to vanish, and post-commit publish events emit the same
// task:cancelled → agent:status/autopilot:updated → daemon:register fan-out.
//
// The expected_active_agent_ids check is the load-bearing piece for the UX:
// the front-end snapshots the agent list when the dialog opens and presents
// the user a checkbox confirmation; if a teammate adds or archives an agent
// while that dialog is open, this endpoint refuses with
// runtime_delete_plan_changed and the latest list, so the user never confirms
// a stale plan.
//
// Served at POST /api/runtimes/:id/unbind-agents-and-delete and, for installed
// clients, the original /archive-agents-and-delete path.
func (h *Handler) UnbindAgentsAndDeleteRuntime(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	runtimeUUID, ok := parseUUIDOrBadRequest(w, runtimeID, "runtime_id")
	if !ok {
		return
	}

	var req unbindAgentsAndDeleteRuntimeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	expected, ok := parseExpectedActiveAgentIDs(req.ExpectedActiveAgentIDs)
	if !ok {
		writeError(w, http.StatusBadRequest, "expected_active_agent_ids must be a list of valid UUIDs")
		return
	}

	rt, member, ok := h.loadRuntimeByUUIDForRequest(w, r, obsmetrics.RuntimeLookupSourceRuntimeAPI, runtimeUUID)
	if !ok {
		return
	}
	wsID := uuidToString(rt.WorkspaceID)
	if !h.canEditRuntime(r, member, rt) {
		writeError(w, http.StatusForbidden, "you can only delete your own runtimes")
		return
	}
	if refuseConnectionManagedRuntime(w, r.Context(), h.DB, rt, "disconnect the provider to remove its runtime") {
		return
	}
	userID := uuidToString(member.UserID)

	profile, hasLiveProfile, err := runtimeLiveProfile(r.Context(), h.Queries, rt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check runtime profile")
		return
	}
	if hasLiveProfile {
		writeProfileInstanceDeleteRefusal(w, r.Context(), h.Queries, rt, profile, true)
		return
	}
	if rt.ProfileID.Valid {
		slog.Warn("deleting orphaned profile-backed runtime instance via cascade",
			"runtime_id", uuidToString(rt.ID),
			"profile_id", uuidToString(rt.ProfileID),
			"workspace_id", wsID,
			"deleted_by", userID)
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	// Lock the runtime row first. PostgreSQL's FK validation on
	// agent.runtime_id requires FOR KEY SHARE on the parent runtime row,
	// which conflicts with FOR UPDATE — so any concurrent INSERT or
	// UPDATE that would point a new/moved agent at this runtime now
	// blocks until our tx finishes. This is the "兜底" lock that keeps
	// new actives from appearing between our snapshot and our unbind.
	target, err := service.LockRuntimeTeardown(r.Context(), qtx, rt.ID)
	if err != nil {
		if !writeRuntimeTeardownBusy(w, err) {
			writeError(w, http.StatusInternalServerError, "failed to lock runtime dependencies")
		}
		return
	}

	// Compare the confirmed plan after freezing the active agent set.
	currentActive, err := qtx.ListActiveAgentsByRuntime(r.Context(), rt.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to enumerate active agents")
		return
	}
	if !activeAgentSetMatches(currentActive, expected) {
		// Refuse with the latest snapshot so the front-end can re-render
		// the dialog and force a fresh user confirmation. Reuses the
		// shared response helper but overrides the code to a planning
		// signal so the dialog can distinguish "you opened from a stale
		// page" from "the plan you confirmed just changed under you".
		body := h.runtimeHasActiveAgentsResponse(currentActive)
		body["code"] = "runtime_delete_plan_changed"
		body["error"] = "the active agent set changed; please review and confirm again."
		writeJSON(w, http.StatusConflict, body)
		return
	}

	// Single teardown, shared with the light DELETE path: unbind every user
	// agent (active and archived) plus their task history, cancel what was
	// running or queued, and hard-delete only the system agents. Nothing the
	// user configured is destroyed — the agents just need a new runtime.
	teardown, err := service.TeardownRuntime(r.Context(), qtx, target, service.RuntimeTeardownOptions{CancelNonTerminalTasks: true})
	if err != nil {
		if errors.Is(err, service.ErrRuntimeNotDrained) {
			slog.Error("runtime delete aborted: tasks not drained",
				"runtime_id", uuidToString(rt.ID), "error", err)
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": "the runtime still has tasks in flight; retry in a moment.",
				"code":  "runtime_delete_not_drained",
			})
			return
		}
		slog.Error("runtime delete teardown failed", "runtime_id", uuidToString(rt.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to unbind agents")
		return
	}

	// Finally delete the runtime row itself.
	if err := service.DeleteAgentRuntime(r.Context(), qtx, rt.ID); err != nil {
		slog.Error("runtime delete failed", "runtime_id", uuidToString(rt.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to delete runtime")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit transaction")
		return
	}
	h.NotifyRuntimeGone(uuidToString(rt.ID))

	h.publishRuntimeTeardown(r.Context(), teardown, wsID, userID)

	slog.Info("runtime deleted, agents unbound",
		"runtime_id", uuidToString(rt.ID),
		"deleted_by", userID,
		"agents_unbound", len(teardown.UnboundAgents),
		"tasks_cancelled", len(teardown.CancelledTasks),
		"autopilots_paused", len(teardown.PausedAutopilots),
	)

	writeJSON(w, http.StatusOK, map[string]any{
		"status":            "ok",
		"agents_unbound":    len(teardown.UnboundAgents),
		"tasks_cancelled":   len(teardown.CancelledTasks),
		"autopilots_paused": len(teardown.PausedAutopilots),
		// Deprecated mirror of agents_unbound: installed clients built against
		// the archive-and-delete contract read this key. The count is the same
		// set of agents; they are no longer archived.
		"agents_archived": len(teardown.UnboundAgents),
	})
}

// parseExpectedActiveAgentIDs validates the cascade endpoint's
// expected_active_agent_ids list. nil / empty is allowed (an empty set is a
// valid plan: "I confirmed there are no active agents" — the cascade then
// just deletes the runtime without unbinding an active agent). Returns ok=false on
// any malformed UUID so the handler responds 400 instead of silently
// matching a different set.
func parseExpectedActiveAgentIDs(raw []string) (map[string]struct{}, bool) {
	return parseExpectedUUIDIDs(raw)
}

// parseExpectedUUIDIDs validates a confirmation snapshot sent by a client.
// Duplicates intentionally collapse into one set member: the server compares
// the effect set, not its transport ordering.
func parseExpectedUUIDIDs(raw []string) (map[string]struct{}, bool) {
	out := make(map[string]struct{}, len(raw))
	for _, s := range raw {
		u, err := util.ParseUUID(s)
		if err != nil || !u.Valid {
			return nil, false
		}
		out[uuidToString(u)] = struct{}{}
	}
	return out, true
}

// activeAgentSetMatches reports whether the live set of active agents on the
// runtime matches the snapshot the front-end confirmed. Order-insensitive
// because the front-end may render in any order; size + membership is what
// matters for "did the plan change?".
func activeAgentSetMatches(current []db.Agent, expected map[string]struct{}) bool {
	return agentSetMatches(current, expected)
}

func agentSetMatches(current []db.Agent, expected map[string]struct{}) bool {
	if len(current) != len(expected) {
		return false
	}
	for _, a := range current {
		if _, ok := expected[uuidToString(a.ID)]; !ok {
			return false
		}
	}
	return true
}

func taskSetMatches(current []db.AgentTaskQueue, expected map[string]struct{}) bool {
	if len(current) != len(expected) {
		return false
	}
	for _, task := range current {
		if _, ok := expected[uuidToString(task.ID)]; !ok {
			return false
		}
	}
	return true
}
