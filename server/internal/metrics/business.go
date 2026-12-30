package metrics

import (
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
	"github.com/prometheus/client_golang/prometheus"
)

var taskDurationBuckets = []float64{1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1200, 3600, 7200}

var chatClaimResumeQueryDurationBuckets = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

var runtimeSweepStageDurationBuckets = []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 15, 30, 60}

const (
	RuntimeSweepStageLiveness                 = "runtime_liveness"
	RuntimeSweepStageOfflineTasks             = "offline_runtime_tasks"
	RuntimeSweepStageReconnectRetries         = "runtime_reconnect_retries"
	RuntimeSweepStageStaleTasks               = "stale_tasks"
	RuntimeSweepStageQueuedExpiry             = "queued_task_expiry"
	RuntimeSweepStageDelegatedFailureRecovery = "delegated_failure_recovery"
	RuntimeSweepStageDeferredChatFinalization = "deferred_chat_finalize"
	RuntimeSweepStageGC                       = "runtime_gc"

	RuntimeGCSkipEligibilityChanged = "eligibility_changed"
	RuntimeGCSkipNonTerminalTask    = "non_terminal_task"
	RuntimeGCSkipWorkspaceMismatch  = "workspace_mismatch"
	RuntimeGCSkipDependencyBusy     = "dependency_busy"
)

type activeTaskLabels struct {
	source      string
	runtimeMode string
}

type BusinessMetrics struct {
	taskEnqueued      *prometheus.CounterVec
	taskDispatched    *prometheus.CounterVec
	taskStarted       *prometheus.CounterVec
	taskTerminal      *prometheus.CounterVec
	taskFailed        *prometheus.CounterVec
	taskQueueWait     *prometheus.HistogramVec
	taskClaimableWait *prometheus.HistogramVec
	taskRunSeconds    *prometheus.HistogramVec
	taskTotalSeconds  *prometheus.HistogramVec
	taskInProgress    *prometheus.GaugeVec
	taskIterations    *prometheus.HistogramVec
	// taskClaimDecision counts claim-path decisions by the poll path that
	// made them, the outcome, and the reason; one increment per claim
	// attempt or per poll-level decision that never enters a claim attempt.
	// See the funnel in internal/service/task_claim_decision.go and the
	// prewarm table below.
	taskClaimDecision *prometheus.CounterVec

	llmTokens         *prometheus.CounterVec
	llmCostUSD        *prometheus.CounterVec
	llmUnpricedTokens *prometheus.CounterVec
	llmRequests       *prometheus.CounterVec

	taskQueuedExpired              *prometheus.CounterVec
	taskLeaseExpired               *prometheus.CounterVec
	chatClaimSessionFallbackNeeded prometheus.Counter
	chatClaimSessionFallbackResult *prometheus.CounterVec
	chatClaimResumeQueryDuration   *prometheus.HistogramVec
	runtimeSweepStageDuration      *prometheus.HistogramVec
	runtimeSweepCandidateRows      *prometheus.CounterVec
	runtimeSweepRowsChanged        *prometheus.CounterVec
	runtimeGCDeleted               prometheus.Counter
	runtimeGCFailed                prometheus.Counter
	runtimeGCSkipped               *prometheus.CounterVec
	entitlementConfigError         prometheus.Counter
	entitlementCache               *prometheus.CounterVec
	entitlementRefresh             *prometheus.CounterVec
	entitlementRefreshDuration     *prometheus.HistogramVec
	entitlementDecision            *prometheus.CounterVec
	entitlementVersionRegression   prometheus.Counter
	autopilotQuotaDecision         *prometheus.CounterVec
	storageQuotaSum                *prometheus.CounterVec
	storageQuotaSumDuration        *prometheus.HistogramVec
	storageQuotaDecision           *prometheus.CounterVec
	apiRateLimitDecision           *prometheus.CounterVec

	// agentRuntimeLookup counts logical agent_runtime lookups by product
	// source — one increment per requested runtime id, whether that id was
	// resolved by its own point read or as one element of a batch query, so
	// the counter is a lookup rate and NOT a database-query QPS. Point reads
	// share one SQL fingerprint and batch reads use another; this counter adds
	// the product-source attribution that neither query shape exposes on its
	// own, including daemon heartbeats, browser polling, and readiness gates.
	// See labels.go for the closed enum.
	agentRuntimeLookup            *prometheus.CounterVec
	issueMetadataMutation         *prometheus.CounterVec
	issueMetadataMutationDuration *prometheus.HistogramVec
	// taskSupplementClaim counts daemon supplement claims by how they were
	// answered, so the share served without a database read is visible
	// (MUL-10995).
	taskSupplementClaim *prometheus.CounterVec
	// The issue PR list read and the GitHub snapshot refreshes it drives
	// (MUL-11316): how many reads find no PR, how many refreshes a read asks
	// for, and how many refreshes change what a card shows.
	issuePullRequestList        *prometheus.CounterVec
	githubPRSnapshotViewRefresh prometheus.Counter
	githubPRSnapshotRefresh     *prometheus.CounterVec
	// taskMessageBatchRows is the message count of each transcript batch a
	// run reports, by daemon minor version and by the flush interval the
	// daemon used (MUL-11279). Its _count is the report rate, which that
	// interval drives; _sum / _count is how many messages each report carries.
	taskMessageBatchRows *prometheus.HistogramVec
	// taskTranscriptReads counts transcript reads by calling client and by how
	// long ago the run ended (MUL-10964).
	taskTranscriptReads *prometheus.CounterVec
	// taskMessageLateReport is how long after its run ended a transcript batch
	// arrived. The server drops the ones past its closing time, so the buckets
	// above it count lost batches.
	taskMessageLateReport prometheus.Histogram
	// daemonHTTPHeartbeatRuntimes is the runtime count of each HTTP heartbeat
	// request, by the reason the daemon gave for not using its WebSocket
	// heartbeat (MUL-11328). Its _count is the request rate, its _sum the
	// runtime beats those requests carry.
	daemonHTTPHeartbeatRuntimes *prometheus.HistogramVec

	activeMu    sync.Mutex
	activeTasks map[string]activeTaskLabels

	// PR3 funnel / community / commercial counters. See business_events.go
	// for the field-level docs and labels.
	events *businessEventMetrics
}

