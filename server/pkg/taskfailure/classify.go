package taskfailure

import (
	"encoding/json"
	"regexp"
	"strings"
)

// providerHTTP5xxRe matches a 3-digit number starting with 5 (5xx HTTP
// status code) that isn't embedded in a longer run of digits OR letters.
// Adapted from the SQL regex `(^|[^0-9])5[0-9][0-9]([^0-9]|$)` from
// MUL-1949 (with the boundary widened below) — keeps phrases like
// "1500ms" or "1.5.0" from accidentally landing in
// provider_server_error.
//
// The boundary excludes letters as well as digits (#9146): workspace and
// task IDs are hex, so a path like "...c429f4b/worktree" embeds "429"
// between letters, and the digit-only guard let it fire. Any offline
// backfill SQL regenerated from MUL-1949 needs the same widened boundary
// (`[^0-9a-z]`) to stay in lock-step.
//
// Compiled at package init: the classifier is on the in-flight write
// path for every failed task, so paying the regex compile cost at
// startup rather than per-call matters.
var providerHTTP5xxRe = regexp.MustCompile(`(^|[^0-9a-z])5[0-9][0-9]([^0-9a-z]|$)`)

// httpAuthCodeRe / httpQuotaCodeRe / httpCapacityCodeRe match specific 3-digit
// HTTP status codes only when they are NOT embedded in a longer number or an
// identifier, using the same alphanumeric-boundary guard as providerHTTP5xxRe.
// Without this guard the bare substrings "401"/"402"/"403"/"429"/"529" fire on
// unrelated numbers — e.g. "402913 tokens", "15290ms", "exit status 4030" —
// misclassifying process or unknown failures as provider billing / rate-limit
// errors. That pollutes failure observability: a genuine process crash gets
// filed under a provider bucket, masking the real cause on failure dashboards.
// (A misfire here still can't cause a spurious retry: the auth / quota /
// capacity buckets these regexes guard are all non-retryable. The only
// agent_error.* reason on internal/service/task.go's retryableReasons
// allowlist is provider_network — MUL-4910 — and these regexes never route
// into it.) The 5xx bucket was already anchored for exactly this reason
// (MUL-1949); these codes were not. #9146 widened every boundary from
// digits-only to alphanumerics because hex workspace IDs put these digit runs
// between letters ("...c429f4b...").
var (
	httpAuthCodeRe     = regexp.MustCompile(`(^|[^0-9a-z])(401|403)([^0-9a-z]|$)`)
	httpQuotaCodeRe    = regexp.MustCompile(`(^|[^0-9a-z])402([^0-9a-z]|$)`)
	httpCapacityCodeRe = regexp.MustCompile(`(^|[^0-9a-z])(429|529)([^0-9a-z]|$)`)
)

// subscriptionLimitRe matches Claude Code's subscription windows: "You've hit
// your 5-hour limit \u00b7 resets 2pm (UTC)", and the same sentence with "session"
// or "weekly". They carry no HTTP status. Matched without the apostrophe so both
// quote forms land here.
var subscriptionLimitRe = regexp.MustCompile(`\bhit your ([1-9][0-9]*-hour|session|weekly) limit\b`)

// V8's JSON parse errors report offsets and sometimes line and column
// numbers. Exclude just those coordinates so HTTP evidence on either side
// still participates in the usual rule ordering.
var jsonErrorPositionRe = regexp.MustCompile(`\bjson at position [0-9]+\b(?: \(line [0-9]+ column [0-9]+\))?`)

func withoutJSONErrorPositions(lower string) string {
	if !strings.Contains(lower, "json at position ") {
		return lower
	}
	return jsonErrorPositionRe.ReplaceAllString(lower, "json")
}

// concurrentRequestLimitWitness is emitted by Anthropic-compatible providers
// that use HTTP 403 for a transient concurrency rejection. Claude Code may
// prefix it with an authentication or access-token failure, but credentials
// remain valid and a later request can succeed. Match the semantic witness
// before both token-window and generic auth rules so the persisted reason and
// member-facing recovery guidance describe the actual failure.
const concurrentRequestLimitWitness = "concurrent request limit"

var httpForbiddenCodeRe = regexp.MustCompile(`(^|[^0-9a-z])403([^0-9a-z]|$)`)

// providerContentFilterRe requires a provider reason/code field rather than a
// bare token, which could name a source file, a config key, or a different
// filtering outcome. Codex reports a filtered Responses API stream as
// "stream disconnected before completion: Incomplete response returned,
// reason: content_filter" (GH #11978).
var providerContentFilterRe = regexp.MustCompile(`(?:^|[^a-z0-9_])(?:finish_reason|reason|code)["']?\s*[:=]\s*(?:"content_filter"|'content_filter'|content_filter(?:$|[\s"')},;\]]))`)

// agentContentFilterPrefixes are errors our own ACP backends write when the
// agent identified a provider content filter (GH #13909). A bare refusal counts
// only for OpenCode, which returns it for nothing else. ACP lets an agent refuse
// for any reason, and Kimi also does when a local hook blocks the prompt, so
// Kimi counts only with the filter code from its session log. Installed daemons
// already send the OpenCode text labelled agent_error.unknown, so changing it
// would stop NormalizeDaemonReason from correcting them.
var agentContentFilterPrefixes = []string{
	"opencode stopped: the provider refused the request",
	"kimi turn failed: [provider.filtered]",
}

// isProviderContentFilter is shared by Classify and NormalizeDaemonReason so
// new and old daemons land on the same reason.
func isProviderContentFilter(lower string) bool {
	return providerContentFilterRe.MatchString(lower) || hasAnyPrefix(lower, agentContentFilterPrefixes...)
}

// Trae wraps both access denials and unrelated provider failures in the same
// prompt error. Require an explicit denial in the RPC data's message.
func isTraePromptResourceDenied(message string) bool {
	const prefix = "traecli session/prompt failed: session/prompt: internal error (code=-32603, data="
	if len(message) < len(prefix) || !strings.EqualFold(message[:len(prefix)], prefix) {
		return false
	}
	data, ok := strings.CutSuffix(message[len(prefix):], ")")
	if !ok {
		return false
	}
	var payload struct {
		Message string `json:"message"`
	}
	return json.Unmarshal([]byte(data), &payload) == nil &&
		strings.Contains(strings.ToLower(payload.Message), "do not have permission to access this resource")
}

// quotaRejection403Witnesses name an exhausted quota or balance outright. Some
// providers and gateways (Kimi Code, one-api style relays) report that as HTTP
// 403, which the bare 403 auth rule would otherwise claim and blame valid
// credentials. "quota exceeded" is matched as a phrase rather than bare
// "quota": a 403 can mention a quota project while being a real access
// failure.
//
// Except for "usage limit", which has always beaten the per-minute guard, a
// witness yields to explicit per-minute wording: "403 quota exceeded for
// tokens per minute limit" is a rate limit to wait out, not a balance to top up.
// Explicit overflow wording also wins over these witnesses: "403 quota
// exceeded: prompt is too long" would hit the same overlong input after a
// top-up, so it stays a resume-unsafe overflow.
var quotaRejection403Witnesses = []string{
	"quota exceeded",
	"exceeded your current quota",
	"insufficient balance",
	"insufficient_balance",
	"balance is too low",
}

// isQuotaRejection403 is shared by Classify and NormalizeDaemonReason so new
// and old daemons land on the same reason.
func isQuotaRejection403(lower string) bool {
	if !httpForbiddenCodeRe.MatchString(lower) {
		return false
	}
	return strings.Contains(lower, "usage limit") ||
		containsAny(lower, quotaRejection403Witnesses...) && !isTokenRateLimit(lower) &&
			!explicitContextOverflow(lower) && !isTokenWindowOverflow(lower)
}

