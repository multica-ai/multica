package substratebridge

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// wsSession is the bridge side of the M3 contract: an ACP (JSON-RPC 2.0)
// session over a WebSocket to the shim running inside the actor. The full
// frame contract — what the shim must implement — lives in contract.md;
// this file only implements the client half.
//
// The session is deliberately narrow: one prompt per connection (open →
// handshake → initialize → session/new|load → prompt → close), because the
// shim's lifetime is bound to one run of the actor and the PoC does not
// multiplex concurrent prompts over one socket.

const (
	// acpHandshakeMethod is the bridge↔shim transport frame that carries
	// the per-run items (contract.md §2). It is a request, not a
	// notification: the shim must acknowledge with the run identity it
	// accepted, so both sides know the run is bound before ACP traffic
	// starts.
	acpHandshakeMethod = "multica/handshake"

	// acpHelloMethod is the bridge↔shim credential challenge that precedes
	// the handshake (W3): the shim proves possession of the dial credential
	// (revision-scoped, S1) before the bridge sends any per-run secret. See
	// §1 of contract.md.
	acpHelloMethod = "multica/hello"

	// acpProtocolVersion is the ACP protocol version the bridge speaks
	// (same constant the Multica ACP backends send: protocolVersion 1).
	acpProtocolVersion = 1

	// acpWriteTimeout bounds one frame write.
	acpWriteTimeout = 30 * time.Second

	// maxFrameBytes caps one inbound WS message (W4): gorilla's default
	// read limit is unlimited, so a runaway shim could make the bridge
	// buffer gigabytes. Oversized frames are a protocol failure, not an
	// availability problem (the shim is misbehaving, not the plane).
	maxFrameBytes = 4 << 20

	// challengeNonceBytes is the hello-challenge nonce length (W3).
	challengeNonceBytes = 16

	// dialCredentialBytes is the dial credential length in bytes (32 random
	// bytes, hex-encoded on the wire) (W3).
	dialCredentialBytes = 32

	// dialCredentialEnvName is the template env the bridge provisions the
	// dial credential in (out-of-band carriage; contract.md §1, S1). The
	// shim compares the upgrade credential against this provisioned value
	// before the upgrade succeeds.
	dialCredentialEnvName = "MULTICA_ACP_DIAL_CRED"

	// dialCredentialHeader is the Authorization header scheme carrying the
	// dial credential on the upgrade request (S1). It never rides the URL
	// or query string: gateways and proxies must not need to redact URIs
	// for the credential to stay secret.
	dialCredentialHeader = "Authorization"
	dialCredentialScheme = "Bearer "
)

// acpCallTimeout bounds non-prompt ACP calls (hello, initialize,
// session/new, session/load, handshake) so a stalled shim cannot hold the
// bridge for the full run budget (W10). A variable so tests can shorten it
// deterministically; production keeps the documented bound.
var acpCallTimeout = 30 * time.Second

// Transport-level sentinels (W7): classification uses errors.Is on these
// rather than substring matching, so transient transport failures map to
// the retryable runtime_offline class and identity mismatches stay
// protocol-class failures. The concrete error (net.OpError, websocket
// CloseError, io.EOF) is wrapped alongside so debugging keeps the detail.
var (
	// errTransportClosed wraps a failure of the underlying socket: dial
	// errors, read/write errors, or abrupt closes. Retryable.
	errTransportClosed = errors.New("substratebridge: actor websocket transport failed")
	// errIdentityMismatch is a protocol violation: the shim acknowledged a
	// run identity other than the one the bridge sent. Not retryable.
	errIdentityMismatch = errors.New("substratebridge: actor handshake identity mismatch")
	// errFrameTooLarge is a protocol violation: the shim sent a message
	// over the bridge's read limit (W4). Not retryable.
	errFrameTooLarge = errors.New("substratebridge: actor sent a frame over the read limit")
	// errProtocolMismatch is a protocol violation: the shim's ACP protocol
	// version is missing or incompatible with the bridge's (W4).
	errProtocolMismatch = errors.New("substratebridge: actor ACP protocol version mismatch")

	// errDialCredentialMissing is a bridge-internal invariant failure: no
	// dial may start without the revision-scoped dial credential (S1).
	// Classified as config_invalid — a retry would burn the run budget on
	// a permanently miswired dial.
	errDialCredentialMissing = errors.New("substratebridge: dial credential is not provisioned for the actor revision")
)

