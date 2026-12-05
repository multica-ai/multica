package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// MaxFallbackRuntimes caps the number of fallback entries configured on an agent.
const MaxFallbackRuntimes = 5

// FallbackRuntimeConfig represents a single ordered fallback entry persisted in
// agent.fallback_runtimes JSONB and exposed over the HTTP API.
type FallbackRuntimeConfig struct {
	RuntimeID     string  `json:"runtime_id"`
	Model         *string `json:"model,omitempty"`
	ThinkingLevel *string `json:"thinking_level,omitempty"`
	ServiceTier   *string `json:"service_tier,omitempty"`
}

// FallbackCandidate is one resolved target in an agent's execution chain:
// index 0 is the primary configuration, indices 1..N are fallback entries.
type FallbackCandidate struct {
	Index         int32
	RuntimeID     pgtype.UUID
	Model         string
	ThinkingLevel string
	ServiceTier   string
}

// FallbackAction classifies how a failed task should proceed with fallback routing.
type FallbackAction int

const (
	// FallbackNone keeps the failure terminal (or leaves non-fallback handling untouched).
	FallbackNone FallbackAction = iota
	// FallbackAfterRetryOnce allows one fast in-place retry on transient 5xx/network
	// failures before failing over to the next candidate.
	FallbackAfterRetryOnce
	// FallbackImmediate fails over immediately to the next healthy candidate.
	FallbackImmediate
)

// ParseFallbackRuntimes decodes agent.fallback_runtimes JSONB cleanly, always
// returning a non-nil slice.
func ParseFallbackRuntimes(raw []byte) []FallbackRuntimeConfig {
	if len(raw) == 0 {
		return []FallbackRuntimeConfig{}
	}
	var out []FallbackRuntimeConfig
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return []FallbackRuntimeConfig{}
	}
	return out
}

// BuildCandidateChain constructs the ordered [primary, fallback #1, ...] list
// for an agent. Invalid/unparseable fallback UUIDs are skipped defensively.
func BuildCandidateChain(agent db.Agent) []FallbackCandidate {
	chain := make([]FallbackCandidate, 0, 1+MaxFallbackRuntimes)
	chain = append(chain, FallbackCandidate{
		Index:         0,
		RuntimeID:     agent.RuntimeID,
		Model:         agent.Model.String,
		ThinkingLevel: agent.ThinkingLevel.String,
		ServiceTier:   agent.ServiceTier.String,
	})
	for i, entry := range ParseFallbackRuntimes(agent.FallbackRuntimes) {
		uid, err := util.ParseUUID(entry.RuntimeID)
		if err != nil || !uid.Valid {
			continue
		}
		var model, thinking, tier string
		if entry.Model != nil {
			model = *entry.Model
		}
		if entry.ThinkingLevel != nil {
			thinking = *entry.ThinkingLevel
		}
		if entry.ServiceTier != nil {
			tier = *entry.ServiceTier
		}
		chain = append(chain, FallbackCandidate{
			Index:         int32(i + 1),
			RuntimeID:     uid,
			Model:         model,
			ThinkingLevel: thinking,
			ServiceTier:   tier,
		})
	}
	return chain
}

// AgentPermitsRuntime reports whether runtimeID is either the agent's primary
// runtime or one of its configured fallback runtimes.
func AgentPermitsRuntime(agent db.Agent, runtimeID pgtype.UUID) bool {
	if !runtimeID.Valid {
		return false
	}
	if agent.RuntimeID.Valid && agent.RuntimeID == runtimeID {
		return true
	}
	for _, entry := range ParseFallbackRuntimes(agent.FallbackRuntimes) {
		uid, err := util.ParseUUID(entry.RuntimeID)
		if err == nil && uid == runtimeID {
			return true
		}
	}
	return false
}

// EffectiveTaskModel returns the model ID a task executes with, preserving
// fallback-level overrides (including empty string for "runtime default" when
// running on a fallback index > 0).
func EffectiveTaskModel(task db.AgentTaskQueue, agent db.Agent) string {
	if task.FallbackIndex > 0 {
		return task.Model.String
	}
	if task.Model.Valid && task.Model.String != "" {
		return task.Model.String
	}
	return agent.Model.String
}

func modelProviderPrefix(model string) string {
	idx := strings.IndexByte(model, '/')
	if idx <= 0 {
		return ""
	}
	return strings.ToLower(model[:idx])
}