// isPerMinuteQuota403 is the per-minute half of the same 403 witnesses:
// "403 quota exceeded for tokens per minute" names a TPM / RPM window, not a
// balance, and not bad credentials either. Disjoint from isQuotaRejection403
// ("usage limit" keeps its quota precedence), and shared by Classify and
// NormalizeDaemonReason so both paths land on the rate limit. A single request
// larger than the whole TPM allowance is excluded: waiting for the next minute
// cannot help, so it stays a resume-unsafe overflow.
func isPerMinuteQuota403(lower string) bool {
	return httpForbiddenCodeRe.MatchString(lower) && !strings.Contains(lower, "usage limit") &&
		containsAny(lower, quotaRejection403Witnesses...) && isTokenRateLimit(lower) &&
		!explicitContextOverflow(lower) && !oversizedTPMRequest(lower)
}

// tpmLabelRe matches a standalone TPM (tokens per minute) label. RPM is left
// out on purpose: a requests-per-minute limit says nothing about input size.
var tpmLabelRe = regexp.MustCompile(`(^|[^0-9a-z])tpm([^0-9a-z]|$)`)

// tokenRateLimitRe matches the per-minute quota labels a gateway prints on a
// rejection: TPM (tokens per minute) and RPM (requests per minute).
var tokenRateLimitRe = regexp.MustCompile(`(^|[^0-9a-z])(tpm|rpm)([^0-9a-z]|$)`)

// isTokenRateLimit reports a per-minute quota rejection. It shares the "token"
// and "limit" words that rule 1 matches ("Token usage exceeds the current model
// TPM (tokens per minute) limit 1000000"), but it is a rate limit to wait out,
// not a full context window.
func isTokenRateLimit(lower string) bool {
	return containsAny(lower, "per minute", "rate limit", "rate_limit_error") ||
		tokenRateLimitRe.MatchString(lower)
}

// isTokenQuotaRejection is the quota case of rule 1's token + limit match.
// Shared by Classify and NormalizeDaemonReason, like isQuotaRejection403, so new
// and old daemons land on the same reason.
func isTokenQuotaRejection(lower string) bool {
	// A request larger than the entire TPM allowance cannot succeed after the
	// quota resets. Preserve its existing resume-unsafe overflow handling.
	return strings.Contains(lower, "token") && strings.Contains(lower, "limit") &&
		isTokenRateLimit(lower) && !strings.Contains(lower, "request too large")
}

// tokenWindowRe matches wording that names a token window outright: "token
// limit", "tokens limit", "token_limit", "token-limit". "token" must start a
// word, so a provider identifier such as "acmetokenproxy" echoed into an error
// never counts (GH #12737).
var tokenWindowRe = regexp.MustCompile(`(^|[^a-z])tokens?[ _-]limit`)

// inputTokensExceedLimitRe matches a provider saying the input or prompt
// token count is over the limit: "prompt token count of 210000 exceeds the
// limit of 200000" (Claude Code gateways) and "Input token exceed the limit"
// (DeepSeek, which may add an unrelated quota_limit_reached code).
var inputTokensExceedLimitRe = regexp.MustCompile(`(^|[^a-z])(input|prompt)[ _-]tokens?([ _-]count)?( of [0-9]+)? exceeds? (the )?limit`)

// oversizedTPMRequest reports OpenAI's "Request too large ... on tokens per
// min (TPM)" for a single request bigger than the whole per-minute allowance.
// It needs the TPM evidence, not just "token" somewhere: a gateway slug such
// as "acmetokenproxy" in "413 Request too large (max 32 MB)" is a byte limit,
// and retiring the session for it would discard a healthy conversation.
func oversizedTPMRequest(lower string) bool {
	return strings.Contains(lower, "request too large") &&
		(strings.Contains(lower, "tokens per min") || tpmLabelRe.MatchString(lower))
}

// claudeLoginExpiryPhrase is the distinctive part of Claude Code's terminal
// error for a sign-in that reached its time limit and cannot be renewed:
// "Failed to authenticate: this login reached its time limit and cannot be
// renewed. Run `claude auth login` ...". Shared by Classify and
// NormalizeDaemonReason (GH #12753).
const claudeLoginExpiryPhrase = "login reached its time limit and cannot be renewed"

// isTokenWindowOverflow reports an explicit token-window overflow: the "token
// limit" phrase, an input or prompt token count over the limit, or OpenAI's
// TPM "Request too large" for a single request bigger than the whole
// allowance, which cannot succeed on retry.
//
// It replaces the old rule of "token" and "limit" appearing anywhere in the
// text. That rule claimed every quota, rate, and access rejection that happened
// to carry both substrings ("usage limit reached, token budget 0 left" in
// #9310, "acmetokenproxy ... daily_limit_amount" in #12737), and each new
// wording needed another guard in front of it.
func isTokenWindowOverflow(lower string) bool {
	return tokenWindowRe.MatchString(lower) ||
		inputTokensExceedLimitRe.MatchString(lower) ||
		oversizedTPMRequest(lower)
}

// explicitContextOverflow reports wording that names the context window or the
// prompt size outright. It wins over the quota guard, so a real overflow that
// also mentions a limit still lands in context_overflow.
func explicitContextOverflow(lower string) bool {
	return containsAny(lower,
		"context length",
		"context_length_exceeded",
		"context limit",
		"maximum context",
		"prompt is too long",
		"context size has been exceeded",
	) || containsAny(lower, contextWindowExceededWitnesses...) ||
		InputTokensOverModelLimit(lower)
}

// Classify maps a free-form error string from the agent runtime / CLI
// to an agent_error.* sub-reason. Always returns a valid
// Reason; falls back to ReasonAgentUnknown when no rule matches and for
// empty input.
//
// The rule order mirrors the SQL CASE expression in MUL-1949
// (db-boy's offline backfill query). The SQL is the source of truth:
// when the two diverge, this Go classifier is wrong and should be
// updated to match. Keeping them in lock-step is required so that
// in-flight rows and historically backfilled rows share the same
// taxonomy.
//
// Matching is case-insensitive substring against the lowercased input.
// More-specific rules come before more-generic ones (e.g.
// context_overflow before provider_quota_limit, because "token limit"
// would otherwise be claimed by the quota bucket via "limit").
//
// One deliberate divergence from the SQL: its `%token%limit%` arm is not
// mirrored. Rule 1 needs explicit token-window wording (isTokenWindowOverflow),
// because "token" and "limit" anywhere in the text also describe quota and
// access rejections (#9310, GH #12737).
//
// Why a substring classifier rather than structured error codes: the
// 11 backend wrappers (server/pkg/agent/*) all surface upstream API
// failures verbatim in Result.Error, often as `API Error: 400 {...}`
// or as raw stderr tails. Insisting on structured codes would require
// touching every backend; a string classifier gives us refined
// failure_reason today and lets per-backend structured upgrades land
// independently.
func Classify(rawError string) Reason {
	trimmed := strings.TrimSpace(WithoutCodebuddyProtocolSummary(rawError))
	if trimmed == "" {
		// SQL maps NULL/empty to a separate bucket ("empty_error"),
		// but that bucket is not part of the canonical taxonomy. In-flight
		// callers should never hand us empty input — if they do, the
		// safest landing is the catchall.
		return ReasonAgentUnknown
	}
	if isTraePromptResourceDenied(trimmed) {
		return ReasonAgentProviderAuthOrAccess
	}
	lower := strings.ToLower(trimmed)
	if reason := classifyTraePromptStreamFailure(lower); reason != "" {
		return reason
	}
	// Cursor's adapter adds event counts to known transport failures. Those
	// numbers are not HTTP status codes (event_count=429 is not a rate limit).
	// Apply the existing precedence to the provider stderr, keeping real auth
	// or quota evidence there while excluding the adapter's diagnostics.
	if isCursorProviderNetworkError(lower) {
		if stderr, wrapped := cursorProviderStderr(lower); wrapped {
			lower = stderr
		}
		// Node stack locations such as index.js:500:403 are not HTTP codes
		// either. Keep non-frame error lines, including actual provider errors.
		lines := strings.Split(lower, "\n")
		for i, line := range lines {
			if cursorStackFrame(line) {
				lines[i] = ""
			}
		}
		lower = strings.Join(lines, "\n")
	}

	return classifyAgentErrorText(lower)
}

