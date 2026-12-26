package substratebridge

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeShim is a minimal in-test implementation of the shim side of the M3
// WS contract: it accepts one bridge connection per run, replies to
// multica/handshake, initialize, session/new and session/load, streams a
// scripted sequence of session/update notifications, and answers
// session/prompt with a stop reason. Calls are recorded for assertions.
type fakeShim struct {
	t *testing.T
	s *httptest.Server

	mu          sync.Mutex
	conns       []*testShimConn
	failLoad    bool // session/load → "session not found" error
	failPrompt  bool // session/prompt → error reply
	slowPrompt  time.Duration
	resumeDelay time.Duration
	// closeAfterHandshake closes the socket right after the handshake
	// ack, simulating transport death mid-setup (W7 test support).
	closeAfterHandshake bool
	// floodAfterHandshake writes one oversized frame right after the
	// handshake ack, then stops reading: exercises the bridge read limit
	// (W4).
	floodAfterHandshake bool
	// stallHandshake accepts the connection but never replies to the hello
	// or handshake frames, simulating a wedged shim: the bridge must fail
	// the setup within acpCallTimeout instead of holding a claim slot
	// until the run budget expires (B1).
	stallHandshake bool
	// badHelloMAC makes the hello reply carry a wrong MAC: the bridge must
	// reject the session as an identity/protocol failure before any
	// per-run payload (including MULTICA_TOKEN) is sent (W3).
	badHelloMAC bool
	// initProtocolVersion is what the initialize reply reports (W4):
	// acpProtocolVersion = compliant; anything else = mismatch.
	initProtocolVersion int
	// omitInitVersion drops protocolVersion from the initialize reply
	// entirely (W4).
	omitInitVersion bool
	// bigChunks makes the streamed updates oversized so the W7/W8 caps
	// (streamed text, per-message payloads) can be pinned end to end.
	bigChunks bool
	// streamCount replaces the scripted update sequence with many small
	// streamed updates, for the W2 terminal-backlog test: everything is
	// queued before the prompt reply is written.
	streamCount int
	// promptDoneAt is stamped just before the prompt reply is written; the
	// B1 flush test compares daemon POST times against it.
	promptDoneAt time.Time
}

type testShimConn struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
	actor   string
	// recorded inbound requests: method → params (in arrival order)
	mu               sync.Mutex
	methods          []string
	params           []json.RawMessage
	lastPromptParams json.RawMessage
	// wire log in arrival order — the W3 golden test asserts MULTICA_TOKEN
	// never reaches the wire before the hello ack. Lines prefixed "> " are
	// bridge→shim frames; "< " are shim→bridge frames.
	frames []string

	// record appends one wire-log entry.
	record func(string)

	// dial credential carried on the upgrade request's Authorization
	// header (S1: the shim proves possession of it via the hello MAC
	// before the bridge sends any secret).
	cred string
	// upgrade request audit (S1): the request URI and Authorization header
	// exactly as received, so tests can pin the header carrier and the
	// credential never appearing in the URL.
	upgradeURL string
	authHeader string
	// prompt block behavior
	blocked chan struct{}

	// notifyAt records the first arrival instant of each bridge→shim
	// method on this connection, so cancel-propagation budget tests can
	// measure the wall time from the cancelled status flip to the shim
	// observing session/cancel. Keyed by method; first
	// arrivals are kept so a repeated method cannot move the timestamp.
	notifyAt map[string]time.Time
}

func newFakeShim(t *testing.T) *fakeShim {
	t.Helper()
	fs := &fakeShim{t: t, initProtocolVersion: acpProtocolVersion}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/", fs.handleWS)
	fs.s = httptest.NewServer(mux)
	t.Cleanup(fs.s.Close)
	return fs
}

// urlFor returns the dial URL for an actor name, matching the bridge's
// WSURLTemplate shape.
func (fs *fakeShim) urlFor(actor string) string {
	return fs.s.URL + "/ws/" + actor
}