func NewBusinessMetrics() *BusinessMetrics {
	validateBusinessMetricLabels()
	m := &BusinessMetrics{
		taskEnqueued: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "enqueued_total",
			Help:      "Total agent tasks enqueued.",
		}, metricLabels("multica_agent_task_enqueued_total")),
		taskDispatched: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "dispatched_total",
			Help:      "Total agent tasks dispatched to a runtime.",
		}, metricLabels("multica_agent_task_dispatched_total")),
		taskStarted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "started_total",
			Help:      "Total agent tasks that reached running state.",
		}, metricLabels("multica_agent_task_started_total")),
		taskTerminal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "terminal_total",
			Help:      "Total agent tasks that reached a terminal state.",
		}, metricLabels("multica_agent_task_terminal_total")),
		taskFailed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "failed_total",
			Help:      "Total failed agent tasks by canonical failure reason.",
		}, metricLabels("multica_agent_task_failed_total")),
		taskQueueWait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "queue_wait_seconds",
			Help:      "Time agent tasks spent queued before dispatch.",
			Buckets:   taskDurationBuckets,
		}, metricLabels("multica_agent_task_queue_wait_seconds")),
		taskClaimableWait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "claimable_wait_seconds",
			Help:      "Time from an agent task's scheduled claimability (creation or fire_at) to dispatch.",
			Buckets:   taskDurationBuckets,
		}, metricLabels("multica_agent_task_claimable_wait_seconds")),
		taskRunSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "run_seconds",
			Help:      "Time agent tasks spent running before a terminal state.",
			Buckets:   taskDurationBuckets,
		}, metricLabels("multica_agent_task_run_seconds")),
		taskTotalSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "total_seconds",
			Help:      "Total time from agent task creation to terminal state.",
			Buckets:   taskDurationBuckets,
		}, metricLabels("multica_agent_task_total_seconds")),
		taskInProgress: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "in_progress",
			Help:      "Current agent tasks dispatched by this process and not yet terminal.",
		}, metricLabels("multica_agent_task_in_progress")),
		taskIterations: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "iteration_count",
			Help:      "Retry attempt count observed when an agent task reaches a terminal state.",
			Buckets:   []float64{1, 2, 3, 4, 5, 10},
		}, metricLabels("multica_agent_task_iteration_count")),
		taskClaimDecision: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "agent_task",
			Name:      "claim_decision_total",
			Help:      "Claim decisions by claim path, outcome, and reason; one increment per claim attempt or per poll-level decision that never enters a claim attempt.",
		}, metricLabels("multica_agent_task_claim_decision_total")),
		llmTokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "llm",
			Name:      "tokens_total",
			Help:      "Total priced LLM tokens by provider, model, token type, runtime mode, and task source.",
		}, metricLabels("multica_llm_tokens_total")),
		llmCostUSD: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "llm",
			Name:      "cost_usd_total",
			Help:      "Total estimated priced LLM token cost in USD.",
		}, metricLabels("multica_llm_cost_usd_total")),
		llmUnpricedTokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "llm",
			Name:      "unpriced_tokens_total",
			Help:      "Total LLM tokens for model aliases without a fixed TSR price.",
		}, metricLabels("multica_llm_unpriced_tokens_total")),
		llmRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "llm",
			Name:      "request_total",
			Help:      "Total task usage reports by normalized LLM provider and model.",
		}, metricLabels("multica_llm_request_total")),
		taskQueuedExpired: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "task",
			Name:      "queued_expired_total",
			Help:      "Total queued tasks expired by the scheduler.",
		}, metricLabels("multica_task_queued_expired_total")),
		taskLeaseExpired: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "task",
			Name:      "lease_expired_total",
			Help:      "Total dispatched or running task leases expired by the scheduler.",
		}, metricLabels("multica_task_lease_expired_total")),
		chatClaimSessionFallbackNeeded: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "chat_claim",
			Name:      "session_fallback_needed_total",
			Help:      "Total chat claims whose session pointer lacked a provider session or workdir.",
		}),
		chatClaimSessionFallbackResult: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "chat_claim",
			Name:      "session_fallback_result_total",
			Help:      "Total chat-claim session fallback query results (hit, miss, or error).",
		}, metricLabels("multica_chat_claim_session_fallback_result_total")),
		chatClaimResumeQueryDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "chat_claim",
			Name:      "resume_query_duration_seconds",
			Help:      "Duration of chat-claim resume-history queries by fixed query name.",
			Buckets:   chatClaimResumeQueryDurationBuckets,
		}, metricLabels("multica_chat_claim_resume_query_duration_seconds")),
		runtimeSweepStageDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica",
			Subsystem: "runtime_sweeper",
			Name:      "stage_duration_seconds",
			Help:      "Duration of each runtime maintenance sweeper stage.",
			Buckets:   runtimeSweepStageDurationBuckets,
		}, metricLabels("multica_runtime_sweeper_stage_duration_seconds")),
		runtimeSweepCandidateRows: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "runtime_sweeper",
			Name:      "candidate_rows_total",
			Help:      "Total candidate rows returned to or examined by the application in each runtime maintenance sweeper stage.",
		}, metricLabels("multica_runtime_sweeper_candidate_rows_total")),
		runtimeSweepRowsChanged: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "runtime_sweeper",
			Name:      "rows_changed_total",
			Help:      "Total rows whose persisted maintenance state changed in each runtime sweeper stage.",
		}, metricLabels("multica_runtime_sweeper_rows_changed_total")),
		runtimeGCDeleted: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "runtime_gc",
			Name:      "deleted_total",
			Help:      "Total stale offline runtimes safely deleted by garbage collection.",
		}),
		runtimeGCFailed: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "runtime_gc",
			Name:      "failed_total",
			Help:      "Total runtime garbage-collection operations that failed.",
		}),
		runtimeGCSkipped: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica",
			Subsystem: "runtime_gc",
			Name:      "skipped_total",
			Help:      "Total runtime garbage-collection candidates safely skipped by reason.",
		}, metricLabels("multica_runtime_gc_skipped_total")),
		entitlementConfigError: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "entitlement", Name: "config_error_total",
			Help: "Total startup failures caused by a malformed Multica Cloud URL for entitlement policy.",
		}),
		entitlementCache: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "entitlement", Name: "cache_total",
			Help: "Total entitlement cache outcomes.",
		}, metricLabels("multica_entitlement_cache_total")),
		entitlementRefresh: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "entitlement", Name: "refresh_total",
			Help: "Total entitlement refresh outcomes.",
		}, metricLabels("multica_entitlement_refresh_total")),
		entitlementRefreshDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica", Subsystem: "entitlement", Name: "refresh_duration_seconds",
			Help: "Duration of entitlement refreshes.", Buckets: chatClaimResumeQueryDurationBuckets,
		}, metricLabels("multica_entitlement_refresh_duration_seconds")),
		entitlementDecision: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "entitlement", Name: "decision_total",
			Help: "Total entitlement decisions by bounded gate, action, and reason.",
		}, metricLabels("multica_entitlement_decision_total")),
		entitlementVersionRegression: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "entitlement", Name: "version_regression_total",
			Help: "Total rejected entitlement subscription-version regressions.",
		}),
		autopilotQuotaDecision: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "autopilot_quota", Name: "decision_total",
			Help: "Total autopilot quota admission outcomes.",
		}, metricLabels("multica_autopilot_quota_decision_total")),
		storageQuotaSum: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "storage_quota", Name: "sum_total",
			Help: "Total attachment storage usage sums by source and result (ok, timeout, error).",
		}, metricLabels("multica_storage_quota_sum_total")),
		storageQuotaSumDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica", Subsystem: "storage_quota", Name: "sum_duration_seconds",
			Help: "Duration of attachment storage usage sums.", Buckets: chatClaimResumeQueryDurationBuckets,
		}, metricLabels("multica_storage_quota_sum_duration_seconds")),
		storageQuotaDecision: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "storage_quota", Name: "decision_total",
			Help: "Total attachment storage limit outcomes.",
		}, metricLabels("multica_storage_quota_decision_total")),
		apiRateLimitDecision: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "api_rate_limit", Name: "decision_total",
			Help: "Total API rate limit decisions by caller class and decision.",
		}, metricLabels("multica_api_rate_limit_decision_total")),
		agentRuntimeLookup: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "agent_runtime", Name: "lookup_total",
			Help: "Total logical agent_runtime lookups by product source and outcome (one per requested id, not per SQL query).",
		}, metricLabels("multica_agent_runtime_lookup_total")),
		issueMetadataMutation: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "issue_metadata", Name: "mutation_total",
			Help: "Total issue metadata mutation attempts by operation and bounded result.",
		}, metricLabels("multica_issue_metadata_mutation_total")),
		issueMetadataMutationDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica", Subsystem: "issue_metadata", Name: "mutation_duration_seconds",
			Help: "Duration of issue metadata database work by operation and bounded result, including fallback reads after conditional no-ops.", Buckets: chatClaimResumeQueryDurationBuckets,
		}, metricLabels("multica_issue_metadata_mutation_duration_seconds")),
		taskSupplementClaim: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "task_supplement", Name: "claim_total",
			Help: "Total daemon supplement claims by result: gate_hit (answered without a database read), empty (read found nothing), claimed.",
		}, metricLabels("multica_task_supplement_claim_total")),
		issuePullRequestList: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "issue_pull_request", Name: "list_total",
			Help: "Total issue pull request list responses by result: empty (no linked PR) or non_empty.",
		}, metricLabels("multica_issue_pull_request_list_total")),
		githubPRSnapshotViewRefresh: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "github_pr_snapshot", Name: "view_refresh_total",
			Help: "Total GitHub PR snapshot refreshes requested by issue pull request list reads.",
		}),
		githubPRSnapshotRefresh: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "github_pr_snapshot", Name: "refresh_total",
			Help: "Total GitHub PR snapshot refresh results: changed, unchanged, or head_mismatch per PR row written; failed per failed fetch or write.",
		}, metricLabels("multica_github_pr_snapshot_refresh_total")),
		taskMessageBatchRows: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica", Subsystem: "task_message", Name: "batch_rows",
			Help:    "Messages per transcript batch a run reports, by the reporting daemon's major.minor version and flush tier.",
			Buckets: taskMessageBatchRowBuckets,
		}, metricLabels("multica_task_message_batch_rows")),
		taskTranscriptReads: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "multica", Subsystem: "task_transcript", Name: "reads_total",
			Help: "Total run transcript reads by calling client and by how long ago the run ended: running, or the shortest of 1h, 1d, 2d, 7d, 14d, 30d and 90d that covers it, or older.",
		}, metricLabels("multica_task_transcript_reads_total")),
		taskMessageLateReport: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "multica", Subsystem: "task_message", Name: "late_report_seconds",
			Help:    "How long after its run ended a transcript batch was reported. Batches later than an hour are dropped.",
			Buckets: []float64{1, 10, 30, 60, 300, 900, 3600, 6 * 3600, 24 * 3600, 7 * 24 * 3600},
		}),
		daemonHTTPHeartbeatRuntimes: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "multica", Subsystem: "daemon", Name: "http_heartbeat_runtimes",
			Help:    "Runtimes per HTTP heartbeat request, by the reason the daemon gave for using HTTP instead of its WebSocket heartbeat (unknown for daemons that do not report one).",
			Buckets: daemonHTTPHeartbeatRuntimeBuckets,
		}, metricLabels("multica_daemon_http_heartbeat_runtimes")),
		activeTasks: map[string]activeTaskLabels{},
		events:      newBusinessEventMetrics(),
	}
	m.prewarmFailureReasons()
	m.prewarmClaimDecisions()
	for _, reason := range []string{RuntimeGCSkipEligibilityChanged, RuntimeGCSkipNonTerminalTask, RuntimeGCSkipWorkspaceMismatch, RuntimeGCSkipDependencyBusy} {
		m.runtimeGCSkipped.WithLabelValues(reason).Add(0)
	}
	// Prewarm the full source x result grid (45 series) so a source that has
	// not fired since this process started reads as zero rather than as a
	// missing series — rate() over an absent series returns nothing, which on
	// a dashboard is indistinguishable from "we never instrumented that path".
	for _, source := range AllRuntimeLookupSources() {
		for _, result := range AllRuntimeLookupResults() {
			m.agentRuntimeLookup.WithLabelValues(source, result).Add(0)
		}
	}
	for _, result := range []string{TaskSupplementClaimGateHit, TaskSupplementClaimEmpty, TaskSupplementClaimClaimed} {
		m.taskSupplementClaim.WithLabelValues(result).Add(0)
	}
	for _, result := range []string{IssuePullRequestListEmpty, IssuePullRequestListNonEmpty} {
		m.issuePullRequestList.WithLabelValues(result).Add(0)
	}
	for _, result := range githubPRSnapshotRefreshResults {
		m.githubPRSnapshotRefresh.WithLabelValues(result).Add(0)
	}
	return m
}