func classifyAgentErrorText(lower string) Reason {
	return matchAgentError(withoutJSONErrorPositions(lower))
}

func matchAgentError(lower string) Reason {
	switch {
	// A concurrent-request rejection can contain both "access token" and HTTP
	// 403. Its specific semantic witness must beat the broader context and auth
	// rules below; this classification does not itself make the reason retryable.
	case strings.Contains(lower, concurrentRequestLimitWitness):
		return ReasonAgentProviderCapacityOrRateLimit

	// Some providers (e.g. Kimi Code) report an exhausted usage window as HTTP
	// 403, and Claude Code may prefix it with an access-token failure. It must
	// beat both the token-window rule (the text has "token" and "limit") and
	// the bare 403 auth rule, or valid credentials get blamed.
	case isQuotaRejection403(lower):
		return ReasonAgentProviderQuotaLimit
	case isPerMinuteQuota403(lower):
		return ReasonAgentProviderCapacityOrRateLimit

	// An explicit content-policy verdict is terminal even when the CLI wraps
	// it in a stream-disconnection or process-exit error, so it must beat
	// rule 7 (provider_network) and rule 13 (process_failure).
	case isProviderContentFilter(lower):
		return ReasonAgentProviderContentFilter

	// 1a. Per-minute token or request quota (TPM / RPM). Rule 1's token +
	//     limit clause matches this wording too, so the quota guard must come
	//     first. The quota is a rate limit to wait out, not a full context
	//     window; explicit overflow wording still wins.
	case isTokenQuotaRejection(lower) && !explicitContextOverflow(lower):
		return ReasonAgentProviderCapacityOrRateLimit

	// 1. Context / token window overflow. Checked early so "token
	//    limit" doesn't get swallowed by the broader "limit" / "quota"
	//    rule below.
	case explicitContextOverflow(lower), isTokenWindowOverflow(lower):
		return ReasonAgentContextOverflow

	// 2. Missing config / API key. Checked before auth because
	//    "missing API key" partly overlaps with "invalid api key"
	//    wording but is structurally a config error, not an auth
	//    rejection.
	case strings.Contains(lower, "missing environment variable"),
		strings.Contains(lower, "missing") && strings.Contains(lower, "api_key"),
		strings.Contains(lower, "api key") && strings.Contains(lower, "required"),
		strings.Contains(lower, providerUnconfiguredPhrase),
		strings.Contains(lower, "no provider configured"):
		return ReasonAgentMissingConfig

	// 3. Auth / access. 401 / 403 / "Not logged in" / invalid token
	//    / lacks access to the model. Status codes use an alphanumeric
	//    boundary so "4030" / "1401ms" / a hex ID containing "401"
	//    don't spuriously land here.
	case httpAuthCodeRe.MatchString(lower),
		containsAny(lower,
			"unauthorized",
			"login required",
			"not logged in",
			"please login again",
			"refresh token",
			"invalid api key",
			"access token",
			"subscription access",
			"does not have access",
			"you may not have access",
			// Claude Code ends the run when its sign-in reaches its time limit
			// (GH #12753). Like the other auth rules, this yields to rule 1 when
			// the text also carries explicit context overflow wording.
			claudeLoginExpiryPhrase,
		):
		return ReasonAgentProviderAuthOrAccess

	// 4. Quota / billing. 402 / insufficient balance / monthly usage
	//    limit / credits exhausted.
	case httpQuotaCodeRe.MatchString(lower), subscriptionLimitRe.MatchString(lower),
		containsAny(lower,
			"insufficient_balance",
			"insufficient balance",
			"balance is too low",
			"monthly usage limit",
			"usage limit",
			"you've hit your limit",
			// Curly apostrophe variant: providers and copy-pasted error
			// strings sometimes use U+2019 instead of ASCII '. SQL ILIKE
			// would not match the curly form either, so this is a small
			// in-flight improvement on top of the SQL classifier.
			"you\u2019ve hit your limit",
			"credits",
			"quota",
		):
		return ReasonAgentProviderQuotaLimit

	// 5. Capacity / rate limit. 429 / 529 / overloaded / rate limit, and
	//    Kiro's throttling message, which carries none of those words and
	//    would otherwise reach rule 6 through its "Internal error" wrapper.
	case httpCapacityCodeRe.MatchString(lower),
		containsAny(lower,
			"rate limit",
			"overloaded",
			"no capacity available",
			kiroThrottledWitness,
		):
		return ReasonAgentProviderCapacityOrRateLimit

	// 5b. Kiro transport failure. Kiro is built on the AWS SDK for Rust, whose
	//     DispatchFailure means the HTTP request never got a response (connect
	//     error, reset, I/O timeout). Kiro surfaces it through ACP as a JSON-RPC
	//     -32603 "Internal error", and that wrapper phrase alone would send it to
	//     rule 6 (provider_server_error), which is not retryable — so a dropped
	//     connection mid-turn ended long tasks outright (MUL-8314). It belongs
	//     in provider_network: retryable, and resume-safe. Checked after the
	//     auth / quota / capacity rules so real provider evidence still wins,
	//     and only before rule 6 because of that wrapper.
	case isKiroDispatchFailure(lower):
		return ReasonAgentProviderNetwork

	// 6. Provider 5xx / server error. The 5xx regex is checked here
	//    rather than as plain string matches because the SQL uses an
	//    anchored regex — see providerHTTP5xxRe's docstring.
	case containsAny(lower,
		"server had an error",
		"provider returned error",
		"internal error",
		"service unavailable",
		"bad gateway",
	),
		providerHTTP5xxRe.MatchString(lower):
		return ReasonAgentProviderServerError

	// 7. Provider network. Stream cut, dial failures, DNS / I/O
	//    timeout below the HTTP layer. "connection closed" / "mid-response"
	//    catch the Claude Code CLI's mid-stream disconnect
	//    ("API Error: Connection closed mid-response. ...") so a transient cut
	//    lands in the retryable provider_network bucket (with session resume)
	//    instead of falling through to agent_error.unknown / process_failure
	//    and terminating the task (MUL-4910). Checked before rule 13 so the
	//    "... exited with error: exit status N ..." variant still routes here.
	//
	//    "deadline exceeded" covers every Go-side context deadline that
	//    reaches the classifier as text — `context deadline exceeded` from a
	//    cancelled request, and net/http's `Client.Timeout exceeded while
	//    awaiting headers` variant. Before MUL-5370 these all landed in
	//    agent_error.unknown, which is not on the retry allowlist, so a
	//    transient stall became a terminal failure with no usable label.
	//    Note this only catches deadlines that arrive as a bare string;
	//    callers holding the error value should classify structurally
	//    instead (see taskRunFailureReason in daemon/daemon.go).
	//    The OpenCode/CodeArts "stream ended" prefixes cover every failure the
	//    shared terminal-signal guard raises (pkg/agent/opencode.go): a step
	//    left open at EOF, a continuation that never started, and a run that
	//    ended on a step with no text, no tool call and no reported usage.
	//    All three mean the same thing — the provider stream died and
	//    `opencode run` still exited 0 — which is this bucket by definition,
	//    and being resume-safe the retry continues the truncated session
	//    instead of redoing the work. Before this they landed in
	//    agent_error.process_failure (the word "signal" in "terminal signal"
	//    matching rule 13 by accident) and agent_error.unknown respectively;
	//    neither is on the retry allowlist, so a transient cut ended the task
	//    outright and max_attempts never applied (#6522).
	//    Pi's OpenAI-compatible SDK surfaces a dropped LiteLLM/OpenAI call as
	//    the bare strings "Connection error." and "Request timed out." on
	//    turn_end.errorMessage (then exits 1). Those used to fall through to
	//    process_failure via "exit status 1" and terminate the task with no
	//    retry (BHD-135). isPiProviderNetworkError matches only the exact bare
	//    messages and the stable Pi/OMP exit composite, rather than treating
	//    the same broad substrings from local tools or MCP servers as retryable.
	//    Mirror these Pi message shapes into the MUL-1949 offline backfill SQL.
	//    Cursor reports connect ETIMEDOUT and mid-stream RetriableError:
	//    Connection stalled failures. Keep those failed resumes network-safe
	//    instead of letting the exit-status wrapper trigger a fresh-session retry.
	//    Bun's fetch (OpenCode's runtime) words a failed TLS handshake and a
	//    peer-dropped socket as fixed sentences behind EPROTO / ECONNRESET.
	//    OpenCode does not retry EPROTO itself, so the session ends on that
	//    bare text, which used to land in agent_error.unknown (or
	//    process_failure with the exit wrapper). See isBunFetchTransportFailure.
	case isPiProviderNetworkError(lower), isCursorProviderNetworkError(lower),
		isBunFetchTransportFailure(lower), isAntigravityEligibilityEOF(lower),
		// The Antigravity adapter's tag for a provider round trip agy gave up
		// on partway through a turn: a transport cut, or the generic upstream
		// NOT_FOUND (code 404) after a tool already finished (#12700). agy
		// marks that 404 as not retryable and its texts match nothing else
		// here, so these runs stopped as agent_error.unknown. The adapter tags
		// only those exact provider texts, and the tag is a PREFIX of the
		// error. Sitting in rule 7 keeps auth / quota / capacity and 5xx
		// evidence ahead of it.
		strings.HasPrefix(lower, AntigravityTransientFailurePrefix),
		// The Codex adapter's tag for a routing timeout in a turn that started
		// no tool. The bare Codex sentence stays unknown: without the tag
		// nothing shows that replaying the turn is safe.
		strings.HasPrefix(lower, CodexRoutingFailurePrefix),
		containsAny(lower,
			"stream disconnected",
			opencodeStreamEndedPrefix,
			codeartsStreamEndedPrefix,
			"connection closed",
			"mid-response",
			"error sending request",
			"unable to connect",
			"dial tcp",
			"connection refused",
			"connectionrefused",
			"dns",
			"i/o timeout",
			"deadline exceeded",
			"timeout exceeded while awaiting",
		):
		return ReasonAgentProviderNetwork

	// 8. Model not found / unavailable. The SQL uses `%model%not%found%`,
	//    which matches "model … not found" with anything in between;
	//    we approximate with both substrings present, which captures
	//    typical phrasings like "model X not found" and "the requested
	//    model was not found". Also matches CLI model-selection validation
	//    failures such as agy's "invalid model selection (...): model X is
	//    not recognized as a known model or custom model in settings".
	case strings.Contains(lower, "model") && strings.Contains(lower, "not found"),
		containsAny(lower,
			"unknown model",
			"selected model",
			"invalid model selection",
			"is not recognized as a known model",
			"not a valid model",
			"unsupported model",
			"model is not supported",
			"http 404",
			"404 page not found",
		):
		return ReasonAgentModelNotFoundOrUnavailable

	// 9. Empty / unparseable output from the agent CLI itself. These
	//    strings come from server/pkg/agent/*.go wrappers and are
	//    stable.
	case containsAny(lower,
		"returned empty output",
		"returned no parseable output",
	):
		return ReasonAgentEmptyOrUnparseableOutput

	// 10. Agent subprocess hard timeout (per-task wall clock).
	case strings.Contains(lower, "timed out after"):
		return ReasonAgentTimeout

	// 11. Runner CLI binary missing, or present but not runnable on this
	//     machine — the npm placeholder stub left behind when a package's
	//     postinstall was blocked passes every "is it installed" check and
	//     only fails at execve (MUL-6164). Operationally the two are the same
	//     verdict: this host has no usable CLI, and re-running cannot fix it.
	case containsAny(lower,
		"executable not found",
		"exec format error",
	):
		return ReasonAgentRuntimeMissingExecutable

	// 12. Runner CLI version too old / incompatible protocol.
	case containsAny(lower,
		"below the minimum supported version",
		"requires a newer version",
	):
		return ReasonAgentRuntimeVersionUnsupported

	// 13. Agent / runner process-level failure. Checked last among
	//     specific rules because "exit status" / "signal" can co-occur
	//     with more specific upstream errors that SHOULD win (e.g. an
	//     agent that crashed *because* the provider rate-limited it
	//     should be classified as rate-limited, not as a process
	//     failure).
	case containsAny(lower,
		"exit status",
		"signal",
		"panic",
		"sigsegv",
		"process exited",
		"start codex:",
		"pipe has been ended",
		"file already closed",
		"initialize failed",
	):
		return ReasonAgentProcessFailure

	// 14. ZCode account sign-in. Last on purpose: the hint only says that
	//     ZCode's credential request was rejected earlier in the run, so any
	//     rule above that recognizes the failure itself knows more.
	case strings.Contains(lower, zcodeAccountSignInHintLower):
		return ReasonAgentMissingConfig
	}

	return ReasonAgentUnknown
}

