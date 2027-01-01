package sharecrm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"
)

// API error codes from ShareCRM IM Gateway (bot-api.md §9).
const (
	codeOK                = 0
	codeMissingParam      = 40001
	codeInvalidParam      = 40002
	codeInvalidAuthHeader = 40003
	codeAccountDisabled   = 40004
	codeAccountNotFound   = 40005
	codeTokenInvalid      = 40100
	codeTokenExpired      = 40101
	codeInternalError     = 50000
	codeBotNotConnected   = 50001
)

var (
	errUnauthorized    = errors.New("sharecrm: unauthorized (token invalid or expired)")
	errBotNotConnected = errors.New("sharecrm: bot not connected (SSE offline)")
)

const (
	pingPath          = "/im-gateway/ping"
	authTokenPath     = "/im-gateway/auth/token"
	sendMessagePath   = "/im-gateway/qixin/message/send"
	tokenSafetyMargin = 5 * time.Minute
	tokenMintTimeout  = 20 * time.Second

	defaultHTTPTimeout        = 15 * time.Second
	defaultSSERecoveryWait    = 3 * time.Second
	defaultSSEFallbackWait    = 1500 * time.Millisecond
	defaultSendRetryDelay     = 500 * time.Millisecond
	maxShareCRMMessageRunes   = 4000
	tokenRetryMaxAttempts     = 4 // initial attempt + up to 3 retries (1s, 2s, 4s)
	maxSendAttemptsPerFailure = 2
)

var tokenRetryBackoffs = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	4 * time.Second,
}

// GatewayError describes an HTTP or business-code failure returned by the
// ShareCRM IM Gateway.
type GatewayError struct {
	Op         string
	HTTPStatus int
	Code       int
	Msg        string
}

func (e *GatewayError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != 0 {
		return fmt.Sprintf("sharecrm: %s code=%d msg=%q", e.Op, e.Code, e.Msg)
	}
	return fmt.Sprintf("sharecrm: %s http %d: %s", e.Op, e.HTTPStatus, e.Msg)
}

func (e *GatewayError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.isAuthError() {
		return errUnauthorized
	}
	if e.isBotNotConnected() {
		return errBotNotConnected
	}
	return nil
}

func (e *GatewayError) isAuthError() bool {
	return e != nil && (e.HTTPStatus == http.StatusUnauthorized || e.Code == codeTokenInvalid || e.Code == codeTokenExpired)
}

func (e *GatewayError) isBotNotConnected() bool {
	return e != nil && e.Code == codeBotNotConnected
}

func (e *GatewayError) isNonRetryable() bool {
	if e == nil {
		return false
	}
	switch e.Code {
	case codeMissingParam, codeInvalidParam, codeInvalidAuthHeader, codeAccountDisabled, codeAccountNotFound:
		return true
	}
	if e.HTTPStatus >= 400 && e.HTTPStatus < 500 &&
		e.HTTPStatus != http.StatusUnauthorized &&
		e.HTTPStatus != http.StatusRequestTimeout &&
		e.HTTPStatus != http.StatusTooManyRequests {
		return true
	}
	return false
}

func (e *GatewayError) isRetryable() bool {
	if e == nil || e.isNonRetryable() || e.isAuthError() || e.isBotNotConnected() {
		return false
	}
	if e.Code == codeInternalError {
		return true
	}
	return e.HTTPStatus >= 500 || e.HTTPStatus == http.StatusRequestTimeout || e.HTTPStatus == http.StatusTooManyRequests
}

// isSafeSendRetryable returns true only when an outbound send failure confirms
// the gateway did not accept the message: explicit code 50000 or HTTP 429.
// Ambiguous proxy/timeout statuses (504, 503, 502, 408, or bare 500 without a
// gateway code) are excluded because /qixin/message/send has no idempotency key
// and proxies (e.g. Envoy) can emit 503 on upstream connection resets after the
// request was already delivered.
func (e *GatewayError) isSafeSendRetryable() bool {
	if e == nil || e.isNonRetryable() || e.isAuthError() || e.isBotNotConnected() {
		return false
	}
	if e.Code == codeInternalError {
		return true
	}
	return e.HTTPStatus == http.StatusTooManyRequests
}