func (m *BusinessMetrics) Collectors() []prometheus.Collector {
	return append([]prometheus.Collector{
		m.taskEnqueued,
		m.taskDispatched,
		m.taskStarted,
		m.taskTerminal,
		m.taskFailed,
		m.taskQueueWait,
		m.taskClaimableWait,
		m.taskRunSeconds,
		m.taskTotalSeconds,
		m.taskInProgress,
		m.taskIterations,
		m.taskClaimDecision,
		m.llmTokens,
		m.llmCostUSD,
		m.llmUnpricedTokens,
		m.llmRequests,
		m.taskQueuedExpired,
		m.taskLeaseExpired,
		m.chatClaimSessionFallbackNeeded,
		m.chatClaimSessionFallbackResult,
		m.chatClaimResumeQueryDuration,
		m.runtimeSweepStageDuration,
		m.runtimeSweepCandidateRows,
		m.runtimeSweepRowsChanged,
		m.runtimeGCDeleted,
		m.runtimeGCFailed,
		m.runtimeGCSkipped,
		m.entitlementConfigError,
		m.entitlementCache,
		m.entitlementRefresh,
		m.entitlementRefreshDuration,
		m.entitlementDecision,
		m.entitlementVersionRegression,
		m.autopilotQuotaDecision,
		m.storageQuotaSum,
		m.storageQuotaSumDuration,
		m.storageQuotaDecision,
		m.apiRateLimitDecision,
		m.agentRuntimeLookup,
		m.issueMetadataMutation,
		m.issueMetadataMutationDuration,
		m.taskSupplementClaim,
		m.issuePullRequestList,
		m.githubPRSnapshotViewRefresh,
		m.githubPRSnapshotRefresh,
		m.taskMessageBatchRows,
		m.taskTranscriptReads,
		m.taskMessageLateReport,
		m.daemonHTTPHeartbeatRuntimes,
	}, m.events.collectors()...)
}

