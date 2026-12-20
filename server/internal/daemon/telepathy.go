package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Telepathy: a live run messages the person it works for without ending its
// turn, and the reply comes back into the same run.
//
// The daemon offers it two ways besides the `multica telepathy` CLI every
// runtime can call:
//
//   - a local MCP server with a `telepathy_send` tool (and `telepathy_wait`)
//     for runtimes that load Multica-managed MCP servers. A call returns as
//     soon as the message is posted, so the model's next step follows the
//     tool result directly;
//   - a marker the daemon reads in the run's own streamed output: a line that
//     starts with "⟪telepathy⟫ " (or "<<telepathy>> ") outside a fenced code
//     block is sent as a Telepathy message, once.
//
// Replies reach the run through the existing additional-input (task
// supplement) path; nothing here polls.

const (
	telepathyMarker      = "⟪telepathy⟫"
	telepathyMarkerASCII = "<<telepathy>>"
	// A share (tell, don't ask) uses the same marker with ":share".
	telepathyMarkerShare      = "⟪telepathy:share⟫"
	telepathyMarkerShareASCII = "<<telepathy:share>>"

	// telepathyDaemonHold is one held wait request; it stays under the
	// control-plane client's 30s timeout.
	telepathyDaemonHold = 25 * time.Second
	// telepathyToolMaxWait bounds the MCP wait tool.
	telepathyToolMaxWait = 10 * time.Minute
	// telepathyMarkerMaxPerRun stops a runaway loop of markers.
	telepathyMarkerMaxPerRun = 20

	telepathySourceTool   = "tool"
	telepathySourceMarker = "marker"

	telepathyKindAsk   = "ask"
	telepathyKindShare = "share"
)

// TelepathySent is the server's answer to a send.
type TelepathySent struct {
	ID string `json:"id"`
}

// TelepathyReply is the server's answer to a wait.
type TelepathyReply struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Reply  *struct {
		Content    string `json:"content"`
		AuthorName string `json:"author_name"`
		Sensitive  bool   `json:"sensitive"`
		Delivery   string `json:"delivery"`
	} `json:"reply,omitempty"`
	RunLive bool `json:"run_live"`
}

// SendTelepathy posts a Telepathy message on a running task's behalf.
func (c *Client) SendTelepathy(ctx context.Context, taskID, content, kind string, sensitiveReply bool, source string) (TelepathySent, error) {
	var out TelepathySent
	err := c.postJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/telepathy", url.PathEscape(taskID)), map[string]any{
		"content": content, "kind": kind, "sensitive_reply": sensitiveReply, "source": source,
	}, &out)
	return out, err
}

// WaitTelepathy holds one wait request for a message the task sent.
func (c *Client) WaitTelepathy(ctx context.Context, taskID, telepathyID string, hold time.Duration) (TelepathyReply, error) {
	var out TelepathyReply
	err := c.getJSON(ctx, fmt.Sprintf("/api/daemon/tasks/%s/telepathy/%s/reply?wait=%d",
		url.PathEscape(taskID), url.PathEscape(telepathyID), int(hold.Round(time.Second)/time.Second)), &out)
	return out, err
}

// ---------------------------------------------------------------------------
// Marker reader
// ---------------------------------------------------------------------------

// telepathyMarkerReader finds marker lines in one run's streamed output.
// Text arrives in chunks; a line is judged once it is complete (or when the
// stream moves on to a tool call, which seals it). Each marker line fires at
// most once, and nothing inside a fenced code block fires.
type telepathyMarkerReader struct {
	mu      sync.Mutex
	partial map[string]*strings.Builder // per stream kind (text, thinking)
	inFence map[string]bool
	sent    map[string]bool // message texts already sent this run
	fired   int
	send    func(m telepathyMarkerMessage)
	// readThinking is set only for runtimes verified to stream their
	// thinking as text; elsewhere thinking is empty, summarized or redacted.
	readThinking bool
	wg      sync.WaitGroup
}

// telepathyAvailable reports whether a claimed task may use Telepathy: the
// server offers it and the run lives on an issue or in a chat.
func telepathyAvailable(task Task) bool {
	return task.TelepathyEnabled && (task.IssueID != "" || task.ChatSessionID != "")
}

// telepathyThinkingVerbatim lists the runtimes whose streamed thinking was
// checked to arrive as readable text, so a marker in it can be read. Claude
// Code sends thinking blocks with an empty text and only a signature (2.1.x,
// stream-json with partial messages), so it is not here; a marker must be in
// its written-out text. Oh-My-Pi streams the model's reasoning verbatim as
// thinking_delta events when its model exposes reasoning.
var telepathyThinkingVerbatim = map[string]bool{
	"omp": true,
}