// ZcodeAccountSignInHint is the sentence the ZCode adapter (pkg/agent/zcode.go)
// adds to a failure after it rejected ZCode's request to decrypt the stored
// account credentials. Classify reads it back as missing_config, the reason
// whose error text clients show without a hover. It is stored in the task's
// error, so keep it clear of the phrases the other rules and the resume guards
// match.
const ZcodeAccountSignInHint = "Models from a ZCode account sign-in can't run in Multica. " +
	"Use a model from an API-key connection instead: https://multica.ai/docs/providers#zcode"

var zcodeAccountSignInHintLower = strings.ToLower(ZcodeAccountSignInHint)

// providerUnconfiguredPhrase is the runtime's wording for "I resolved no LLM
// provider at all" — structurally a configuration gap, not a rejected
// credential. This const is the single source of truth for its two readers:
// rule 2 of Classify above (which maps it to ReasonAgentMissingConfig) and
// ProviderUnconfigured below. Keep them together; a second literal copy is how
// the two drift apart.
const providerUnconfiguredPhrase = "no llm provider configured"

// ProviderUnconfigured reports whether an agent error is the runtime refusing
// to start because it resolved no provider whatsoever. Callers use it to
// attach context about WHERE the runtime looked — the failure text names a
// remedy ("run `hermes model`") without naming the home it would apply to, so
// a runtime reading a different config directory than the user edited sends
// them to fix the wrong file (GH #6872).
//
// Substring, not equality: the phrase reaches us wrapped in the ACP transport's
// own framing (`hermes session/new failed: session/new: Internal error
// (code=-32603, data={"details":"No LLM provider configured. …`).
//
// This says nothing about which credential is missing or whether one would
// help — it is strictly "the runtime resolved no provider". An expired key, a
// 401, or a provider the user configured but mistyped are all different
// failures and must not be widened into this.
func ProviderUnconfigured(errText string) bool {
	if errText == "" {
		return false
	}
	return strings.Contains(strings.ToLower(errText), providerUnconfiguredPhrase)
}

// contextWindowExceededWitnesses are the two wordings for an overflow reported
// on the RESPONSE rather than as a 400 on the request: the provider accepts the
// call and ends the turn with stop_reason "model_context_window_exceeded", which
// Claude Code 2.1.x surfaces verbatim as "API Error: The model has reached its
// context window limit." (GH #6360). Both are matched so a backend forwarding
// the raw stop reason classifies the same way as one forwarding the CLI's copy.
//
// Neither carries "token" nor any of rule 1's other phrases, so before this the
// failure landed in agent_error.unknown — a reason no resume blacklist covers,
// which left the over-full session pinned as the resume pointer and made every
// later comment on that issue replay the same overflow.
//
// Each is an unambiguous witness on its own, which is what lets
// NormalizeDaemonReason reuse them to upgrade an older daemon's catchall
// server-side. Matched against pre-lowercased text.
// Mirror these substrings into the MUL-1949 offline backfill SQL.
//
// terminal_reason=prompt_too_long joins them for GH #6402: it is the structured
// enum value Claude Code puts on the result frame when the turn ended because
// the context window is full, and the daemon quotes it verbatim into the error
// it reports (see claudeTerminalReasonFailure in pkg/agent/claude.go). Being an
// enum token rather than prose, it is at least as unambiguous as the two above
// — no free-form provider message produces it by accident — so a run classified
// from it lands in context_overflow even when the CLI's accompanying copy is
// empty or reworded between releases.
var contextWindowExceededWitnesses = []string{
	"context window limit",
	"model_context_window_exceeded",
	TerminalReasonPromptTooLong,
}