// RecordIssueMetadataMutation records the UPDATE and, for a no-row result, its
// fallback read. HTTP latency and pool acquisition pressure are exposed by the
// existing HTTP and DB pool collectors, while these labels distinguish useful
// writes from no-op load.
func (m *BusinessMetrics) RecordIssueMetadataMutation(op, result string, duration time.Duration) {
	if m == nil {
		return
	}
	switch op {
	case "set", "delete":
	default:
		op = "other"
	}
	switch result {
	case "changed", "noop", "not_found", "error":
	default:
		result = "error"
	}
	m.issueMetadataMutation.WithLabelValues(op, result).Inc()
	m.issueMetadataMutationDuration.WithLabelValues(op, result).Observe(duration.Seconds())
}

// Results of RecordTaskSupplementClaim.
const (
	TaskSupplementClaimGateHit = "gate_hit"
	TaskSupplementClaimEmpty   = "empty"
	TaskSupplementClaimClaimed = "claimed"
)

// RecordTaskSupplementClaim counts one successful supplement claim response.
// gate_hit was answered without a database read; empty read the database and
// found nothing; claimed handed the daemon a message.
func (m *BusinessMetrics) RecordTaskSupplementClaim(result string) {
	if m == nil {
		return
	}
	switch result {
	case TaskSupplementClaimGateHit, TaskSupplementClaimEmpty, TaskSupplementClaimClaimed:
	default:
		return
	}
	m.taskSupplementClaim.WithLabelValues(result).Inc()
}

// Results of RecordIssuePullRequestList.
const (
	IssuePullRequestListEmpty    = "empty"
	IssuePullRequestListNonEmpty = "non_empty"
)

// RecordIssuePullRequestList counts one issue pull request list response by
// whether it listed any PR.
func (m *BusinessMetrics) RecordIssuePullRequestList(empty bool) {
	if m == nil {
		return
	}
	result := IssuePullRequestListNonEmpty
	if empty {
		result = IssuePullRequestListEmpty
	}
	m.issuePullRequestList.WithLabelValues(result).Inc()
}

// RecordGitHubPRSnapshotViewRefresh counts one snapshot refresh an issue pull
// request list read asked for.
func (m *BusinessMetrics) RecordGitHubPRSnapshotViewRefresh() {
	if m != nil {
		m.githubPRSnapshotViewRefresh.Inc()
	}
}

// githubPRSnapshotRefreshResults are the results ghsnapshot reports
// (ghsnapshot.RefreshChanged and its siblings).
var githubPRSnapshotRefreshResults = []string{"changed", "unchanged", "head_mismatch", "failed"}

// RecordGitHubPRSnapshotRefresh counts one snapshot refresh result. It
// implements ghsnapshot.Recorder; unknown results are dropped.
func (m *BusinessMetrics) RecordGitHubPRSnapshotRefresh(result string) {
	if m == nil || !slices.Contains(githubPRSnapshotRefreshResults, result) {
		return
	}
	m.githubPRSnapshotRefresh.WithLabelValues(result).Inc()
}

var taskMessageBatchRowBuckets = []float64{1, 2, 4, 8, 16, 32, 64, 128}

// daemonMinorVersionRe matches the major.minor prefix of a daemon's version:
// "v0.16.3", "0.16.0-rc1" and "v0.16.0-5-gabc123" all read 0.16.
var daemonMinorVersionRe = regexp.MustCompile(`^v?(\d{1,2})\.(\d{1,3})(?:[.+-]|$)`)