// HandshakePayload is the per-run context carriage: everything the
// shim must mount into the run before the agent boots — run identity,
// per-run env (including the daemon's auth token), checkout spec, skills
// manifest, remote-MCP config — plus the composed prompt delivered after
// session setup.
//
// Secret material (MULTICA_TOKEN and other mat_ tokens) lives here, never
// in a template revision (doc.go).
type HandshakePayload struct {
	// RunIdentity identifies the Multica run: task, issue and attempt.
	TaskID       string `json:"task_id"`
	IssueID      string `json:"issue_id"`
	IssueKey     string `json:"issue_key,omitempty"`
	WorkspaceID  string `json:"workspace_id"`
	Attempt      int32  `json:"attempt"`
	PriorSession string `json:"prior_session,omitempty"`

	// RunEnv is the per-run environment the daemon would inject locally,
	// including MULTICA_TOKEN. The shim injects these into the agent
	// process. Keys are validated by the bridge (no MULTICA_* overrides of
	// template env — the handshake cannot mutate template env; conflicts
	// are dropped with a warning on the shim side, which has the template
	// values it must not shadow).
	RunEnv map[string]string `json:"run_env,omitempty"`

	// CheckoutSpec is the per-run checkout: repo URL + ref per repository.
	// Wire key `checkout` (W8: aligned with contract.md §2; the earlier
	// `checkout_spec` tag never matched the documented contract).
	CheckoutSpec []RepoCheckout `json:"checkout,omitempty"`

	// SkillsManifest describes the skill files the shim must materialize
	// into the workdir (idempotent on resume): name → file contents or
	// fetch URLs. The daemon already resolved skill bundles; M2 carries
	// the manifest.
	SkillsManifest []SkillManifestEntry `json:"skills_manifest,omitempty"`

	// AgentsManifest is the AGENTS.md content for the workspace.
	AgentsManifest string `json:"agents_manifest,omitempty"`

	// RemoteMCPConfig is the run's remote MCP connections, as resolved by
	// the daemon at claim time. Wire key `remote_mcp` (W8).
	RemoteMCPConfig json.RawMessage `json:"remote_mcp,omitempty"`

	// CustomArgs are the agent's fixed CLI arguments (W2: per-run
	// carriage, never a template field). Validated by validateCustomArgs
	// before dialing; the shim applies them to the agent process launch.
	CustomArgs []string `json:"custom_args,omitempty"`

	// Config is the resolved stable agent configuration, exactly the JSON
	// the revision was compiled from (MULTICA_AGENT_CONFIG_JSON). It lets
	// the shim verify (and re-derive) the config it runs with (W8:
	// contract.md §2 documents a `config` field; v1 code never sent one).
	Config json.RawMessage `json:"config,omitempty"`

	// Deadline is the run's wall-clock budget (RFC3339), the daemon-side
	// task deadline mirrored for the shim's watchdog.
	Deadline string `json:"deadline,omitempty"`
}

// RepoCheckout is one repository checkout instruction.
type RepoCheckout struct {
	URL string `json:"url"`
	Ref string `json:"ref,omitempty"`
}

// SkillManifestEntry is one skill to materialize.
type SkillManifestEntry struct {
	Name    string `json:"name"`
	Content string `json:"content,omitempty"`
	URL     string `json:"url,omitempty"`
}

// sessionUpdateHandler receives normalized ACP updates from the shim.
type sessionUpdateHandler func(updateType string, payload json.RawMessage)

