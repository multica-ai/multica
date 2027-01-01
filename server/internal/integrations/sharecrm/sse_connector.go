package sharecrm

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// sse_connector runs one installation's SSE session against the ShareCRM IM
// Gateway. Expected in-lease transitions (clean EOF after max_lifetime, reset
// cursor expiry, single 401 token refresh) loop inside run(); transport/server
// failures return to engine.Supervisor for backoff and lease management.

const (
	defaultReconnectDelay = time.Second
	minSSERetryDelay      = 100 * time.Millisecond
	maxSSERetryDelay      = 60 * time.Second
	sseConnectTimeout     = 30 * time.Second
	defaultSSEIdleTimeout = 3 * time.Minute
	maxSSELineBytes       = 4 << 20 // 4 MiB guard against malformed/unbounded SSE lines
)

var (
	errSSEReset       = errors.New("sharecrm sse: server reset cursor")
	errSSEIdleTimeout = errors.New("sharecrm sse: stream idle timeout")
)

// sseSessionState persists cursor, bot identity, and server-suggested retry
// delay across reconnects and channel rebuilds within one installation's
// dispatchSlot lifecycle.
type sseSessionState struct {
	mu          sync.Mutex
	lastEventID string
	botFullID   string
	retryDelay  time.Duration
}

func (s *sseSessionState) snapshot() (lastEventID, botFullID string, retryDelay time.Duration) {
	if s == nil {
		return "", "", defaultReconnectDelay
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delay := s.retryDelay
	if delay <= 0 {
		delay = defaultReconnectDelay
	}
	return s.lastEventID, s.botFullID, delay
}

func (s *sseSessionState) setLastEventID(id string) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	s.lastEventID = id
	s.mu.Unlock()
}

func (s *sseSessionState) clearLastEventID() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.lastEventID = ""
	s.mu.Unlock()
}

func (s *sseSessionState) setBotFullID(id string) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	s.botFullID = id
	s.mu.Unlock()
}

func (s *sseSessionState) setRetryDelay(d time.Duration) {
	if s == nil || d <= 0 {
		return
	}
	clamped := clampRetryDelay(d)
	s.mu.Lock()
	s.retryDelay = clamped
	s.mu.Unlock()
}

func clampRetryDelay(d time.Duration) time.Duration {
	if d < minSSERetryDelay {
		return minSSERetryDelay
	}
	if d > maxSSERetryDelay {
		return maxSSERetryDelay
	}
	return d
}

// sseConnector owns SSE stream sessions for one appId.
type sseConnector struct {
	httpClient  *http.Client
	baseURL     string
	appID       string
	appSecret   string
	client      *Client
	state       *sseSessionState
	onMessage   func(ctx context.Context, data *botMessageData) error
	logger      *slog.Logger
	idleTimeout time.Duration
	sleep       func(ctx context.Context, d time.Duration) bool
	jitter      func(d time.Duration) time.Duration
}

func (c *sseConnector) withDefaults() {
	if c.httpClient == nil {
		c.httpClient = &http.Client{}
	}
	if c.logger == nil {
		c.logger = slog.Default()
	}
	if c.client == nil {
		c.client = NewClient(c.httpClient)
	}
	if c.state == nil {
		c.state = &sseSessionState{}
	}
	if c.idleTimeout <= 0 {
		c.idleTimeout = defaultSSEIdleTimeout
	}
	if c.sleep == nil {
		c.sleep = sleepContext
	}
	if c.jitter == nil {
		c.jitter = addUpTo20PctJitter
	}
	c.baseURL = normalizeBaseURL(c.baseURL)
}

// run maintains the SSE connection until ctx is cancelled or an unexpected error
// requires Supervisor-level backoff. Clean EOF (max_lifetime expiry), cursor
// reset events, and a single 401 token refresh reconnect inline so the lease is
// kept hot and Last-Event-ID continuity is preserved.
func (c *sseConnector) run(ctx context.Context) error {
	c.withDefaults()
	defer c.client.markSSEDisconnected(c.appID)

	authRefreshed := false
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}

		err := c.openAndRead(ctx)
		c.client.markSSEDisconnected(c.appID)
		if ctx.Err() != nil {
			return nil
		}

		switch {
		case err == nil:
			// Clean EOF — typically server closing on max_lifetime expiry.
			authRefreshed = false
			_, _, retryDelay := c.state.snapshot()
			wait := c.jitter(retryDelay)
			c.logger.InfoContext(ctx, "sharecrm sse: stream closed, reconnecting",
				"app_id", c.appID, "reconnect_in", wait)
			if !c.sleep(ctx, wait) {
				return nil
			}

		case errors.Is(err, errSSEReset):
			authRefreshed = false
			c.logger.InfoContext(ctx, "sharecrm sse: reconnecting immediately after cursor reset",
				"app_id", c.appID)

		case errors.Is(err, errSSEIdleTimeout):
			authRefreshed = false
			_, _, retryDelay := c.state.snapshot()
			wait := c.jitter(retryDelay)
			c.logger.InfoContext(ctx, "sharecrm sse: reconnecting after idle timeout",
				"app_id", c.appID, "reconnect_in", wait)
			if !c.sleep(ctx, wait) {
				return nil
			}

		case errors.Is(err, errUnauthorized):
			c.client.invalidate(c.appID, c.baseURL)
			if authRefreshed {
				return err
			}
			authRefreshed = true
			c.logger.InfoContext(ctx, "sharecrm sse: 401 on connect, refreshing token and retrying",
				"app_id", c.appID)

		default:
			return err
		}
	}
}