func (fs *fakeShim) handleWS(w http.ResponseWriter, r *http.Request) {
	// S1: the dial credential rides the upgrade request Authorization
	// header (Bearer-prefixed), never the query string. A legacy
	// `?cred=`-style dial fails closed with 401 — the fake mirrors the
	// real shim's pre-upgrade rejection and doubles as the bridge-side
	// regression pin that the query carrier cannot come back silently.
	if got := r.URL.Query().Get("cred"); got != "" {
		http.Error(w, "dial credential must not travel in the query string", http.StatusUnauthorized)
		return
	}
	cred, err := bearerCredential(r)
	if err != nil {
		http.Error(w, "missing or invalid dial credential", http.StatusUnauthorized)
		return
	}
	conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	sc := &testShimConn{
		conn:    conn,
		blocked: make(chan struct{}),
		actor:   strings.TrimPrefix(r.URL.Path, "/ws/"),
		notifyAt: make(map[string]time.Time),
		// S1: the provisioned dial credential from the upgrade request's
		// Authorization header; the shim proves possession of it via the
		// hello MAC before the bridge sends any secret.
		cred: cred,
		// S1 audit: record the request URI and Authorization header as
		// received, before any extraction, for carrier assertions.
		upgradeURL: r.URL.String(),
		authHeader: r.Header.Get("Authorization"),
	}
	var wireMu sync.Mutex
	sc.record = func(line string) {
		wireMu.Lock()
		defer wireMu.Unlock()
		sc.mu.Lock()
		sc.frames = append(sc.frames, line)
		sc.mu.Unlock()
	}
	fs.mu.Lock()
	fs.conns = append(fs.conns, sc)
	fs.mu.Unlock()
	go fs.serveConn(sc)
}

// bearerCredential extracts the dial credential from the upgrade request's
// Authorization header (S1): `Bearer <64 hex chars>`. Anything else fails
// closed. The fake mirrors the real shim's pre-upgrade check
// (shim/internal/shim/server.go).
func bearerCredential(r *http.Request) (string, error) {
	const scheme = "Bearer "
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, scheme) {
		return "", fmt.Errorf("missing bearer credential")
	}
	cred := strings.TrimPrefix(auth, scheme)
	if len(cred) != dialCredentialBytes*2 {
		return "", fmt.Errorf("credential must be %d hex chars", dialCredentialBytes*2)
	}
	if _, err := hex.DecodeString(cred); err != nil {
		return "", fmt.Errorf("credential is not hex: %w", err)
	}
	return cred, nil
}

