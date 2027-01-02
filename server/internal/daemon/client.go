package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/localenv"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/httptransport"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// requestError is returned by postJSON/getJSON when the server responds with an error status.
type requestError struct {
	Method     string
	Path       string
	StatusCode int
	Body       string
}

func (e *requestError) Error() string {
	return fmt.Sprintf("%s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

var errInvalidResponseBody = errors.New("invalid response body")

// isWorkspaceNotFoundError returns true if the error is a 404 with "workspace not found" body.
func isWorkspaceNotFoundError(err error) bool {
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return false
	}
	if reqErr.StatusCode != http.StatusNotFound {
		return false
	}
	return strings.Contains(strings.ToLower(reqErr.Body), "workspace not found")
}

// isTaskNotFoundError returns true if the error is a 404 with "task not found"
// body. The daemon uses this to detect that a task was deleted server-side
// (issue removed, agent reassigned, ...) while the local agent was still
// running, so it can interrupt the agent rather than letting it keep
// emitting tool calls against a dead task.
func isTaskNotFoundError(err error) bool {
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return false
	}
	if reqErr.StatusCode != http.StatusNotFound {
		return false
	}
	return strings.Contains(strings.ToLower(reqErr.Body), "task not found")
}

// isUnauthorizedError returns true if the error is a 401 from the server.
// Used by the token-renewal loop to surface a clear "re-login required"
// message instead of a generic transport-level retry.
func isUnauthorizedError(err error) bool {
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return false
	}
	return reqErr.StatusCode == http.StatusUnauthorized
}

// isRuntimeNotFoundError returns true if the error is a 404 with "runtime not
// found" body. The daemon uses this to detect that the runtime row was deleted
// server-side (UI Delete, 7-day offline GC) while the daemon was still
// heartbeating against the dead UUID, so it can prune the stale runtime from
// its local state and re-register instead of looping on the dead ID forever.
//
// Server-side, this body is paired with pgx.ErrNoRows specifically (other DB
// errors return 500), so a transient DB hiccup cannot make the daemon
// self-cleanup.
func isRuntimeNotFoundError(err error) bool {
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return false
	}
	if reqErr.StatusCode != http.StatusNotFound {
		return false
	}
	return strings.Contains(strings.ToLower(reqErr.Body), "runtime not found")
}

// Client handles HTTP communication with the Multica server daemon API.
type Client struct {
	restartInstance func() *protocol.RestartInstance
	baseURL         string
	token           string
	client          *http.Client

	// bundleClient downloads skill bundles. Unlike client it carries no fixed
	// Timeout: bundles can be large and slow on jittery links, so the caller
	// supplies a per-request, size-scaled deadline via context instead of
	// being capped by the 30s control-plane timeout that fits heartbeat /
	// claim but not a multi-megabyte body read. (GitHub #4505)
	bundleClient *http.Client

	// Identity headers sent on every request as X-Client-*. Populated by
	// SetIdentity(); empty values are simply omitted.
	platform string
	version  string
	os       string

	workspaceMu                    sync.Mutex
	workspaceETag                  string
	workspaceCache                 []WorkspaceInfo
	workspaceCacheValid            bool
	legacyWorkspaceEndpointEnabled bool
	issueGCBatchMu                 sync.Mutex
	legacyIssueGCBatchEnabled      bool
	workspaceGCBatchMu             sync.Mutex
	legacyWorkspaceGCBatchEnabled  bool
}

// NewClient creates a new daemon API client.
func NewClient(baseURL string) *Client {
	return &Client{
		baseURL:      baseURL,
		client:       &http.Client{Timeout: 30 * time.Second, Transport: newAPITransport()},
		bundleClient: &http.Client{Transport: newAPITransport()},
		platform:     "daemon",
		os:           normalizeGOOS(runtime.GOOS),
	}
}

// newAPITransport clones the default transport and adds any extra trust roots
// from MULTICA_CA_BUNDLE / SSL_CERT_FILE (see httptransport.RootCAs).
func newAPITransport() http.RoundTripper {
	rt := httptransport.CloneDefault()
	if t, ok := rt.(*http.Transport); ok {
		httptransport.ApplyRootCAs(t)
	}
	return rt
}

// CloseIdleConnections drops pooled daemon HTTP connections. The
// daemon calls this after repeated heartbeat transport failures so a stale
// keep-alive socket from a server restart cannot delay recovery indefinitely.
func (c *Client) CloseIdleConnections() {
	if c == nil {
		return
	}
	if c.client != nil {
		c.client.CloseIdleConnections()
	}
	if c.bundleClient != nil {
		c.bundleClient.CloseIdleConnections()
	}
}

// normalizeGOOS maps Go's runtime.GOOS values to the protocol vocabulary
// used by X-Client-OS / client_os ("macos" / "windows" / "linux").
func normalizeGOOS(goos string) string {
	switch goos {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	default:
		return goos
	}
}

// SetVersion records the daemon's CLI version, sent as X-Client-Version.
// Called by Daemon.Run after config is loaded.
func (c *Client) SetVersion(v string) {
	c.version = v
}

// setIdentityHeaders attaches X-Client-Platform/Version/OS to req when set.
func (c *Client) setIdentityHeaders(req *http.Request) {
	if c.platform != "" {
		req.Header.Set("X-Client-Platform", c.platform)
	}
	if c.version != "" {
		req.Header.Set("X-Client-Version", c.version)
	}
	if c.os != "" {
		req.Header.Set("X-Client-OS", c.os)
	}
	req.Header.Set("X-Client-Capabilities", daemonHTTPClientCapabilities())
}

// daemonClientCapabilities is the X-Client-Capabilities value the daemon
// advertises on the WS handshake. A claim built over WS gets the common
// capability gating plus WS-only scheduling metadata. rpc-v1 advertises WS
// request/response support (MUL-4257).
func daemonClientCapabilities() string {
	return strings.Join(append(daemonCommonCapabilities(),
		protocol.DaemonCapabilityClaimPollHintsV1,
	), ",")
}

// daemonHTTPClientCapabilities omits claim-poll-hints-v1 because HTTP fallback
// responses cannot drive the healthy-WS scheduler. Advertising it there would
// make the server run the deferred-task hint query only for the daemon to ignore
// the result.
func daemonHTTPClientCapabilities() string {
	return strings.Join(daemonCommonCapabilities(), ",")
}

func daemonCommonCapabilities() []string {
	return []string{
		protocol.DaemonCapabilityForceRecheckV1,
		protocol.DaemonCapabilitySkillBundlesV1,
		protocol.DaemonCapabilityCoalescedCommentsV1,
		protocol.DaemonCapabilityLocalWorktreeV1,
		protocol.DaemonCapabilitySourceContextQuickCreateV1,
		protocol.DaemonCapabilityRPCV1,
		protocol.DaemonCapabilityPlatformSkillV1,
		protocol.DaemonCapabilityCheckoutKeepsWorkV1,
		protocol.DaemonCapabilityJoinedWakeupsV1,
		protocol.DaemonCapabilityWorkflowStatusRulesV1,
		protocol.DaemonCapabilityWorkflowStatusMapV1,
		protocol.DaemonCapabilityCLICommentSteerV1,
		protocol.DaemonCapabilityDocCommentV1,
		protocol.DaemonCapabilityLarkCLIAutoInstallV1,
		protocol.DaemonCapabilityGithubStarV1,
		protocol.DaemonCapabilityFirstTurnIssueV1,
	}
}

// SetToken sets the auth token for authenticated requests.
func (c *Client) SetToken(token string) {
	c.token = token
}

// Token returns the current auth token.
func (c *Client) Token() string {
	return c.token
}

func (c *Client) ClaimTask(ctx context.Context, runtimeID string) (*Task, error) {
	var resp struct {
		Task *Task `json:"task"`
	}
	if err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/tasks/claim", runtimeID), map[string]any{}, &resp); err != nil {
		return nil, err
	}
	return resp.Task, nil
}

func (c *Client) ResolveRemoteMCPCredential(ctx context.Context, daemonToken, taskID, contributionID string) (http.Header, error) {
	var response struct {
		CredentialHeader string `json:"credential_header"`
		Credential       string `json:"credential"`
	}
	// A Plugin-contributed connection keeps its credential in the Plugin's own
	// secret storage, which a different route serves. The marker travels on the
	// contribution id because that is all the broker hands back at dial time.
	route := "remote-mcp"
	if strings.HasPrefix(contributionID, remotemcp.PluginContributionPrefix) {
		route = "plugin-mcp"
	}
	path := fmt.Sprintf("/api/daemon/tasks/%s/%s/%s/credential",
		url.PathEscape(taskID), route, url.PathEscape(contributionID))
	if err := c.getJSONWithToken(ctx, path, daemonToken, &response); err != nil {
		return nil, err
	}
	headers := make(http.Header)
	if response.CredentialHeader != "" {
		headers.Set(response.CredentialHeader, response.Credential)
	}
	return headers, nil
}

// batchClaimRequestTimeout is the short, request-scoped deadline for the
// machine-level batch claim (MUL-4257). Unlike the per-runtime claim — which
// gets the full 30s control-plane timeout because a stall there only blocks
// that one runtime's goroutine — the batch call covers every runtime the
// daemon hosts in a single request, so a slow claim would delay ALL of them
// (the head-of-line coupling the per-runtime pollers were split to avoid,
// MUL-1744). Bounding the batch to a few seconds caps that worst-case
// starvation; a claim that commits server-side after the client gives up is
// recovered by ReclaimStaleDispatchedTasksForRuntimes on the next poll. Kept
// comfortably above p99 claim latency so recovery stays the exception.
const batchClaimRequestTimeout = protocol.DaemonBatchClaimRequestTimeout