// ClassifyFallbackAction maps a canonical task failure reason to the failover
// policy agreed upon for runtime/provider errors.
func ClassifyFallbackAction(reason string) FallbackAction {
	switch reason {
	case "",
		"manual",
		string(taskfailure.ReasonAgentBlocked),
		string(taskfailure.ReasonIterationLimit),
		string(taskfailure.ReasonAPIInvalidRequest),
		string(taskfailure.ReasonInvalidTaskIdentity),
		string(taskfailure.ReasonAgentContextOverflow),
		string(taskfailure.ReasonRuntimeAccessRevoked),
		string(taskfailure.ReasonProcessCleanupUnconfirmed),
		string(taskfailure.ReasonProcessCleanupBlocked),
		string(taskfailure.ReasonAgentProviderContentFilter):
		return FallbackNone

	case string(taskfailure.ReasonAgentProviderServerError),
		string(taskfailure.ReasonAgentProviderNetwork):
		return FallbackAfterRetryOnce

	case string(taskfailure.ReasonRuntimeOffline),
		string(taskfailure.ReasonRuntimeReconnectTimeout),
		string(taskfailure.ReasonRuntimeRecovery),
		string(taskfailure.ReasonRuntimeCLITimeout),
		string(taskfailure.ReasonEnvironmentPrepareFailed),
		string(taskfailure.ReasonLocalDirectoryMissing),
		string(taskfailure.ReasonTimeout),
		string(taskfailure.ReasonRuntimeAccessDenied),
		string(taskfailure.ReasonSkillBundleUnavailable),
		string(taskfailure.ReasonQueuedExpired),
		"codex_semantic_inactivity",
		string(taskfailure.ReasonAgentProviderAuthOrAccess),
		string(taskfailure.ReasonAgentProviderQuotaLimit),
		string(taskfailure.ReasonAgentProviderCapacityOrRateLimit),
		string(taskfailure.ReasonAgentProcessFailure),
		string(taskfailure.ReasonAgentEmptyOrUnparseableOutput),
		string(taskfailure.ReasonAgentTimeout),
		string(taskfailure.ReasonAgentMissingConfig),
		string(taskfailure.ReasonAgentModelNotFoundOrUnavailable),
		string(taskfailure.ReasonAgentRuntimeVersionUnsupported),
		string(taskfailure.ReasonAgentRuntimeMissingExecutable),
		string(taskfailure.ReasonAgentUnknown):
		return FallbackImmediate

	default:
		return FallbackNone
	}
}

// FallbackCircuitBreaker tracks per-(agent, runtime, model) failure cooldowns
// in memory so subsequent tasks route around unhealthy primary targets and
// automatically probe them again once the cooldown window expires.
type FallbackCircuitBreaker struct {
	mu        sync.RWMutex
	cooldowns map[string]time.Time
	nowFn     func() time.Time
}

// NewFallbackCircuitBreaker creates an initialized circuit breaker.
func NewFallbackCircuitBreaker() *FallbackCircuitBreaker {
	return &FallbackCircuitBreaker{
		cooldowns: make(map[string]time.Time),
		nowFn:     time.Now,
	}
}

func (b *FallbackCircuitBreaker) now() time.Time {
	if b != nil && b.nowFn != nil {
		return b.nowFn()
	}
	return time.Now()
}

func breakerKey(agentID, runtimeID, model string) string {
	return agentID + "|" + runtimeID + "|" + model
}

// CooldownDuration returns how long a candidate should cool down for a failure reason.
func CooldownDuration(reason string) time.Duration {
	switch reason {
	case string(taskfailure.ReasonAgentProviderAuthOrAccess),
		string(taskfailure.ReasonAgentProviderQuotaLimit),
		string(taskfailure.ReasonAgentModelNotFoundOrUnavailable),
		string(taskfailure.ReasonAgentMissingConfig),
		string(taskfailure.ReasonAgentRuntimeVersionUnsupported),
		string(taskfailure.ReasonAgentRuntimeMissingExecutable),
		string(taskfailure.ReasonRuntimeAccessDenied):
		return 15 * time.Minute

	case string(taskfailure.ReasonAgentProviderServerError),
		string(taskfailure.ReasonAgentProviderNetwork):
		return 3 * time.Minute

	case string(taskfailure.ReasonAgentProviderCapacityOrRateLimit),
		string(taskfailure.ReasonAgentProcessFailure),
		string(taskfailure.ReasonAgentEmptyOrUnparseableOutput),
		string(taskfailure.ReasonAgentTimeout),
		string(taskfailure.ReasonTimeout),
		string(taskfailure.ReasonEnvironmentPrepareFailed),
		string(taskfailure.ReasonRuntimeCLITimeout),
		string(taskfailure.ReasonLocalDirectoryMissing),
		string(taskfailure.ReasonRuntimeOffline),
		string(taskfailure.ReasonRuntimeReconnectTimeout),
		string(taskfailure.ReasonRuntimeRecovery),
		string(taskfailure.ReasonSkillBundleUnavailable),
		string(taskfailure.ReasonQueuedExpired),
		"codex_semantic_inactivity",
		string(taskfailure.ReasonAgentUnknown):
		return 5 * time.Minute

	default:
		return 0
	}
}