func (fs *fakeShim) serveConn(sc *testShimConn) {
	defer func() { _ = sc.conn.Close() }()
	for {
		_, data, err := sc.conn.ReadMessage()
		if err != nil {
			return
		}
		var frame struct {
			ID     *int64          `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			return
		}
		sc.mu.Lock()
		sc.methods = append(sc.methods, frame.Method)
		sc.params = append(sc.params, frame.Params)
		if _, seen := sc.notifyAt[frame.Method]; !seen {
			sc.notifyAt[frame.Method] = time.Now()
		}
		if frame.Method == "session/prompt" {
			sc.lastPromptParams = frame.Params
		}
		sc.mu.Unlock()
		sc.record("> " + string(data))

		if frame.Method == acpHelloMethod {
			// The shim proves possession of the dial credential by MACing
			// the bridge's nonce with it. The credential itself never
			// crosses an ACP frame (W3).
			if fs.stallHandshake {
				continue
			}
			var hello struct {
				Actor  string `json:"actor"`
				TaskID string `json:"task_id"`
				Nonce  string `json:"nonce"`
			}
			if err := json.Unmarshal(frame.Params, &hello); err != nil {
				fs.reply(sc, frame.ID, nil, &rpcErrorFrame{Code: -32600, Message: "bad hello"})
				continue
			}
			nonce, err := hex.DecodeString(hello.Nonce)
			if err != nil {
				fs.reply(sc, frame.ID, nil, &rpcErrorFrame{Code: -32600, Message: "bad hello nonce"})
				continue
			}
			mac := testDialMAC(sc.cred, nonce)
			if fs.badHelloMAC {
				mac = "0000000000000000000000000000000000000000000000000000000000000000"
			}
			fs.reply(sc, frame.ID, map[string]any{
				"actor":   sc.actor,
				"task_id": hello.TaskID,
				"mac":     mac,
			}, nil)
			continue
		}
		if frame.Method == acpHandshakeMethod {
			var hs HandshakePayload
			if err := json.Unmarshal(frame.Params, &hs); err != nil {
				fs.reply(sc, frame.ID, nil, &rpcErrorFrame{Code: -32600, Message: "bad handshake"})
				continue
			}
			// The shim records the per-run payload for assertions and
			// echoes the identity back.
			if fs.floodAfterHandshake {
				// Flood BEFORE the ack: the bridge read loop hits the read
				// limit while still waiting for the handshake reply, so the
				// recorded cause is the protocol failure, not the transport
				// consequence of the closing socket (W4).
				_ = sc.conn.WriteMessage(websocket.TextMessage, make([]byte, maxFrameBytes+1))
			}
			fs.reply(sc, frame.ID, map[string]any{
				"actor":   sc.actor,
				"task_id": hs.TaskID,
			}, nil)
			if fs.closeAfterHandshake {
				_ = sc.conn.Close()
				return
			}
			continue
		}
		switch frame.Method {
		case "initialize":
			initReply := map[string]any{
				"agentInfo": map[string]any{"name": "fake-shim"},
			}
			if !fs.omitInitVersion {
				initReply["protocolVersion"] = fs.initProtocolVersion
			}
			fs.reply(sc, frame.ID, initReply, nil)
		case "session/new":
			fs.reply(sc, frame.ID, map[string]any{"sessionId": "sess-new-1"}, nil)
		case "session/load":
			if fs.failLoad {
				fs.reply(sc, frame.ID, nil, &rpcErrorFrame{Code: -32000, Message: "session not found"})
			} else {
				fs.reply(sc, frame.ID, map[string]any{"sessionId": "sess-prior-1"}, nil)
			}
		case "session/prompt":
			// Stream a scripted update sequence, then respond.
			go fs.streamUpdates(sc, frame.ID)
			if fs.failPrompt {
				fs.reply(sc, frame.ID, nil, &rpcErrorFrame{Code: -32001, Message: "model rate limit exceeded"})
			}
		default:
			fs.reply(sc, frame.ID, nil, &rpcErrorFrame{Code: -32601, Message: "method not found"})
		}
	}
}

// streamUpdates writes a scripted agent_message_chunk → tool_call →
// tool_call_update → agent_message_chunk sequence, then answers the
// pending session/prompt with stopReason end_turn. Updates are sent
// before the optional slow-prompt delay so a watcher flush (W2) can
// observe pending messages mid-run.
func (fs *fakeShim) streamUpdates(sc *testShimConn, promptID *int64) {
	if fs.streamCount > 0 {
		for i := 0; i < fs.streamCount; i++ {
			fs.notify(sc, "session/update", map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": fmt.Sprintf("update %d", i)},
			})
		}
	} else {
		chunk1, toolOutput, chunk2 := "working on it", "file.txt", "done"
		if fs.bigChunks {
			// Two big text chunks (their sum exceeds the output cap) and one
			// big tool result, for the W7/W8 caps.
			chunk1 = strings.Repeat("x", maxOutputBytes/2)
			toolOutput = strings.Repeat("y", maxOutputBytes)
			chunk2 = strings.Repeat("z", maxOutputBytes/2)
		}
		fs.notify(sc, "session/update", map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": chunk1},
		})
		fs.notify(sc, "session/update", map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "call-1",
			"name":          "shell",
			"rawInput":      map[string]any{"cmd": "ls"},
		})
		if fs.slowPrompt > 0 {
			time.Sleep(fs.slowPrompt)
		}
		fs.notify(sc, "session/update", map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "call-1",
			"output":        toolOutput,
		})
		fs.notify(sc, "session/update", map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": chunk2},
		})
	}
	// Stamp the prompt-completion instant BEFORE the reply is written: the
	// bridge's B1 assertions compare message-POST times against it.
	fs.mu.Lock()
	fs.promptDoneAt = time.Now()
	fs.mu.Unlock()
	// Answer the prompt.
	fs.reply(sc, promptID, map[string]any{
		"sessionId":  "sess-new-1",
		"stopReason": "end_turn",
	}, nil)
}

func (fs *fakeShim) notify(sc *testShimConn, method string, params any) {
	sc.writeMu.Lock()
	defer sc.writeMu.Unlock()
	frame, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
	sc.record("< " + string(frame))
	_ = sc.conn.WriteMessage(websocket.TextMessage, frame)
}

func (fs *fakeShim) reply(sc *testShimConn, id *int64, result any, rpcErr *rpcErrorFrame) {
	sc.writeMu.Lock()
	defer sc.writeMu.Unlock()
	frame := map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
	if rpcErr != nil {
		frame["error"] = rpcErr
		delete(frame, "result")
	}
	data, _ := json.Marshal(frame)
	sc.record("< " + string(data))
	_ = sc.conn.WriteMessage(websocket.TextMessage, data)
}

func (fs *fakeShim) connCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return len(fs.conns)
}

func (fs *fakeShim) methodsOf(i int) []string {
	fs.mu.Lock()
	sc := fs.conns[i]
	fs.mu.Unlock()
	sc.mu.Lock()
	defer sc.mu.Unlock()
	// Return a snapshot, not the live backing array: serveConn appends to
	// sc.methods under sc.mu, so an unsynchronized (fs.mu-only) live slice
	// races with the read goroutine and can be resliced mid-iteration
	// (CI race, TestCancelNotifiesSessionBeforeClose poller). Same
	// snapshot guarantee as framesOf.
	return append([]string(nil), sc.methods...)
}

func (fs *fakeShim) handshakeOf(i int) *HandshakePayload {
	handshake, err := fs.rawHandshakeOf(i)
	if err != nil {
		return nil
	}
	var hs HandshakePayload
	_ = json.Unmarshal(handshake.params, &hs)
	return &hs
}

// rawFrame is one recorded inbound frame with its method and params.
type rawFrame struct {
	method string
	raw    string
	params json.RawMessage
}

// rawHandshakeOf returns the handshake frame of connection i (skipping the
// hello challenge frames that precede it), or an error when the shim never
// received one — which is exactly the assertion W3's tests make.
func (fs *fakeShim) rawHandshakeOf(i int) (rawFrame, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	sc := fs.conns[i]
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for j := range sc.methods {
		if sc.methods[j] == acpHandshakeMethod {
			// Copy the params so the returned frame stays valid after the
			// lock is released: callers unmarshal it outside the critical
			// section (handshakeOf), and a snapshot cannot alias the buffer
			// the shim's read goroutine keeps appending to.
			return rawFrame{
				method: sc.methods[j],
				raw:    sc.frames[j],
				params: append(json.RawMessage(nil), sc.params[j]...),
			}, nil
		}
	}
	return rawFrame{}, fmt.Errorf("no handshake frame recorded on connection %d", i)
}

// framesOf returns the raw inbound frames of connection i.
func (fs *fakeShim) framesOf(i int) []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	sc := fs.conns[i]
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return append([]string(nil), sc.frames...)
}

// upgradeAudit returns the recorded upgrade request URI and Authorization
// header of connection i (S1 carrier assertions).
func (fs *fakeShim) upgradeAudit(i int) (upgradeURL, auth string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	sc := fs.conns[i]
	return sc.upgradeURL, sc.authHeader
}

// notifyAtOf returns the arrival instant of the first bridge→shim frame
// for method on connection i, and whether it has been observed. Same
// two-lock pattern as methodsOf: fs.mu selects the connection and sc.mu
// guards its per-connection state, never held at the same time.
func (fs *fakeShim) notifyAtOf(i int, method string) (time.Time, bool) {
	fs.mu.Lock()
	if i < 0 || i >= len(fs.conns) {
		fs.mu.Unlock()
		return time.Time{}, false
	}
	sc := fs.conns[i]
	fs.mu.Unlock()
	sc.mu.Lock()
	defer sc.mu.Unlock()
	t, ok := sc.notifyAt[method]
	return t, ok
}

// TestMethodsOfSnapshotUnderConcurrentAppend pins the M2 follow-up CI
// race (run 44634690800, TestCancelNotifiesSessionBeforeClose):
// methodsOf used to return the live backing array of sc.methods — read
// under fs.mu — while the shim's per-connection read goroutine appended
// to the same slice under sc.mu, so the waitFor poller could iterate a
// slice that was being appended to or resliced concurrently. The
// accessor now returns a copy under both locks; this test keeps frames
// arriving while it hammers the accessor, so a regression to the
// live-slice return is surfaced by the race detector (the authoritative
// assertion for the unsynchronized access itself) and every observed
// snapshot must hold only well-formed recorded methods.
func TestMethodsOfSnapshotUnderConcurrentAppend(t *testing.T) {
	fs := newFakeShim(t)

	dialURL := "ws" + strings.TrimPrefix(fs.s.URL, "http") + "/ws/stress"
	conn, _, err := (&websocket.Dialer{}).Dial(dialURL, http.Header{
		"Authorization": {"Bearer " + testCredHex},
	})
	if err != nil {
		t.Fatalf("dial shim: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// handleWS registers the connection before its read goroutine starts
	// appending recorded frames.
	waitFor(t, "the shim to register the connection", time.Second, func() bool {
		return fs.connCount() == 1
	})

	// One inbound method type keeps every snapshot homogeneous: any torn
	// or aliased snapshot is immediately visible.
	const total = 128
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < total; i++ {
			frame, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      i,
				"method":  "session/prompt",
				"params":  map[string]any{"n": i},
			})
			if err := conn.WriteMessage(websocket.TextMessage, frame); err != nil {
				return
			}
		}
	}()

	// Hammer the accessor between polls, overlapping with the appends.
	waitFor(t, "every frame to be recorded", 5*time.Second, func() bool {
		for i := 0; i < 64; i++ {
			for _, m := range fs.methodsOf(0) {
				if m != "session/prompt" {
					t.Fatalf("methodsOf returned a torn entry: %q", m)
				}
			}
		}
		return len(fs.methodsOf(0)) >= total
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the writer goroutine did not finish")
	}
}

// fakeDaemon is an in-test Multica daemon API: it records every call and
// scripts the claim/status/complete/fail flow the bridge exercises.
type fakeDaemon struct {
	t *testing.T
	s *httptest.Server

	mu          sync.Mutex
	register    []map[string]any
	heartbeats  int
	claims      []string // runtime IDs claimed
	starts      []string
	messages    map[string][]map[string]any
	messagePOST []int             // per-POST batch sizes (W2)
	postBytes   []int             // per-POST body sizes (W8 byte-split test)
	postAt      []time.Time       // per-POST timestamps (B1)
	completes   map[string]string // task → output
	fails       map[string]classifiedFailure
	statuses    map[string]string // scripted status per task
	cancelAcked map[string]bool
	nextTask    string               // next task to hand out ("" = nothing)
	envOverride map[string]any       // scripted custom_env for the handed-out task (W1 test)
	completeAt  map[string]time.Time // when the first complete POST landed (W9 test)

	// messageGate, when non-nil, holds every /messages POST after it is
	// recorded until the channel is closed: a test can then drive
	// concurrent queue activity while a flush POST is in flight (W1
	// flush-race regression test).
	messageGate chan struct{}
}

func newFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	fd := &fakeDaemon{
		t:           t,
		messages:    map[string][]map[string]any{},
		completes:   map[string]string{},
		fails:       map[string]classifiedFailure{},
		statuses:    map[string]string{},
		cancelAcked: map[string]bool{},
		completeAt:  map[string]time.Time{},
	}
	mux := http.NewServeMux()
	fd.s = httptest.NewServer(mux)
	t.Cleanup(fd.s.Close)

	mux.HandleFunc("/api/daemon/register", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		fd.mu.Lock()
		fd.register = append(fd.register, body)
		fd.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"runtimes": []map[string]any{{"id": "runtime-1"}}})
	})
	mux.HandleFunc("/api/daemon/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		fd.mu.Lock()
		fd.heartbeats++
		fd.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{})
	})
	mux.HandleFunc("/api/daemon/runtimes/", func(w http.ResponseWriter, r *http.Request) {
		// claim: /api/daemon/runtimes/{id}/tasks/claim
		if !strings.HasSuffix(r.URL.Path, "/tasks/claim") {
			http.NotFound(w, r)
			return
		}
		fd.mu.Lock()
		fd.claims = append(fd.claims, "")
		taskID := fd.nextTask
		fd.nextTask = ""
		fd.mu.Unlock()
		if taskID == "" {
			writeJSON(w, http.StatusOK, map[string]any{"tasks": []any{}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tasks": []map[string]any{fd.taskPayload(taskID)}})
	})
	mux.HandleFunc("/api/daemon/tasks/", func(w http.ResponseWriter, r *http.Request) {
		// path: /api/daemon/tasks/{id}/{action}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/daemon/tasks/"), "/")
		if len(parts) != 2 {
			http.NotFound(w, r)
			return
		}
		taskID, action := parts[0], parts[1]
		fd.mu.Lock()
		switch action {
		case "start":
			fd.starts = append(fd.starts, taskID)
			writeJSON(w, http.StatusOK, map[string]any{})
		case "messages":
			var body struct {
				Messages []map[string]any `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			fd.messages[taskID] = append(fd.messages[taskID], body.Messages...)
			fd.messagePOST = append(fd.messagePOST, len(body.Messages))
			fd.postBytes = append(fd.postBytes, int(r.ContentLength))
			fd.postAt = append(fd.postAt, time.Now())
			gate := fd.messageGate
			fd.mu.Unlock()
			if gate != nil {
				// Held until the test releases the gate (W1 flush-race
				// test); the POST is already recorded, so the test can
				// observe it while the flush is in flight.
				<-gate
			}
			writeJSON(w, http.StatusOK, map[string]any{})
			return
		case "complete":
			var body struct {
				Output string `json:"output"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			fd.completes[taskID] = body.Output
			if _, seen := fd.completeAt[taskID]; !seen {
				fd.completeAt[taskID] = time.Now()
			}
			writeJSON(w, http.StatusOK, map[string]any{})
		case "fail":
			var body struct {
				FailureReason  string `json:"failure_reason"`
				FailureMessage string `json:"failure_message"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			fd.fails[taskID] = classifiedFailure{Reason: body.FailureReason, Message: body.FailureMessage}
			writeJSON(w, http.StatusOK, map[string]any{})
		case "status":
			writeJSON(w, http.StatusOK, map[string]any{"status": fd.statuses[taskID]})
		case "cancel-ack":
			fd.cancelAcked[taskID] = true
			writeJSON(w, http.StatusOK, map[string]any{})
		default:
			http.NotFound(w, r)
		}
		fd.mu.Unlock()
	})
	return fd
}