// sseStateEntry tracks per-appId SSE online readiness in this process so
// outbound sends hitting 50001 can wait briefly for a reconnecting stream.
type sseStateEntry struct {
	online  bool
	known   bool
	readyCh chan struct{}
}

// Client caches access tokens and posts outbound messages. One instance is
// shared across installations; the cache is keyed by appId + baseURL. Safe for
// concurrent use. Per-installation gateway base URLs are passed per call.
type Client struct {
	httpClient *http.Client
	now        func() time.Time
	sleep      func(ctx context.Context, d time.Duration) bool
	jitter     func(d time.Duration) time.Duration

	sseRecoveryWait time.Duration
	sseFallbackWait time.Duration
	sendRetryDelay  time.Duration

	mu        sync.Mutex
	tokens    map[string]cachedToken
	sseStates map[string]*sseStateEntry
	minting   singleflight.Group
}

type cachedToken struct {
	value      string
	expiresAt  time.Time
	baseURL    string
	secretHash [32]byte
}

// NewClient builds the shared outbound client.
func NewClient(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &Client{
		httpClient:      httpClient,
		now:             time.Now,
		sleep:           sleepContext,
		jitter:          addUpTo20PctJitter,
		sseRecoveryWait: defaultSSERecoveryWait,
		sseFallbackWait: defaultSSEFallbackWait,
		sendRetryDelay:  defaultSendRetryDelay,
		tokens:          map[string]cachedToken{},
		sseStates:       map[string]*sseStateEntry{},
	}
}