// WSOpts configures one session.
type WSOpts struct {
	// URL is the dial URL (bridge config template with {actor} resolved).
	URL string
	// ActorName is echoed in the handshake for the shim to verify.
	ActorName string
	// Handshake carries the per-run items (contract.md §2).
	Handshake *HandshakePayload
	// DialCredential is the revision-scoped dial credential provisioned
	// out-of-band in the template env (MULTICA_ACP_DIAL_CRED) and minted
	// once per compiled template revision (contract.md §1, S1). It rides
	// the upgrade request Authorization header; an empty credential fails
	// closed before the dial.
	DialCredential string
	// OnUpdate receives each normalized ACP update.
	OnUpdate sessionUpdateHandler
	// OnClosed, when set, fires with the close cause after the socket
	// ends.
	OnClosed func(err error)
}

// acpSession is one live ACP session over WS.
type acpSession struct {
	conn   *websocket.Conn
	write  sync.Mutex
	nextID atomic.Int64
	opts   WSOpts

	pending   map[int64]chan rpcResult
	pendingMu sync.Mutex
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

type rpcResult struct {
	data json.RawMessage
	err  error
}

// dial opens the WebSocket, authenticates the shim with the hello
// challenge (W3) and performs the transport handshake (multica/handshake).
// It returns once the shim has acknowledged the run identity — before any
// ACP traffic.
func dialWS(ctx context.Context, opts WSOpts) (*acpSession, error) {
	// S1 (contract.md §1): the dial credential is provisioned out-of-band
	// in the template env (MULTICA_ACP_DIAL_CRED), minted once per compiled
	// template revision by the bridge and read back from the stored
	// revision on reuse. It travels in the upgrade request Authorization
	// header — never in a URL or query string — and the shim proves
	// possession of it via the multica/hello MAC before any per-run secret
	// goes on the wire.
	credential := opts.DialCredential
	if credential == "" {
		return nil, fmt.Errorf("substratebridge: dial actor ws: %w", errDialCredentialMissing)
	}
	nonce := make([]byte, challengeNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("substratebridge: hello nonce: %w", err)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	conn, _, err := dialer.DialContext(ctx, opts.URL, http.Header{
		dialCredentialHeader: {dialCredentialScheme + credential},
	})
	if err != nil {
		return nil, fmt.Errorf("substratebridge: dial actor ws: %w: %w", errTransportClosed, err)
	}
	s := &acpSession{
		conn: conn,
		opts: opts,
		done: make(chan struct{}),
	}
	s.pending = map[int64]chan rpcResult{}
	// W4: bound every inbound message before the read loop starts, so an
	// oversized frame cannot buffer unboundedly (gorilla defaults to no
	// limit) — and so the handshake itself is covered.
	conn.SetReadLimit(maxFrameBytes)
	go s.readLoop()

	// B1: every control call is bounded by acpCallTimeout — a shim that
	// accepts the upgrade but never answers cannot hold the run slot for
	// the full run budget.
	hctx, cancelHandshake := context.WithTimeout(ctx, acpCallTimeout)
	defer cancelHandshake()
	mac, err := helloChallenge(hctx, s, opts.ActorName, opts.Handshake.TaskID, nonce)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("substratebridge: hello: %w", err)
	}
	if mac != dialMAC(credential, nonce) {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: hello MAC mismatch", errIdentityMismatch)
	}

	var ack struct {
		Actor   string `json:"actor"`
		TaskID  string `json:"task_id"`
		Attempt int32  `json:"attempt"`
	}
	if err := s.call(hctx, acpHandshakeMethod, s.opts.Handshake, &ack); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("substratebridge: handshake: %w", err)
	}
	if ack.TaskID != opts.Handshake.TaskID || ack.Actor != opts.ActorName {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: got actor=%q task=%q want actor=%q task=%q",
			errIdentityMismatch, ack.Actor, ack.TaskID, opts.ActorName, opts.Handshake.TaskID)
	}
	return s, nil
}