// RecordFailure places (agentID, runtimeID, model) into cooldown when the reason
// warrants avoiding it on subsequent dispatches.
func (b *FallbackCircuitBreaker) RecordFailure(agentID, runtimeID, model, reason string) {
	if b == nil || agentID == "" || runtimeID == "" {
		return
	}
	d := CooldownDuration(reason)
	if d <= 0 {
		return
	}
	until := b.now().Add(d)
	k := breakerKey(agentID, runtimeID, model)
	b.mu.Lock()
	if existing, ok := b.cooldowns[k]; !ok || until.After(existing) {
		b.cooldowns[k] = until
	}
	b.mu.Unlock()
}

// RecordSuccess clears any active cooldown for (agentID, runtimeID, model).
func (b *FallbackCircuitBreaker) RecordSuccess(agentID, runtimeID, model string) {
	if b == nil || agentID == "" || runtimeID == "" {
		return
	}
	k := breakerKey(agentID, runtimeID, model)
	b.mu.Lock()
	delete(b.cooldowns, k)
	b.mu.Unlock()
}

// IsCoolingDown reports whether (agentID, runtimeID, model) is currently in a
// cooldown window. Expired entries are cleared lazily (half-open auto-recovery).
func (b *FallbackCircuitBreaker) IsCoolingDown(agentID, runtimeID, model string, now time.Time) bool {
	if b == nil || agentID == "" || runtimeID == "" {
		return false
	}
	k := breakerKey(agentID, runtimeID, model)
	b.mu.RLock()
	until, ok := b.cooldowns[k]
	b.mu.RUnlock()
	if !ok {
		return false
	}
	if !now.Before(until) {
		b.mu.Lock()
		if cur, still := b.cooldowns[k]; still && !now.Before(cur) {
			delete(b.cooldowns, k)
		}
		b.mu.Unlock()
		return false
	}
	return true
}

// IsRuntimeHealthyForCandidate checks runtime authorization, online status,
// and heartbeat freshness (aligned with ClaimAgentTask's freshness gate).
func IsRuntimeHealthyForCandidate(rt db.AgentRuntime, agent db.Agent, now time.Time) bool {
	if !runtimeVerdict(rt, agent).Ready() {
		return false
	}
	lastSeen := rt.UpdatedAt.Time
	if rt.LastSeenAt.Valid {
		lastSeen = rt.LastSeenAt.Time
	}
	if lastSeen.IsZero() {
		return false
	}
	maxAge := time.Duration(RuntimeClaimFreshnessSeconds) * time.Second
	return now.Sub(lastSeen) <= maxAge
}

// SelectEnqueueCandidateFromMap picks the first healthy, authorized, non-cooling
// candidate in the agent's chain. When fallbackIndex > 0, it also returns the
// reason string ("primary_unavailable" or "primary_cooling_down").
func SelectEnqueueCandidateFromMap(
	agent db.Agent,
	runtimesByID map[string]db.AgentRuntime,
	breaker *FallbackCircuitBreaker,
	now time.Time,
) (FallbackCandidate, string) {
	chain := BuildCandidateChain(agent)
	if len(chain) <= 1 {
		return chain[0], ""
	}

	agentID := util.UUIDToString(agent.ID)
	primary := chain[0]
	primaryHealthy := false
	primaryCooling := false
	if primary.RuntimeID.Valid {
		if rt, ok := runtimesByID[util.UUIDToString(primary.RuntimeID)]; ok {
			primaryHealthy = IsRuntimeHealthyForCandidate(rt, agent, now)
		}
		if primaryHealthy {
			primaryCooling = breaker.IsCoolingDown(agentID, util.UUIDToString(primary.RuntimeID), primary.Model, now)
		}
	}

	var firstHealthy *FallbackCandidate
	for i := range chain {
		cand := chain[i]
		if !cand.RuntimeID.Valid {
			continue
		}
		rid := util.UUIDToString(cand.RuntimeID)
		rt, ok := runtimesByID[rid]
		if !ok || !IsRuntimeHealthyForCandidate(rt, agent, now) {
			continue
		}
		if firstHealthy == nil {
			c := cand
			firstHealthy = &c
		}
		if breaker.IsCoolingDown(agentID, rid, cand.Model, now) {
			continue
		}
		if cand.Index == 0 {
			return cand, ""
		}
		if primaryHealthy && primaryCooling {
			return cand, "primary_cooling_down"
		}
		return cand, "primary_unavailable"
	}

	if firstHealthy != nil {
		if firstHealthy.Index > 0 {
			return *firstHealthy, "primary_unavailable"
		}
		return *firstHealthy, ""
	}
	return primary, ""
}