type gatewayEnvelope struct {
	Code *int            `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

type authTokenData struct {
	AccessToken string `json:"accessToken"`
	ExpiresIn   int64  `json:"expiresIn"`
	TokenType   string `json:"tokenType"`
}

type sendMessageData struct {
	MessageID string `json:"message_id"`
}

func normalizeBaseURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return DefaultGatewayBaseURL
	}
	return base
}

// Ping checks Gateway health via GET /im-gateway/ping (expects "pong").
func Ping(ctx context.Context, httpClient *http.Client, baseURL string) error {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	base := normalizeBaseURL(baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+pingPath, nil)
	if err != nil {
		return fmt.Errorf("sharecrm: build ping request: %w", err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("sharecrm: ping request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return fmt.Errorf("sharecrm: read ping response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return &GatewayError{Op: "ping", HTTPStatus: resp.StatusCode, Msg: truncate(strings.TrimSpace(string(raw)), 200)}
	}
	if strings.TrimSpace(string(raw)) != "pong" {
		return fmt.Errorf("sharecrm: unexpected ping response %q", truncate(strings.TrimSpace(string(raw)), 64))
	}
	return nil
}

// FetchAccessToken mints a token from appId/appSecret with Gateway v1.5.1 §12.2
// retry behavior (up to 3 retries on network/timeout/5xx/50000; immediate failure
// on 40001-40005 or non-retryable 4xx).
func FetchAccessToken(ctx context.Context, httpClient *http.Client, baseURL, appID, appSecret string) (string, int64, error) {
	return fetchAccessTokenWithRetry(ctx, httpClient, baseURL, appID, appSecret, sleepContext, addUpTo20PctJitter)
}

func fetchAccessTokenWithRetry(
	ctx context.Context,
	httpClient *http.Client,
	baseURL, appID, appSecret string,
	sleep func(context.Context, time.Duration) bool,
	jitter func(time.Duration) time.Duration,
) (string, int64, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	if sleep == nil {
		sleep = sleepContext
	}
	if jitter == nil {
		jitter = addUpTo20PctJitter
	}
	base := normalizeBaseURL(baseURL)
	body, err := json.Marshal(map[string]string{
		"appId":     appID,
		"appSecret": appSecret,
	})
	if err != nil {
		return "", 0, fmt.Errorf("sharecrm: marshal auth request: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < tokenRetryMaxAttempts; attempt++ {
		tok, exp, err := fetchAccessTokenOnce(ctx, httpClient, base, body)
		if err == nil {
			return tok, exp, nil
		}
		lastErr = err
		if ctx.Err() != nil || !isRetryableTokenError(err) || attempt >= len(tokenRetryBackoffs) {
			return "", 0, err
		}
		if !sleep(ctx, jitter(tokenRetryBackoffs[attempt])) {
			return "", 0, ctx.Err()
		}
	}
	return "", 0, lastErr
}

func fetchAccessTokenOnce(ctx context.Context, httpClient *http.Client, base string, body []byte) (string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+authTokenPath, bytes.NewReader(body))
	if err != nil {
		return "", 0, fmt.Errorf("sharecrm: build auth request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("sharecrm: auth request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", 0, fmt.Errorf("sharecrm: read auth response: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return "", 0, &GatewayError{Op: "auth", HTTPStatus: resp.StatusCode, Msg: truncate(strings.TrimSpace(string(raw)), 200)}
	}
	var env gatewayEnvelope
	if len(raw) > 0 && json.Unmarshal(raw, &env) == nil && env.Code != nil {
		if *env.Code != codeOK {
			return "", 0, &GatewayError{Op: "auth", HTTPStatus: resp.StatusCode, Code: *env.Code, Msg: env.Msg}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			var data authTokenData
			if err := json.Unmarshal(env.Data, &data); err != nil {
				return "", 0, fmt.Errorf("sharecrm: decode auth data: %w", err)
			}
			if data.AccessToken == "" {
				return "", 0, errors.New("sharecrm: auth response missing accessToken")
			}
			return data.AccessToken, data.ExpiresIn, nil
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", 0, &GatewayError{Op: "auth", HTTPStatus: resp.StatusCode, Msg: truncate(strings.TrimSpace(string(raw)), 200)}
	}
	return "", 0, fmt.Errorf("sharecrm: decode auth envelope: empty or malformed response")
}

func isRetryableTokenError(err error) bool {
	if err == nil {
		return false
	}
	var gwErr *GatewayError
	if errors.As(err, &gwErr) {
		return gwErr.isRetryable()
	}
	return isTransportError(err)
}

func tokenCacheKey(appID, baseURL string) string {
	return appID + "@" + baseURL
}

func (c *Client) accessToken(ctx context.Context, baseURL, appID, appSecret string) (string, error) {
	base := normalizeBaseURL(baseURL)
	secretHash := sha256.Sum256([]byte(appSecret))
	if t, ok := c.cachedToken(appID, base, secretHash); ok {
		return t, nil
	}
	cacheKey := tokenCacheKey(appID, base)
	v, err, _ := c.minting.Do(cacheKey, func() (any, error) {
		if t, ok := c.cachedToken(appID, base, secretHash); ok {
			return t, nil
		}
		mintCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tokenMintTimeout)
		defer cancel()
		token, expiresIn, err := fetchAccessTokenWithRetry(mintCtx, c.httpClient, base, appID, appSecret, c.sleep, c.jitter)
		if err != nil {
			return "", err
		}
		ttl := time.Duration(expiresIn) * time.Second
		if ttl <= 0 {
			ttl = 2 * time.Hour
		}
		if ttl > tokenSafetyMargin {
			ttl -= tokenSafetyMargin
		}
		c.mu.Lock()
		c.tokens[cacheKey] = cachedToken{
			value:      token,
			expiresAt:  c.now().Add(ttl),
			baseURL:    base,
			secretHash: secretHash,
		}
		c.mu.Unlock()
		return token, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (c *Client) cachedToken(appID, baseURL string, secretHash [32]byte) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t, ok := c.tokens[tokenCacheKey(appID, baseURL)]
	if !ok || t.baseURL != baseURL || t.secretHash != secretHash || c.now().After(t.expiresAt) || t.value == "" {
		return "", false
	}
	return t.value, true
}

func (c *Client) invalidate(appID, baseURL string) {
	base := normalizeBaseURL(baseURL)
	c.mu.Lock()
	delete(c.tokens, tokenCacheKey(appID, base))
	c.mu.Unlock()
}

func (c *Client) markSSEConnected(appID string) {
	if appID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.sseStates[appID]
	if entry == nil {
		entry = &sseStateEntry{}
		c.sseStates[appID] = entry
	}
	entry.known = true
	entry.online = true
	if entry.readyCh != nil {
		close(entry.readyCh)
		entry.readyCh = nil
	}
}

func (c *Client) markSSEDisconnected(appID string) {
	if appID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.sseStates[appID]
	if entry == nil {
		entry = &sseStateEntry{}
		c.sseStates[appID] = entry
	}
	entry.known = true
	entry.online = false
	if entry.readyCh == nil {
		entry.readyCh = make(chan struct{})
	}
}

// waitSSERecovery waits briefly for the per-appId SSE stream to reconnect when
// outbound hits 50001 (Bot not connected). Returns true unless ctx was cancelled.
func (c *Client) waitSSERecovery(ctx context.Context, appID string) bool {
	c.mu.Lock()
	entry := c.sseStates[appID]
	var waitCh chan struct{}
	waitDur := c.sseFallbackWait
	if entry != nil && entry.known && !entry.online {
		if entry.readyCh == nil {
			entry.readyCh = make(chan struct{})
		}
		waitCh = entry.readyCh
		waitDur = c.sseRecoveryWait
	}
	c.mu.Unlock()

	if waitCh == nil {
		return c.sleep(ctx, waitDur)
	}
	if waitDur <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(waitDur)
	defer t.Stop()
	select {
	case <-waitCh:
		return true
	case <-t.C:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// SendMessage posts a text reply into chatID. Long replies are split into
// <=4000-rune chunks; only the first chunk carries replyMessageID.
func (c *Client) SendMessage(ctx context.Context, baseURL, appID, appSecret, chatID, text string, replyMessageID *int64) (string, error) {
	ids, err := c.SendMessageChunks(ctx, baseURL, appID, appSecret, chatID, text, replyMessageID)
	if err != nil {
		return "", err
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

// SendMessageChunks splits text at <=4000-rune boundaries and delivers each
// chunk in order, returning the delivered Gateway message IDs.
func (c *Client) SendMessageChunks(ctx context.Context, baseURL, appID, appSecret, chatID, text string, replyMessageID *int64) ([]string, error) {
	if strings.TrimSpace(chatID) == "" {
		return nil, errors.New("sharecrm: chat_id is required")
	}
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	base := normalizeBaseURL(baseURL)
	chunks := chunkMessageText(text, maxShareCRMMessageRunes)
	if len(chunks) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(chunks))
	for i, chunk := range chunks {
		var replyID *int64
		if i == 0 && replyMessageID != nil && *replyMessageID > 0 {
			replyID = replyMessageID
		}
		msgID, err := c.sendSingleChunk(ctx, base, appID, appSecret, chatID, chunk, replyID)
		if err != nil {
			return ids, err
		}
		if msgID != "" {
			ids = append(ids, msgID)
		}
	}
	return ids, nil
}

func (c *Client) sendSingleChunk(ctx context.Context, base, appID, appSecret, chatID, text string, replyMessageID *int64) (string, error) {
	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if replyMessageID != nil && *replyMessageID > 0 {
		payload["reply_message_id"] = *replyMessageID
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("sharecrm: marshal send request: %w", err)
	}

	var (
		authRetried       bool
		offlineRetried    bool
		transientRetried  bool
		lastErr           error
	)
	for {
		token, err := c.accessToken(ctx, base, appID, appSecret)
		if err != nil {
			return "", fmt.Errorf("sharecrm: access token: %w", err)
		}
		msgID, err := c.postSend(ctx, base, token, body)
		if err == nil {
			return msgID, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return "", err
		}

		var gwErr *GatewayError
		switch {
		case errors.As(err, &gwErr) && gwErr.isAuthError():
			c.invalidate(appID, base)
			if authRetried {
				return "", err
			}
			authRetried = true
			continue

		case errors.As(err, &gwErr) && gwErr.isBotNotConnected():
			if offlineRetried {
				return "", err
			}
			offlineRetried = true
			if !c.waitSSERecovery(ctx, appID) {
				return "", lastErr
			}
			continue

		case errors.As(err, &gwErr) && gwErr.isNonRetryable():
			return "", err

		case isSafeSendRetryError(err):
			// Gateway /qixin/message/send defines no idempotency key (bot-api.md §12.4):
			// retry at most once only when we know the server returned 50000/5xx or
			// dialing failed before a request could be processed — never after an
			// indeterminate read timeout.
			if transientRetried {
				return "", err
			}
			transientRetried = true
			if !c.sleep(ctx, c.jitter(c.sendRetryDelay)) {
				return "", lastErr
			}
			continue

		default:
			return "", err
		}
	}
}

func (c *Client) postSend(ctx context.Context, base, token string, body []byte) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+sendMessagePath, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("sharecrm: build send request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("sharecrm: send request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("sharecrm: read send response: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return "", &GatewayError{Op: "send", HTTPStatus: resp.StatusCode, Msg: truncate(strings.TrimSpace(string(raw)), 200)}
	}
	var env gatewayEnvelope
	if len(raw) > 0 && json.Unmarshal(raw, &env) == nil && env.Code != nil {
		if *env.Code == codeOK && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			var data sendMessageData
			if len(env.Data) > 0 {
				_ = json.Unmarshal(env.Data, &data)
			}
			return data.MessageID, nil
		}
		if *env.Code != codeOK {
			return "", &GatewayError{Op: "send", HTTPStatus: resp.StatusCode, Code: *env.Code, Msg: env.Msg}
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &GatewayError{Op: "send", HTTPStatus: resp.StatusCode, Msg: truncate(strings.TrimSpace(string(raw)), 200)}
	}
	return "", errors.New("sharecrm: decode send envelope: empty or malformed response")
}

// isTransportError returns true for transient network / timeout failures.
func isTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && errors.Is(urlErr.Err, context.Canceled) {
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// isSafeSendRetryError returns true only when a send failure is confirmed safe
// to retry once without risking duplicate delivery: explicit code 50000, HTTP
// 429, or a pre-request dial failure (`op == "dial"`), never a read/deadline
// timeout or ambiguous proxy/gateway errors (504, 503, 502, 408, bare 500).
func isSafeSendRetryError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var gwErr *GatewayError
	if errors.As(err, &gwErr) {
		return gwErr.isSafeSendRetryable()
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	return false
}

// chunkMessageText splits text into chunks of at most limit runes, preferring
// paragraph (\n\n), line (\n), or word-space boundaries inside the final
// quarter of each chunk.
func chunkMessageText(text string, limit int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return []string{text}
	}

	var chunks []string
	rest := text
	for len(rest) > 0 {
		rest = strings.TrimLeft(rest, "\r\n")
		if rest == "" {
			break
		}
		if utf8.RuneCountInString(rest) <= limit {
			chunks = append(chunks, strings.TrimSpace(rest))
			break
		}
		cutByte := runeIndexToByteOffset(rest, limit)
		window := rest[:cutByte]
		splitAt := -1
		minSplit := len(window) * 3 / 4
		for _, sep := range []string{"\n\n", "\n", " "} {
			if idx := strings.LastIndex(window, sep); idx >= minSplit {
				splitAt = idx + len(sep)
				break
			}
		}
		if splitAt <= 0 {
			splitAt = cutByte
		}
		chunk := strings.TrimSpace(rest[:splitAt])
		if chunk != "" {
			chunks = append(chunks, chunk)
		}
		rest = rest[splitAt:]
	}
	return chunks
}

func runeIndexToByteOffset(s string, maxRunes int) int {
	if maxRunes <= 0 {
		return 0
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return i
		}
		count++
	}
	return len(s)
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func addUpTo20PctJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	extra := time.Duration(float64(d) * 0.2 * rand.Float64())
	return d + extra
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