// inputTokensOverModelLimitRe matches the provider's 400 for a request larger
// than the model's whole context window, worded by token counts rather than by
// "context" or "prompt":
//
//	API Error: 400 This request has ~1234567 input tokens, but claude-opus-5-5 supports up to 1000000 tokens.
//
// None of rule 1's phrases appear in it, so it used to land in
// agent_error.unknown: the over-full session stayed the resume pointer and
// every later run on the issue, including a manual rerun, replayed the same
// rejection.
//
// Both counts are required: the request's input tokens and the model's
// maximum. (?s) lets the gap span a newline, as `.` does in PostgreSQL. Keep in
// sync with the GetLastTaskSession / GetLastChatTaskSession /
// GetLastDocTaskSession resume queries (pkg/db/queries), which apply the same
// guard to rows an older daemon left as agent_error.unknown.
var inputTokensOverModelLimitRe = regexp.MustCompile(`(?is)[0-9][0-9,]*\s+input tokens\b.{0,200}?\bsupports up to\s+[0-9][0-9,]*\s+tokens\b`)

// InputTokensOverModelLimit reports a request rejected because its input token
// count exceeds the model's maximum. A per-minute quota can be worded with the
// same counts ("... supports up to 1000000 tokens per minute"); that is a rate
// limit to wait out, so it does not match.
func InputTokensOverModelLimit(errText string) bool {
	if errText == "" {
		return false
	}
	return inputTokensOverModelLimitRe.MatchString(errText) &&
		!isTokenRateLimit(strings.ToLower(errText))
}

// legacySkillBundlePrefix is the exact wrapper a pre-MUL-5370 daemon put on a
// failed skill-bundle download. It is an unambiguous witness: no other code
// path ever produced it, and a current daemon writes "skill bundle
// unavailable: ..." instead.
const legacySkillBundlePrefix = "resolve skill bundles:"

// legacySkillBundleReasons are the buckets an older daemon's own classifier
// could land that failure in. All three mean "we only knew it was some
// transport fault": agent_error.unknown from a daemon predating the deadline
// rule, agent_error.provider_network from one that has it, and the
// pre-MUL-1949 coarse agent_error. None of them carries information that
// upgrading would discard.
var legacySkillBundleReasons = map[string]bool{
	string(ReasonAgentUnknown):         true,
	string(ReasonAgentProviderNetwork): true,
	"agent_error":                      true,
}

// legacyContextOverflowReasons are the buckets an older daemon lands the
// response-side context overflow in: agent_error.unknown from its own
// classifier (its rule 1 predates contextWindowExceededWitnesses) and the
// pre-MUL-1949 coarse agent_error.
//
// Deliberately narrower than legacySkillBundleReasons. A refined reason means
// the old daemon matched an earlier rule on the same text — process_failure on
// a crash marker, provider_network on a stream cut — and that says more about
// what actually ended the run than a witness appearing somewhere in the same
// blob does. Upgrading those would discard information; leaving them alone
// costs at most the pre-existing behaviour.
var legacyContextOverflowReasons = map[string]bool{
	string(ReasonAgentUnknown): true,
	"agent_error":              true,
}

// legacyOpenclawCLITimeoutWitnesses identify an OpenClaw config-discovery
// timeout in the wire text of a daemon that predates the sentinel
// (execenv.ErrOpenclawCLITimeout). Both halves must appear: the prep-stage
// wrapper naming this exact call site, and the deadline phrase. That pair is
// only produced by execOpenclawCLI's cancellation branch.
var legacyOpenclawCLITimeoutWitnesses = []string{
	"prepare openclaw config",
	"deadline exceeded",
}

// legacyOpenclawCLITimeoutReasons are the buckets an older daemon lands that
// timeout in. provider_network is what its own rule 7 produces from
// "deadline exceeded" text, and agent_error / agent_error.unknown cover the
// coarser pre-MUL-1949 shapes.
//
// Worth upgrading at the server rather than waiting for the fleet: the stale
// label is not merely imprecise, it is actively harmful — it puts a
// deterministic local failure on the retry allowlist (each retry re-pays the
// same 8-11s and fails identically) and shows "check your network" copy for a
// stall that has nothing to do with the network (#7112).
var legacyOpenclawCLITimeoutReasons = map[string]bool{
	string(ReasonAgentUnknown):         true,
	string(ReasonAgentProviderNetwork): true,
	"agent_error":                      true,
}

// legacyEnvironmentPrepareWitnesses are the wrappers the daemon puts on a
// failed execenv.Prepare / execenv.Reuse, and on a failed per-task temp dir.
// Each opens the error at character zero, and no other code path emits them,
// so the prefix alone establishes that the run died setting up its workspace
// and never reached an agent. The temp-dir wrapper is the same phase: a full
// /tmp reports "disk quota exceeded", and Classify's billing rule matches the
// bare word "quota", which blamed the model account for a local disk.
var legacyEnvironmentPrepareWitnesses = []string{
	"prepare execution environment:",
	"reuse execution environment:",
	"prepare task temp dir:",
}

// isCursorProviderNetworkError recognizes captured Cursor provider errors,
// bare or in the adapter's exit/prompt-write wrapper. Do not match transport
// phrases globally: local tool or MCP failures are not provider evidence.
func isCursorProviderNetworkError(lower string) bool {
	if stderr, wrapped := cursorProviderStderr(lower); wrapped {
		lower = stderr
	}
	if strings.HasPrefix(lower, "error: [unavailable] connect etimedout ") {
		return true
	}
	// Node may append a stack trace. Match the exact first-line message, not
	// an arbitrary RetriableError or a substring quoted by another tool.
	firstLine, _, _ := strings.Cut(lower, "\n")
	switch strings.TrimSpace(firstLine) {
	case "retriableerror: connection stalled", "retriableerror: connection stalled repeatedly":
		return true
	}
	return false
}

func cursorProviderStderr(lower string) (string, bool) {
	if !strings.HasPrefix(lower, "cursor-agent exited with error: ") &&
		!strings.HasPrefix(lower, "cursor-agent prompt write failed: ") {
		return "", false
	}
	_, stderr, ok := strings.Cut(lower, "; cursor stderr: ")
	return strings.TrimSpace(stderr), ok
}

func cursorStackFrame(line string) bool {
	return (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) &&
		strings.HasPrefix(strings.TrimSpace(line), "at ")
}

// Refined status buckets can also be stale when an old daemon matched a count
// or stack location. Require the same classification from that diagnostic text;
// a plain transport message or a genuinely refined reason stays intact.
func cursorDiagnosticReason(reason, lower string) bool {
	switch Reason(reason) {
	case ReasonAgentProviderAuthOrAccess, ReasonAgentProviderQuotaLimit,
		ReasonAgentProviderCapacityOrRateLimit, ReasonAgentProviderServerError:
	default:
		return false
	}
	var diagnostics []string
	if _, wrapped := cursorProviderStderr(lower); wrapped {
		header, _, _ := strings.Cut(lower, "; cursor stderr: ")
		if strings.Contains(header, " (result_seen=false, ") {
			diagnostics = append(diagnostics, header)
		}
	}
	for _, line := range strings.Split(lower, "\n") {
		if cursorStackFrame(line) {
			diagnostics = append(diagnostics, line)
		}
	}
	return len(diagnostics) > 0 && Classify(strings.Join(diagnostics, "\n")) == Reason(reason)
}

