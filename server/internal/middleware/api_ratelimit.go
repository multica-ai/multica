package middleware

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/go-redis/redis_rate/v10"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/projectaccess"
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
	// APIRateLimitDocsURL explains the limits and the alternatives to polling.
	APIRateLimitDocsURL = "https://multica.ai/docs/auth-tokens#rate-limits"

	// apiRateLimitTimeout bounds the Redis round trips one request spends on
	// the limiter. Past it the request is admitted: a slow Redis must not
	// slow every API call down with it.
	apiRateLimitTimeout = 100 * time.Millisecond
	// apiRateLimitGateWait bounds how long a request waits for the
	// workspace's Cloud policy when it is not cached. The fetch keeps going
	// and fills the cache for later requests; this one is admitted.
	apiRateLimitGateWait = 200 * time.Millisecond
)

// APIRateLimitConfig is the deployment's own configuration. Every limit is
// requests per hour, and 0 leaves that class unlimited. With Multica Cloud
// connected, a PAT request in a workspace takes its limit and action from the
// workspace's api_requests gate instead; these limits then apply only to
// requests outside a workspace.
type APIRateLimitConfig struct {
	// Action applies to every limit here: observe admits a request past the
	// limit and reports it, enforce refuses it. Empty or off disables them.
	Action                 entitlement.Action
	PATPerHour             int
	SessionPerHour         int
	TaskPerHour            int
	UnauthenticatedPerHour int
	TrustedProxies         []netip.Prefix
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
	configured := deps.Gates != nil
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
	period time.Duration
	action entitlement.Action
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
		if b, ok := l.bucket(r); ok && !l.admit(w, r, b, requestHeaders) {
			return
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
	res, ok := l.allow(r.Context(), b)
	if !ok {
		return true
	}
	w.Header().Set(h.limit, strconv.Itoa(b.limit))
	w.Header().Set(h.remaining, strconv.Itoa(res.Remaining))
	w.Header().Set(h.reset, strconv.FormatInt(time.Now().Add(res.ResetAfter).UnixMilli(), 10))
	if h.name != "" {
		w.Header().Set(h.name, b.scope)
	}
	if res.Allowed > 0 {
		l.record(b, APIRateLimitAllow)
		return true
	}
	l.top.add(b)
	if b.action != entitlement.ActionEnforce {
		l.record(b, APIRateLimitWouldReject)
		return true
	}
	l.record(b, APIRateLimitReject)
	writeAPIRateLimited(w, b, res.RetryAfter)
	return false
}

// allow takes one request from b. ok=false means Redis failed or was too slow
// and the request is admitted without being counted.
func (l *APIRateLimiter) allow(ctx context.Context, b apiBucket) (*redis_rate.Result, bool) {
	ctx, cancel := context.WithTimeout(ctx, apiRateLimitTimeout)
	defer cancel()
	res, err := l.limiter.Allow(ctx, b.key, redis_rate.Limit{Rate: b.limit, Burst: b.limit, Period: b.period})
	if err != nil {
		l.record(b, APIRateLimitFailOpen)
		slog.Debug("api rate limit: redis unavailable; admitting request", "class", b.class, "error", err)
		return nil, false
	}
	return res, true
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
	default:
		msg = fmt.Sprintf("Rate limit exceeded: %s. Retry in %d seconds. Instead of polling, wait for changes with `multica issue wakeup` or the /ws event stream; see %s",
			describeBucket(b), secs, APIRateLimitDocsURL)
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