// claimTasksResult carries optional scheduling metadata understood only by
// daemons advertising claim-poll-hints-v1. A zero-value result is deliberately
// conservative: it makes the poller retain PollInterval, which protects new
// daemons talking to old servers and claims whose WS outcome was uncertain.
//
// ForceRecheckedRuntimeIDs is the server's force_rechecked_runtime_ids
// acknowledgement (#7452): the forced runtimes the server observed genuinely
// idle this cycle (a zero-candidate scan, cache re-armed). It is a POINTER so absence is distinguishable from emptiness:
// a non-nil empty slice means an upgraded server acknowledged nothing, so the
// caller keeps every drained runtime forced; nil means the server omitted the
// field (it predates #7452, or the legacy per-runtime fallback ran), so the
// caller drops the drained hints as before #7452 and the empty-claim TTL stays
// the outer bound. The WS transport also synthesizes values: the cooldown
// branch returns present-but-empty (nothing was sent) and the uncertain-after-
// send branch acknowledges the whole drained set (a frame went out, so
// replaying the hint could double-claim).
type claimTasksResult struct {
	Tasks                       []*Task   `json:"tasks"`
	ClaimPollHintSupported      bool      `json:"claim_poll_hint_supported,omitempty"`
	NextDeferredTaskAfterMillis int64     `json:"next_deferred_task_after_ms,omitempty"`
	ForceRecheckedRuntimeIDs    *[]string `json:"force_rechecked_runtime_ids,omitempty"`
	ClaimedOverWS               bool      `json:"-"`
}

// ClaimTasks is the machine-level (MUL-4257) batch counterpart of ClaimTask:
// it asks the server, in a single request, to claim up to maxTasks tasks across
// every runtime the daemon hosts. daemonID scopes the request to this machine —
// the server rejects any runtime_id whose runtime.daemon_id doesn't match, so a
// stale/crossed runtime set can't claim another machine's tasks. Each returned
// Task carries its own RuntimeID so the daemon routes it to the matching
// runtime locally. The request runs under a short, request-scoped deadline
// (batchClaimRequestTimeout) rather than the shared 30s control-plane timeout so
// one slow claim cannot stall the whole batch; the deadline propagates to the
// server and cancels the in-flight query there too.
func (c *Client) ClaimTasks(ctx context.Context, daemonID string, runtimeIDs []string, maxTasks int) ([]*Task, error) {
	result, err := c.claimTasksWithHints(ctx, daemonID, runtimeIDs, maxTasks)
	return result.Tasks, err
}

// claimTasksWithHints issues the HTTP batch claim and returns the full
// claimTasksResult, including any scheduling hints and the #7452
// force_rechecked_runtime_ids acknowledgement. forceRecheckIDs are the runtimes
// woken since the last claim; they ride along in the request body so the server
// bypasses their cached "empty" verdict for exactly this claim.
func (c *Client) claimTasksWithHints(ctx context.Context, daemonID string, runtimeIDs []string, maxTasks int, forceRecheckIDs ...string) (claimTasksResult, error) {
	return c.claimTasksWithBody(ctx, claimTasksBody(daemonID, runtimeIDs, maxTasks, forceRecheckIDs...))
}

// claimTasksWithBody posts an already-built batch-claim body, so the WS-first
// policy can send the same body (including held_task_ids) over HTTP.
func (c *Client) claimTasksWithBody(ctx context.Context, body map[string]any) (claimTasksResult, error) {
	reqCtx, cancel := context.WithTimeout(ctx, batchClaimRequestTimeout)
	defer cancel()
	var resp claimTasksResult
	if err := c.postJSON(reqCtx, "/api/daemon/tasks/claim", body, &resp); err != nil {
		return claimTasksResult{}, err
	}
	return resp, nil
}

// claimTasksBody builds the batch-claim request body shared by the HTTP and
// WS-first transports so both stay byte-identical. force_recheck_runtime_ids
// (#7452) is an optional, additive field: it is omitted when no runtime was
// woken so a steady-state poll is exactly the pre-#7452 request, and an older
// server that does not know the field simply ignores it.
func claimTasksBody(daemonID string, runtimeIDs []string, maxTasks int, forceRecheckIDs ...string) map[string]any {
	body := map[string]any{
		"daemon_id":   daemonID,
		"runtime_ids": runtimeIDs,
		"max_tasks":   maxTasks,
	}
	if len(forceRecheckIDs) > 0 {
		body["force_recheck_runtime_ids"] = forceRecheckIDs
	}
	return body
}

// isBatchClaimUnsupported reports whether err is a 404 from the batch claim
// endpoint — i.e. the server predates the /api/daemon/tasks/claim route and the
// daemon must fall back to the legacy per-runtime claim (MUL-4257). The batch
// handler itself never returns 404, so a 404 here means the route is
// unregistered on an un-upgraded server.
func isBatchClaimUnsupported(err error) bool {
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return false
	}
	return reqErr.StatusCode == http.StatusNotFound
}

// claimTasksLegacy is the pre-batch compatibility fallback (MUL-4257): claim per
// runtime via the legacy POST /api/daemon/runtimes/{id}/tasks/claim so a new
// daemon still works against a server that has no batch route. Returns up to
// maxTasks tasks. A per-runtime error is only propagated when nothing has been
// claimed yet; otherwise the partial result is returned and the next poll
// retries the rest.
func (c *Client) claimTasksLegacy(ctx context.Context, runtimeIDs []string, maxTasks int) ([]*Task, error) {
	if maxTasks <= 0 {
		return nil, nil
	}
	out := make([]*Task, 0, maxTasks)
	for _, rid := range runtimeIDs {
		if len(out) >= maxTasks {
			break
		}
		task, err := c.ClaimTask(ctx, rid)
		if err != nil {
			if len(out) == 0 {
				return nil, err
			}
			return out, nil
		}
		if task != nil {
			out = append(out, task)
		}
	}
	return out, nil
}

// TransferStats records successful HTTP response-body bytes read by a logical
// call. For a skill-bundle download it separates "the link never produced a
// successful response" from "a 2xx body arrived but did not finish" — a
// distinction the failure text could not previously express, so a connectivity
// fault read as a broken skill and sent reporters chasing the wrong thing
// (GitHub #7386).
//
// Across retries the fields keep the high-water mark rather than the last
// attempt: the question they answer is "did this link ever get anywhere", and
// one attempt that reached the body says more than a later one that did not.
// The zero value is usable, and every method is nil-safe so callers that do
// not want the accounting can pass nil.
type TransferStats struct {
	// ResponseStarted reports whether 2xx response headers ever arrived. Error
	// response bodies are deliberately excluded: their bytes describe a server
	// business error, not progress downloading a skill bundle.
	ResponseStarted bool
	// BytesRead is the most response-body bytes any single attempt read.
	BytesRead int64
}

func (t *TransferStats) observeResponseStarted() {
	if t != nil {
		t.ResponseStarted = true
	}
}

// wrap returns r instrumented to feed this attempt's byte count back into t.
func (t *TransferStats) wrap(r io.Reader) io.Reader {
	if t == nil {
		return r
	}
	return &countingReader{inner: r, stats: t}
}

// countingReader tallies one attempt and raises the parent high-water mark as
// it goes, so a failure mid-body still reports how far that attempt got.
type countingReader struct {
	inner   io.Reader
	stats   *TransferStats
	attempt int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.inner.Read(p)
	if n > 0 {
		c.attempt += int64(n)
		if c.attempt > c.stats.BytesRead {
			c.stats.BytesRead = c.attempt
		}
	}
	return n, err
}

// ResolveSkillBundle downloads a single skill bundle. It uses bundleClient (no
// fixed timeout) so the deadline is governed entirely by ctx, which the daemon
// scales to the bundle's size, and retries transient transport blips within
// whatever budget ctx leaves. Resolving one skill per request — rather than the
// agent's whole bundle in one atomic body read — lets each download fit its own
// deadline and be cached independently, so a slow link makes incremental
// progress instead of failing the entire set on every dispatch. (GitHub #4505)
func (c *Client) ResolveSkillBundle(ctx context.Context, runtimeID, taskID string, ref SkillRefData) (SkillData, TransferStats, error) {
	var resp struct {
		Bundles []SkillData `json:"bundles"`
	}
	var stats TransferStats
	path := fmt.Sprintf("/api/daemon/runtimes/%s/tasks/%s/skill-bundles/resolve", runtimeID, taskID)
	if err := c.postJSONViaWithRetry(ctx, c.bundleClient, path, map[string]any{
		"skills": []SkillRefData{ref},
	}, &resp, skillBundleResolveRetrySchedule, &stats); err != nil {
		return SkillData{}, stats, err
	}
	if len(resp.Bundles) != 1 {
		return SkillData{}, stats, fmt.Errorf("resolve skill bundle: expected 1 bundle, got %d", len(resp.Bundles))
	}
	return resp.Bundles[0], stats, nil
}

func (c *Client) ExtendTaskPrepareLease(ctx context.Context, runtimeID, taskID string) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/tasks/%s/prepare-lease", runtimeID, taskID), map[string]any{}, nil)
}

type TaskSupplement struct {
	CommentID  string `json:"comment_id"`
	AuthorType string `json:"author_type"`
	AuthorName string `json:"author_name"`
	Content    string `json:"content"`
	// Attachments bound to the steered comment or message. Older servers
	// omit the field; the references inlined into the content stay the only
	// attachment signal then.
	Attachments []TaskSupplementAttachment `json:"attachments,omitempty"`
}

func (c *Client) ClaimTaskSupplement(ctx context.Context, taskID string) (*TaskSupplement, error) {
	var supplement TaskSupplement
	if err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/supplements/claim", taskID), map[string]any{
		"capabilities": []string{protocol.DaemonCapabilityTaskSupplementAuthorV1},
	}, &supplement); err != nil {
		return nil, err
	}
	if supplement.CommentID == "" {
		return nil, nil
	}
	return &supplement, nil
}

func (c *Client) AckTaskSupplement(ctx context.Context, taskID, commentID string, delivered bool, errText string) error {
	return c.postJSONWithRetry(ctx,
		fmt.Sprintf("/api/daemon/tasks/%s/supplements/%s/ack", taskID, commentID),
		map[string]any{"delivered": delivered, "error": errText}, nil,
		[]time.Duration{0, 100 * time.Millisecond, 300 * time.Millisecond})
}

// startTaskRetrySchedule allows two short reconnects without the terminal
// callbacks' 124s backoff. The whole start has a 30s budget (not 3 x the HTTP
// client's 30s timeout). Preparation keeps renewing its 45s lease every 15s
// throughout requests and backoff; its own deadline can end this sooner.
// runTask calls this once. Task-level retries are separate executions, with
// fresh claims, and cannot reuse this acknowledgement.
var startTaskRetrySchedule = []time.Duration{500 * time.Millisecond, 2 * time.Second}