// Older daemons report these Cursor transport failures as process_failure
// (wrapped exit), unknown (bare stderr), or the coarse agent_error bucket.
// Preserve more specific reasons such as auth, quota, and hard timeouts.
var legacyCursorProviderNetworkReasons = map[string]bool{
	string(ReasonAgentProcessFailure): true,
	string(ReasonAgentUnknown):        true,
	"agent_error":                     true,
}

// Kiro's stream-error witness, as it appears in session/prompt failures:
//
//	kiro session/prompt failed: session/prompt: Internal error (code=-32603,
//	data=Encountered an error in the response stream: An unknown error
//	occurred: dispatch failure)
//
// Both phrases are required. The stream prefix alone also wraps deterministic
// request rejections (e.g. an oversized history image) that a
// retry would only reproduce; "dispatch failure" alone is too generic to treat
// as provider evidence when it comes from a tool or MCP server.
const (
	kiroResponseStreamErrorPhrase = "encountered an error in the response stream"
	kiroDispatchFailurePhrase     = "dispatch failure"
)

// kiroThrottledWitness is Kiro CLI's fixed message for a throttled request
// (GH #10652), surfaced through the same -32603 response-stream wrapper:
//
//	kiro session/prompt failed: session/prompt: Internal error (code=-32603,
//	data=Encountered an error in the response stream: The request was
//	throttled by the service (request_id: ...))
//
// The whole phrase is matched rather than a bare "throttled", which also
// appears in unrelated text such as log or heartbeat descriptions.
const kiroThrottledWitness = "request was throttled by the service"

func isKiroDispatchFailure(lower string) bool {
	return strings.Contains(lower, kiroResponseStreamErrorPhrase) &&
		strings.Contains(lower, kiroDispatchFailurePhrase)
}

// legacyKiroDispatchFailureReasons are the buckets a daemon predating rule 5b
// files a Kiro dispatch failure under: provider_server_error via the
// "Internal error" wrapper, or the catchalls.
var legacyKiroDispatchFailureReasons = map[string]bool{
	string(ReasonAgentProviderServerError): true,
	string(ReasonAgentUnknown):             true,
	"agent_error":                          true,
}

// bunFetchTransportWitnesses are the fixed sentences Bun's fetch attaches to a
// TLS handshake failure (EPROTO) and to a socket the peer closed mid-request
// (ECONNRESET). They are Bun's own wording, not a generic phrase a local tool
// or test would print, so either one identifies a provider transport cut.
var bunFetchTransportWitnesses = []string{
	"the tls handshake failed. does the server speak tls on this port",
	"the socket connection was closed unexpectedly",
}

func isBunFetchTransportFailure(lower string) bool {
	return containsAny(lower, bunFetchTransportWitnesses...)
}

// agy checks eligibility before starting a turn. Restrict EOF to those
// requests so a local tool or an incomplete model response cannot trigger a retry.
var antigravityEligibilityEOFRe = regexp.MustCompile(`^eligibility check failed: (?:` +
	`post "https://daily-cloudcode-pa\.googleapis\.com/v1internal:(?:loadcodeassist|fetchuserinfo)"|` +
	`get "https://www\.googleapis\.com/oauth2/v2/userinfo"` +
	`): (?:unexpected )?eof$`)

func isAntigravityEligibilityEOF(lower string) bool {
	// The structured result takes precedence. On a process exit the only
	// provider diagnostic may be in the stderr tail attached by withAgentStderr.
	msg, stderr, _ := strings.Cut(lower, "; agy stderr: ")
	if strings.HasPrefix(msg, "agy exited with error: ") {
		msg = stderr
	}
	return antigravityEligibilityEOFRe.MatchString(strings.TrimPrefix(msg, "error: "))
}

// AntigravityTransientFailurePrefix opens the error the Antigravity adapter
// reports for a provider failure it judges transient (pkg/agent/antigravity.go).
// Lowercase because Classify matches on lowercased text; the adapter writes it
// verbatim.
const AntigravityTransientFailurePrefix = "agy provider request failed mid-turn"

// CodexRoutingFailurePrefix opens the error the Codex adapter reports when a
// turn could not reach the provider and started no tool (pkg/agent/codex.go).
// Lowercase for the same reason as AntigravityTransientFailurePrefix.
const CodexRoutingFailurePrefix = "codex could not reach its provider before any tool ran"

func isPiProviderNetworkError(lower string) bool {
	for _, message := range []string{"connection error.", "request timed out."} {
		if lower == message ||
			strings.HasPrefix(lower, message+"; pi exited with error: ") ||
			strings.HasPrefix(lower, message+"; omp exited with error: ") {
			return true
		}
	}
	return false
}

// opencodeStreamEndedPrefix opens every failure the OpenCode terminal-signal
// guard raises (pkg/agent/opencode.go). Exactly one code path emits it, and it
// is a PREFIX of the whole error rather than a phrase somewhere inside it, so
// its presence identifies the failure outright.
const (
	opencodeStreamEndedPrefix = "opencode stream ended"
	codeartsStreamEndedPrefix = "codearts stream ended"
)

// legacyOpencodeStreamEndedReasons are the buckets a daemon predating rule 7's
// entry lands these errors in: process_failure for the two "terminal signal"
// variants, whose word "signal" its rule 13 matches by accident, unknown for
// anything its rules miss, and the pre-MUL-1949 coarse agent_error.
//
// Wider than legacyContextOverflowReasons on purpose, and the witness is why.
// That rule leaves refined reasons alone because a phrase appearing somewhere
// in an error blob says less than the bucket an earlier rule already picked.
// Here the witness is the guard's own message from its first character, so the
// old bucket cannot be describing some other, better-identified cause — it is
// the same failure under a label that predates knowing what it was.
var legacyOpencodeStreamEndedReasons = map[string]bool{
	string(ReasonAgentProcessFailure): true,
	string(ReasonAgentUnknown):        true,
	"agent_error":                     true,
}

// Older daemons report Bun fetch and agy eligibility transport failures
// as unknown, process_failure (wrapped exit), or the coarse agent_error.
var legacyTransportReasons = map[string]bool{
	string(ReasonAgentProcessFailure): true,
	string(ReasonAgentUnknown):        true,
	"agent_error":                     true,
}

// legacyConcurrentRequestLimitReasons are the stale buckets emitted by daemons
// whose classifiers let a generic token/context or HTTP 403 rule win over this
// more specific wire shape. The raw witness keeps the upgrade narrow; unrelated
// context overflows and authentication failures retain their original reason.
var legacyConcurrentRequestLimitReasons = map[string]bool{
	string(ReasonAgentContextOverflow):      true,
	string(ReasonAgentProviderAuthOrAccess): true,
	string(ReasonAgentUnknown):              true,
	"agent_error":                           true,
}

// legacyUsageLimit403Reasons are the stale buckets an older daemon lands a
// 403 usage-limit rejection in: the bare 403 auth rule, the token-window rule
// when an access-token prefix is present, or the catchalls.
var legacyUsageLimit403Reasons = map[string]bool{
	string(ReasonAgentContextOverflow):      true,
	string(ReasonAgentProviderAuthOrAccess): true,
	string(ReasonAgentUnknown):              true,
	"agent_error":                           true,
}

// legacySubscriptionLimitReasons are the buckets a daemon predating the hourly
// form of subscriptionLimitRe lands that limit in: process_failure when the CLI
// exit status wraps it, or the catchalls.
var legacySubscriptionLimitReasons = map[string]bool{
	string(ReasonAgentProcessFailure): true,
	string(ReasonAgentUnknown):        true,
	"agent_error":                     true,
}

// legacyContentFilterReasons are the buckets an older daemon lands a filtered
// response in: provider_network from the stream-disconnection wrapper (which is
// retryable, so the stale label replays the same blocked request),
// process_failure from the exit-status wrapper, or the catchalls.
var legacyContentFilterReasons = map[string]bool{
	string(ReasonAgentProviderNetwork): true,
	string(ReasonAgentProcessFailure):  true,
	string(ReasonAgentUnknown):         true,
	"agent_error":                      true,
}