// SelectNextFailoverCandidateFromMap selects the next healthy, authorized
// candidate strictly after currentIndex in the agent's fallback chain.
func SelectNextFailoverCandidateFromMap(
	agent db.Agent,
	runtimesByID map[string]db.AgentRuntime,
	breaker *FallbackCircuitBreaker,
	currentIndex int32,
	now time.Time,
) (FallbackCandidate, bool) {
	chain := BuildCandidateChain(agent)
	if len(chain) <= 1 {
		return FallbackCandidate{}, false
	}
	agentID := util.UUIDToString(agent.ID)
	var firstHealthy *FallbackCandidate
	for _, cand := range chain {
		if cand.Index <= currentIndex || !cand.RuntimeID.Valid {
			continue
		}
		rid := util.UUIDToString(cand.RuntimeID)
		rt, ok := runtimesByID[rid]
		if !ok || !IsRuntimeHealthyForCandidate(rt, agent, now) {
			continue
		}
		if firstHealthy == nil {
			c := cand
			firstHealthy = &c
		}
		if !breaker.IsCoolingDown(agentID, rid, cand.Model, now) {
			return cand, true
		}
	}
	if firstHealthy != nil {
		return *firstHealthy, true
	}
	return FallbackCandidate{}, false
}

func loadAgentCandidateRuntimes(ctx context.Context, lookup RuntimeLookup, agent db.Agent) (map[string]db.AgentRuntime, error) {
	chain := BuildCandidateChain(agent)
	seen := make(map[string]struct{}, len(chain))
	ids := make([]pgtype.UUID, 0, len(chain))
	for _, cand := range chain {
		if !cand.RuntimeID.Valid {
			continue
		}
		key := util.UUIDToString(cand.RuntimeID)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		ids = append(ids, cand.RuntimeID)
	}
	if len(ids) == 0 {
		return map[string]db.AgentRuntime{}, nil
	}
	return lookup.GetMany(ctx, ids)
}

func (s *TaskService) fallbackBreaker() *FallbackCircuitBreaker {
	if s != nil && s.FallbackBreaker != nil {
		return s.FallbackBreaker
	}
	return nil
}

// ResolveEnqueueCandidate selects the initial target candidate for a new task.
// When the agent has no fallback runtimes configured, it returns primary
// immediately with zero database overhead.
func (s *TaskService) ResolveEnqueueCandidate(ctx context.Context, q *db.Queries, agent db.Agent) (FallbackCandidate, string) {
	chain := BuildCandidateChain(agent)
	if s == nil || q == nil || len(chain) <= 1 {
		return chain[0], ""
	}
	lookup := RuntimeLookup{Queries: q, Metrics: s.Metrics, Source: obsmetrics.RuntimeLookupSourceTask}
	runtimesByID, err := loadAgentCandidateRuntimes(ctx, lookup, agent)
	if err != nil {
		return chain[0], ""
	}
	now := time.Now()
	if b := s.fallbackBreaker(); b != nil {
		now = b.now()
	}
	return SelectEnqueueCandidateFromMap(agent, runtimesByID, s.fallbackBreaker(), now)
}

func (s *TaskService) recordTaskSuccessForBreaker(ctx context.Context, task db.AgentTaskQueue) {
	b := s.fallbackBreaker()
	if b == nil || !task.RuntimeID.Valid {
		return
	}
	model := task.Model.String
	if task.FallbackIndex == 0 && (!task.Model.Valid || task.Model.String == "") {
		if agent, err := s.Queries.GetAgent(ctx, task.AgentID); err == nil {
			model = agent.Model.String
		}
	}
	b.RecordSuccess(util.UUIDToString(task.AgentID), util.UUIDToString(task.RuntimeID), model)
}