const (
	startTaskTimeout = 30 * time.Second
	// Start responses can include an issue snapshot alongside the capability.
	maxStartTaskResponseBytes = 1 << 20
)

var errStartClaimRejected = errors.New("task start claim rejected")

// startTaskResult is what the server's start response tells the daemon about
// the run. Older servers omit both fields.
type startTaskResult struct {
	SupplementNegotiated bool
	// ProgressPublished means the server announced the launch itself.
	ProgressPublished bool
}

func (c *Client) StartTask(ctx context.Context, task Task, capabilities ...string) (startTaskResult, error) {
	var started startTaskResult
	var decodeResponse responseDecoder = func(r io.Reader) error {
		data, err := io.ReadAll(io.LimitReader(r, maxStartTaskResponseBytes+1))
		if err != nil {
			return err
		}
		if len(data) > maxStartTaskResponseBytes {
			return fmt.Errorf("%w: task start exceeds %d bytes", errInvalidResponseBody, maxStartTaskResponseBytes)
		}
		var response struct {
			SupplementCapability     string `json:"supplement_capability"`
			ProcessCleanupCapability string `json:"process_cleanup_capability"`
			StartProgressPublished   bool   `json:"start_progress_published"`
		}
		// Empty acknowledgements start the task without negotiating supplements.
		// Invalid JSON fails without retrying; transport read failures can retry.
		if len(data) != 0 {
			if err := json.Unmarshal(data, &response); err != nil {
				return fmt.Errorf("%w: task start: %w", errInvalidResponseBody, err)
			}
		}
		started = startTaskResult{
			SupplementNegotiated: response.SupplementCapability == protocol.DaemonCapabilityTaskSupplementV1,
			ProgressPublished:    response.StartProgressPublished,
		}
		if slices.Contains(capabilities, protocol.DaemonCapabilityMuseAppProcessCleanupV1) && response.ProcessCleanupCapability != protocol.DaemonCapabilityMuseAppProcessCleanupV1 {
			return fmt.Errorf("%w: Muse app requires server support for remote execution cleanup; upgrade the Multica server before using this runtime", errInvalidResponseBody)
		}
		return nil
	}
	path := fmt.Sprintf("/api/daemon/tasks/%s/start", task.ID)
	if !task.StartClaimSupported {
		// Old servers have no safe replay contract. Preserve one attempt.
		if err := c.postJSON(ctx, path, map[string]any{"capabilities": capabilities}, decodeResponse); err != nil {
			return startTaskResult{}, err
		}
		return started, nil
	}
	if task.RuntimeID == "" || task.DispatchedAt == "" {
		return startTaskResult{}, fmt.Errorf("start task: claim is missing runtime_id or dispatched_at")
	}
	ctx, cancel := context.WithTimeout(ctx, startTaskTimeout)
	defer cancel()
	err := c.postJSONWithRetry(ctx, path, map[string]any{
		"runtime_id":    task.RuntimeID,
		"capabilities":  capabilities,
		"dispatched_at": task.DispatchedAt,
	}, decodeResponse, startTaskRetrySchedule)
	var reqErr *requestError
	if errors.As(err, &reqErr) && reqErr.StatusCode == http.StatusConflict {
		return startTaskResult{}, fmt.Errorf("%w: %w", errStartClaimRejected, err)
	}
	if err != nil {
		return startTaskResult{}, err
	}
	return started, nil
}

// MarkTaskWaitingLocalDirectory parks a freshly-dispatched task in the
// waiting_local_directory state on the server. The daemon calls this after
// it has claimed a task whose project carries a local_directory resource
// but the path mutex is held by another in-flight task. reason is a short
// human-readable hint (e.g. "<path>") surfaced by the UI alongside the
// status. Idempotent on the daemon's side — calling twice with the same
// reason is a no-op once the row is already waiting_local_directory (the
// underlying SQL filters on status='dispatched', so the second call is a
// 400 the daemon swallows and proceeds to wait).
func (c *Client) MarkTaskWaitingLocalDirectory(ctx context.Context, taskID, reason string) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/wait-local-directory", taskID), map[string]any{
		"reason": reason,
	}, nil)
}

// TaskCancelAck is the payload of the daemon's cancel acknowledgement.
type TaskCancelAck struct {
	// Nil is an older daemon with no explicit cleanup acknowledgement.
	ProcessCleanupConfirmed *bool
	// ProcessCleanupCheck accompanies an unconfirmed cleanup this daemon keeps
	// checking.
	ProcessCleanupCheck bool
	// BranchName: a cancelled worktree task has already finalized — its
	// partial work is committed to a branch in the user's repo. The cancel
	// path discards the rest of the result, so this ack is the only channel
	// left to report where that work went.
	BranchName string
	// DurableWorkDir is the configured local_directory path that became
	// authoritative after the disposable task worktree was removed.
	DurableWorkDir string
	// ErrorMessage / FailureReason: set when the cancelled run additionally
	// FAILED to persist its work (worktree Finalize abort). There is no branch
	// then; the error text carrying the preserved-worktree path is the only
	// pointer to the agent's work, and without this the cancel path would
	// swallow it entirely.
	ErrorMessage  string
	FailureReason string
	// RetiredSessionID: a resumed session this run produced no output on
	// before the cancel landed, or one a fresh-session retry abandoned. The
	// server retires it so later triggers start fresh (MUL-8188).
	RetiredSessionID string
}

// AckTaskCancelled tells the server this daemon observed the task's
// cancellation and has finished flushing the transcript (runner.run only
// returns after executeAndDrain's drain wait), so the server can settle its
// deferred chat finalization now instead of waiting out the sweeper grace
// period (#5219). Idempotent server-side.
//
// Retried on transient errors like the complete/fail callbacks: when the ack
// carries a branch or an error it is a terminal delivery — the only pointer to
// the cancelled task's work — and a single lost POST would lose it forever.
// The server never overwrites already-recorded values, so replays are safe.
func (c *Client) AckTaskCancelled(ctx context.Context, taskID string, ack TaskCancelAck) error {
	body := map[string]any{}
	if ack.ProcessCleanupConfirmed != nil {
		body["process_cleanup_confirmed"] = *ack.ProcessCleanupConfirmed
	}
	if ack.ProcessCleanupCheck {
		body["process_cleanup_check"] = true
	}
	if ack.BranchName != "" {
		body["branch_name"] = ack.BranchName
	}
	if ack.DurableWorkDir != "" {
		body["durable_work_dir"] = ack.DurableWorkDir
	}
	if ack.ErrorMessage != "" {
		body["error_message"] = ack.ErrorMessage
	}
	if ack.FailureReason != "" {
		body["failure_reason"] = ack.FailureReason
	}
	if ack.RetiredSessionID != "" {
		body["retired_session_id"] = ack.RetiredSessionID
	}
	return c.postJSONWithRetry(ctx, fmt.Sprintf("/api/daemon/tasks/%s/cancel-ack", taskID), body, nil, defaultTerminalRetrySchedule)
}

// ConfirmTaskProcessCleanup reports that every process a finished
// cleanup_unconfirmed run left behind has exited. confirmed is false when the
// server had nothing to confirm; a 409 means the run's terminal report has not
// landed yet. The caller owns retries.
func (c *Client) ConfirmTaskProcessCleanup(ctx context.Context, taskID string) (bool, error) {
	var resp struct {
		Confirmed bool `json:"confirmed"`
	}
	err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/process-cleanup-confirmed", taskID), map[string]any{}, &resp)
	return resp.Confirmed, err
}

func (c *Client) ReportProgress(ctx context.Context, taskID, summary string, step, total int) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/progress", taskID), map[string]any{
		"summary": summary,
		"step":    step,
		"total":   total,
	}, nil)
}

// TaskMessageData represents a single agent execution message for batch reporting.
type TaskMessageData struct {
	// CallID is an opaque tool-call identity scoped to one backend execution.
	CallID  string         `json:"call_id,omitempty"`
	Seq     int            `json:"seq"`
	Type    string         `json:"type"`
	Tool    string         `json:"tool,omitempty"`
	Content string         `json:"content,omitempty"`
	Input   map[string]any `json:"input,omitempty"`
	Output  string         `json:"output,omitempty"`
	// CreatedAt is when the daemon observed the event, before the 500ms report
	// batch. Without it, every row in one batch gets the same database time.
	CreatedAt time.Time `json:"created_at"`
	// OutputTruncated reports whether Output dropped bytes to fit the preview
	// budget. Tri-state on purpose: nil means this daemon did not measure it,
	// which an older installed daemon talking to a newer server cannot say any
	// other way, and which the server must not record as "complete".
	OutputTruncated *bool `json:"output_truncated,omitempty"`
	// IdempotencyKey lets a batch be sent again after a failure whose outcome
	// the daemon cannot see (a timeout after the server committed) without
	// storing its messages twice.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// ReportTaskMessages posts one transcript batch. flushInterval is the report
// interval the batch was collected over (0 to omit it). The returned interval
// is how often the server wants this run reported from now on, 0 when it does
// not say: older servers never do.
func (c *Client) ReportTaskMessages(ctx context.Context, taskID string, messages []TaskMessageData, flushInterval time.Duration) (time.Duration, error) {
	body := map[string]any{"messages": messages}
	if flushInterval > 0 {
		body["flush_interval_ms"] = flushInterval.Milliseconds()
	}
	var resp struct {
		FlushIntervalMs int64 `json:"flush_interval_ms"`
	}
	err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/messages", taskID), body, responseDecoder(func(r io.Reader) error {
		// A 2xx means the batch is stored. An unreadable body only means
		// the server gave no interval, so it must not turn into a retry.
		_ = json.NewDecoder(r).Decode(&resp)
		return nil
	}))
	if err != nil {
		return 0, err
	}
	if resp.FlushIntervalMs <= 0 {
		return 0, nil
	}
	// Capped before the conversion so no value can overflow a Duration; the
	// caller applies the real bounds.
	return time.Duration(min(resp.FlushIntervalMs, maxTaskMessageFlushInterval.Milliseconds())) * time.Millisecond, nil
}

