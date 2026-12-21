package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-redis/redis_rate/v10"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/publiclinks"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// APIRateLimitClass is the kind of caller a request is counted as. Each class
// has its own buckets, so a script running through a personal access token
// cannot lock its owner out of the web app.
type APIRateLimitClass string

const (
	// APIRateLimitPAT is a mul_ personal access token: the CLI and scripts.
	APIRateLimitPAT APIRateLimitClass = "pat"
	// APIRateLimitSession is a sign-in session: Web, Desktop and Mobile.
	APIRateLimitSession APIRateLimitClass = "session"
	// APIRateLimitTask is a mat_ task token. Every run of a person's agents
	// in a workspace draws from one bucket.
	APIRateLimitTask APIRateLimitClass = "task"
	// APIRateLimitUnauthenticated counts failed authentication per client IP.
	APIRateLimitUnauthenticated APIRateLimitClass = "unauthenticated"
)

// Decisions reported to APIRateLimitMetrics.
const (
	APIRateLimitAllow       = "allow"
	APIRateLimitWouldReject = "would_reject"
	APIRateLimitReject      = "reject"
	APIRateLimitFailOpen    = "fail_open"
)

const (
	// APIRateLimitCode is the stable error code of a 429 from this limiter.
	APIRateLimitCode = "RATELIMITED"
	// apiRateLimitDocsPage explains the limits and the alternatives to
	// polling, relative to the deployment's docs root.
	apiRateLimitDocsPage = "auth-tokens#rate-limits"

	// apiRateLimitTimeout bounds the Redis round trips one request spends on
	// the limiter. Past it the request is admitted: a slow Redis must not
	// slow every API call down with it.
	apiRateLimitTimeout = 100 * time.Millisecond
	// apiRateLimitGateWait bounds how long a request waits for the
	// workspace's Cloud policy when it is not cached. The fetch keeps going
	// and fills the cache for later requests; this one is admitted.
	apiRateLimitGateWait = 200 * time.Millisecond

	// DefaultPATUnitBytes weights large PAT 2xx responses at
	// ceil(uncompressed_bytes / 64 KiB) units against the caller's PAT bucket.
	// Responses up to 64 KiB remain 1 unit and make no second Redis call.
	// DefaultPATMaxExtraUnits bounds the extra units one single response can
	// add; DefaultPATMaxDebtUnits is the minimum cumulative bucket debt ceiling
	// across concurrent large responses so parallel in-flight downloads sum
	// their unpaid costs while keeping Redis key TTL bounded.
	DefaultPATUnitBytes     = 64 << 10
	DefaultPATMaxExtraUnits = 64
	DefaultPATMaxDebtUnits  = 4096

	// DefaultPATHeavyCommentsPerHour bounds large (>= DefaultPATHeavyCommentBytes)
	// GET /api/issues/{id}/comments responses per PAT caller and issue.
	DefaultPATHeavyCommentsPerHour = 30
	DefaultPATHeavyCommentsBurst   = 5
	DefaultPATHeavyCommentBytes    = 64 << 10

	heavyCommentsEndpointScope = "issue_comments_large_read"
)

// APIRateLimitDocsURL is the rate-limit docs page on the deployment's docs
// root (MULTICA_DOCS_URL / DOCS_URL), falling back to the official docs.
func APIRateLimitDocsURL() string {
	return publiclinks.DocsPage(apiRateLimitDocsPage)
}

// APIRateLimitConfig is the deployment's own configuration. Every limit is
// requests per hour, and 0 leaves that class unlimited. With Multica Cloud
// connected, a PAT request in a workspace takes its limit and action from the
// workspace's api_requests gate instead; these limits then apply only to
// requests outside a workspace.
type APIRateLimitConfig struct {
	// Action applies to every limit here: observe admits a request past the
	// limit and reports it, enforce refuses it. Empty or off disables them.
	Action     entitlement.Action
	PATPerHour int
	// PATUnitBytes weights large PAT responses at ceil(bytes / PATUnitBytes)
	// units against the caller's PAT bucket. 0 leaves every request at 1 unit.
	PATUnitBytes int
	// PATHeavyCommentsPerHour limits large (>= PATHeavyCommentBytes) comment
	// list responses per PAT user and issue. 0 disables this per-issue limit.
	PATHeavyCommentsPerHour int
	PATHeavyCommentsBurst   int
	PATHeavyCommentBytes    int
	// PATHeavyCommentsAction overrides Action for the per-issue heavy comment
	// limit when non-empty (enforce, observe, or off).
	PATHeavyCommentsAction entitlement.Action
	SessionPerHour         int
	TaskPerHour            int
	UnauthenticatedPerHour int
	TrustedProxies         []netip.Prefix
}

func (c APIRateLimitConfig) heavyCommentsAction() entitlement.Action {
	if c.PATHeavyCommentsAction != "" {
		return c.PATHeavyCommentsAction
	}
	return c.Action
}

func (c APIRateLimitConfig) heavyCommentsPerHour() int {
	action := c.heavyCommentsAction()
	if action != entitlement.ActionObserve && action != entitlement.ActionEnforce {
		return 0
	}
	return c.PATHeavyCommentsPerHour
}