// daemonVersionLabel reduces a reported client version to major.minor, the
// granularity daemon behavior changes at. The version is a client-sent header
// any caller can set, so only 0.0 through 1.99 get their own value (at most
// 200 label values); anything else is "other" and a missing one is "unknown".
func daemonVersionLabel(version string) string {
	if version == "" {
		return "unknown"
	}
	m := daemonMinorVersionRe.FindStringSubmatch(version)
	if m == nil {
		return "other"
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major > 1 || minor > 99 {
		return "other"
	}
	return strconv.Itoa(major) + "." + strconv.Itoa(minor)
}

// liveFlushIntervalMs is the daemon's default transcript report interval, the
// one the server keeps for runs someone is reading.
const liveFlushIntervalMs = 150

// flushTierLabel names the interval a batch was collected over: "fast" at the
// live interval, "slow" above it, and "unknown" for a daemon that does not
// report one.
func flushTierLabel(flushIntervalMs int64) string {
	switch {
	case flushIntervalMs <= 0:
		return "unknown"
	case flushIntervalMs <= liveFlushIntervalMs:
		return "fast"
	default:
		return "slow"
	}
}

// RecordTaskMessageBatch observes one transcript batch of rows messages
// reported by a daemon at clientVersion, collected over flushIntervalMs (0
// when the daemon does not say).
func (m *BusinessMetrics) RecordTaskMessageBatch(clientVersion string, flushIntervalMs int64, rows int) {
	if m == nil {
		return
	}
	m.taskMessageBatchRows.WithLabelValues(daemonVersionLabel(clientVersion), flushTierLabel(flushIntervalMs)).Observe(float64(rows))
}

// transcriptAgeLabel buckets how long ago a run ended; a zero endedAt is a run
// that has not.
func transcriptAgeLabel(endedAt, now time.Time) string {
	const day = 24 * time.Hour
	age := now.Sub(endedAt)
	switch {
	case endedAt.IsZero():
		return "running"
	case age <= time.Hour:
		return "1h"
	case age <= day:
		return "1d"
	case age <= 2*day:
		return "2d"
	case age <= 7*day:
		return "7d"
	case age <= 14*day:
		return "14d"
	case age <= 30*day:
		return "30d"
	case age <= 90*day:
		return "90d"
	default:
		return "older"
	}
}

// RecordTranscriptRead counts one read of a run's transcript by a client on
// platform. endedAt is zero while the run is going.
func (m *BusinessMetrics) RecordTranscriptRead(platform string, endedAt time.Time) {
	if m == nil {
		return
	}
	m.taskTranscriptReads.WithLabelValues(NormalizePlatform(platform), transcriptAgeLabel(endedAt, time.Now())).Inc()
}

// RecordLateTaskMessageBatch observes a transcript batch reported late after
// its run ended.
func (m *BusinessMetrics) RecordLateTaskMessageBatch(late time.Duration) {
	if m == nil {
		return
	}
	m.taskMessageLateReport.Observe(late.Seconds())
}

var daemonHTTPHeartbeatRuntimeBuckets = []float64{1, 2, 5, 10, 20, 50, 100, 200}

// daemonHTTPHeartbeatReasonLabel bounds the client-sent HTTP heartbeat reason
// to the values daemons send: "unknown" when absent, "other" when unrecognized.
func daemonHTTPHeartbeatReasonLabel(reason string) string {
	switch reason {
	case protocol.HeartbeatReasonWSDisconnected, protocol.HeartbeatReasonWSAckStale, protocol.HeartbeatReasonPendingWorkHint:
		return reason
	case "":
		return "unknown"
	default:
		return "other"
	}
}

// RecordDaemonHTTPHeartbeat observes one HTTP heartbeat request covering
// runtimes runtimes, sent for reason.
func (m *BusinessMetrics) RecordDaemonHTTPHeartbeat(reason string, runtimes int) {
	if m == nil {
		return
	}
	m.daemonHTTPHeartbeatRuntimes.WithLabelValues(daemonHTTPHeartbeatReasonLabel(reason)).Observe(float64(runtimes))
}

func (m *BusinessMetrics) RecordEntitlementConfigError() {
	if m != nil {
		m.entitlementConfigError.Inc()
	}
}

func (m *BusinessMetrics) RecordEntitlementCache(outcome string) {
	if m != nil {
		m.entitlementCache.WithLabelValues(outcome).Inc()
	}
}

func (m *BusinessMetrics) RecordEntitlementRefresh(outcome string, seconds float64) {
	if m == nil {
		return
	}
	m.entitlementRefresh.WithLabelValues(outcome).Inc()
	m.entitlementRefreshDuration.WithLabelValues(outcome).Observe(seconds)
}

func (m *BusinessMetrics) RecordEntitlementDecision(gate, action, reason string) {
	if m != nil {
		m.entitlementDecision.WithLabelValues(gate, action, reason).Inc()
	}
}

// RecordClaimDecision counts one claim-path decision. Labels are normalized
// upstream by the single funnel in internal/service/task_claim_decision.go;
// this method deliberately does not re-normalize (same contract as
// RecordEntitlementDecision).
func (m *BusinessMetrics) RecordClaimDecision(claimPath, outcome, reason string) {
	if m == nil {
		return
	}
	m.taskClaimDecision.WithLabelValues(claimPath, outcome, reason).Inc()
}

// RecordAgentRuntimeLookup counts one logical agent_runtime lookup — one
// requested runtime id resolved, whether by a point read or as one element of
// a batch query. It is therefore a lookup rate, not a SQL-query count: a single
// batch read that resolves N ids increments this N times.
//
// Call it from service.RuntimeLookup and nowhere else: the point of the metric
// is that every read is attributed, and a second entry point is how a call site
// ends up counted twice or not at all. Both labels are normalized here, so a
// typo at a call site degrades to "other"/"error" instead of minting a series.
func (m *BusinessMetrics) RecordAgentRuntimeLookup(source, result string) {
	if m == nil {
		return
	}
	m.agentRuntimeLookup.WithLabelValues(
		NormalizeAgentRuntimeLookupSource(source),
		NormalizeAgentRuntimeLookupResult(result),
	).Inc()
}

func (m *BusinessMetrics) RecordEntitlementVersionRegression() {
	if m != nil {
		m.entitlementVersionRegression.Inc()
	}
}

func (m *BusinessMetrics) RecordAutopilotQuotaDecision(action, source, result string) {
	if m == nil {
		return
	}
	switch source {
	case "schedule", "webhook", "manual", "api":
	default:
		source = "other"
	}
	m.autopilotQuotaDecision.WithLabelValues(action, source, result).Inc()
}

func normalizeStorageQuotaSource(source string) string {
	switch source {
	case "upload", "sub_issue", "channel", "usage":
		return source
	default:
		return "other"
	}
}

// RecordStorageQuotaSum records one attachment storage usage sum.
func (m *BusinessMetrics) RecordStorageQuotaSum(source, result string, durationSeconds float64) {
	if m == nil {
		return
	}
	switch result {
	case "ok", "timeout", "error":
	default:
		result = "error"
	}
	source = normalizeStorageQuotaSource(source)
	m.storageQuotaSum.WithLabelValues(source, result).Inc()
	m.storageQuotaSumDuration.WithLabelValues(source).Observe(durationSeconds)
}

// RecordStorageQuotaDecision records one storage limit outcome: admitted,
// observed, rejected, or fail_open.
func (m *BusinessMetrics) RecordStorageQuotaDecision(action, source, result string) {
	if m == nil {
		return
	}
	switch action {
	case "observe", "enforce":
	default:
		action = "other"
	}
	switch result {
	case "admitted", "observed", "rejected", "fail_open":
	default:
		result = "other"
	}
	m.storageQuotaDecision.WithLabelValues(action, normalizeStorageQuotaSource(source), result).Inc()
}

// RecordAPIRateLimitDecision records one API rate limit decision: allow,
// would_reject (observe), reject, or fail_open, per caller class.
func (m *BusinessMetrics) RecordAPIRateLimitDecision(class, decision string) {
	if m == nil {
		return
	}
	switch class {
	case "pat", "session", "task", "unauthenticated":
	default:
		class = "other"
	}
	switch decision {
	case "allow", "would_reject", "reject", "fail_open":
	default:
		decision = "other"
	}
	m.apiRateLimitDecision.WithLabelValues(class, decision).Inc()
}

func (m *BusinessMetrics) RecordRuntimeGCDeleted() {
	if m == nil {
		return
	}
	m.runtimeGCDeleted.Inc()
}

func (m *BusinessMetrics) RecordRuntimeGCFailed() {
	if m == nil {
		return
	}
	m.runtimeGCFailed.Inc()
}

func (m *BusinessMetrics) RecordRuntimeGCSkipped(reason string) {
	if m == nil {
		return
	}
	m.runtimeGCSkipped.WithLabelValues(normalizeRuntimeGCSkipReason(reason)).Inc()
}

func normalizeRuntimeGCSkipReason(reason string) string {
	switch reason {
	case RuntimeGCSkipEligibilityChanged, RuntimeGCSkipNonTerminalTask, RuntimeGCSkipWorkspaceMismatch, RuntimeGCSkipDependencyBusy:
		return reason
	default:
		return "unknown"
	}
}

// ObserveRuntimeSweepStage records one bounded-cardinality maintenance stage.
// candidates is the number of rows returned to or examined by the application,
// not PostgreSQL executor rows; changed is the subset whose persisted
// maintenance state changed.
func (m *BusinessMetrics) ObserveRuntimeSweepStage(stage string, duration time.Duration, candidates, changed int) {
	if m == nil {
		return
	}
	stage = normalizeRuntimeSweepStage(stage)
	if candidates < 0 {
		candidates = 0
	}
	if changed < 0 {
		changed = 0
	}
	m.runtimeSweepStageDuration.WithLabelValues(stage).Observe(duration.Seconds())
	m.runtimeSweepCandidateRows.WithLabelValues(stage).Add(float64(candidates))
	m.runtimeSweepRowsChanged.WithLabelValues(stage).Add(float64(changed))
}

func normalizeRuntimeSweepStage(stage string) string {
	switch stage {
	case RuntimeSweepStageLiveness,
		RuntimeSweepStageOfflineTasks,
		RuntimeSweepStageReconnectRetries,
		RuntimeSweepStageStaleTasks,
		RuntimeSweepStageQueuedExpiry,
		RuntimeSweepStageDelegatedFailureRecovery,
		RuntimeSweepStageDeferredChatFinalization,
		RuntimeSweepStageGC:
		return stage
	default:
		return "other"
	}
}

func (m *BusinessMetrics) RecordTaskEnqueued(source, runtimeMode string) {
	if m == nil {
		return
	}
	m.taskEnqueued.WithLabelValues(NormalizeTaskSource(source), NormalizeRuntimeMode(runtimeMode)).Inc()
}

func (m *BusinessMetrics) RecordTaskDispatched(taskID, source, runtimeMode string, queueWaitSeconds, claimableWaitSeconds float64) {
	if m == nil {
		return
	}
	source = NormalizeTaskSource(source)
	runtimeMode = NormalizeRuntimeMode(runtimeMode)
	m.taskDispatched.WithLabelValues(source, runtimeMode).Inc()
	if queueWaitSeconds >= 0 {
		m.taskQueueWait.WithLabelValues(source, runtimeMode).Observe(queueWaitSeconds)
	}
	if claimableWaitSeconds >= 0 {
		m.taskClaimableWait.WithLabelValues(source, runtimeMode).Observe(claimableWaitSeconds)
	}
	m.markTaskInProgress(taskID, source, runtimeMode)
}

func (m *BusinessMetrics) RecordTaskStarted(source, runtimeMode, provider string) {
	if m == nil {
		return
	}
	m.taskStarted.WithLabelValues(
		NormalizeTaskSource(source),
		NormalizeRuntimeMode(runtimeMode),
		NormalizeRuntimeProvider(provider),
	).Inc()
}

func (m *BusinessMetrics) RecordTaskTerminal(taskID, source, runtimeMode, terminalStatus string, runSeconds, totalSeconds float64, attempt int32) {
	if m == nil {
		return
	}
	source = NormalizeTaskSource(source)
	runtimeMode = NormalizeRuntimeMode(runtimeMode)
	terminalStatus = NormalizeTerminalStatus(terminalStatus)
	m.taskTerminal.WithLabelValues(source, runtimeMode, terminalStatus).Inc()
	if runSeconds >= 0 {
		m.taskRunSeconds.WithLabelValues(source, runtimeMode, terminalStatus).Observe(runSeconds)
	}
	if totalSeconds >= 0 {
		m.taskTotalSeconds.WithLabelValues(source, runtimeMode, terminalStatus).Observe(totalSeconds)
	}
	if attempt < 1 {
		attempt = 1
	}
	m.taskIterations.WithLabelValues(source, terminalStatus).Observe(float64(attempt))
	m.clearTaskInProgress(taskID)
}

func (m *BusinessMetrics) RecordTaskFailed(source, runtimeMode, failureReason string) {
	if m == nil {
		return
	}
	m.taskFailed.WithLabelValues(
		NormalizeTaskSource(source),
		NormalizeRuntimeMode(runtimeMode),
		NormalizeFailureReason(failureReason),
	).Inc()
}

func (m *BusinessMetrics) RecordTaskQueuedExpired(source, runtimeMode string) {
	if m == nil {
		return
	}
	m.taskQueuedExpired.WithLabelValues(NormalizeTaskSource(source), NormalizeRuntimeMode(runtimeMode)).Inc()
}

func (m *BusinessMetrics) RecordTaskLeaseExpired(source string) {
	if m == nil {
		return
	}
	m.taskLeaseExpired.WithLabelValues(NormalizeTaskSource(source)).Inc()
}

// RecordChatClaimSessionFallbackNeeded counts a claim whose chat-session
// pointer lacked either the provider session or the workdir.
func (m *BusinessMetrics) RecordChatClaimSessionFallbackNeeded() {
	if m == nil {
		return
	}
	m.chatClaimSessionFallbackNeeded.Inc()
}

func (m *BusinessMetrics) RecordChatClaimSessionFallbackHit() {
	m.recordChatClaimSessionFallbackResult("hit")
}

func (m *BusinessMetrics) RecordChatClaimSessionFallbackMiss() {
	m.recordChatClaimSessionFallbackResult("miss")
}

func (m *BusinessMetrics) RecordChatClaimSessionFallbackError() {
	m.recordChatClaimSessionFallbackResult("error")
}

func (m *BusinessMetrics) recordChatClaimSessionFallbackResult(result string) {
	if m == nil {
		return
	}
	m.chatClaimSessionFallbackResult.WithLabelValues(result).Inc()
}

func (m *BusinessMetrics) observeChatClaimResumeQuery(query string, seconds float64) {
	if m == nil || seconds < 0 {
		return
	}
	m.chatClaimResumeQueryDuration.WithLabelValues(query).Observe(seconds)
}

func (m *BusinessMetrics) ObserveChatClaimLastSessionQuery(seconds float64) {
	m.observeChatClaimResumeQuery("last_session", seconds)
}

func (m *BusinessMetrics) ObserveChatClaimRolloutMissingQuery(seconds float64) {
	m.observeChatClaimResumeQuery("rollout_missing", seconds)
}

// costUSDTicks is the provider's own price for this usage in 1e-10 USD, or 0
// when it reported none. When present it wins over the rate table: the table
// cannot express request-level rules such as xAI's 2x surcharge above a 200K
// prompt, so for those providers the local estimate is structurally low.
func (m *BusinessMetrics) RecordLLMUsage(source, runtimeMode, rawProvider, modelAlias string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens, costUSDTicks int64) {
	if m == nil {
		return
	}
	source = NormalizeTaskSource(source)
	runtimeMode = NormalizeRuntimeMode(runtimeMode)
	price, priced := PriceForRuntimeModel(rawProvider, modelAlias)
	if !priced {
		provider := NormalizeRuntimeProvider(rawProvider)
		alias := NormalizeModelAlias(modelAlias)
		m.recordUnpricedTokens(provider, alias, "input", inputTokens)
		m.recordUnpricedTokens(provider, alias, "output", outputTokens)
		m.recordUnpricedTokens(provider, alias, "cache_read", cacheReadTokens)
		m.recordUnpricedTokens(provider, alias, "cache_write", cacheWriteTokens)
		// Having no rate row does not mean having no cost: the provider may
		// have priced the turn itself (`grok-composer-*` is in the Grok Build
		// catalog but absent from xAI's price sheet). Dropping the charge here
		// would under-report real spend purely for lack of a rate we no longer
		// need. Without rates there is nothing to split the total by, so it
		// lands whole in the `input` bucket — the same fallback
		// distributeAuthoritativeCost uses when it has no shape to scale.
		if costUSDTicks > 0 {
			m.llmCostUSD.
				WithLabelValues(provider, alias, NormalizeTokenType("input"), runtimeMode, source).
				Add(float64(costUSDTicks) / CostUSDTicksPerUSD)
		}
		m.llmRequests.WithLabelValues(provider, "unknown", runtimeMode).Inc()
		return
	}

	costs := [4]float64{
		tokenCostUSD(inputTokens, price.InputPerM),
		tokenCostUSD(outputTokens, price.OutputPerM),
		tokenCostUSD(cacheReadTokens, price.CacheReadPerM),
		tokenCostUSD(cacheWriteTokens, price.CacheWritePerM),
	}
	if costUSDTicks > 0 {
		costs = distributeAuthoritativeCost(float64(costUSDTicks)/CostUSDTicksPerUSD, costs)
	}

	m.recordPricedTokens(price.Provider, price.Model, "input", runtimeMode, source, inputTokens, costs[0])
	m.recordPricedTokens(price.Provider, price.Model, "output", runtimeMode, source, outputTokens, costs[1])
	m.recordPricedTokens(price.Provider, price.Model, "cache_read", runtimeMode, source, cacheReadTokens, costs[2])
	m.recordPricedTokens(price.Provider, price.Model, "cache_write", runtimeMode, source, cacheWriteTokens, costs[3])
	m.llmRequests.WithLabelValues(price.Provider, price.Model, runtimeMode).Inc()
}

// distributeAuthoritativeCost rescales the per-token-type estimates so they
// sum to the provider's actual charge. `llm_cost_usd` is broken down by
// token_type and the provider reports one number for the whole turn, so the
// split has to come from somewhere; the rate table's own proportions are the
// best available guess and keep the total exact. Only the total is
// authoritative — the per-type split remains an estimate, which is why this
// scales rather than inventing a new label value.
//
// A zero estimate (unknown rates, or a turn recorded with no tokens) has no
// proportions to scale, so the charge lands on `input` to avoid dropping real
// spend from the total.
func distributeAuthoritativeCost(actual float64, estimated [4]float64) [4]float64 {
	total := estimated[0] + estimated[1] + estimated[2] + estimated[3]
	if total <= 0 {
		return [4]float64{actual, 0, 0, 0}
	}
	scale := actual / total
	for i := range estimated {
		estimated[i] *= scale
	}
	return estimated
}

func (m *BusinessMetrics) recordPricedTokens(provider, model, tokenType, runtimeMode, source string, tokens int64, cost float64) {
	tokenType = NormalizeTokenType(tokenType)
	if tokens > 0 {
		m.llmTokens.WithLabelValues(provider, model, tokenType, runtimeMode, source).Add(float64(tokens))
	}
	// Provider-reported cost can exist without a token breakdown.
	if cost > 0 {
		m.llmCostUSD.WithLabelValues(provider, model, tokenType, runtimeMode, source).Add(cost)
	}
}

func (m *BusinessMetrics) recordUnpricedTokens(provider, modelAlias, tokenType string, tokens int64) {
	if tokens <= 0 {
		return
	}
	m.llmUnpricedTokens.WithLabelValues(provider, modelAlias, NormalizeTokenType(tokenType)).Add(float64(tokens))
}

func (m *BusinessMetrics) markTaskInProgress(taskID, source, runtimeMode string) {
	if taskID == "" {
		m.taskInProgress.WithLabelValues(source, runtimeMode).Inc()
		return
	}
	m.activeMu.Lock()
	defer m.activeMu.Unlock()
	if _, ok := m.activeTasks[taskID]; ok {
		return
	}
	m.activeTasks[taskID] = activeTaskLabels{source: source, runtimeMode: runtimeMode}
	m.taskInProgress.WithLabelValues(source, runtimeMode).Inc()
}

func (m *BusinessMetrics) clearTaskInProgress(taskID string) {
	if taskID == "" {
		return
	}
	m.activeMu.Lock()
	labels, ok := m.activeTasks[taskID]
	if ok {
		delete(m.activeTasks, taskID)
	}
	m.activeMu.Unlock()
	if ok {
		m.taskInProgress.WithLabelValues(labels.source, labels.runtimeMode).Dec()
	}
}

func (m *BusinessMetrics) prewarmFailureReasons() {
	for _, source := range []string{"issue", "chat", "autopilot", "autopilot_issue", "quick_create", "other"} {
		for _, runtimeMode := range []string{"local", "cloud", "unknown"} {
			for _, reason := range taskfailure.AllReasons() {
				m.taskFailed.WithLabelValues(source, runtimeMode, reason.String()).Add(0)
			}
		}
	}
}

// prewarmClaimDecisions seeds every (claim_path, outcome, reason) series the
// claim paths can emit so an outcome that has not fired since this process
// started reads as zero instead of as a missing series (same rationale as the
// agent_runtime_lookup grid above). The table mirrors claimReasonFor in
// internal/service/task_claim_decision.go; keep the two in sync when an
// outcome is added.
func (m *BusinessMetrics) prewarmClaimDecisions() {
	for _, s := range claimDecisionSeries() {
		m.taskClaimDecision.WithLabelValues(s.claimPath, s.outcome, s.reason).Add(0)
	}
}

type claimDecisionSeriesKey struct{ claimPath, outcome, reason string }

// claimDecisionSeries enumerates the closed set of legal label combinations:
// the claimTask outcomes shared by every poll path, the no_tasks reason split
// by whether the caller had a candidate list, and the poll exits (single
// runtime and batch) that never enter claimTask. Values mirror the constants
// in internal/service/task_claim_decision.go.
func claimDecisionSeries() []claimDecisionSeriesKey {
	claimTaskOutcomes := []claimDecisionSeriesKey{
		{"", "claimed", "claimed"},
		{"", "no_capacity", "agent_concurrency_cap"},
		{"", "runtime_no_capacity", "runtime_concurrency_cap"},
		{"", "no_runtime", "agent_unbound"},
		{"", "runtime_mismatch", "agent_rebound"},
		{"", "error_get_agent", "error"},
		{"", "error_count_running", "error"},
		{"", "error_claim", "error"},
		{"", "error_reanchor_chat_input", "error"},
		{"", "error_transaction", "error"},
	}
	var series []claimDecisionSeriesKey
	for _, claimPath := range []string{"agent", "runtime", "batch"} {
		for _, o := range claimTaskOutcomes {
			series = append(series, claimDecisionSeriesKey{claimPath, o.outcome, o.reason})
		}
	}
	// The agent path has no candidate list, so its no_tasks can only say the
	// cause is unknown; the runtime and batch paths see the candidate count.
	series = append(series, claimDecisionSeriesKey{"agent", "no_tasks", "unknown_candidates"})
	for _, claimPath := range []string{"runtime", "batch"} {
		series = append(series,
			claimDecisionSeriesKey{claimPath, "no_tasks", "candidates_unclaimed"},
			claimDecisionSeriesKey{claimPath, "no_tasks", "no_visible_candidates"},
		)
	}
	for _, s := range []claimDecisionSeriesKey{
		{"runtime", "empty_cache_hit", "empty_cache"},
		{"runtime", "empty_db", "no_visible_candidates"},
		{"runtime", "reclaimed_dispatched", "stale_dispatch_recovered"},
		{"runtime", "error_promote_deferred", "error"},
		{"runtime", "error_reclaim_dispatched", "error"},
		{"runtime", "error_list", "error"},
		{"batch", "empty_cache_hit", "empty_cache"},
		{"batch", "empty_db", "no_visible_candidates"},
		{"batch", "reclaimed_dispatched", "stale_dispatch_recovered"},
		{"batch", "error_promote_deferred", "error"},
		{"batch", "error_reclaim_dispatched", "error"},
		{"batch", "error_list", "error"},
	} {
		series = append(series, s)
	}
	return series
}