// newTaskTelepathyMarkers returns the marker reader for one task, or nil when
// the task cannot use Telepathy.
func newTaskTelepathyMarkers(task Task, provider string, client *Client, logger *slog.Logger) *telepathyMarkerReader {
	if !telepathyAvailable(task) || client == nil {
		return nil
	}
	taskID := task.ID
	r := newTelepathyMarkerReader(func(m telepathyMarkerMessage) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		sent, err := client.SendTelepathy(ctx, taskID, m.Content, m.Kind, false, telepathySourceMarker)
		if err != nil {
			logger.Warn("telepathy marker not sent", "error", err)
			return
		}
		logger.Info("telepathy marker sent", "telepathy_id", sent.ID)
	})
	r.readThinking = telepathyThinkingVerbatim[provider]
	return r
}

type telepathyMarkerCtxKey struct{}

// withTelepathyMarkers attaches a run's marker reader so the drain loop of
// every execution in the task (retries included) feeds the same reader.
func withTelepathyMarkers(ctx context.Context, r *telepathyMarkerReader) context.Context {
	if r == nil {
		return ctx
	}
	return context.WithValue(ctx, telepathyMarkerCtxKey{}, r)
}

func telepathyMarkersFromContext(ctx context.Context) *telepathyMarkerReader {
	r, _ := ctx.Value(telepathyMarkerCtxKey{}).(*telepathyMarkerReader)
	return r
}

// dispatch sends off the drain loop, so a slow server never stalls the
// transcript.
func (r *telepathyMarkerReader) dispatch(fire []telepathyMarkerMessage) {
	for _, m := range fire {
		r.wg.Add(1)
		go func(m telepathyMarkerMessage) {
			defer r.wg.Done()
			r.send(m)
		}(m)
	}
}

// Wait gives in-flight sends up to d to finish.
func (r *telepathyMarkerReader) Wait(d time.Duration) {
	if r == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// telepathyMarkerMessage is one marker line: its message and its kind.
type telepathyMarkerMessage struct {
	Content string
	Kind    string
}

func newTelepathyMarkerReader(send func(m telepathyMarkerMessage)) *telepathyMarkerReader {
	return &telepathyMarkerReader{partial: map[string]*strings.Builder{}, inFence: map[string]bool{}, sent: map[string]bool{}, send: send}
}

// Feed adds streamed output of one kind ("text" or "thinking").
func (r *telepathyMarkerReader) Feed(kind, chunk string) {
	if r == nil || chunk == "" || (kind == "thinking" && !r.readThinking) {
		return
	}
	r.mu.Lock()
	b := r.partial[kind]
	if b == nil {
		b = &strings.Builder{}
		r.partial[kind] = b
	}
	b.WriteString(chunk)
	buf := b.String()
	var lines []string
	for {
		i := strings.IndexByte(buf, '\n')
		if i < 0 {
			break
		}
		lines = append(lines, buf[:i])
		buf = buf[i+1:]
	}
	b.Reset()
	b.WriteString(buf)
	fire := r.judgeLocked(kind, lines)
	r.mu.Unlock()
	r.dispatch(fire)
}

// Seal judges whatever partial line is pending for every kind: the model
// moved on (a tool call, or the end of the run).
func (r *telepathyMarkerReader) Seal() {
	if r == nil {
		return
	}
	r.mu.Lock()
	var fire []telepathyMarkerMessage
	for kind, b := range r.partial {
		if b.Len() == 0 {
			continue
		}
		line := b.String()
		b.Reset()
		fire = append(fire, r.judgeLocked(kind, []string{line})...)
		// A block left open at a seal does not swallow later turns' text.
		r.inFence[kind] = false
	}
	r.mu.Unlock()
	r.dispatch(fire)
}

func (r *telepathyMarkerReader) judgeLocked(kind string, lines []string) []telepathyMarkerMessage {
	var fire []telepathyMarkerMessage
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			r.inFence[kind] = !r.inFence[kind]
			continue
		}
		if r.inFence[kind] {
			continue
		}
		m, ok := parseTelepathyMarker(line)
		// The same message in thinking and then in the reply text, or
		// repeated, is sent once.
		if !ok || r.fired >= telepathyMarkerMaxPerRun || r.sent[m.Content] {
			continue
		}
		r.sent[m.Content] = true
		r.fired++
		fire = append(fire, m)
	}
	return fire
}