func (c *Client) CompleteTask(ctx context.Context, taskID, output, branchName, sessionID, workDir string, sessionRolloutMissing bool, retiredSessionID, durableWorkDir string) error {
	return c.completeTaskWithRetrySchedule(ctx, taskID, output, branchName, sessionID, workDir, sessionRolloutMissing, retiredSessionID, durableWorkDir, defaultTerminalRetrySchedule)
}

func (c *Client) completeTaskWithRetrySchedule(ctx context.Context, taskID, output, branchName, sessionID, workDir string, sessionRolloutMissing bool, retiredSessionID, durableWorkDir string, schedule []time.Duration) error {
	body := map[string]any{"output": output}
	if branchName != "" {
		body["branch_name"] = branchName
	}
	if sessionID != "" {
		body["session_id"] = sessionID
	}
	if workDir != "" {
		body["work_dir"] = workDir
	}
	if durableWorkDir != "" {
		body["durable_work_dir"] = durableWorkDir
	}
	if sessionRolloutMissing {
		body["session_rollout_missing"] = true
	}
	if retiredSessionID != "" {
		body["retired_session_id"] = retiredSessionID
	}
	return c.postJSONWithRetry(ctx, fmt.Sprintf("/api/daemon/tasks/%s/complete", taskID), body, nil, schedule)
}

func (c *Client) ReportTaskUsage(ctx context.Context, taskID string, usage []TaskUsageEntry) error {
	if len(usage) == 0 {
		return nil
	}
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/usage", taskID), map[string]any{
		"usage": usage,
	}, nil)
}

// ReportTaskUsageSnapshot posts the same rows mid-run, as a cumulative snapshot
// of what the agent has spent so far (STOE-30). UpsertTaskUsage overwrites per
// (task_id, provider, model), so snapshots cannot accumulate; the flag is what
// keeps the server's additive metrics counter and per-run log on the terminal
// report, where they would otherwise bill each flush against the last.
// TaskEnvironmentReport is one entry of a task's environment snapshot.
type TaskEnvironmentReport struct {
	Key       string     `json:"key"`
	Source    string     `json:"source"`
	Kind      string     `json:"kind,omitempty"`
	Repo      string     `json:"repo,omitempty"`
	Name      string     `json:"name"`
	Label     string     `json:"label"`
	URL       string     `json:"url"`
	Port      int        `json:"port"`
	State     string     `json:"state"`
	Detail    string     `json:"detail"`
	StartedAt time.Time  `json:"started_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Excerpt   string     `json:"excerpt,omitempty"`
}

// ReportTaskEnvironments replaces the task's environment snapshot; whatever
// it leaves out the server records as stopped. controllable tells the server
// this daemon carries out environment commands. changesOnly reports that the
// server needs an unchanged snapshot only every environmentChangesOnlyResend;
// older servers never say so and expect it every environmentHeartbeat.
func (c *Client) ReportTaskEnvironments(ctx context.Context, taskID string, envs []TaskEnvironmentReport) (changesOnly bool, err error) {
	if envs == nil {
		envs = []TaskEnvironmentReport{}
	}
	var resp struct {
		ChangesOnly bool `json:"changes_only"`
	}
	err = c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/environments", taskID), map[string]any{
		"environments": envs,
		"controllable": true,
	}, responseDecoder(func(r io.Reader) error {
		// A 2xx means the snapshot is stored. An unreadable body only means
		// the server did not opt out of heartbeats.
		_ = json.NewDecoder(r).Decode(&resp)
		return nil
	}))
	return err == nil && resp.ChangesOnly, err
}

// ReportTaskEnvironmentConfigs records what a finished task's repositories
// declare, which the sidebar offers to start.
func (c *Client) ReportTaskEnvironmentConfigs(ctx context.Context, taskID string, envs []localenv.Declared) error {
	if envs == nil {
		envs = []localenv.Declared{}
	}
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/environment-configs", taskID), map[string]any{
		"environments": envs,
	}, nil)
}

// ReportTaskContextReceipt records which context sources this run was handed
// (MUL-9013). The server keeps one receipt per task; a second report for the
// same task (the fresh-session retry) replaces the first.
func (c *Client) ReportTaskContextReceipt(ctx context.Context, taskID string, receipt ContextReceipt) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/context-receipt", taskID), map[string]any{
		"receipt": receipt,
	}, nil)
}

// ReportTaskRateLimits posts the subscription rate-limit snapshot the agent
// CLI reported while running the task; the server keeps the newest one as the
// state of the task's runtime.
func (c *Client) ReportTaskRateLimits(ctx context.Context, taskID string, snapshot agent.RateLimitSnapshot) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/rate-limits", taskID), map[string]any{
		"rate_limits": snapshot,
	}, nil)
}

// ReportRuntimeRateLimits posts a subscription rate-limit snapshot probed
// directly by the daemon for runtimeID (including while idle).
func (c *Client) ReportRuntimeRateLimits(ctx context.Context, runtimeID string, snapshot agent.RateLimitSnapshot) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/rate-limits", runtimeID), map[string]any{
		"rate_limits": snapshot,
	}, nil)
}

// EnvironmentCommand is a stop, restart, start or log read a member asked
// for from the issue sidebar.
type EnvironmentCommand struct {
	ID          string `json:"id"`
	Action      string `json:"action"`
	WorkspaceID string `json:"workspace_id"`
	IssueID     string `json:"issue_id"`
	TaskID      string `json:"task_id"`
	LocalKey    string `json:"local_key"`
	Repo        string `json:"repo"`
	Name        string `json:"name"`
}

// EnvironmentCommandResult is how a command went.
type EnvironmentCommandResult struct {
	OK             bool    `json:"ok"`
	Error          string  `json:"error,omitempty"`
	Output         *string `json:"output,omitempty"`
	EnvironmentKey string  `json:"environment_key,omitempty"`
}

func (c *Client) ClaimEnvironmentCommands(ctx context.Context, runtimeID string) ([]EnvironmentCommand, error) {
	var resp struct {
		Commands []EnvironmentCommand `json:"commands"`
	}
	if err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/environment-commands/claim", runtimeID), map[string]any{}, &resp); err != nil {
		return nil, err
	}
	return resp.Commands, nil
}

func (c *Client) ReportEnvironmentCommandResult(ctx context.Context, runtimeID, commandID string, result EnvironmentCommandResult) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/environment-commands/%s/result", runtimeID, commandID), result, nil)
}

func (c *Client) ReportTaskUsageSnapshot(ctx context.Context, taskID string, usage []TaskUsageEntry) error {
	if len(usage) == 0 {
		return nil
	}
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/usage", taskID), map[string]any{
		"usage":    usage,
		"snapshot": true,
	}, nil)
}

func (c *Client) FailTask(ctx context.Context, taskID, errMsg, sessionID, workDir, branchName, failureReason string, sessionRolloutMissing bool, retiredSessionID, durableWorkDir string) error {
	return c.failTaskWithRetrySchedule(ctx, terminalTaskReport{
		taskID: taskID, errorMessage: errMsg, sessionID: sessionID, workDir: workDir, branchName: branchName,
		failureReason: failureReason, sessionRolloutMissing: sessionRolloutMissing, retiredSessionID: retiredSessionID, durableWorkDir: durableWorkDir,
	}, defaultTerminalRetrySchedule)
}

func (c *Client) failTaskWithRetrySchedule(ctx context.Context, report terminalTaskReport, schedule []time.Duration) error {
	body := protocol.TaskFailRequest{
		Error:                 report.errorMessage,
		SessionID:             report.sessionID,
		WorkDir:               report.workDir,
		DurableWorkDir:        report.durableWorkDir,
		BranchName:            report.branchName,
		FailureReason:         report.failureReason,
		SessionRolloutMissing: report.sessionRolloutMissing,
		RetiredSessionID:      report.retiredSessionID,
		NoToolCallsStarted:    report.noToolCallsStarted,
		ProcessCleanupCheck:   report.processCleanupCheck,
	}
	// Older servers automatically replay a provider_network failure. Keep the
	// original server-error label on the wire when the turn cannot be verified.
	if !body.NoToolCallsStarted && body.FailureReason == taskfailure.ReasonAgentProviderNetwork.String() && taskfailure.IsTraePromptStreamDisconnect(body.Error) {
		body.FailureReason = taskfailure.ReasonAgentProviderServerError.String()
	}
	return c.postJSONWithRetry(ctx, fmt.Sprintf("/api/daemon/tasks/%s/fail", report.taskID), body, nil, schedule)
}

// PinTaskSession persists the agent's session_id and work_dir on the task
// row mid-flight so a daemon crash doesn't lose the resume pointer.
func (c *Client) PinTaskSession(ctx context.Context, taskID, sessionID, workDir string) error {
	if sessionID == "" && workDir == "" {
		return nil
	}
	body := map[string]any{}
	if sessionID != "" {
		body["session_id"] = sessionID
	}
	if workDir != "" {
		body["work_dir"] = workDir
	}
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/session", taskID), body, nil)
}

// RecoverOrphans tells the server to fail any dispatched/running tasks the
// previous daemon process for this runtime left behind. The server will
// auto-retry eligible tasks.
func (c *Client) RecoverOrphans(ctx context.Context, runtimeID string) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/recover-orphans", runtimeID), map[string]any{}, nil)
}

// GetTaskStatus returns the current status of a task. Used by the daemon to
// detect terminal/interruption signals (cancelled, failed, completed, or a
// 404 task-not-found) while a task is executing.
func (c *Client) GetTaskStatus(ctx context.Context, taskID string) (string, error) {
	var resp struct {
		Status string `json:"status"`
	}
	if err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/status", taskID), &resp); err != nil {
		return "", err
	}
	return resp.Status, nil
}

// HeartbeatResponse, PendingUpdate, etc. alias the wire types so HTTP and WS
// heartbeat paths share a single type and a single decoder shape. Aliases
// (rather than wrappers) keep call sites unchanged.
type (
	HeartbeatResponse       = protocol.DaemonHeartbeatAckPayload
	PendingUpdate           = protocol.DaemonHeartbeatPendingUpdate
	PendingModelList        = protocol.DaemonHeartbeatPendingModelList
	PendingLocalSkills      = protocol.DaemonHeartbeatPendingLocalSkills
	PendingLocalSkillImport = protocol.DaemonHeartbeatPendingLocalSkillImport
)

// HeartbeatBatchResponse aliases the wire type of the batch HTTP heartbeat.
type HeartbeatBatchResponse = protocol.DaemonHeartbeatBatchResponse

func (c *Client) heartbeatInstance() *protocol.RestartInstance {
	if c.restartInstance == nil {
		return nil
	}
	return c.restartInstance()
}

// SendHeartbeat sends the single-runtime HTTP heartbeat. reason
// (protocol.HeartbeatReason*) says why HTTP is used; a server that predates
// the field ignores it.
func (c *Client) SendHeartbeat(ctx context.Context, runtimeID, reason string) (*HeartbeatResponse, error) {
	body := map[string]any{
		"runtime_id":             runtimeID,
		"supports_batch_import":  true,
		"supports_queued_update": true,
	}
	if inst := c.heartbeatInstance(); inst != nil {
		body["restart_instance"] = inst
	}
	if reason != "" {
		body["reason"] = reason
	}
	var resp HeartbeatResponse
	if err := c.postJSON(ctx, "/api/daemon/heartbeat", body, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// errHeartbeatBatchUnsupported reports a server that predates the batch
// heartbeat form (MUL-11328).
var errHeartbeatBatchUnsupported = errors.New("server does not accept batch heartbeats")

// SendHeartbeatBatch heartbeats several runtimes in one request (MUL-11328).
// It returns errHeartbeatBatchUnsupported when the server predates the batch
// form: such a server reads the body as a single-runtime heartbeat without a
// runtime_id and answers 400 "runtime_id is required", which a current server
// never does for a non-empty batch.
func (c *Client) SendHeartbeatBatch(ctx context.Context, runtimeIDs []string, reason string) (*HeartbeatBatchResponse, error) {
	var resp HeartbeatBatchResponse
	err := c.postJSON(ctx, "/api/daemon/heartbeat", protocol.DaemonHeartbeatBatchRequest{
		RestartInstance:      c.heartbeatInstance(),
		RuntimeIDs:           runtimeIDs,
		Reason:               reason,
		SupportsBatchImport:  true,
		SupportsQueuedUpdate: true,
	}, &resp)
	if err != nil {
		var reqErr *requestError
		if errors.As(err, &reqErr) && reqErr.StatusCode == http.StatusBadRequest &&
			strings.Contains(reqErr.Body, "runtime_id is required") {
			return nil, errHeartbeatBatchUnsupported
		}
		return nil, err
	}
	return &resp, nil
}

// ReportUpdateResult sends the CLI update result back to the server.
func (c *Client) ReportUpdateResult(ctx context.Context, runtimeID, updateID string, result map[string]any) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/update/%s/result", runtimeID, updateID), result, nil)
}

// ReportCLITools reports companion CLI tool readiness (e.g. lark-cli) for this
// daemon's runtimes so the web/desktop UI reflects install progress live.
func (c *Client) ReportCLITools(ctx context.Context, runtimeID string, tools map[string]protocol.CLIToolStatus) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/cli-tools", runtimeID), map[string]any{
		"cli_tools": tools,
	}, nil)
}

// ReportModelListResult sends the model-discovery result back to the server.
func (c *Client) ReportModelListResult(ctx context.Context, runtimeID, requestID string, result map[string]any) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/models/%s/result", runtimeID, requestID), result, nil)
}

// ReportLocalSkillListResult sends the runtime-local-skill inventory back to the server.
func (c *Client) ReportLocalSkillListResult(ctx context.Context, runtimeID, requestID string, result map[string]any) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/local-skills/%s/result", runtimeID, requestID), result, nil)
}

// ReportLocalSkillImportResult sends a runtime-local-skill bundle back to the server.
func (c *Client) ReportLocalSkillImportResult(ctx context.Context, runtimeID, requestID string, result map[string]any) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/local-skills/import/%s/result", runtimeID, requestID), result, nil)
}

// ClaimGithubStarRequest claims the next pending hardcoded multica-ai/multica
// GitHub star check/write request queued for this personal local runtime.
func (c *Client) ClaimGithubStarRequest(ctx context.Context, runtimeID string) (*protocol.DaemonGithubStarRequest, error) {
	var resp protocol.DaemonGithubStarClaimResponse
	if err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/github-star/claim", runtimeID), map[string]any{}, &resp); err != nil {
		return nil, err
	}
	return resp.Request, nil
}

// ReportGithubStarResult completes a claimed GitHub star check/write request.
func (c *Client) ReportGithubStarResult(ctx context.Context, runtimeID, requestID string, result protocol.DaemonGithubStarResultRequest) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/github-star/%s/complete", runtimeID, requestID), result, nil)
}

// FileChangeRequest is one queued "fetch this file body from the pinned trees"
// order the daemon claims after a file_changes_requested hint.
type FileChangeRequest struct {
	RequestID string    `json:"request_id"`
	TaskID    string    `json:"task_id"`
	FileID    string    `json:"file_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// GetPendingFileChangeRequests claims every pending run file change body
// request for the runtime. A 404 means the server predates the relay; the
// daemon stops probing instead of hammering a route that will never exist.
func (c *Client) GetPendingFileChangeRequests(ctx context.Context, runtimeID string) ([]FileChangeRequest, error) {
	var resp struct {
		Requests []FileChangeRequest `json:"requests"`
	}
	if err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/runtimes/%s/file-change-requests", runtimeID), &resp); err != nil {
		return nil, err
	}
	return resp.Requests, nil
}