func (c APIRateLimitConfig) perHour(class APIRateLimitClass) int {
	if c.Action != entitlement.ActionObserve && c.Action != entitlement.ActionEnforce {
		return 0
	}
	switch class {
	case APIRateLimitPAT:
		return c.PATPerHour
	case APIRateLimitSession:
		return c.SessionPerHour
	case APIRateLimitTask:
		return c.TaskPerHour
	case APIRateLimitUnauthenticated:
		return c.UnauthenticatedPerHour
	}
	return 0
}

// APIRateLimitMetrics accepts only bounded labels.
type APIRateLimitMetrics interface {
	RecordAPIRateLimitDecision(class, decision string)
}

// APIRateLimitDeps are the limiter's collaborators. Redis is required: without
// it the limiter is off. Redis should honor context deadlines
// (ContextTimeoutEnabled) so apiRateLimitTimeout holds. Gates is nil without
// Multica Cloud.
type APIRateLimitDeps struct {
	Redis   redis.UniversalClient
	Queries *db.Queries
	Gates   entitlement.Provider
	Metrics APIRateLimitMetrics
}

// APIRateLimiter is the per-caller leaky-bucket limit on the authenticated
// REST API (MUL-11336). A nil *APIRateLimiter admits everything.
type APIRateLimiter struct {
	cfg         APIRateLimitConfig
	rdb         redis.UniversalClient
	limiter     *redis_rate.Limiter
	queries     *db.Queries
	memberships *auth.MembershipCache
	gates       entitlement.Provider
	metrics     APIRateLimitMetrics
	top         *apiRateLimitTop
}

// NewAPIRateLimiter returns nil, admitting everything, when there is no Redis
// or nothing to limit.
func NewAPIRateLimiter(cfg APIRateLimitConfig, deps APIRateLimitDeps) *APIRateLimiter {
	configured := deps.Gates != nil || cfg.heavyCommentsPerHour() > 0
	for _, class := range []APIRateLimitClass{APIRateLimitPAT, APIRateLimitSession, APIRateLimitTask, APIRateLimitUnauthenticated} {
		configured = configured || cfg.perHour(class) > 0
	}
	if !configured {
		return nil
	}
	if deps.Redis == nil {
		slog.Warn("api rate limit: configured but REDIS_URL is unset; requests are not limited")
		return nil
	}
	return &APIRateLimiter{
		cfg:         cfg,
		rdb:         deps.Redis,
		limiter:     redis_rate.NewLimiter(deps.Redis),
		queries:     deps.Queries,
		memberships: auth.NewMembershipCache(deps.Redis),
		gates:       deps.Gates,
		metrics:     deps.Metrics,
		top:         &apiRateLimitTop{},
	}
}

type apiBucket struct {
	class APIRateLimitClass
	// scope says what the bucket is per, for the 429 message.
	scope  string
	key    string
	userID string
	limit  int
	burst  int
	period time.Duration
	action entitlement.Action
}

func (b apiBucket) effectiveBurst() int {
	if b.burst > 0 {
		return b.burst
	}
	return b.limit
}

// Middleware counts every authenticated request. Mount it right after Auth:
// it hands the original ResponseWriter back from AuthFailures.
func (l *APIRateLimiter) Middleware(next http.Handler) http.Handler {
	if l == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if aw, ok := w.(*authFailureWriter); ok {
			w = aw.ResponseWriter
		}
		b, hasBucket := l.bucket(r)
		if hasBucket {
			proceed, withinLimit := l.admitWithOutcome(w, r, b, requestHeaders)
			if !proceed {
				return
			}
			if withinLimit && b.class == APIRateLimitPAT && l.cfg.PATUnitBytes > 0 {
				cw := &patCostWriter{
					ResponseWriter: w,
					limiter:        l,
					reqCtx:         r.Context(),
					bucket:         b,
					unitBytes:      l.cfg.PATUnitBytes,
				}
				next.ServeHTTP(cw, r)
				cw.finish()
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Endpoint adds a separate, lower limit for one route on top of the caller's
// overall limit, counted per caller and route. It uses the deployment's
// action and is off when limit is not positive.
func (l *APIRateLimiter) Endpoint(name string, limit int, period time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if l == nil || limit <= 0 || period <= 0 {
			return next
		}
		action := l.cfg.Action
		if action != entitlement.ActionObserve && action != entitlement.ActionEnforce {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			class, userID := requestClass(r)
			b := apiBucket{
				class: class, scope: name, userID: userID,
				key:   "mul:api:endpoint:" + name + ":" + string(class) + ":" + userID,
				limit: limit, period: period, action: action,
			}
			if l.admit(w, r, b, endpointHeaders) {
				next.ServeHTTP(w, r)
			}
		})
	}
}

// AuthFailures limits failed authentication per client IP. Mount it before
// Auth. Only a 401 from Auth is counted, so an authenticated request is never
// affected and costs no Redis call; a failure past the limit is answered with
// 429 instead of 401.
func (l *APIRateLimiter) AuthFailures(next http.Handler) http.Handler {
	if l == nil {
		return next
	}
	limit := l.cfg.perHour(APIRateLimitUnauthenticated)
	if limit <= 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := extractIP(r, l.cfg.TrustedProxies)
		b := apiBucket{
			class: APIRateLimitUnauthenticated, scope: "address", key: "mul:api:unauthenticated:" + ip,
			limit: limit, period: time.Hour, action: l.cfg.Action,
		}
		next.ServeHTTP(&authFailureWriter{ResponseWriter: w, limiter: l, request: r, bucket: b}, r)
	})
}