type failureRecoveryMode int

const (
	recoveryNone failureRecoveryMode = iota
	recoveryInPlaceRetry
	recoveryFallback
)

type taskFailureRecoveryPlan struct {
	mode              failureRecoveryMode
	overlay           runtimeMCPOverlayData
	fireAt            pgtype.Timestamptz
	maxAttempts       pgtype.Int4
	fallbackCandidate FallbackCandidate
	fallbackReason    string
	forceFreshSession bool
}

func candidateTaskEligibility(t db.AgentTaskQueue) bool {
	return !t.AutopilotRunID.Valid &&
		!IsTriageTask(t) &&
		(t.IssueID.Valid || t.ChatSessionID.Valid || t.DocID.Valid || isSourceContextQuickCreateTask(t))
}

// planTaskFailureRecovery computes whether a failed task should perform an
// in-place retry, fail over to the next fallback candidate, or settle terminally.
func (s *TaskService) planTaskFailureRecovery(
	ctx context.Context,
	parent db.AgentTaskQueue,
	failureReason, errMsg string,
	noToolCallsStarted bool,
) (taskFailureRecoveryPlan, error) {
	var plan taskFailureRecoveryPlan
	if errMsg != "" && !noToolCallsStarted && taskfailure.IsTraePromptStreamDisconnect(errMsg) {
		return plan, nil
	}

	agent, agentErr := s.Queries.GetAgent(ctx, parent.AgentID)
	effectiveModel := parent.Model.String
	if agentErr == nil {
		effectiveModel = EffectiveTaskModel(parent, agent)
	}
	if b := s.fallbackBreaker(); b != nil && parent.RuntimeID.Valid {
		b.RecordFailure(
			util.UUIDToString(parent.AgentID),
			util.UUIDToString(parent.RuntimeID),
			effectiveModel,
			failureReason,
		)
	}

	if !candidateTaskEligibility(parent) {
		return plan, nil
	}

	var chain []FallbackCandidate
	if agentErr == nil {
		chain = BuildCandidateChain(agent)
	}

	// Fast-path: no fallback chain configured -> preserve 100% existing retry behavior.
	if len(chain) <= 1 {
		if !retryEligible(failureReason, parent) {
			return plan, nil
		}
		plan.mode = recoveryInPlaceRetry
		plan.maxAttempts = pgtype.Int4{Int32: retryAttemptCeiling(failureReason, parent.MaxAttempts), Valid: true}
		if delay := retryDelayForAttempt(failureReason, parent.Attempt); delay > 0 {
			plan.fireAt = pgtype.Timestamptz{Time: time.Now().Add(delay), Valid: true}
		}
		if agentErr == nil {
			overlay, oerr := s.buildRuntimeMCPOverlay(ctx, parent.OriginatorUserID, agent)
			if oerr != nil {
				return taskFailureRecoveryPlan{}, oerr
			}
			plan.overlay = overlay
		}
		return plan, nil
	}

	action := ClassifyFallbackAction(failureReason)
	if action == FallbackNone {
		return plan, nil
	}

	if action == FallbackAfterRetryOnce && parent.Attempt < 2 && parent.MaxAttempts > 1 {
		plan.mode = recoveryInPlaceRetry
		plan.maxAttempts = pgtype.Int4{Int32: 2, Valid: true}
		overlay, oerr := s.buildRuntimeMCPOverlay(ctx, parent.OriginatorUserID, agent)
		if oerr != nil {
			return taskFailureRecoveryPlan{}, oerr
		}
		plan.overlay = overlay
		return plan, nil
	}

	runtimesByID, err := loadAgentCandidateRuntimes(ctx, s.runtimeLookup(), agent)
	if err == nil {
		now := time.Now()
		if b := s.fallbackBreaker(); b != nil {
			now = b.now()
		}
		if next, ok := SelectNextFailoverCandidateFromMap(agent, runtimesByID, s.fallbackBreaker(), parent.FallbackIndex, now); ok {
			forceFresh := next.RuntimeID != parent.RuntimeID
			if !forceFresh {
				nextProv := modelProviderPrefix(next.Model)
				prevProv := modelProviderPrefix(effectiveModel)
				if nextProv != "" && prevProv != "" && nextProv != prevProv {
					forceFresh = true
				}
			}
			overlay, oerr := s.buildRuntimeMCPOverlay(ctx, parent.OriginatorUserID, agent)
			if oerr != nil {
				return taskFailureRecoveryPlan{}, oerr
			}
			plan.mode = recoveryFallback
			plan.overlay = overlay
			plan.fallbackCandidate = next
			plan.fallbackReason = failureReason
			plan.forceFreshSession = forceFresh
			plan.maxAttempts = pgtype.Int4{Int32: 2, Valid: true}
			return plan, nil
		}
	}

	// All fallback candidates are unavailable or exhausted; if the failure is
	// runtime_offline, keep the existing deferred reconnect retry on the last
	// runtime so transient disconnects still recover when the machine returns.
	if failureReason == string(taskfailure.ReasonRuntimeOffline) && retryEligible(failureReason, parent) {
		plan.mode = recoveryInPlaceRetry
		plan.maxAttempts = pgtype.Int4{Int32: retryAttemptCeiling(failureReason, parent.MaxAttempts), Valid: true}
		plan.fireAt = pgtype.Timestamptz{Time: time.Now().Add(runtimeOfflineRetryDeferral), Valid: true}
		overlay, oerr := s.buildRuntimeMCPOverlay(ctx, parent.OriginatorUserID, agent)
		if oerr != nil {
			return taskFailureRecoveryPlan{}, oerr
		}
		plan.overlay = overlay
	}
	return plan, nil
}