// PostFileChangeResponse delivers the fetched file body (state "ok") or a
// purged marker to the server's relay mailbox.
func (c *Client) PostFileChangeResponse(ctx context.Context, requestID string, body any) error {
	return c.postJSON(ctx, fmt.Sprintf("/api/daemon/file-change-requests/%s", requestID), body, nil)
}

// WorkspaceInfo holds minimal workspace metadata returned by the API.
type WorkspaceInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// ConfigVersion and RuntimeProfilesVersion change whenever the workspace's
	// repos endpoint or runtime-profiles endpoint may answer differently.
	// Empty from servers that predate them (and from the legacy endpoint),
	// which means "unknown — always re-read" (MUL-11124).
	ConfigVersion          string `json:"config_version,omitempty"`
	RuntimeProfilesVersion string `json:"runtime_profiles_version,omitempty"`
}

// RenewTokenResponse mirrors handler.RenewPATResponse — kept loose (string +
// bool) because the daemon never parses the timestamp itself; it just logs it
// for operator visibility.
type RenewTokenResponse struct {
	ExpiresAt string `json:"expires_at"`
	Renewed   bool   `json:"renewed"`
}

// RenewToken asks the server to extend the daemon's current PAT in place when
// it's within the server-side renewal window. The server is authoritative on
// the threshold — the daemon doesn't know the token's expires_at locally —
// so this is safe to call on any cadence; the only thing extra calls cost is
// one round trip and one cheap SELECT.
func (c *Client) RenewToken(ctx context.Context) (*RenewTokenResponse, error) {
	var resp RenewTokenResponse
	if err := c.postJSON(ctx, "/api/tokens/current/renew", map[string]any{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ListWorkspaces fetches the minimal workspace membership set used by the
// daemon. New servers expose a daemon-specific endpoint with ETag support;
// when an installed daemon talks to an older server, the first 404 that the
// legacy full-workspace endpoint can stand in for switches this process to it.
// A proxy without a backend answers 404 to both, which must not switch it.
func (c *Client) ListWorkspaces(ctx context.Context) ([]WorkspaceInfo, error) {
	c.workspaceMu.Lock()
	defer c.workspaceMu.Unlock()

	if c.legacyWorkspaceEndpointEnabled {
		return c.listLegacyWorkspaces(ctx)
	}

	const path = "/api/daemon/workspaces"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	c.setIdentityHeaders(req)
	if c.workspaceETag != "" {
		req.Header.Set("If-None-Match", c.workspaceETag)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, resp.Body)
		workspaces, err := c.listLegacyWorkspaces(ctx)
		if err != nil {
			return nil, err
		}
		c.legacyWorkspaceEndpointEnabled = true
		c.workspaceETag = ""
		c.workspaceCache = nil
		c.workspaceCacheValid = false
		return workspaces, nil
	}
	if resp.StatusCode == http.StatusNotModified {
		if !c.workspaceCacheValid {
			return nil, fmt.Errorf("GET %s returned 304 without a cached workspace set", path)
		}
		return append([]WorkspaceInfo(nil), c.workspaceCache...), nil
	}
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &requestError{Method: http.MethodGet, Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}

	var workspaces []WorkspaceInfo
	if err := json.NewDecoder(resp.Body).Decode(&workspaces); err != nil {
		return nil, err
	}
	c.workspaceETag = resp.Header.Get("ETag")
	c.workspaceCache = append([]WorkspaceInfo(nil), workspaces...)
	c.workspaceCacheValid = true
	return append([]WorkspaceInfo(nil), workspaces...), nil
}

func (c *Client) listLegacyWorkspaces(ctx context.Context) ([]WorkspaceInfo, error) {
	var workspaces []WorkspaceInfo
	if err := c.getJSON(ctx, "/api/workspaces", &workspaces); err != nil {
		return nil, err
	}
	return workspaces, nil
}

func (c *Client) usesLegacyWorkspaceEndpoint() bool {
	c.workspaceMu.Lock()
	defer c.workspaceMu.Unlock()
	return c.legacyWorkspaceEndpointEnabled
}

// IssueGCStatus holds the minimal issue info returned by the GC check endpoint.
//
// Category is the issue's lifecycle (unstarted/started/done/closed) and is what
// GC decides on. Status is the legacy seven-value enum, still populated by the
// server for installed daemons and used here only when Category is absent —
// a server predating MUL-7364 — or unrecognized. See issueGCLifecycle in gc.go.
type IssueGCStatus struct {
	Status    string    `json:"status"`
	Category  string    `json:"category,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// IssueGCCheckResult is one explicit issue result from the workspace batch
// endpoint. Found=false deliberately covers both a deleted issue and an ID
// outside the requested workspace, preserving the server's anti-enumeration
// contract. Err is only populated by the legacy per-issue fallback.
type IssueGCCheckResult struct {
	ID        string    `json:"id"`
	Found     bool      `json:"found"`
	Status    string    `json:"status,omitempty"`
	Category  string    `json:"category,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
	Err       error     `json:"-"`
}

type issueGCBatchResponse struct {
	Issues []IssueGCCheckResult `json:"issues"`
}

// isGCBatchUnsupported distinguishes chi's unmatched-route response on an
// older server from the JSON 404 returned by a current server when the caller
// cannot access the requested workspace. Only the former is a compatibility
// signal; falling back on an authorization 404 would turn one denied request
// into hundreds of legacy probes.
func isGCBatchUnsupported(err error) bool {
	var reqErr *requestError
	return errors.As(err, &reqErr) &&
		reqErr.StatusCode == http.StatusNotFound &&
		strings.TrimSpace(reqErr.Body) == "404 page not found"
}

// GetIssueGCChecks reconciles a workspace's issue IDs in one request. When a
// new daemon reaches an older server that does not have the batch route, the
// first 404 permanently switches this client process to the legacy per-issue
// endpoint. Other batch failures are returned without fan-out so a transient
// server problem cannot amplify request volume.
func (c *Client) GetIssueGCChecks(ctx context.Context, workspaceID string, issueIDs []string) (map[string]IssueGCCheckResult, error) {
	c.issueGCBatchMu.Lock()
	defer c.issueGCBatchMu.Unlock()

	if c.legacyIssueGCBatchEnabled {
		return c.getLegacyIssueGCChecks(ctx, issueIDs), nil
	}

	path := fmt.Sprintf("/api/daemon/workspaces/%s/issues/gc-check", workspaceID)
	var resp issueGCBatchResponse
	err := c.postJSON(ctx, path, map[string]any{"issue_ids": issueIDs}, &resp)
	if err != nil {
		if !isGCBatchUnsupported(err) {
			return nil, err
		}
		c.legacyIssueGCBatchEnabled = true
		return c.getLegacyIssueGCChecks(ctx, issueIDs), nil
	}

	results := make(map[string]IssueGCCheckResult, len(resp.Issues))
	for _, result := range resp.Issues {
		results[result.ID] = result
	}
	return results, nil
}

func (c *Client) getLegacyIssueGCChecks(ctx context.Context, issueIDs []string) map[string]IssueGCCheckResult {
	results := make(map[string]IssueGCCheckResult, len(issueIDs))
	for _, issueID := range issueIDs {
		status, err := c.GetIssueGCCheck(ctx, issueID)
		if err != nil {
			var reqErr *requestError
			if errors.As(err, &reqErr) && reqErr.StatusCode == http.StatusNotFound {
				results[issueID] = IssueGCCheckResult{ID: issueID, Found: false}
			} else {
				results[issueID] = IssueGCCheckResult{ID: issueID, Err: err}
			}
			continue
		}
		results[issueID] = IssueGCCheckResult{
			ID:        issueID,
			Found:     true,
			Status:    status.Status,
			Category:  status.Category,
			UpdatedAt: status.UpdatedAt,
		}
	}
	return results
}

// GetIssueGCCheck returns the status and updated_at of an issue for GC decisions.
func (c *Client) GetIssueGCCheck(ctx context.Context, issueID string) (*IssueGCStatus, error) {
	var resp IssueGCStatus
	if err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/issues/%s/gc-check", issueID), &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ChatSessionGCStatus mirrors IssueGCStatus for chat sessions.
type ChatSessionGCStatus struct {
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
}

// GetChatSessionGCCheck returns the status of a chat session for GC decisions.
// A 404 from this endpoint indicates the session row was hard-deleted (the
// user explicitly removed it), which the caller treats as an immediate-clean
// signal.
func (c *Client) GetChatSessionGCCheck(ctx context.Context, sessionID string) (*ChatSessionGCStatus, error) {
	var resp ChatSessionGCStatus
	if err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/chat-sessions/%s/gc-check", sessionID), &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// AutopilotRunGCStatus carries the status of an autopilot run. CompletedAt
// is the run's terminal timestamp (zero for non-terminal runs). The GC loop
// reclaims a terminal run's never-reused workdir as soon as it sees the
// terminal status, so it no longer gates on CompletedAt; the field is kept for
// the API response contract and diagnostics.
type AutopilotRunGCStatus struct {
	Status      string    `json:"status"`
	CompletedAt time.Time `json:"completed_at"`
}

// GetAutopilotRunGCCheck returns the status of an autopilot run for GC decisions.
func (c *Client) GetAutopilotRunGCCheck(ctx context.Context, runID string) (*AutopilotRunGCStatus, error) {
	var resp AutopilotRunGCStatus
	if err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/autopilot-runs/%s/gc-check", runID), &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// TaskGCStatus carries the agent_task_queue status for quick-create cleanup.
// Quick-create tasks have no separate parent record, so GC keys directly on
// the task itself.
type TaskGCStatus struct {
	Status      string    `json:"status"`
	CompletedAt time.Time `json:"completed_at"`
}

// GetTaskGCCheck returns the status of an agent task for GC decisions.
func (c *Client) GetTaskGCCheck(ctx context.Context, taskID string) (*TaskGCStatus, error) {
	var resp TaskGCStatus
	if err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/gc-check", taskID), &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// WorkspaceGCCheckRequest lists the chat sessions, autopilot runs, and
// quick-create tasks of one workspace that a GC batch reconciles. The server
// caps each list at workspaceGCBatchSize IDs.
type WorkspaceGCCheckRequest struct {
	ChatSessionIDs  []string `json:"chat_session_ids,omitempty"`
	AutopilotRunIDs []string `json:"autopilot_run_ids,omitempty"`
	TaskIDs         []string `json:"task_ids,omitempty"`
	// IncludeMergedPRHeads asks for MergedPRHeads. An older server ignores it.
	IncludeMergedPRHeads bool `json:"include_merged_pr_heads,omitempty"`
}

// GCCheckResult is one explicit result of the workspace gc-check batch.
// Found=false covers a deleted row and one outside the workspace alike, which
// is what a 404 from the per-ID endpoints meant. Chat sessions carry
// UpdatedAt; autopilot runs and tasks carry CompletedAt. Err is only
// populated by the legacy per-ID fallback.
type GCCheckResult struct {
	ID          string    `json:"id"`
	Found       bool      `json:"found"`
	Status      string    `json:"status,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
	Err         error     `json:"-"`
}

// WorkspaceGCCheckResults holds the batch results keyed by requested ID.
type WorkspaceGCCheckResults struct {
	ChatSessions  map[string]GCCheckResult
	AutopilotRuns map[string]GCCheckResult
	Tasks         map[string]GCCheckResult
}

type workspaceGCBatchResponse struct {
	ChatSessions  []GCCheckResult `json:"chat_sessions"`
	AutopilotRuns []GCCheckResult `json:"autopilot_runs"`
	Tasks         []GCCheckResult `json:"tasks"`
	MergedPRHeads []string        `json:"merged_pr_heads"`
}

// GetWorkspaceGCChecks reconciles a workspace's chat session, autopilot run,
// and quick-create task IDs in one request. It follows GetIssueGCChecks: only
// an older server's unmatched-route 404 permanently switches this client
// process to the per-ID endpoints, and any other batch failure is returned
// without fan-out.
func (c *Client) GetWorkspaceGCChecks(ctx context.Context, workspaceID string, req WorkspaceGCCheckRequest) (WorkspaceGCCheckResults, error) {
	c.workspaceGCBatchMu.Lock()
	defer c.workspaceGCBatchMu.Unlock()

	if c.legacyWorkspaceGCBatchEnabled {
		return c.getLegacyWorkspaceGCChecks(ctx, req), nil
	}

	path := fmt.Sprintf("/api/daemon/workspaces/%s/gc-check", workspaceID)
	var resp workspaceGCBatchResponse
	if err := c.postJSON(ctx, path, req, &resp); err != nil {
		if !isGCBatchUnsupported(err) {
			return WorkspaceGCCheckResults{}, err
		}
		c.legacyWorkspaceGCBatchEnabled = true
		return c.getLegacyWorkspaceGCChecks(ctx, req), nil
	}
	return WorkspaceGCCheckResults{
		ChatSessions:  gcCheckResultsByID(resp.ChatSessions),
		AutopilotRuns: gcCheckResultsByID(resp.AutopilotRuns),
		Tasks:         gcCheckResultsByID(resp.Tasks),
	}, nil
}

// GetMergedPRHeads returns the last commit of each pull request recently merged
// in the workspace. A server that predates the field, or the batch route
// itself, yields none, which leaves the checkouts classified by Git alone.
func (c *Client) GetMergedPRHeads(ctx context.Context, workspaceID string) ([]string, error) {
	var resp workspaceGCBatchResponse
	path := fmt.Sprintf("/api/daemon/workspaces/%s/gc-check", workspaceID)
	if err := c.postJSON(ctx, path, WorkspaceGCCheckRequest{IncludeMergedPRHeads: true}, &resp); err != nil {
		if isGCBatchUnsupported(err) {
			return nil, nil
		}
		return nil, err
	}
	return resp.MergedPRHeads, nil
}

func gcCheckResultsByID(results []GCCheckResult) map[string]GCCheckResult {
	byID := make(map[string]GCCheckResult, len(results))
	for _, result := range results {
		byID[result.ID] = result
	}
	return byID
}

func (c *Client) getLegacyWorkspaceGCChecks(ctx context.Context, req WorkspaceGCCheckRequest) WorkspaceGCCheckResults {
	results := WorkspaceGCCheckResults{
		ChatSessions:  make(map[string]GCCheckResult, len(req.ChatSessionIDs)),
		AutopilotRuns: make(map[string]GCCheckResult, len(req.AutopilotRunIDs)),
		Tasks:         make(map[string]GCCheckResult, len(req.TaskIDs)),
	}
	for _, id := range req.ChatSessionIDs {
		results.ChatSessions[id] = c.chatSessionGCCheckResult(ctx, id)
	}
	for _, id := range req.AutopilotRunIDs {
		results.AutopilotRuns[id] = c.autopilotRunGCCheckResult(ctx, id)
	}
	for _, id := range req.TaskIDs {
		results.Tasks[id] = c.taskGCCheckResult(ctx, id)
	}
	return results
}

// chatSessionGCCheckResult, autopilotRunGCCheckResult, and taskGCCheckResult
// ask a per-ID endpoint and fold its 404 into Found=false, the shape the
// batch endpoint returns.
func (c *Client) chatSessionGCCheckResult(ctx context.Context, id string) GCCheckResult {
	status, err := c.GetChatSessionGCCheck(ctx, id)
	if err != nil {
		return gcCheckErrorResult(id, err)
	}
	return GCCheckResult{ID: id, Found: true, Status: status.Status, UpdatedAt: status.UpdatedAt}
}

func (c *Client) autopilotRunGCCheckResult(ctx context.Context, id string) GCCheckResult {
	status, err := c.GetAutopilotRunGCCheck(ctx, id)
	if err != nil {
		return gcCheckErrorResult(id, err)
	}
	return GCCheckResult{ID: id, Found: true, Status: status.Status, CompletedAt: status.CompletedAt}
}

func (c *Client) taskGCCheckResult(ctx context.Context, id string) GCCheckResult {
	status, err := c.GetTaskGCCheck(ctx, id)
	if err != nil {
		return gcCheckErrorResult(id, err)
	}
	return GCCheckResult{ID: id, Found: true, Status: status.Status, CompletedAt: status.CompletedAt}
}

func gcCheckErrorResult(id string, err error) GCCheckResult {
	if isAccessNotFound(err) {
		return GCCheckResult{ID: id}
	}
	return GCCheckResult{ID: id, Err: err}
}

// RuntimeOfflineCodeNotExecutable marks a runtime taken offline because the OS
// refuses to execute its agent CLI. It is the one deregistration cause that no
// amount of waiting fixes, which is what the server needs to know: work for an
// offline machine may queue until the machine returns, but work for this one
// must be refused with an explanation (MUL-6164).
const RuntimeOfflineCodeNotExecutable = "not_executable"

// RuntimeOfflineCodeDshProfile marks a runtime taken offline because the DSH
// runtime profile it depends on is not installed. Like not_executable it is not
// something waiting fixes on its own — a human installs a bundle, or configures
// the daemon to — so work for it is refused with an explanation rather than
// queued forever. The exception is an install the daemon is running right now,
// which Installing states explicitly.
//
// Missing profiles and confirmed manual-repair configurations reach this code.
// A profile that answers with a protocol this daemon does not drive remains
// non-demotable: the daemon can be the stale side of that separate skew.
const RuntimeOfflineCodeDshProfile = "dsh_profile"

// RuntimeOfflineReason is why a runtime went offline, in the form clients can
// act on: a stable code they switch on and localize, and the command that
// repairs the install. Prose stays in Detail for logs — never as the thing a
// client parses.
type RuntimeOfflineReason struct {
	Code   string                  `json:"code"`
	Detail string                  `json:"detail,omitempty"`
	Repair *agent.ExecFormatRepair `json:"repair,omitempty"`
	// Installing reports that the daemon has an automatic install in flight for
	// this runtime. It is the difference between "a human has to act" and "this
	// comes back by itself", which the server cannot infer from the code alone:
	// without it, a successful install that is still running would look exactly
	// like a machine waiting on an operator who was never going to be told.
	Installing bool `json:"installing,omitempty"`
}

// Deregister takes runtimes offline. reasons is optional and keyed by runtime
// id: a daemon shutting down has nothing to explain, while one that condemned a
// broken CLI does.
func (c *Client) Deregister(ctx context.Context, runtimeIDs []string, reasons map[string]RuntimeOfflineReason) error {
	body := map[string]any{"runtime_ids": runtimeIDs}
	if len(reasons) > 0 {
		body["offline_reasons"] = reasons
	}
	return c.postJSON(ctx, "/api/daemon/deregister", body, nil)
}

// RegisterResponse holds the server's response to a daemon registration.
type RegisterResponse struct {
	Runtimes     []Runtime       `json:"runtimes"`
	Repos        []RepoData      `json:"repos"`
	ReposVersion string          `json:"repos_version"`
	Settings     json.RawMessage `json:"settings,omitempty"`
	CACerts      string          `json:"ca_certs,omitempty"`
}

func (c *Client) Register(ctx context.Context, req map[string]any) (*RegisterResponse, error) {
	var resp RegisterResponse
	if err := c.postJSON(ctx, "/api/daemon/register", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

type WorkspaceReposResponse struct {
	WorkspaceID  string          `json:"workspace_id"`
	Repos        []RepoData      `json:"repos"`
	ReposVersion string          `json:"repos_version"`
	Settings     json.RawMessage `json:"settings,omitempty"`
	// CACerts is the server's extra CA certificates (PEM) for git; see
	// applyGitCACerts.
	CACerts string `json:"ca_certs,omitempty"`
}

func (c *Client) GetWorkspaceRepos(ctx context.Context, workspaceID string) (*WorkspaceReposResponse, error) {
	var resp WorkspaceReposResponse
	if err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/workspaces/%s/repos", workspaceID), &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GitHubRepoTokenResponse mirrors POST /api/daemon/workspaces/{workspaceId}/github/repo-token.
type GitHubRepoTokenResponse struct {
	Managed            bool   `json:"managed"`
	PermissionsMissing bool   `json:"permissions_missing,omitempty"`
	Token              string `json:"token,omitempty"`
	BotLogin           string `json:"bot_login,omitempty"`
	BotEmail           string `json:"bot_email,omitempty"`
	Owner              string `json:"owner,omitempty"`
	Repo               string `json:"repo,omitempty"`
}

// IssueGitHubRepoToken requests a short-lived single-repository GitHub App
// installation token for Managed Bot Git identity. Older servers that predate
// the endpoint return 404/405, which degrades cleanly to Managed=false.
func (c *Client) IssueGitHubRepoToken(ctx context.Context, workspaceID, repoURL string) (*GitHubRepoTokenResponse, error) {
	return c.IssueGitHubReposToken(ctx, workspaceID, []string{repoURL})
}

// IssueGitHubReposToken requests a short-lived GitHub App installation token
// scoped to one or more repositories sharing the same workspace installation.
func (c *Client) IssueGitHubReposToken(ctx context.Context, workspaceID string, repoURLs []string) (*GitHubRepoTokenResponse, error) {
	var resp GitHubRepoTokenResponse
	body := map[string]any{}
	if len(repoURLs) == 1 {
		body["repo_url"] = repoURLs[0]
	} else {
		body["repo_urls"] = repoURLs
	}
	err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/workspaces/%s/github/repo-token", workspaceID), body, &resp)
	if err != nil {
		var reqErr *requestError
		if errors.As(err, &reqErr) && (reqErr.StatusCode == http.StatusNotFound || reqErr.StatusCode == http.StatusMethodNotAllowed) {
			return &GitHubRepoTokenResponse{Managed: false}, nil
		}
		return nil, err
	}
	return &resp, nil
}

// SyncGitHubPRCheckRun mirrors one check run or commit status inside a
// daemon-synced local GitHub PR snapshot.
type SyncGitHubPRCheckRun struct {
	Name            string `json:"name"`
	Status          string `json:"status"`
	Conclusion      string `json:"conclusion,omitempty"`
	DetailsURL      string `json:"details_url,omitempty"`
	IsStatusContext bool   `json:"is_status_context,omitempty"`
}

// SyncGitHubPRItem mirrors POST /api/daemon/workspaces/{workspaceId}/github/sync-prs.
type SyncGitHubPRItem struct {
	RepoOwner         string                 `json:"repo_owner"`
	RepoName          string                 `json:"repo_name"`
	Number            int32                  `json:"number"`
	Title             string                 `json:"title"`
	Body              string                 `json:"body,omitempty"`
	State             string                 `json:"state"`
	Draft             bool                   `json:"draft,omitempty"`
	Merged            bool                   `json:"merged,omitempty"`
	HTMLURL           string                 `json:"html_url"`
	Branch            string                 `json:"branch,omitempty"`
	AuthorLogin       string                 `json:"author_login,omitempty"`
	AuthorAvatarURL   string                 `json:"author_avatar_url,omitempty"`
	CreatedAt         string                 `json:"created_at,omitempty"`
	UpdatedAt         string                 `json:"updated_at,omitempty"`
	MergedAt          string                 `json:"merged_at,omitempty"`
	ClosedAt          string                 `json:"closed_at,omitempty"`
	HeadSHA           string                 `json:"head_sha,omitempty"`
	Additions         int32                  `json:"additions,omitempty"`
	Deletions         int32                  `json:"deletions,omitempty"`
	ChangedFiles      int32                  `json:"changed_files,omitempty"`
	Mergeable         string                 `json:"mergeable,omitempty"`
	MergeStateStatus  string                 `json:"merge_state_status,omitempty"`
	ChecksRollupState string                 `json:"checks_rollup_state,omitempty"`
	CheckRuns         []SyncGitHubPRCheckRun `json:"check_runs,omitempty"`
}

// LocalGitHubPRItem mirrors GET /api/daemon/workspaces/{workspaceId}/github/local-prs.
type LocalGitHubPRItem struct {
	RepoOwner string `json:"repo_owner"`
	RepoName  string `json:"repo_name"`
	Number    int32  `json:"number"`
	HeadSHA   string `json:"head_sha,omitempty"`
}

func (c *Client) ListDaemonLocalGitHubPRs(ctx context.Context, workspaceID, afterOwner, afterRepo string, afterNumber int32, limit int) ([]LocalGitHubPRItem, error) {
	var resp struct {
		PullRequests []LocalGitHubPRItem `json:"pull_requests"`
	}
	q := url.Values{}
	if afterOwner != "" {
		q.Set("after_owner", afterOwner)
	}
	if afterRepo != "" {
		q.Set("after_repo", afterRepo)
	}
	if afterNumber > 0 {
		q.Set("after_number", strconv.Itoa(int(afterNumber)))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := fmt.Sprintf("/api/daemon/workspaces/%s/github/local-prs", workspaceID)
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	err := c.getJSON(ctx, path, &resp)
	if err != nil {
		var reqErr *requestError
		if errors.As(err, &reqErr) && (reqErr.StatusCode == http.StatusNotFound || reqErr.StatusCode == http.StatusMethodNotAllowed) {
			return nil, nil
		}
		return nil, err
	}
	return resp.PullRequests, nil
}

func (c *Client) SyncDaemonGitHubPRs(ctx context.Context, workspaceID string, items []SyncGitHubPRItem) error {
	if len(items) == 0 {
		return nil
	}
	body := map[string]any{"pull_requests": items}
	err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/workspaces/%s/github/sync-prs", workspaceID), body, nil)
	if err != nil {
		var reqErr *requestError
		if errors.As(err, &reqErr) && (reqErr.StatusCode == http.StatusNotFound || reqErr.StatusCode == http.StatusMethodNotAllowed) {
			return nil
		}
		return err
	}
	return nil
}

// RuntimeProfile mirrors the server's workspace custom runtime profile
// (MUL-3284). runtime_type selects the compatibility target, while
// protocol_family identifies its execution backend. command_name is the executable
// the daemon resolves on PATH and launches. fixed_args are launch arguments
// every agent on this runtime inherits.
type RuntimeProfile struct {
	ID             string   `json:"id"`
	WorkspaceID    string   `json:"workspace_id"`
	DaemonID       *string  `json:"daemon_id"`
	DisplayName    string   `json:"display_name"`
	ProtocolFamily string   `json:"protocol_family"`
	RuntimeType    string   `json:"runtime_type"`
	CommandName    string   `json:"command_name"`
	Description    *string  `json:"description"`
	FixedArgs      []string `json:"fixed_args"`
	Visibility     string   `json:"visibility"`
	Enabled        bool     `json:"enabled"`
}

// RuntimeProfilesResponse is the body of
// GET /api/daemon/workspaces/{workspaceID}/runtime-profiles. The server only
// returns enabled profiles for the workspace.
type RuntimeProfilesResponse struct {
	WorkspaceID     string           `json:"workspace_id"`
	RuntimeProfiles []RuntimeProfile `json:"runtime_profiles"`
}

// GetRuntimeProfiles fetches the workspace's enabled custom runtime profiles.
// Mirrors GetWorkspaceRepos. Callers must treat this as best-effort: an older
// server with no profiles route returns 404, which the daemon swallows and
// continues with built-in runtimes only.
func (c *Client) GetRuntimeProfiles(ctx context.Context, workspaceID, daemonID string) (*RuntimeProfilesResponse, error) {
	var resp RuntimeProfilesResponse
	if err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/workspaces/%s/runtime-profiles?daemon_id=%s", workspaceID, url.QueryEscape(daemonID)), &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// defaultTerminalRetrySchedule is the backoff used by postJSONWithRetry for
// terminal task callbacks (CompleteTask / FailTask). N entries → N+1 attempts
// in the worst case (one immediate + N retries). Five backoffs totalling
// 124s is wide enough to ride out the short upstream blips we've seen
// (MUL-2780) without leaving the task stuck if the outage outlives the
// window.
var defaultTerminalRetrySchedule = []time.Duration{
	4 * time.Second,
	8 * time.Second,
	16 * time.Second,
	32 * time.Second,
	64 * time.Second,
}

// skillBundleResolveRetrySchedule rides out brief transport blips on a single
// bundle download. Kept short on purpose: the real budget is the size-scaled
// context deadline the daemon sets per skill, and a skill that still fails is
// retried on the next dispatch once its siblings are cached. N entries → N+1
// attempts. (GitHub #4505)
var skillBundleResolveRetrySchedule = []time.Duration{
	500 * time.Millisecond,
	2 * time.Second,
}

// retrySleep is the sleep used between retry attempts. Pulled into a package
// variable so tests can swap in an instant sleep without rewriting the
// caller's schedule.
var retrySleep = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// isTransientError reports whether err looks like a hiccup that's likely to
// resolve on retry: connection / TLS / I/O errors at the transport layer
// (including client timeouts surfacing as context.DeadlineExceeded inside
// http.Client.Do), 5xx server responses, and 408/429 rate-limit-style 4xx
// codes. Response validation errors marked with errInvalidResponseBody and
// other 4xx codes are permanent.
//
// The caller is responsible for separately bailing on parent-context
// cancellation; this predicate cannot distinguish "the daemon is shutting
// down" from "the HTTP client timed out a single attempt" because both
// reach here as context errors wrapped by net/http.
func isTransientError(err error) bool {
	if err == nil || errors.Is(err, errInvalidResponseBody) {
		return false
	}
	var reqErr *requestError
	if errors.As(err, &reqErr) {
		if reqErr.StatusCode >= 500 {
			return true
		}
		if reqErr.StatusCode == http.StatusRequestTimeout || reqErr.StatusCode == http.StatusTooManyRequests {
			return true
		}
		return false
	}
	return true
}

// postJSONWithRetry posts a JSON body with bounded exponential backoff,
// intended for "must reach the server" terminal callbacks (CompleteTask /
// FailTask). It retries transient errors per isTransientError and stops
// immediately on permanent 4xx responses so we don't burn the schedule on
// requests the server has already rejected.
//
// schedule controls the sleeps between attempts. With N entries the helper
// performs N+1 attempts in the worst case (one initial + N retries). The
// returned error is the last response from the server, so callers can still
// inspect it with isTransientError to decide whether to fall back to a
// different terminal call (e.g. complete → fail on permanent error only).
//
// The server-side CompleteTask / FailTask treat "already terminal" as an
// idempotent success (see service/task.go), so a duplicate replay from a
// retry is safe even if the server's prior response was lost in transit.
func (c *Client) postJSONWithRetry(ctx context.Context, path string, reqBody any, respBody any, schedule []time.Duration) error {
	return c.postJSONViaWithRetry(ctx, c.client, path, reqBody, respBody, schedule, nil)
}

// postJSONViaWithRetry is postJSONWithRetry over an explicit http.Client, so
// large-body endpoints can run on bundleClient (deadline from ctx) while the
// control-plane keeps its fixed 30s client.
func (c *Client) postJSONViaWithRetry(ctx context.Context, httpClient *http.Client, path string, reqBody any, respBody any, schedule []time.Duration, stats *TransferStats) error {
	var lastErr error
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return lastErr
			}
			return err
		}
		err := c.postJSONViaObserved(ctx, httpClient, path, reqBody, respBody, stats)
		if err == nil {
			return nil
		}
		lastErr = err
		if !isTransientError(err) {
			return err
		}
		if attempt >= len(schedule) {
			return err
		}
		if sleepErr := retrySleep(ctx, schedule[attempt]); sleepErr != nil {
			return err
		}
	}
}

func (c *Client) postJSON(ctx context.Context, path string, reqBody any, respBody any) error {
	return c.postJSONVia(ctx, c.client, path, reqBody, respBody)
}

// responseDecoder customizes successful-response decoding inside each attempt.
type responseDecoder func(io.Reader) error

// postJSONVia is postJSON over an explicit http.Client. Callers pick the client
// to control the timeout regime: c.client (fixed 30s) for control-plane calls,
// c.bundleClient (deadline from ctx) for large skill-bundle downloads.
// respBody can be a JSON destination or a responseDecoder that decodes a
// successful response inside each attempt, before retry decisions are made.
func (c *Client) postJSONVia(ctx context.Context, httpClient *http.Client, path string, reqBody any, respBody any) error {
	return c.postJSONViaObserved(ctx, httpClient, path, reqBody, respBody, nil)
}

// postJSONViaObserved is postJSONVia that additionally records what the attempt
// moved into stats (nil to skip). Callers use it to tell "the link never
// produced a response" apart from "the body arrived too slowly to finish" —
// see TransferStats.
func (c *Client) postJSONViaObserved(ctx context.Context, httpClient *http.Client, path string, reqBody any, respBody any, stats *TransferStats) error {
	var body io.Reader
	if reqBody != nil {
		data, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	c.setIdentityHeaders(req)

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &requestError{Method: http.MethodPost, Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}
	stats.observeResponseStarted()
	respReader := stats.wrap(resp.Body)
	if respBody == nil {
		io.Copy(io.Discard, respReader)
		return nil
	}
	if decode, ok := respBody.(responseDecoder); ok {
		return decode(respReader)
	}
	return json.NewDecoder(respReader).Decode(respBody)
}

func (c *Client) getJSON(ctx context.Context, path string, respBody any) error {
	return c.getJSONWithToken(ctx, path, c.token, respBody)
}

// getJSONWithToken performs one GET with an explicit credential. It is used by
// the Remote MCP broker so its short-lived daemon token cannot replace or race
// the client's long-lived PAT used by concurrent control-plane requests.
func (c *Client) getJSONWithToken(ctx context.Context, path, token string, respBody any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	c.setIdentityHeaders(req)

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &requestError{Method: http.MethodGet, Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}
	if respBody == nil {
		io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(respBody)
}

// postJSONWithToken is getJSONWithToken's write counterpart, for the daemon's
// task-scoped calls that carry a body.
func (c *Client) postJSONWithToken(ctx context.Context, path, token string, reqBody, respBody any) error {
	encoded, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	c.setIdentityHeaders(req)

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &requestError{Method: http.MethodPost, Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}
	if respBody == nil {
		io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(respBody)
}

// InvokeAgentPluginHook asks the server to make one agent-triggered hook call.
//
// The daemon deliberately does not call the plugin itself: the signing secret
// is derived from the deployment key and stays on the server, and routing
// through it keeps the rate limit, circuit breaker, `net:` destination check
// and invocation record on one code path for every trigger.
func (c *Client) InvokeAgentPluginHook(ctx context.Context, daemonToken, taskID, installationID, hookKey string, input json.RawMessage) (json.RawMessage, error) {
	var response struct {
		Status string          `json:"status"`
		Output json.RawMessage `json:"output,omitempty"`
		Error  string          `json:"error,omitempty"`
	}
	path := fmt.Sprintf("/api/daemon/tasks/%s/plugin-hooks", url.PathEscape(taskID))
	body := map[string]any{"installation_id": installationID, "hook_key": hookKey}
	if len(input) > 0 {
		body["input"] = input
	}
	if err := c.postJSONWithToken(ctx, path, daemonToken, body, &response); err != nil {
		return nil, err
	}
	// A refused or failed hook comes back as a 200 with a status, so that the
	// caller can render it as a TOOL error rather than a broken transport —
	// an unreachable plugin endpoint must not fail the agent's task.
	if response.Status != "ok" {
		if response.Error != "" {
			return nil, errors.New(response.Error)
		}
		return nil, errors.New("the plugin hook did not succeed")
	}
	return response.Output, nil
}