// parseTelepathyMarker accepts a line that starts (after up to three spaces
// of indent, as Markdown allows) with a marker, a space, and a message. The
// plain marker asks; the ":share" marker shares. A marker anywhere else in a
// line, inline code, a quote or a list item does not count.
func parseTelepathyMarker(line string) (telepathyMarkerMessage, bool) {
	line = strings.TrimRight(line, "\r")
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 {
		return telepathyMarkerMessage{}, false
	}
	rest := line[indent:]
	for _, marker := range []struct{ text, kind string }{
		{telepathyMarker, telepathyKindAsk},
		{telepathyMarkerASCII, telepathyKindAsk},
		{telepathyMarkerShare, telepathyKindShare},
		{telepathyMarkerShareASCII, telepathyKindShare},
	} {
		if !strings.HasPrefix(rest, marker.text) {
			continue
		}
		after := rest[len(marker.text):]
		if after == "" || (after[0] != ' ' && after[0] != '\t') {
			return telepathyMarkerMessage{}, false
		}
		content := strings.TrimSpace(after)
		if content == "" {
			return telepathyMarkerMessage{}, false
		}
		return telepathyMarkerMessage{Content: content, Kind: marker.kind}, true
	}
	return telepathyMarkerMessage{}, false
}

// ---------------------------------------------------------------------------
// MCP tool
// ---------------------------------------------------------------------------

type telepathyMCPServer struct {
	taskID string
	client *Client
	path   string
	logger *slog.Logger
}

// startTaskTelepathyMCP serves the Telepathy tools to one task, and returns
// the MCP config fragment to merge, like the plugin hook server beside it.
func startTaskTelepathyMCP(lifetimeCtx context.Context, taskID string, client *Client, logger *slog.Logger) (json.RawMessage, *pluginHookMCPSet, error) {
	if client == nil || taskID == "" {
		return nil, nil, nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, fmt.Errorf("listen for telepathy MCP server: %w", err)
	}
	pathToken, err := randomBrokerToken()
	if err != nil {
		_ = listener.Close()
		return nil, nil, err
	}
	handler := &telepathyMCPServer{taskID: taskID, client: client, path: "/" + pathToken, logger: logger}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	set := &pluginHookMCPSet{server: server, listener: listener}
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && logger != nil {
			logger.Warn("telepathy MCP server stopped unexpectedly", "task_id", taskID, "error", serveErr)
		}
	}()
	go func() {
		<-lifetimeCtx.Done()
		set.Close()
	}()
	raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"multica-telepathy": map[string]any{
			"type": "http",
			"url":  "http://" + listener.Addr().String() + handler.path,
		},
	}})
	if err != nil {
		set.Close()
		return nil, nil, err
	}
	return raw, set, nil
}

var telepathyToolDescriptors = []map[string]any{
	{
		"name": "telepathy_send",
		"description": "Message the person this run works for without ending your turn. The message appears in the issue thread or chat, marked as coming from this live run, and they are notified. " +
			"Returns at once with the message id: keep working on everything that does not need the answer. Their reply reaches this run at your next step as an added message that names this message. " +
			"kind \"ask\" (default): you want something only they can give (a value, a choice, a file, a yes). kind \"share\": they should know something now (a finding, a risk, a heads-up on what you are about to do); a reply is optional. " +
			"Also use it to answer a question they asked into this run. " +
			"Set sensitive_reply on an ask for a value that must not stay in the visible history, such as a sign-in code.",
		"inputSchema": json.RawMessage(`{"type":"object","properties":{"message":{"type":"string","description":"What to ask or tell the person. Plain, short, self-contained."},"kind":{"type":"string","enum":["ask","share"],"description":"ask (default): you want something from them. share: tell them something now; a reply is optional."},"sensitive_reply":{"type":"boolean","description":"On an ask: ask for a reply that is not kept in the visible history."}},"required":["message"]}`),
	},
	{
		"name":        "telepathy_wait",
		"description": "Block until the person replies to a Telepathy message this run sent, then return the reply. Use only when you cannot go on without it; otherwise keep working and the reply arrives at your next step.",
		"inputSchema": json.RawMessage(`{"type":"object","properties":{"id":{"type":"string","description":"The id telepathy_send returned."},"timeout_seconds":{"type":"integer","description":"How long to wait, at most 600. Default 300."}},"required":["id"]}`),
	},
}

func (s *telepathyMCPServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != s.path || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, pluginHookMCPMaxRequestBytes))
	if err != nil {
		writePluginHookMCPError(w, nil, -32700, "could not read the request")
		return
	}
	var request pluginHookMCPRequest
	if err := json.Unmarshal(body, &request); err != nil {
		writePluginHookMCPError(w, nil, -32700, "request is not valid JSON-RPC")
		return
	}
	switch request.Method {
	case "initialize":
		writePluginHookMCPResult(w, request.ID, map[string]any{
			"protocolVersion": pluginHookMCPProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "multica-telepathy", "version": "1"},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "tools/list":
		writePluginHookMCPResult(w, request.ID, map[string]any{"tools": telepathyToolDescriptors})
	case "tools/call":
		s.handleCall(w, r, request)
	default:
		writePluginHookMCPError(w, request.ID, -32601, "unsupported method "+request.Method)
	}
}