// authFailureWriter stands in for the ResponseWriter while Auth runs. Auth
// either writes its refusal through it, or passes the request on to
// Middleware, which swaps the original writer back in for every handler
// after it.
type authFailureWriter struct {
	http.ResponseWriter
	limiter *APIRateLimiter
	request *http.Request
	bucket  apiBucket
	wrote   bool
	refused bool
}

func (w *authFailureWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.wrote = true
	if status == http.StatusUnauthorized && !w.limiter.admit(w.ResponseWriter, w.request, w.bucket, requestHeaders) {
		w.refused = true
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *authFailureWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.refused {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

// admit counts the request in b and reports whether it may proceed. It writes
// the rate limit headers, and the 429 when it refuses.
func (l *APIRateLimiter) admit(w http.ResponseWriter, r *http.Request, b apiBucket, h rateLimitHeaders) bool {
	proceed, _ := l.admitWithOutcome(w, r, b, h)
	return proceed
}

func (l *APIRateLimiter) admitWithOutcome(w http.ResponseWriter, r *http.Request, b apiBucket, h rateLimitHeaders) (proceed bool, withinLimit bool) {
	res, ok := l.allow(r.Context(), b)
	if !ok {
		return true, false
	}
	w.Header().Set(h.limit, strconv.Itoa(b.limit))
	w.Header().Set(h.remaining, strconv.Itoa(res.Remaining))
	w.Header().Set(h.reset, strconv.FormatInt(time.Now().Add(res.ResetAfter).UnixMilli(), 10))
	if h.name != "" {
		w.Header().Set(h.name, b.scope)
	}
	if res.Allowed > 0 {
		l.record(b, APIRateLimitAllow)
		return true, true
	}
	l.top.add(b)
	if b.action != entitlement.ActionEnforce {
		l.record(b, APIRateLimitWouldReject)
		return true, false
	}
	l.record(b, APIRateLimitReject)
	writeAPIRateLimited(w, b, res.RetryAfter)
	return false, false
}

// allow takes one request from b. ok=false means Redis failed or was too slow
// and the request is admitted without being counted.
func (l *APIRateLimiter) allow(ctx context.Context, b apiBucket) (*redis_rate.Result, bool) {
	ctx, cancel := context.WithTimeout(ctx, apiRateLimitTimeout)
	defer cancel()
	res, err := l.limiter.Allow(ctx, b.key, redis_rate.Limit{Rate: b.limit, Burst: b.effectiveBurst(), Period: b.period})
	if err != nil {
		l.record(b, APIRateLimitFailOpen)
		slog.Debug("api rate limit: redis unavailable; admitting request", "class", b.class, "error", err)
		return nil, false
	}
	return res, true
}

// chargeGCRADebtScript advances a redis_rate GCRA key's theoretical arrival
// time (tat) by extra units after an already-admitted large PAT response.
// Unlike AllowAtMost — which clamps at 0 remaining and drops any unpaid
// deficit when a bucket is near empty — advancing tat ensures subsequent
// requests wait until the large response's full byte cost has refilled.
var chargeGCRADebtScript = redis.NewScript(`
redis.replicate_commands()

local rate_limit_key = KEYS[1]
local burst = tonumber(ARGV[1])
local rate = tonumber(ARGV[2])
local period = tonumber(ARGV[3])
local extra = tonumber(ARGV[4])
local max_extra = tonumber(ARGV[5])
local max_debt = tonumber(ARGV[6])

if max_extra and extra > max_extra then
  extra = max_extra
end
if extra < 0 then
  extra = 0
end

local emission_interval = period / rate
local burst_offset = emission_interval * burst
local max_tat_lead = burst_offset + (emission_interval * max_debt)

local jan_1_2017 = 1483228800
local now_parts = redis.call("TIME")
local now = (now_parts[1] - jan_1_2017) + (now_parts[2] / 1000000)

local tat = redis.call("GET", rate_limit_key)
if not tat then
  tat = now
else
  tat = tonumber(tat)
end
tat = math.max(tat, now)

local new_tat = tat + (emission_interval * extra)
if new_tat - now > max_tat_lead then
  new_tat = now + max_tat_lead
end

local reset_after = new_tat - now
if reset_after > 0 then
  redis.call("SET", rate_limit_key, new_tat, "EX", math.ceil(reset_after))
end

local allow_at = new_tat - burst_offset
local diff = now - allow_at
local remaining = math.floor(diff / emission_interval)
if remaining < 0 then
  remaining = 0
end
return {remaining, tostring(reset_after)}
`)

// drainExtra deducts extra units from b after a large 2xx PAT response,
// recording unpaid units as GCRA debt so a near-empty bucket cannot serve a
// stream of multi-megabyte responses at 1 refilled unit each. Per-response
// extra is bounded by DefaultPATMaxExtraUnits while cumulative debt across
// concurrent responses is bounded separately by maxDebt.
func (l *APIRateLimiter) drainExtra(ctx context.Context, b apiBucket, extra int) (*redis_rate.Result, bool) {
	if extra <= 0 || l.rdb == nil {
		return nil, false
	}
	if extra > DefaultPATMaxExtraUnits {
		extra = DefaultPATMaxExtraUnits
	}
	maxDebt := max(DefaultPATMaxDebtUnits, b.effectiveBurst()*2)
	ctx, cancel := context.WithTimeout(ctx, apiRateLimitTimeout)
	defer cancel()
	v, err := chargeGCRADebtScript.Run(
		ctx,
		l.rdb,
		[]string{"rate:" + b.key},
		b.effectiveBurst(),
		b.limit,
		b.period.Seconds(),
		extra,
		DefaultPATMaxExtraUnits,
		maxDebt,
	).Result()
	if err != nil {
		l.record(b, APIRateLimitFailOpen)
		slog.Debug("api rate limit: redis unavailable during byte-cost deduction", "class", b.class, "error", err)
		return nil, false
	}
	vals, okCast := v.([]any)
	if !okCast || len(vals) < 2 {
		return nil, false
	}
	remInt, _ := vals[0].(int64)
	resetStr, _ := vals[1].(string)
	resetSec, _ := strconv.ParseFloat(resetStr, 64)
	var resetDur time.Duration
	if resetSec > 0 {
		resetDur = time.Duration(resetSec * float64(time.Second))
	}
	return &redis_rate.Result{
		Allowed:    extra,
		Remaining:  int(remInt),
		ResetAfter: resetDur,
	}, true
}

func patResponseUnits(bytes, unitBytes int) int {
	if bytes <= unitBytes || unitBytes <= 0 {
		return 1
	}
	extra := (bytes - 1) / unitBytes
	if extra > DefaultPATMaxExtraUnits {
		extra = DefaultPATMaxExtraUnits
	}
	return 1 + extra
}

type patCostWriter struct {
	http.ResponseWriter
	limiter     *APIRateLimiter
	reqCtx      context.Context
	bucket      apiBucket
	unitBytes   int
	wroteHeader bool
	charged     bool
	status      int
	written     int
}

func (w *patCostWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *patCostWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *patCostWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = status
	if status < 400 {
		if cl, err := strconv.Atoi(w.Header().Get("Content-Length")); err == nil && cl >= 0 {
			w.charged = true
			cost := patResponseUnits(cl, w.unitBytes)
			if extra := cost - 1; extra > 0 {
				w.Header().Set("X-RateLimit-Requests-Cost", strconv.Itoa(cost))
				if res, ok := w.limiter.drainExtra(context.WithoutCancel(w.reqCtx), w.bucket, extra); ok {
					w.Header().Set(requestHeaders.remaining, strconv.Itoa(res.Remaining))
					w.Header().Set(requestHeaders.reset, strconv.FormatInt(time.Now().Add(res.ResetAfter).UnixMilli(), 10))
				}
			}
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *patCostWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(p)
	w.written += n
	return n, err
}

func (w *patCostWriter) finish() {
	if !w.charged && (!w.wroteHeader || w.status < 400) && w.written > w.unitBytes {
		w.charged = true
		if extra := patResponseUnits(w.written, w.unitBytes) - 1; extra > 0 {
			w.limiter.drainExtra(context.WithoutCancel(w.reqCtx), w.bucket, extra)
		}
	}
}

// peekGCRAScript inspects a redis_rate GCRA key without modifying it so a
// caller already past its heavy-comment budget can be refused before running
// database queries, while small (< 64 KiB) responses never create or advance
// the key.
var peekGCRAScript = redis.NewScript(`
local rate_limit_key = KEYS[1]
local burst = tonumber(ARGV[1])
local rate = tonumber(ARGV[2])
local period = tonumber(ARGV[3])

local tat = redis.call("GET", rate_limit_key)
if not tat then
  return {1, burst, "-1", "0"}
end
tat = tonumber(tat)

local emission_interval = period / rate
local burst_offset = emission_interval * burst
local jan_1_2017 = 1483228800
local now_parts = redis.call("TIME")
local now = (now_parts[1] - jan_1_2017) + (now_parts[2] / 1000000)

tat = math.max(tat, now)
local new_tat = tat + emission_interval
local allow_at = new_tat - burst_offset
local diff = now - allow_at
local remaining = diff / emission_interval

if remaining < 0 then
  local reset_after = tat - now
  local retry_after = diff * -1
  return {0, 0, tostring(retry_after), tostring(reset_after)}
end
return {1, math.floor(remaining), "-1", tostring(tat - now)}
`)

func (l *APIRateLimiter) peek(ctx context.Context, b apiBucket) (allowed bool, remaining int, retryAfter, resetAfter time.Duration, ok bool) {
	if l.rdb == nil {
		return true, b.effectiveBurst(), 0, 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, apiRateLimitTimeout)
	defer cancel()
	v, err := peekGCRAScript.Run(ctx, l.rdb, []string{"rate:" + b.key}, b.effectiveBurst(), b.limit, b.period.Seconds()).Result()
	if err != nil {
		l.record(b, APIRateLimitFailOpen)
		slog.Debug("api rate limit: redis unavailable during peek; admitting request", "class", b.class, "error", err)
		return true, 0, 0, 0, false
	}
	vals, okCast := v.([]any)
	if !okCast || len(vals) < 4 {
		return true, 0, 0, 0, false
	}
	allowInt, _ := vals[0].(int64)
	remInt, _ := vals[1].(int64)
	retryStr, _ := vals[2].(string)
	resetStr, _ := vals[3].(string)
	retrySec, _ := strconv.ParseFloat(retryStr, 64)
	resetSec, _ := strconv.ParseFloat(resetStr, 64)
	var retryDur, resetDur time.Duration
	if retrySec > 0 {
		retryDur = time.Duration(retrySec * float64(time.Second))
	}
	if resetSec > 0 {
		resetDur = time.Duration(resetSec * float64(time.Second))
	}
	return allowInt > 0, int(remInt), retryDur, resetDur, true
}

type heavyCommentStateKey struct{}

type heavyCommentState struct {
	limiter          *APIRateLimiter
	userID           string
	fallbackIssueID  string
	canonicalIssueID string
	limit            int
	burst            int
	heavyBytes       int
	action           entitlement.Action
	precheckedUUID   bool
}

func (s *heavyCommentState) bucket() (apiBucket, bool) {
	id := s.canonicalIssueID
	if id == "" {
		id = s.fallbackIssueID
	}
	if id == "" {
		return apiBucket{}, false
	}
	return apiBucket{
		class:  APIRateLimitPAT,
		scope:  heavyCommentsEndpointScope,
		key:    "mul:api:heavy_comments:pat:" + s.userID + ":" + id,
		userID: s.userID,
		limit:  s.limit,
		burst:  s.burst,
		period: time.Hour,
		action: s.action,
	}, true
}

// isBoundedCommentProjection reports whether the query uses one of the bounded
// projections recommended in the 429 guidance (summary=true or --thread with
// --tail <= 50). Those projections are exempt from the per-issue heavy-comment
// bucket in both precheck and post-marshal charging (they still count normally
// against the caller's global byte-weighted PAT allowance).
func isBoundedCommentProjection(q url.Values) bool {
	if q.Get("summary") == "true" {
		return true
	}
	if q.Get("thread") != "" && q.Get("tail") != "" {
		if tail, err := strconv.Atoi(q.Get("tail")); err == nil && tail >= 0 && tail <= 50 {
			return true
		}
	}
	return false
}

// AdmitCommentListFetch records the canonical resolved issue UUID on the
// request's heavy-comment limiter state and, under enforce, refuses non-lightweight
// PAT comment reads upfront once the caller has already exhausted their
// per-issue heavy-response allowance (including when called via an issue key
// like MUL-123 instead of the UUID).
func AdmitCommentListFetch(w http.ResponseWriter, r *http.Request, canonicalIssueID string) bool {
	state, _ := r.Context().Value(heavyCommentStateKey{}).(*heavyCommentState)
	if state == nil {
		return true
	}
	state.canonicalIssueID = strings.ToLower(strings.TrimSpace(canonicalIssueID))
	if state.precheckedUUID && state.canonicalIssueID == state.fallbackIssueID {
		return true
	}
	return state.precheck(w, r)
}

func (s *heavyCommentState) precheck(w http.ResponseWriter, r *http.Request) bool {
	q := r.URL.Query()
	if s.action != entitlement.ActionEnforce || q.Get("since") != "" || isBoundedCommentProjection(q) {
		return true
	}
	b, ok := s.bucket()
	if !ok {
		return true
	}
	allowed, _, retryAfter, resetAfter, peekOK := s.limiter.peek(r.Context(), b)
	if !peekOK || allowed {
		return true
	}
	w.Header().Set(endpointHeaders.limit, strconv.Itoa(b.limit))
	w.Header().Set(endpointHeaders.remaining, "0")
	w.Header().Set(endpointHeaders.reset, strconv.FormatInt(time.Now().Add(resetAfter).UnixMilli(), 10))
	w.Header().Set(endpointHeaders.name, b.scope)
	s.limiter.top.add(b)
	s.limiter.record(b, APIRateLimitReject)
	writeAPIRateLimited(w, b, retryAfter)
	return false
}

// HeavyCommentRead limits repeated large (>= 64 KiB) comment-list responses
// from the same personal access token on the same issue. Small issues, summary
// scans, short thread tails, small --since polls, web/Desktop sessions, and
// agent task tokens are unaffected.
func (l *APIRateLimiter) HeavyCommentRead(issueParam string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if l == nil {
			return next
		}
		limit := l.cfg.heavyCommentsPerHour()
		if limit <= 0 {
			return next
		}
		action := l.cfg.heavyCommentsAction()
		burst := l.cfg.PATHeavyCommentsBurst
		if burst <= 0 {
			burst = DefaultPATHeavyCommentsBurst
		}
		if burst > limit {
			burst = limit
		}
		heavyBytes := l.cfg.PATHeavyCommentBytes
		if heavyBytes <= 0 {
			heavyBytes = DefaultPATHeavyCommentBytes
		}

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			class, userID := requestClass(r)
			if class != APIRateLimitPAT || userID == "" || isBoundedCommentProjection(r.URL.Query()) {
				next.ServeHTTP(w, r)
				return
			}
			rawParam := strings.TrimSpace(chi.URLParam(r, issueParam))
			normalized := strings.ToLower(rawParam)
			isUUID := false
			if parsed, err := uuid.Parse(rawParam); err == nil {
				normalized = parsed.String()
				isUUID = true
			}
			state := &heavyCommentState{
				limiter:         l,
				userID:          userID,
				fallbackIssueID: normalized,
				limit:           limit,
				burst:           burst,
				heavyBytes:      heavyBytes,
				action:          action,
			}
			r = r.WithContext(context.WithValue(r.Context(), heavyCommentStateKey{}, state))
			if isUUID {
				state.precheckedUUID = true
				if !state.precheck(w, r) {
					return
				}
			}

			hw := &heavyCommentWriter{
				ResponseWriter: w,
				reqCtx:         r.Context(),
				state:          state,
			}
			next.ServeHTTP(hw, r)
			hw.finish()
		})
	}
}

type heavyCommentWriter struct {
	http.ResponseWriter
	reqCtx      context.Context
	state       *heavyCommentState
	wroteHeader bool
	committed   bool
	refused     bool
	status      int
	buf         bytes.Buffer
}

func (w *heavyCommentWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *heavyCommentWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = status
	if status != http.StatusOK {
		w.committed = true
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if cl, err := strconv.Atoi(w.Header().Get("Content-Length")); err == nil {
		if cl < w.state.heavyBytes {
			w.committed = true
			w.ResponseWriter.WriteHeader(http.StatusOK)
			return
		}
		w.decideHeavyAndCommit()
	}
}

func (w *heavyCommentWriter) decideHeavyAndCommit() {
	if w.committed || w.refused {
		return
	}
	b, ok := w.state.bucket()
	if !ok {
		w.committed = true
		w.ResponseWriter.WriteHeader(http.StatusOK)
		return
	}
	res, allowOK := w.state.limiter.allow(context.WithoutCancel(w.reqCtx), b)
	if !allowOK {
		w.committed = true
		w.ResponseWriter.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set(endpointHeaders.limit, strconv.Itoa(b.limit))
	w.Header().Set(endpointHeaders.remaining, strconv.Itoa(res.Remaining))
	w.Header().Set(endpointHeaders.reset, strconv.FormatInt(time.Now().Add(res.ResetAfter).UnixMilli(), 10))
	w.Header().Set(endpointHeaders.name, b.scope)
	if res.Allowed > 0 {
		w.state.limiter.record(b, APIRateLimitAllow)
		w.committed = true
		w.ResponseWriter.WriteHeader(http.StatusOK)
		return
	}
	w.state.limiter.top.add(b)
	if b.action != entitlement.ActionEnforce {
		w.state.limiter.record(b, APIRateLimitWouldReject)
		w.committed = true
		w.ResponseWriter.WriteHeader(http.StatusOK)
		return
	}
	w.state.limiter.record(b, APIRateLimitReject)
	w.refused = true
	for _, h := range []string{"Content-Length", "X-Comments-Truncated", "X-Comments-Context-Incomplete", "X-Multica-Next-Before", "X-Multica-Next-Before-Id"} {
		w.Header().Del(h)
	}
	writeAPIRateLimited(w.ResponseWriter, b, res.RetryAfter)
}

func (w *heavyCommentWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.refused {
		return len(p), nil
	}
	if w.committed {
		return w.ResponseWriter.Write(p)
	}
	_, _ = w.buf.Write(p)
	if w.buf.Len() >= w.state.heavyBytes {
		w.decideHeavyAndCommit()
		if w.refused {
			w.buf.Reset()
			return len(p), nil
		}
		if w.committed && w.buf.Len() > 0 {
			_, err := w.ResponseWriter.Write(w.buf.Bytes())
			w.buf.Reset()
			if err != nil {
				return 0, err
			}
		}
	}
	return len(p), nil
}

func (w *heavyCommentWriter) finish() {
	if w.refused || w.committed || !w.wroteHeader {
		return
	}
	if w.buf.Len() >= w.state.heavyBytes {
		w.decideHeavyAndCommit()
		if w.refused {
			w.buf.Reset()
			return
		}
	} else {
		w.committed = true
		w.ResponseWriter.WriteHeader(w.status)
	}
	if w.buf.Len() > 0 {
		_, _ = w.ResponseWriter.Write(w.buf.Bytes())
		w.buf.Reset()
	}
}

func (l *APIRateLimiter) record(b apiBucket, decision string) {
	if l.metrics != nil {
		l.metrics.RecordAPIRateLimitDecision(string(b.class), decision)
	}
}

// requestClass reads the credential Auth verified and the person its requests
// count against. It never reads anything the client sent itself.
func requestClass(r *http.Request) (APIRateLimitClass, string) {
	userID := r.Header.Get("X-User-ID")
	if r.Header.Get("X-Actor-Source") == "task_token" {
		// An agent run counts against the agent's owner, whoever's runtime it
		// is on: counted per run, every new run would start on a full bucket.
		// X-User-ID is the runtime's owner, kept for an agent nobody owns.
		if run, ok := TaskRunFromContext(r.Context()); ok && run.AgentOwnerID.Valid {
			userID = util.UUIDToString(run.AgentOwnerID)
		}
		return APIRateLimitTask, userID
	}
	if IsPersonalAccessToken(r.Context()) {
		return APIRateLimitPAT, userID
	}
	return APIRateLimitSession, userID
}

// bucket picks the bucket a request is counted in. ok=false admits it
// uncounted: its class has no limit here.
func (l *APIRateLimiter) bucket(r *http.Request) (apiBucket, bool) {
	ctx := r.Context()
	class, userID := requestClass(r)
	envLimit := l.cfg.perHour(class)
	envBucket := func(scope, key string) (apiBucket, bool) {
		if envLimit <= 0 {
			return apiBucket{}, false
		}
		return apiBucket{
			class: class, scope: scope, key: "mul:api:" + string(class) + ":" + key, userID: userID,
			limit: envLimit, period: time.Hour, action: l.cfg.Action,
		}, true
	}
	if class == APIRateLimitTask {
		// Auth wrote the token's own workspace over whatever the client sent,
		// so it needs no membership check.
		return envBucket("agent owner", userID+":"+r.Header.Get("X-Workspace-ID"))
	}
	cloud := class == APIRateLimitPAT && l.gates != nil
	if userID == "" || (envLimit <= 0 && !cloud) {
		return apiBucket{}, false
	}

	// A PAT bound to one workspace counts there; anything else names its
	// workspace by ID, which counts only for a member.
	workspaceID := ""
	if pat, ok := PersonalAccessTokenFromContext(ctx); ok && pat.WorkspaceID != "" {
		workspaceID = pat.WorkspaceID
	} else {
		var ok bool
		if workspaceID, ok = l.memberWorkspace(ctx, userID, bucketWorkspace(r, class)); !ok {
			// Redis is failing: counting would fail too, and the database
			// must not take every membership check instead.
			l.record(apiBucket{class: class}, APIRateLimitFailOpen)
			return apiBucket{}, false
		}
	}
	if workspaceID == "" {
		return envBucket("account", userID)
	}
	key := userID + ":" + workspaceID
	if !cloud {
		return envBucket("workspace", key)
	}
	decision, ok := l.gate(ctx, workspaceID)
	switch decision.Reason {
	case entitlement.ReasonUnavailable, entitlement.ReasonInvalidPolicy, entitlement.ReasonVersionRegression:
		// Cloud failed fast rather than slowly; admitted all the same.
		l.record(apiBucket{class: class}, APIRateLimitFailOpen)
		return apiBucket{}, false
	}
	if !ok || decision.Gate.Limit == nil ||
		(decision.Gate.Action != entitlement.ActionObserve && decision.Gate.Action != entitlement.ActionEnforce) {
		return apiBucket{}, false
	}
	return apiBucket{
		class: class, scope: "workspace", key: "mul:api:" + string(class) + ":" + key, userID: userID,
		limit: *decision.Gate.Limit, period: time.Hour, action: decision.Gate.Action,
	}, true
}

// bucketWorkspace is the workspace ID a request is counted under, before the
// membership check; "" counts it in the person's own bucket. The server acts
// on a slug before an ID, and on ?workspace_id or X-Workspace-ID depending on
// the route, so an ID counts only where it cannot disagree with the workspace
// acted on: two different IDs count in the person's bucket, and so does a PAT
// request that names a slug. The app's sessions send their slug with the
// matching X-Workspace-ID, which keeps them in the workspace's bucket.
func bucketWorkspace(r *http.Request, class APIRateLimitClass) string {
	query := r.URL.Query()
	id, queryID := r.Header.Get("X-Workspace-ID"), query.Get("workspace_id")
	if id == "" {
		id = queryID
	} else if queryID != "" && !strings.EqualFold(id, queryID) {
		return ""
	}
	if class == APIRateLimitPAT && (r.Header.Get("X-Workspace-Slug") != "" || query.Get("workspace_slug") != "") {
		return ""
	}
	return id
}

// memberWorkspace returns the workspace named by id when the user is a member
// of it, so a made-up workspace ID cannot open a fresh bucket. Anything else,
// "", counts in the user's own bucket. ok=false means the membership cache's
// Redis failed, and the request should be admitted uncounted.
func (l *APIRateLimiter) memberWorkspace(ctx context.Context, userID, id string) (string, bool) {
	if id == "" || l.queries == nil {
		return "", true
	}
	wsUUID, err := util.ParseUUID(id)
	if err != nil {
		return "", true
	}
	userUUID, err := util.ParseUUID(userID)
	if err != nil {
		return "", true
	}
	workspaceID := util.UUIDToString(wsUUID)
	cacheCtx, cancel := context.WithTimeout(ctx, apiRateLimitTimeout)
	defer cancel()
	cached, err := l.memberships.Lookup(cacheCtx, userID, workspaceID)
	if err != nil {
		slog.Debug("api rate limit: membership cache unavailable; admitting request", "error", err)
		return "", false
	}
	if cached {
		return workspaceID, true
	}
	member, err := l.queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID: userUUID, WorkspaceID: wsUUID,
	})
	if err != nil {
		return "", true
	}
	// Every reader takes a cached entry for a member who is not a guest, and
	// some skip the guest checks on a hit. A guest still counts in the
	// workspace, but is looked up each time, as the handlers do.
	if !projectaccess.IsGuestRole(member.Role) {
		// Its own budget: the lookup and the query may have spent the first.
		setCtx, cancelSet := context.WithTimeout(context.WithoutCancel(ctx), apiRateLimitTimeout)
		defer cancelSet()
		l.memberships.Set(setCtx, userID, workspaceID)
	}
	return workspaceID, true
}

// gate reads the workspace's api_requests policy, waiting at most
// apiRateLimitGateWait for a policy that is not cached.
func (l *APIRateLimiter) gate(ctx context.Context, workspaceID string) (entitlement.Decision, bool) {
	id, err := uuid.Parse(workspaceID)
	if err != nil {
		return entitlement.Decision{}, false
	}
	result := make(chan entitlement.Decision, 1)
	go func() { result <- l.gates.Gate(ctx, id, entitlement.GateAPIRequests) }()
	timer := time.NewTimer(apiRateLimitGateWait)
	defer timer.Stop()
	select {
	case decision := <-result:
		return decision, true
	case <-timer.C:
		if l.metrics != nil {
			l.metrics.RecordAPIRateLimitDecision(string(APIRateLimitPAT), APIRateLimitFailOpen)
		}
		return entitlement.Decision{}, false
	}
}

type rateLimitHeaders struct{ limit, remaining, reset, name string }

var requestHeaders = rateLimitHeaders{
	limit:     "X-RateLimit-Requests-Limit",
	remaining: "X-RateLimit-Requests-Remaining",
	reset:     "X-RateLimit-Requests-Reset",
}

var endpointHeaders = rateLimitHeaders{
	limit:     "X-RateLimit-Endpoint-Requests-Limit",
	remaining: "X-RateLimit-Endpoint-Requests-Remaining",
	reset:     "X-RateLimit-Endpoint-Requests-Reset",
	name:      "X-RateLimit-Endpoint-Name",
}

// APIRateLimitHeaders lists the response headers the limiter sets, for CORS.
func APIRateLimitHeaders() []string {
	return []string{
		"Retry-After",
		requestHeaders.limit, requestHeaders.remaining, requestHeaders.reset,
		"X-RateLimit-Requests-Cost",
		endpointHeaders.limit, endpointHeaders.remaining, endpointHeaders.reset, endpointHeaders.name,
	}
}

func writeAPIRateLimited(w http.ResponseWriter, b apiBucket, retryAfter time.Duration) {
	secs := int(math.Ceil(retryAfter.Seconds()))
	if secs < 1 {
		secs = 1
	}
	var msg string
	switch {
	case b.class == APIRateLimitUnauthenticated:
		msg = fmt.Sprintf("Too many failed authentication attempts from this address. Retry in %d seconds.", secs)
	case b.scope == heavyCommentsEndpointScope:
		msg = fmt.Sprintf("Rate limit exceeded: large comment list responses on one issue are limited to %d per hour (burst %d) for personal access tokens. Retry in %d seconds. Fetch only new comments with `multica issue comment list <issue-id> --since <RFC3339>`, or scan threads with `--roots-only --summary` and `--thread <comment-id> --tail 30`; see %s",
			b.limit, b.effectiveBurst(), secs, APIRateLimitDocsURL())
	default:
		msg = fmt.Sprintf("Rate limit exceeded: %s. Retry in %d seconds. Instead of polling, wait for changes with `multica issue wakeup` or the /ws event stream; see %s",
			describeBucket(b), secs, APIRateLimitDocsURL())
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": APIRateLimitCode})
}

func describeBucket(b apiBucket) string {
	per := "hour"
	if b.period != time.Hour {
		per = b.period.String()
	}
	who := map[APIRateLimitClass]string{
		APIRateLimitPAT:     "personal access tokens",
		APIRateLimitSession: "signed-in sessions",
		APIRateLimitTask:    "agent runs",
	}[b.class]
	switch b.scope {
	case "workspace":
		return fmt.Sprintf("%s are limited to %d requests per %s for each person in a workspace", who, b.limit, per)
	case "account":
		return fmt.Sprintf("%s are limited to %d requests per %s for each person outside a workspace (requests without an X-Workspace-ID header)", who, b.limit, per)
	case "agent owner":
		return fmt.Sprintf("%s are limited to %d requests per %s for each agent owner in a workspace", who, b.limit, per)
	default:
		return fmt.Sprintf("%s is limited to %d requests per %s for each caller", b.scope, b.limit, per)
	}
}