func (s *TaskService) createRecoveryChildInTx(
	ctx context.Context,
	qtx *db.Queries,
	parent db.AgentTaskQueue,
	plan taskFailureRecoveryPlan,
) (*db.AgentTaskQueue, error) {
	if plan.mode == recoveryNone {
		return nil, nil
	}
	if _, err := qtx.LockAgentForTaskEnqueue(ctx, parent.AgentID); err != nil {
		return nil, err
	}
	var child db.AgentTaskQueue
	var err error
	switch plan.mode {
	case recoveryInPlaceRetry:
		child, err = qtx.CreateRetryTask(ctx, db.CreateRetryTaskParams{
			NewTaskID:            dbid.NewV7(),
			ID:                   parent.ID,
			FireAt:               plan.fireAt,
			MaxAttempts:          plan.maxAttempts,
			RuntimeMcpOverlay:    plan.overlay.Overlay,
			RuntimeConnectedApps: plan.overlay.ConnectedApps,
		})
	case recoveryFallback:
		cand := plan.fallbackCandidate
		child, err = qtx.CreateFallbackTask(ctx, db.CreateFallbackTaskParams{
			NewTaskID:            dbid.NewV7(),
			ParentID:             parent.ID,
			RuntimeID:            cand.RuntimeID,
			ForceFreshSession:    plan.forceFreshSession,
			MaxAttempts:          plan.maxAttempts,
			RuntimeMcpOverlay:    plan.overlay.Overlay,
			RuntimeConnectedApps: plan.overlay.ConnectedApps,
			Model:                pgtype.Text{String: cand.Model, Valid: cand.Model != ""},
			ThinkingLevel:        pgtype.Text{String: cand.ThinkingLevel, Valid: cand.ThinkingLevel != ""},
			ServiceTier:          pgtype.Text{String: cand.ServiceTier, Valid: cand.ServiceTier != ""},
			FallbackIndex:        cand.Index,
			FallbackReason:       pgtype.Text{String: plan.fallbackReason, Valid: plan.fallbackReason != ""},
		})
	}
	if err != nil {
		return nil, err
	}
	transferErr := transferPendingSourceContextToRetry(ctx, qtx, parent, child)
	if errors.Is(transferErr, pgx.ErrNoRows) {
		deleted, deleteErr := qtx.DeleteUnstartedQuickCreateRetryTask(ctx, child.ID)
		if deleteErr != nil || deleted != 1 {
			return nil, fmt.Errorf("discard source context retry without attach authority: changed=%d: %w", deleted, deleteErr)
		}
		slog.Info("task recovery skipped: source context already transferred or attached",
			"task_id", util.UUIDToString(parent.ID),
			"child_task_id", util.UUIDToString(child.ID),
		)
		return nil, nil
	}
	if transferErr != nil {
		return nil, fmt.Errorf("transfer pending source context to retry: %w", transferErr)
	}
	if err := qtx.CopyChannelTaskDelivery(ctx, db.CopyChannelTaskDeliveryParams{
		ChildTaskID: child.ID, ParentTaskID: parent.ID,
	}); err != nil {
		return nil, fmt.Errorf("copy retry channel delivery: %w", err)
	}
	return &child, nil
}