func (fd *fakeDaemon) taskPayload(taskID string) map[string]any {
	// envOverride is written by tests under fd.mu while the claim loop is
	// still claiming; snapshot it under the same lock so the handler
	// goroutine never reads the map concurrently with a delete.
	fd.mu.Lock()
	env := make(map[string]any, len(fd.envOverride))
	for k, v := range fd.envOverride {
		env[k] = v
	}
	fd.mu.Unlock()
	return map[string]any{
		"id":                      taskID,
		"issue_id":                "11111111-2222-3333-4444-555555555555",
		"issue_identifier":        "INFRA-1234",
		"issue_title":             "Do the thing",
		"workspace_id":            "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		"attempt":                 1,
		"prior_session_id":        "",
		"trigger_comment_content": "please fix it",
		"agent": map[string]any{
			"id":           "agent-1",
			"name":         "Eng Agent",
			"instructions": "Be concise.",
			"model":        "openai/gpt-5",
			"custom_env":   env,
		},
	}
}

func (fd *fakeDaemon) setStatus(taskID, status string) {
	fd.mu.Lock()
	fd.statuses[taskID] = status
	fd.mu.Unlock()
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// testDialMAC computes the hello-challenge MAC the shim side derives from
// the dial credential it saw on the upgrade request. It must stay in sync
// with the bridge's dialMAC (ws.go); the golden tests pin the wire format.
func testDialMAC(credential string, nonce []byte) string {
	mac := hmac.New(sha256.New, []byte(credential))
	mac.Write(nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

// isHexCredential reports whether s is exactly 64 hex chars (a 32-byte
// dial credential, S1).
func isHexCredential(s string) bool {
	if len(s) != dialCredentialBytes*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// tamperStoredCred rewrites the dial credential env value of the stored
// revision, leaving every other surface untouched (B1, round-3 review:
// the credential IS part of the verification comparison — a stored value
// that does not equal the bridge's derivation fails closed).
func tamperStoredCred(ate *FakeAte, atespace, name, cred string) {
	ate.mu.Lock()
	defer ate.mu.Unlock()
	stored := ate.templates[atespace+"/"+name]
	clone := *stored
	c := *stored.Containers[0]
	env := make([]*EnvVar, 0, len(c.Env))
	for _, e := range c.Env {
		if e.Name == dialCredentialEnvName {
			v := *e
			v.Value = cred
			env = append(env, &v)
			continue
		}
		env = append(env, e)
	}
	c.Env = env
	clone.Containers = []*Container{&c}
	ate.templates[atespace+"/"+name] = &clone
}

// tamperStoredTemplate rewrites the stored revision with an arbitrary
// mutation of the template, leaving the revision name untouched (round-5
// review W1/W2: structural anomalies — nil containers or env entries,
// duplicated env names — must fail closed with ErrRevisionMismatch,
// never panic).
func tamperStoredTemplate(ate *FakeAte, atespace, name string, mutate func(*ActorTemplate)) {
	ate.mu.Lock()
	defer ate.mu.Unlock()
	stored := ate.templates[atespace+"/"+name]
	clone := *stored
	if mutate != nil {
		mutate(&clone)
	}
	ate.templates[atespace+"/"+name] = &clone
}

// waitFor polls cond until it holds or the timeout lapses.
func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// newTestBridge builds a bridge wired to the fakes, ready for Run or
// direct executeRun calls.
func newTestBridge(t *testing.T, fd *fakeDaemon, ate *FakeAte, shim *fakeShim, mutate func(*Config)) *Bridge {
	t.Helper()
	// Gorilla's dialer requires a ws:// scheme; the fake shim serves it
	// over the test HTTP server.
	shimWSURL := "ws" + strings.TrimPrefix(shim.s.URL, "http")
	cfg := Config{
		Workspace:     "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		ProfileID:     "profile-1234",
		DaemonID:      "bridge-daemon-1",
		ServerURL:     fd.s.URL,
		OwnerToken:    "owner-token",
		AteURL:        "http://127.0.0.1:17000", // never dialed: FakeAte is in-memory
		AteAtespace:   "test-atespace",
		ActorImage:    "registry.example.com/multica-actor:v1",
		WSURLTemplate: shimWSURL + "/ws/{actor}",
		DialCredKey:   testCredHex,
		DialCredEpoch: 1,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	b, err := New(cfg, ate, nil)
	if err != nil {
		t.Fatalf("new bridge: %v", err)
	}
	if err := b.register(context.Background()); err != nil {
		t.Fatalf("register: %v", err)
	}
	return b
}

// directTask builds a claimedTask for direct executeRun tests.
func directTask(taskID string) *claimedTask {
	var body map[string]any
	_ = json.Unmarshal([]byte(`{
		"id": "`+taskID+`",
		"issue_id": "11111111-2222-3333-4444-555555555555",
		"issue_identifier": "INFRA-1234",
		"issue_title": "Do the thing",
		"workspace_id": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		"attempt": 1,
		"trigger_comment_content": "please fix it",
		"repos": [{"url": "https://example.com/repo.git", "ref": "main"}],
		"agent": {
			"id": "agent-1",
			"name": "Eng Agent",
			"instructions": "Be concise.",
			"model": "openai/gpt-5",
			"custom_env": {"FOO": "bar"}
		}
	}`), &body)
	data, _ := json.Marshal(body)
	var t claimedTask
	_ = json.Unmarshal(data, &t)
	return &t
}

func requireNoError(t *testing.T, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: unexpected error: %v", what, err)
	}
}

func assertEqual(t *testing.T, got, want any, what string) {
	t.Helper()
	gotStr := fmt.Sprintf("%v", got)
	wantStr := fmt.Sprintf("%v", want)
	if gotStr != wantStr {
		t.Fatalf("%s: got %v, want %v", what, gotStr, wantStr)
	}
}

var _ = context.Background

// digest50 is a fixed 50-hex-char (200-bit) digest for name golden tests
// (W5): the widened truncation DigestFor feeds into revisionName and
// actorName.
const digest50 = "abcdef1234567890abcdef1234567890abcdef1234567890ab"

// digest50Alt is a different 50-hex digest for distinctness assertions.
const digest50Alt = "1234567890abcdef1234567890abcdef1234567890abcdef12"

// testCredHex is a fixed 64-hex-char (32-byte) dial credential for compile
// and tamper fixtures (S1: the credential value itself is not part of the
// revision identity).
const testCredHex = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