// legacyClaudeLoginExpiryReasons are the stale buckets a daemon reports the
// Claude Code sign-in expiry in (GH #12753): context_overflow or the coarse
// "agent_error" from daemons whose rule 1 matched "time limit" and
// "setup-token", and, for daemons built after #12740 narrowed rule 1,
// agent_error.unknown or agent_error.process_failure (when the CLI's exit
// status wraps the text).
var legacyClaudeLoginExpiryReasons = map[string]bool{
	string(ReasonAgentContextOverflow): true,
	string(ReasonAgentProcessFailure):  true,
	string(ReasonAgentUnknown):         true,
	"agent_error":                      true,
}

// legacyTokenRateLimitReasons are the buckets an older daemon lands a
// per-minute token quota rejection in: context_overflow, from the token + limit
// clause of its rule 1 before isTokenQuotaRejection existed.
var legacyTokenRateLimitReasons = map[string]bool{
	string(ReasonAgentContextOverflow): true,
}

// NormalizeDaemonReason upgrades a failure_reason reported by an older daemon
// onto the taxonomy this server understands, using the raw error text as the
// witness. It returns the reason unchanged when nothing applies.
//
// Why this exists (MUL-5370): installed daemons upgrade on their own cadence,
// so a fix that only labels a failure correctly on the daemon side reaches
// nobody until every host updates. The daemon reports a non-empty reason, so
// FailTask's "classify when empty" guard does not fire, and the server would
// persist the stale label — no auto-retry, and the chat bubble falls back to
// generic copy. Recognising the wire shape an old daemon produces closes that
// gap the moment the server deploys.
//
// This is a boundary compatibility shim, not internal fallback logic: each rule
// can be deleted once no daemon old enough to produce its wire shape is still
// reporting. The exception is isUnattributedSessionStartFailure, which corrects
// current daemons too.
func NormalizeDaemonReason(reason, rawError string) Reason {
	rawError = WithoutCodebuddyProtocolSummary(rawError)
	if reason == ReasonAgentProviderServerError.String() && isTraePromptResourceDenied(strings.TrimSpace(rawError)) {
		return ReasonAgentProviderAuthOrAccess
	}
	// Older daemons treated the billing rejection as a rate limit because
	// they only recognized the numeric status and the structured balance code.
	if reason == ReasonAgentProviderCapacityOrRateLimit.String() &&
		strings.Contains(strings.ToLower(rawError), "insufficient balance") &&
		Classify(rawError) == ReasonAgentProviderQuotaLimit {
		return ReasonAgentProviderQuotaLimit
	}
	if legacyConcurrentRequestLimitReasons[reason] &&
		strings.Contains(strings.ToLower(rawError), concurrentRequestLimitWitness) {
		return ReasonAgentProviderCapacityOrRateLimit
	}
	lowerError := strings.ToLower(strings.TrimSpace(rawError))
	withoutPositions := withoutJSONErrorPositions(lowerError)
	if legacyUsageLimit403Reasons[reason] && isQuotaRejection403(withoutPositions) {
		return ReasonAgentProviderQuotaLimit
	}
	if legacyUsageLimit403Reasons[reason] && isPerMinuteQuota403(withoutPositions) {
		return ReasonAgentProviderCapacityOrRateLimit
	}
	if reason == ReasonAPIInvalidRequest.String() && InvalidRequestReason(rawError) == ReasonAgentProviderContentFilter {
		return ReasonAgentProviderContentFilter
	}
	if legacyContentFilterReasons[reason] && isProviderContentFilter(strings.ToLower(rawError)) {
		return ReasonAgentProviderContentFilter
	}
	// An older daemon whose rule 1 predates the quota guard reports a TPM or RPM
	// rejection as context_overflow. Relabel it unless the text also names the
	// context window outright.
	if rawLower := strings.ToLower(rawError); legacyTokenRateLimitReasons[reason] &&
		isTokenQuotaRejection(rawLower) && !explicitContextOverflow(rawLower) {
		return ReasonAgentProviderCapacityOrRateLimit
	}
	// #9310 / GH #12737: an older daemon's rule 1 matched "token" and "limit"
	// anywhere, so a quota rejection that carries both substrings (a provider
	// slug such as "acmetokenproxy" plus a "daily_limit_amount" field, or
	// "usage limit reached, token budget 0 left") arrived as context_overflow.
	// Relabel only when the current classifier lands on quota, which requires
	// explicit quota wording and no token-window or context wording.
	if reason == ReasonAgentContextOverflow.String() && Classify(rawError) == ReasonAgentProviderQuotaLimit {
		return ReasonAgentProviderQuotaLimit
	}
	// GH #12753: relabel a stale daemon report of the Claude Code sign-in
	// expiry. The expiry phrase keeps the upgrade narrow, and requiring this
	// server's classifier to land on auth keeps a mixed text that also names
	// the context window outright on whatever the current rules decide.
	if legacyClaudeLoginExpiryReasons[reason] &&
		strings.Contains(strings.ToLower(rawError), claudeLoginExpiryPhrase) &&
		Classify(rawError) == ReasonAgentProviderAuthOrAccess {
		return ReasonAgentProviderAuthOrAccess
	}
	// Classify must still agree, so a co-occurring overflow or access signal
	// keeps the more specific reason.
	if legacySubscriptionLimitReasons[reason] &&
		subscriptionLimitRe.MatchString(strings.ToLower(rawError)) &&
		Classify(rawError) == ReasonAgentProviderQuotaLimit {
		return ReasonAgentProviderQuotaLimit
	}
	if legacySkillBundleReasons[reason] &&
		strings.HasPrefix(strings.TrimSpace(rawError), legacySkillBundlePrefix) {
		return ReasonSkillBundleUnavailable
	}
	// GH #6360: the same mixed-version gap, on a failure where waiting for
	// every host to update is more expensive. A daemon whose rule 1 predates
	// contextWindowExceededWitnesses reports the catchall, and the catchall is
	// on no resume blacklist — so the over-full session stays pinned as the
	// resume pointer and every later comment on that issue replays the same
	// overflow. One un-upgraded host means a permanently stuck (agent, issue)
	// pair, not just a missing label; upgrading here retires the session the
	// moment the server deploys.
	if legacyContextOverflowReasons[reason] &&
		(containsAny(strings.ToLower(rawError), contextWindowExceededWitnesses...) ||
			InputTokensOverModelLimit(rawError)) {
		return ReasonAgentContextOverflow
	}
	// #6522: the same gap once more. Rule 7 only decides where these land when
	// THIS server classifies them, and it classifies only when the daemon sent
	// no reason at all. An installed daemon predating that entry reports a
	// non-empty agent_error.process_failure instead, which the empty-reason
	// branch in FailTask deliberately skips — so the run stays off the retry
	// allowlist on exactly the un-upgraded hosts most likely to be hitting a
	// flaky provider. Upgrading here makes the retry work the moment the server
	// deploys, without waiting on the daemon fleet.
	switch Reason(reason) {
	case "", "agent_error", ReasonAgentUnknown, ReasonAgentProviderServerError:
		if refined := classifyTraePromptStreamFailure(lowerError); refined != "" {
			return refined
		}
	}
	// Normalize before retry eligibility is evaluated so installed daemons
	// receive the same bounded, resume-safe recovery as current ones. Retain
	// Classify's precedence if a more specific provider failure is present.
	if (legacyCursorProviderNetworkReasons[reason] || cursorDiagnosticReason(reason, lowerError)) &&
		isCursorProviderNetworkError(lowerError) && Classify(rawError) == ReasonAgentProviderNetwork {
		return ReasonAgentProviderNetwork
	}
	// MUL-8314: same mixed-version gap for Kiro's dispatch failure. Classify
	// must still agree, so a co-occurring auth / quota / capacity signal keeps
	// the more specific reason.
	if legacyKiroDispatchFailureReasons[reason] && isKiroDispatchFailure(lowerError) &&
		Classify(rawError) == ReasonAgentProviderNetwork {
		return ReasonAgentProviderNetwork
	}
	// GH #10652: a daemon predating kiroThrottledWitness files Kiro's
	// throttling under the same wrapper buckets. Neither bucket is retryable,
	// so this only corrects the label; Classify must still agree.
	if legacyKiroDispatchFailureReasons[reason] &&
		strings.Contains(lowerError, kiroThrottledWitness) &&
		Classify(rawError) == ReasonAgentProviderCapacityOrRateLimit {
		return ReasonAgentProviderCapacityOrRateLimit
	}
	if legacyOpencodeStreamEndedReasons[reason] &&
		(strings.HasPrefix(lowerError, opencodeStreamEndedPrefix) ||
			strings.HasPrefix(lowerError, codeartsStreamEndedPrefix)) {
		return ReasonAgentProviderNetwork
	}
	// Keep more specific provider errors and environment preparation failures
	// ahead of transport diagnostics in stderr.
	if legacyTransportReasons[reason] &&
		(isBunFetchTransportFailure(lowerError) || isAntigravityEligibilityEOF(lowerError)) &&
		!hasAnyPrefix(lowerError, legacyEnvironmentPrepareWitnesses...) &&
		Classify(rawError) == ReasonAgentProviderNetwork {
		return ReasonAgentProviderNetwork
	}
	// #7112: same mixed-version gap. A daemon predating the OpenClaw CLI
	// timeout sentinel reports provider_network for a local config-discovery
	// stall, which both misleads the user and burns auto-retries on a failure
	// that cannot succeed until the host gets faster or the deadline is raised.
	if legacyOpenclawCLITimeoutReasons[reason] &&
		containsAll(strings.ToLower(rawError), legacyOpenclawCLITimeoutWitnesses...) {
		return ReasonRuntimeCLITimeout
	}
	// #7913: the same mixed-version gap on environment preparation. A daemon
	// predating the structural tag classifies the host's own filesystem error
	// from its text and reports some agent_error.* value — the catchall today,
	// provider_server_error on the report that opened the issue. Every one of
	// them is wrong by construction: the prefix proves the task died before an
	// agent process existed, so the whole agent_error.* namespace is upgraded
	// here rather than an enumerated subset of it.
	//
	// Last, so the openclaw rule above keeps its own preparation failure: that
	// one names a specific cause inside this same phase and says strictly more.
	if isAgentSideReason(reason) && hasAnyPrefix(lowerError, legacyEnvironmentPrepareWitnesses...) {
		return ReasonEnvironmentPrepareFailed
	}
	// MUL-11898: a daemon predating the invalid-model-selection witnesses in
	// rule 8 reports agy/CLI model validation rejections as unknown / process
	// failure / coarse agent_error. Upgrade when Classify agrees so chat and
	// run views show actionable model guidance immediately on server deploy.
	if legacyModelUnavailableReasons[reason] &&
		isModelSelectionFailure(lowerError) &&
		Classify(rawError) == ReasonAgentModelNotFoundOrUnavailable {
		return ReasonAgentModelNotFoundOrUnavailable
	}
	// MUL-9665: a daemon predating ReasonLocalDirectoryMissing reports a
	// deleted or moved project folder as the generic local_directory_error,
	// which tells the user nothing about what to fix.
	if reason == legacyLocalDirectoryReason && strings.HasPrefix(lowerError, legacyLocalDirectoryMissingPrefix) {
		return ReasonLocalDirectoryMissing
	}
	// Older daemons matched JSON coordinates as HTTP codes. Only correct
	// a reported reason if the old rules reproduce it and removing just
	// those coordinates changes the verdict. Keep unrelated explicit reasons.
	switch Reason(reason) {
	case ReasonAgentProviderAuthOrAccess, ReasonAgentProviderQuotaLimit,
		ReasonAgentProviderCapacityOrRateLimit, ReasonAgentProviderServerError:
		if withoutPositions != lowerError && matchAgentError(lowerError) == Reason(reason) &&
			matchAgentError(withoutPositions) != Reason(reason) {
			return Classify(rawError)
		}
	}
	// GH #14212: last, so every rule above that recognizes a cause still wins.
	if reason == ReasonAgentProviderServerError.String() && isUnattributedSessionStartFailure(lowerError) {
		return ReasonAgentUnknown
	}
	return Reason(reason)
}