// dialMAC is the hello-challenge MAC: hex(HMAC-SHA256(credential, nonce)).
// testhelpers_test.go's testDialMAC must stay in sync (the golden test
// pins the wire format).
func dialMAC(credential string, nonce []byte) string {
	mac := hmac.New(sha256.New, []byte(credential))
	mac.Write(nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

// helloChallenge sends multica/hello and waits for the shim's MAC reply.
// The MAC derivation is carrier-independent (key = credential string
// bytes, message = raw nonce bytes, both sides) — S1 only changed where
// the credential is carried on the upgrade request, not how the MAC is
// derived or checked.
func helloChallenge(ctx context.Context, s *acpSession, actor, taskID string, nonce []byte) (string, error) {
	var reply struct {
		Actor  string `json:"actor"`
		TaskID string `json:"task_id"`
		MAC    string `json:"mac"`
	}
	params := map[string]any{
		"actor":   actor,
		"task_id": taskID,
		"nonce":   hex.EncodeToString(nonce),
	}
	if err := s.call(ctx, acpHelloMethod, params, &reply); err != nil {
		return "", fmt.Errorf("challenge: %w", err)
	}
	if reply.TaskID != taskID || reply.Actor != actor {
		return "", fmt.Errorf("%w: got actor=%q task=%q want actor=%q task=%q",
			errIdentityMismatch, reply.Actor, reply.TaskID, actor, taskID)
	}
	return reply.MAC, nil
}

// call sends a JSON-RPC request and waits for its response.
func (s *acpSession) call(ctx context.Context, method string, params, out any) error {
	id := s.nextID.Add(1)
	paramsBytes, err := json.Marshal(params)
	if err != nil {
		return err
	}
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  json.RawMessage(paramsBytes),
	})
	if err != nil {
		return err
	}

	ch := make(chan rpcResult, 1)
	s.pendingMu.Lock()
	s.pending[id] = ch
	s.pendingMu.Unlock()
	defer func() {
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
	}()

	s.write.Lock()
	s.conn.SetWriteDeadline(time.Now().Add(acpWriteTimeout))
	writeErr := s.conn.WriteMessage(websocket.TextMessage, frame)
	s.write.Unlock()
	if writeErr != nil {
		// If the session already recorded a terminal error (e.g. the read
		// loop hit the frame limit), that root cause must win over the
		// transport consequence of the closing socket (W4).
		select {
		case <-s.done:
			return s.closeErr
		default:
		}
		return fmt.Errorf("write %s: %w: %w", method, errTransportClosed, writeErr)
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return res.err
		}
		if out != nil && res.data != nil {
			return json.Unmarshal(res.data, out)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return s.closeErr
	}
}

// notify sends a JSON-RPC notification (no response expected).
func (s *acpSession) notify(method string, params any) error {
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return err
	}
	s.write.Lock()
	defer s.write.Unlock()
	s.conn.SetWriteDeadline(time.Now().Add(acpWriteTimeout))
	if err := s.conn.WriteMessage(websocket.TextMessage, frame); err != nil {
		return fmt.Errorf("write %s: %w: %w", method, errTransportClosed, err)
	}
	return nil
}