func (c *sseConnector) openAndRead(ctx context.Context) error {
	c.withDefaults()
	token, err := c.client.accessToken(ctx, c.baseURL, c.appID, c.appSecret)
	if err != nil {
		return fmt.Errorf("token: %w", err)
	}

	sseURL, err := buildSSEURL(c.baseURL, token, GatewayProtocolVersion)
	if err != nil {
		return fmt.Errorf("build sse url: %w", err)
	}

	streamCtx, streamCancel := context.WithCancel(ctx)
	defer streamCancel()

	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, sseURL, nil)
	if err != nil {
		return fmt.Errorf("build sse request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	if lastID, _, _ := c.state.snapshot(); lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}

	httpClient := c.streamHTTPClient()
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("sse dial: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized {
		c.client.invalidate(c.appID, c.baseURL)
		return errUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &GatewayError{
			Op:         "sse",
			HTTPStatus: resp.StatusCode,
			Msg:        truncate(strings.TrimSpace(string(body)), 200),
		}
	}

	return c.readStream(streamCtx, streamCancel, resp.Body)
}

func buildSSEURL(baseURL, token, version string) (string, error) {
	u, err := url.Parse(baseURL + "/im-gateway/bot/events")
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("token", token)
	q.Set("version", version)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (c *sseConnector) streamHTTPClient() *http.Client {
	clone := *c.httpClient
	clone.Timeout = 0
	if tr, ok := clone.Transport.(*http.Transport); ok && tr != nil && tr.ResponseHeaderTimeout == 0 {
		trClone := tr.Clone()
		trClone.ResponseHeaderTimeout = sseConnectTimeout
		clone.Transport = trClone
	} else if clone.Transport == nil {
		if def, ok := http.DefaultTransport.(*http.Transport); ok {
			trClone := def.Clone()
			trClone.ResponseHeaderTimeout = sseConnectTimeout
			clone.Transport = trClone
		}
	}
	return &clone
}

func (c *sseConnector) readStream(ctx context.Context, cancelStream context.CancelFunc, body io.Reader) error {
	// Idle watchdog closes the stream by cancelling streamCtx if neither events
	// nor ": keepalive" comments arrive within idleTimeout (or max_lifetime +
	// grace once connected).
	idleTimer := time.NewTimer(c.idleTimeout)
	defer idleTimer.Stop()

	var (
		mu             sync.Mutex
		maxLifetimeEnd time.Time
		idleTimedOut   atomic.Bool
	)
	resetWatchdog := func() {
		mu.Lock()
		d := c.idleTimeout
		if !maxLifetimeEnd.IsZero() {
			if rem := time.Until(maxLifetimeEnd); rem < d {
				d = rem
			}
		}
		mu.Unlock()
		if d < 0 {
			d = 0
		}
		idleTimer.Reset(d)
	}
	setMaxLifetime := func(ms int64) {
		if ms <= 0 {
			return
		}
		mu.Lock()
		maxLifetimeEnd = time.Now().Add(time.Duration(ms)*time.Millisecond + 60*time.Second)
		mu.Unlock()
	}

	watchdogDone := make(chan struct{})
	defer close(watchdogDone)
	go func() {
		select {
		case <-idleTimer.C:
			c.logger.WarnContext(ctx, "sharecrm sse: stream idle timeout, reconnecting",
				"app_id", c.appID, "idle_timeout", c.idleTimeout)
			idleTimedOut.Store(true)
			cancelStream()
		case <-ctx.Done():
		case <-watchdogDone:
		}
	}()

	reader := bufio.NewReaderSize(body, 64*1024)
	var (
		eventName string
		eventID   string
		dataLines []string
	)
	flush := func() error {
		if len(dataLines) == 0 {
			eventName, eventID, dataLines = "", "", nil
			return nil
		}
		data := strings.Join(dataLines, "\n")
		name := eventName
		if name == "" {
			name = "message"
		}
		id := eventID
		eventName, eventID, dataLines = "", "", nil
		return c.handleEvent(ctx, name, id, data, setMaxLifetime)
	}

	for {
		if err := ctx.Err(); err != nil {
			if idleTimedOut.Load() {
				return errSSEIdleTimeout
			}
			return nil
		}
		line, err := readBoundedSSELine(reader, maxSSELineBytes)
		if err != nil {
			if err == io.EOF {
				if flushErr := flush(); flushErr != nil {
					return flushErr
				}
				return nil
			}
			if idleTimedOut.Load() {
				return errSSEIdleTimeout
			}
			return err
		}
		resetWatchdog()
		line = strings.TrimRight(line, "\r\n")

		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		// SSE comment (heartbeat): ": keepalive"
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, hasColon := strings.Cut(line, ":")
		if !hasColon {
			continue
		}
		// Per SSE spec, strip at most one leading U+0020 space after ":".
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			eventName = value
		case "id":
			if !strings.ContainsRune(value, '\x00') {
				eventID = value
			}
		case "retry":
			if ms, convErr := strconv.Atoi(strings.TrimSpace(value)); convErr == nil && ms > 0 {
				c.state.setRetryDelay(time.Duration(ms) * time.Millisecond)
			}
		case "data":
			dataLines = append(dataLines, value)
		}
	}
}

func readBoundedSSELine(reader *bufio.Reader, maxBytes int) (string, error) {
	var buf []byte
	for {
		frag, err := reader.ReadSlice('\n')
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes {
				return "", fmt.Errorf("sharecrm sse: line exceeds %d bytes", maxBytes)
			}
			buf = append(buf, frag...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && err != io.EOF {
			return "", err
		}
		if len(buf) == 0 && err == io.EOF {
			return "", io.EOF
		}
		return string(buf), nil
	}
}

func (c *sseConnector) handleEvent(ctx context.Context, name, id, data string, setMaxLifetime func(ms int64)) error {
	defer channel.RecoverPanic(c.logger, "sharecrm: sse event", "app_id", c.appID, "event_id", id)
	var envelope struct {
		Type   string          `json:"type"`
		Reason string          `json:"reason"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(data), &envelope); err != nil {
		c.logger.WarnContext(ctx, "sharecrm sse: bad event json", "error", err)
		return nil
	}
	typ := envelope.Type
	if typ == "" {
		typ = name
	}
	switch typ {
	case "connected":
		var cd struct {
			BotFullID       string `json:"bot_full_id"`
			ProtocolVersion string `json:"protocol_version"`
			ClientVersion   string `json:"client_version"`
			MaxLifetime     int64  `json:"max_lifetime"`
			Retry           int64  `json:"retry"`
		}
		if len(envelope.Data) > 0 {
			_ = json.Unmarshal(envelope.Data, &cd)
		}
		c.state.setBotFullID(cd.BotFullID)
		if cd.Retry > 0 {
			c.state.setRetryDelay(time.Duration(cd.Retry) * time.Millisecond)
		}
		if setMaxLifetime != nil {
			setMaxLifetime(cd.MaxLifetime)
		}
		c.client.markSSEConnected(c.appID)
		c.logger.InfoContext(ctx, "sharecrm sse: connected",
			"app_id", c.appID, "bot_full_id", cd.BotFullID,
			"protocol_version", cd.ProtocolVersion, "max_lifetime_ms", cd.MaxLifetime)
		return nil

	case "reset":
		c.logger.WarnContext(ctx, "sharecrm sse: cursor reset; offline messages during disconnect could not be replayed",
			"app_id", c.appID, "reason", envelope.Reason)
		c.state.clearLastEventID()
		return errSSEReset

	case "message":
		var full struct {
			Data botMessageData `json:"data"`
		}
		if err := json.Unmarshal([]byte(data), &full); err != nil {
			c.logger.WarnContext(ctx, "sharecrm sse: bad message envelope", "error", err)
			return nil
		}
		if c.onMessage != nil {
			if err := c.onMessage(ctx, &full.Data); err != nil {
				c.logger.WarnContext(ctx, "sharecrm sse: onMessage error", "error", err)
				return nil
			}
		}
		// Advance Last-Event-ID only after the message event was parsed and
		// accepted for processing (bot-api.md §10 step 5, §11).
		if id != "" {
			c.state.setLastEventID(id)
		}
		return nil

	case "error":
		c.logger.WarnContext(ctx, "sharecrm sse: error event", "data", truncate(data, 200))
		return nil

	default:
		c.logger.DebugContext(ctx, "sharecrm sse: ignored event", "type", typ)
		return nil
	}
}