// acpSessionStartErrorRe matches the opening of an ACP adapter's error for a
// session it could not restore or create, up to the JSON-RPC message:
//
//	hermes session/resume failed: session/resume: Internal error (code=-32603, …
//	dim session/load: session/load: Internal error (code=-32603, …
//
// Anchored at the start, so the same text quoted by a tool or a prompt error
// does not match.
var acpSessionStartErrorRe = regexp.MustCompile(
	`^[a-z0-9_-]+ session/(?:resume|load|new)(?: [^:]+)?: session/(?:resume|load|new): internal error \(code=-32603`)

// isUnattributedSessionStartFailure reports whether the agent runtime failed to
// restore or create a session and only the words "Internal error" put the
// failure in provider_server_error. That is JSON-RPC's standard text for -32603
// and names no provider: no prompt has been sent, so the user would be told to
// wait for a model service that was never called. A 5xx or any other provider
// wording in the error keeps the provider label.
//
// Applied to the final report rather than inside Classify, which the daemon also
// uses to decide whether to start over in a fresh session (freshSessionMayHelp).
// The rest of the text only decides whether provider evidence remains. Its own
// classification is not used: words such as "stream disconnected" would make
// the failure provider_network, which retries automatically.
func isUnattributedSessionStartFailure(lower string) bool {
	return acpSessionStartErrorRe.MatchString(lower) &&
		classifyAgentErrorText(lower) == ReasonAgentProviderServerError &&
		classifyAgentErrorText(strings.ReplaceAll(lower, "internal error", "")) != ReasonAgentProviderServerError
}

// legacyModelUnavailableReasons are the catchall buckets a daemon predating
// the model-selection witnesses files an unrecognized model under.
var legacyModelUnavailableReasons = map[string]bool{
	string(ReasonAgentProcessFailure): true,
	string(ReasonAgentUnknown):        true,
	"agent_error":                     true,
}

func isModelSelectionFailure(lower string) bool {
	return containsAny(lower,
		"invalid model selection",
		"is not recognized as a known model",
		"not a valid model",
		"unsupported model",
		"model is not supported",
	)
}

// legacyLocalDirectoryReason is the daemon's catchall for local_directory
// failures. It sits outside the canonical taxonomy, so it has no constant.
const legacyLocalDirectoryReason = "local_directory_error"

// legacyLocalDirectoryMissingPrefix opens the error an older daemon's
// validateLocalPath returns when the linked directory is gone. Compared
// lowercased, like every witness here.
const legacyLocalDirectoryMissingPrefix = "local_directory: path does not exist:"

// containsAll reports whether s contains every one of the supplied substrings.
// Used where a single phrase would be ambiguous and only the combination
// identifies the failure. Caller pre-lowercases s, same contract as
// containsAny.
func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return len(subs) > 0
}

// hasAnyPrefix reports whether s starts with any of the supplied prefixes.
// Used where the witness is the wrapper opening an error rather than a phrase
// somewhere inside it, which is what makes it unambiguous. Caller
// pre-lowercases s, same contract as containsAny.
func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// isAgentSideReason reports whether a wire value blames the agent process —
// any refined agent_error.* sub-reason, or the pre-MUL-1949 coarse bucket they
// were split out of. Used by normalization rules whose witness proves the run
// never reached an agent, so that every such label is known to be wrong
// without enumerating them.
func isAgentSideReason(reason string) bool {
	return Reason(reason).IsAgentError() || reason == "agent_error"
}

// containsAny reports whether s contains any of the supplied substrings.
// Caller is responsible for lowercasing s ahead of time so the helper
// stays cheap on the hot path — pre-lowercasing once is faster than
// case-folding inside each substring scan.
func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