// readLoop dispatches incoming frames: responses to pending calls and
// session/update notifications.
func (s *acpSession) readLoop() {
	for {
		_, data, err := s.conn.ReadMessage()
		if err != nil {
			if errors.Is(err, websocket.ErrReadLimit) {
				// W4: the shim sent a message over maxFrameBytes. This is a
				// protocol violation, not an availability problem: the run
				// must not retry the same oversized payload.
				s.finish(fmt.Errorf("%w (over %d bytes): %w", errFrameTooLarge, maxFrameBytes, err))
				return
			}
			// Transport death (close frame, timeout, EOF): typed for
			// retry classification, wrapped for detail.
			s.finish(fmt.Errorf("%w: %w", errTransportClosed, err))
			return
		}
		var frame struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *rpcErrorFrame  `json:"error"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			// Not JSON-RPC: close the session; the run fails.
			s.finish(fmt.Errorf("malformed frame: %w", err))
			return
		}
		switch {
		case frame.ID != nil:
			s.pendingMu.Lock()
			ch := s.pending[*frame.ID]
			delete(s.pending, *frame.ID)
			s.pendingMu.Unlock()
			if ch == nil {
				continue
			}
			if frame.Error != nil {
				ch <- rpcResult{err: &acpRPCError{Code: frame.Error.Code, Message: frame.Error.Message}}
			} else {
				ch <- rpcResult{data: frame.Result}
			}
		case frame.Method != "":
			s.opts.OnUpdate(frame.Method, frame.Params)
		}
	}
}

type rpcErrorFrame struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// acpRPCError mirrors pkg/agent's ACP error handling: a JSON-RPC error
// object on a response.
type acpRPCError struct {
	Code    int
	Message string
}

func (e *acpRPCError) Error() string {
	return fmt.Sprintf("acp error %d: %s", e.Code, e.Message)
}

// isResumeRejected mirrors isACPResumeRejected semantics: session/load
// fails on an expired or unknown session id (the shim keeps sessions for
// the actor's lifetime; a rebuilt actor starts a fresh session).
func isResumeRejected(err error) bool {
	var rpcErr *acpRPCError
	if errors.As(err, &rpcErr) {
		msg := strings.ToLower(rpcErr.Message)
		return strings.Contains(msg, "session") && (strings.Contains(msg, "not found") || strings.Contains(msg, "unknown") || strings.Contains(msg, "expired"))
	}
	return false
}

// transportRetryable reports whether an error is a transport-level net
// failure (dial, refused, timeout, socket death) regardless of its string.
// Used by classifyRunFailure and daemonRetryable (W7).
func transportRetryable(err error) bool {
	if err == nil {
		return false
	}
	var opErr *net.OpError
	var netErr net.Error
	return errors.As(err, &opErr) || errors.As(err, &netErr)
}

// finish marks the session closed once.
func (s *acpSession) finish(err error) {
	s.closeOnce.Do(func() {
		s.closeErr = err
		close(s.done)
		if s.opts.OnClosed != nil {
			s.opts.OnClosed(err)
		}
	})
}

// Close terminates the socket. A cancel propagates as a session/cancel
// notification followed by a close — within the 5s budget measured by
// cancel_test.go.
func (s *acpSession) Close() error {
	s.finish(nil)
	_ = s.conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(acpWriteTimeout))
	return s.conn.Close()
}

// PromptRequest is one prompt turn.
type PromptRequest struct {
	SessionID string
	Prompt    []PromptContent
}

// PromptContent is one ACP content block (subset the bridge composes).
type PromptContent struct {
	Type string `json:"type"` // "text" or "resource_link"
	Text string `json:"text,omitempty"`
	URI  string `json:"uri,omitempty"`
}

// PromptResult is the final response of a prompt turn.
type PromptResult struct {
	SessionID  string `json:"sessionId"`
	StopReason string `json:"stopReason"`
}

// sessionUpdateType mirrors normalizeACPUpdate's type names so bridge and
// server agree on the update vocabulary.
func normalizeWSUpdateType(method string, payload json.RawMessage) (string, json.RawMessage) {
	var updateType struct {
		SessionUpdate string `json:"sessionUpdate"`
		Type          string `json:"type"`
	}
	_ = json.Unmarshal(payload, &updateType)
	if updateType.SessionUpdate != "" {
		return canonicalUpdateType(updateType.SessionUpdate), payload
	}
	if updateType.Type != "" {
		return canonicalUpdateType(updateType.Type), payload
	}
	// Externally tagged: {"agentMessageChunk": {...}}.
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(payload, &wrapper); err == nil && len(wrapper) == 1 {
		for k, v := range wrapper {
			return canonicalUpdateType(k), v
		}
	}
	return "", payload
}

func canonicalUpdateType(t string) string {
	key := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(t), "_", ""), "-", ""))
	switch key {
	case "agentmessagechunk":
		return "agent_message_chunk"
	case "agentthoughtchunk":
		return "agent_thought_chunk"
	case "toolcall":
		return "tool_call"
	case "toolcallupdate":
		return "tool_call_update"
	case "usageupdate":
		return "usage_update"
	case "turnend", "endturn":
		return "turn_end"
	default:
		return ""
	}
}