func (s *telepathyMCPServer) handleCall(w http.ResponseWriter, r *http.Request, request pluginHookMCPRequest) {
	var params struct {
		Name      string `json:"name"`
		Arguments struct {
			Message        string `json:"message"`
			Kind           string `json:"kind"`
			SensitiveReply bool   `json:"sensitive_reply"`
			ID             string `json:"id"`
			TimeoutSeconds int    `json:"timeout_seconds"`
		} `json:"arguments"`
	}
	if err := json.Unmarshal(request.Params, &params); err != nil {
		writePluginHookMCPError(w, request.ID, -32602, "invalid tool call parameters")
		return
	}
	toolError := func(msg string) {
		writePluginHookMCPResult(w, request.ID, map[string]any{
			"isError": true,
			"content": []map[string]any{{"type": "text", "text": msg}},
		})
	}
	text := func(msg string) {
		writePluginHookMCPResult(w, request.ID, map[string]any{
			"content": []map[string]any{{"type": "text", "text": msg}},
		})
	}
	switch params.Name {
	case "telepathy_send":
		message := strings.TrimSpace(params.Arguments.Message)
		if message == "" {
			toolError("message is required")
			return
		}
		kind := strings.TrimSpace(params.Arguments.Kind)
		switch kind {
		case "", telepathyKindAsk:
			kind = telepathyKindAsk
		case telepathyKindShare:
			if params.Arguments.SensitiveReply {
				toolError("a share asks for nothing: drop sensitive_reply, or send an ask")
				return
			}
		default:
			toolError(`kind must be "ask" or "share"`)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		sent, err := s.client.SendTelepathy(ctx, s.taskID, message, kind, params.Arguments.SensitiveReply, telepathySourceTool)
		if err != nil {
			toolError("could not send: " + err.Error())
			return
		}
		if kind == telepathyKindShare {
			text(fmt.Sprintf("Shared (id %s). Keep working: if they reply, it reaches this run at your next step.", sent.ID))
			return
		}
		text(fmt.Sprintf("Sent (id %s). Keep working on what does not need the answer: the reply reaches this run at your next step.", sent.ID))
	case "telepathy_wait":
		id := strings.TrimSpace(params.Arguments.ID)
		if id == "" {
			toolError("id is required")
			return
		}
		timeout := 300 * time.Second
		if params.Arguments.TimeoutSeconds > 0 {
			timeout = min(time.Duration(params.Arguments.TimeoutSeconds)*time.Second, telepathyToolMaxWait)
		}
		reply, err := waitTelepathyReply(r.Context(), s.client, s.taskID, id, timeout)
		if err != nil {
			toolError("could not wait: " + err.Error())
			return
		}
		if reply.Reply == nil {
			text(fmt.Sprintf("No reply within %s. The message stays open: a later reply reaches this run at its next step.", timeout))
			return
		}
		prefix := "Reply"
		if reply.Reply.AuthorName != "" {
			prefix = "Reply from " + reply.Reply.AuthorName
		}
		if reply.Reply.Sensitive {
			prefix += " (sensitive: use it, and do not repeat it in comments, messages or files)"
		}
		text(prefix + ":\n\n" + reply.Reply.Content)
	default:
		writePluginHookMCPError(w, request.ID, -32602, "unknown tool "+params.Name)
	}
}

// waitTelepathyReply holds wait requests until a reply or the timeout. Each
// request is held by the server and returns as soon as the reply lands.
func waitTelepathyReply(ctx context.Context, client *Client, taskID, id string, timeout time.Duration) (TelepathyReply, error) {
	deadline := time.Now().Add(timeout)
	for {
		hold := min(time.Until(deadline), telepathyDaemonHold)
		if hold < 0 {
			hold = 0
		}
		callCtx, cancel := context.WithTimeout(ctx, hold+20*time.Second)
		reply, err := client.WaitTelepathy(callCtx, taskID, id, hold)
		cancel()
		if err != nil {
			return TelepathyReply{}, err
		}
		if reply.Status == "answered" && reply.Reply != nil {
			return reply, nil
		}
		// Each request is held by the server; stop when the run has ended
		// (nothing more will be held) or under a second is left.
		if !reply.RunLive || time.Until(deadline) < time.Second || ctx.Err() != nil {
			return reply, nil
		}
	}
}
