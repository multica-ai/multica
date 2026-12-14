package qq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// APIError is a QQ OpenAPI failure. It deliberately keeps the provider's
// message out of logs where it could echo credentials; callers log Code.
type APIError struct {
	Status  int
	Code    int
	Message string
}

func (e *APIError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("qq: provider rejected request (HTTP %d, code %d)", e.Status, e.Code)
	}
	return fmt.Sprintf("qq: provider rejected request (HTTP %d)", e.Status)
}

func (e *APIError) rejectedCredentials() bool {
	if e.Status >= 400 && e.Status < 500 {
		return true
	}
	// The token endpoint and some OpenAPI errors answer HTTP 200 with a
	// business code. A non-zero code is an authoritative refusal.
	return e.Status == http.StatusOK && e.Code != 0
}

// Client is one bot installation's OpenAPI client. It owns the AccessToken
// cache: the token is valid for about two hours and every call refreshes it
// lazily, so an idle bot does not keep a goroutine alive.
type Client struct {
	appID     string
	appSecret string
	baseURL   string
	tokenURL  string
	http      *http.Client

	mu        sync.Mutex
	token     string
	expiresAt time.Time
	now       func() time.Time
}

// ClientConfig configures a bot client. AppID/AppSecret are required.
type ClientConfig struct {
	AppID     string
	AppSecret string
	APIBase   string
	TokenURL  string
	HTTP      *http.Client
}

// NewClient builds a client. Empty base/token URLs use the production hosts.
func NewClient(cfg ClientConfig) *Client {
	base := strings.TrimRight(cfg.APIBase, "/")
	if base == "" {
		base = DefaultAPIBase
	}
	tokenURL := strings.TrimSpace(cfg.TokenURL)
	if tokenURL == "" {
		tokenURL = DefaultTokenURL
	}
	client := cfg.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		appID:     cfg.AppID,
		appSecret: cfg.AppSecret,
		baseURL:   base,
		tokenURL:  tokenURL,
		http:      client,
		now:       time.Now,
	}
}

type tokenResponse struct {
	AccessToken string      `json:"access_token"`
	ExpiresIn   flexSeconds `json:"expires_in"`
	Error       string      `json:"error"`
	ErrorCode   int         `json:"error_code"`
	Code        int         `json:"code"`
	Message     string      `json:"message"`
}

// flexSeconds accepts the documented string form and the numeric form some
// deployments return.
type flexSeconds int64

func (f *flexSeconds) UnmarshalJSON(raw []byte) error {
	text := strings.Trim(string(raw), `"`)
	if text == "" || text == "null" {
		*f = 0
		return nil
	}
	seconds, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return ErrProtocol
	}
	*f = flexSeconds(seconds)
	return nil
}

// AccessToken returns a cached token, fetching one when it is missing or close
// to expiry. QQ issues a new token inside the final minute, so refresh early.
func (c *Client) AccessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && c.now().Before(c.expiresAt.Add(-time.Minute)) {
		return c.token, nil
	}
	body, err := json.Marshal(map[string]string{"appId": c.appID, "clientSecret": c.appSecret})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, bytes.NewReader(body))
	if err != nil {
		return "", ErrProtocol
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &APIError{Status: resp.StatusCode}
	}
	var parsed tokenResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", ErrProtocol
	}
	if parsed.AccessToken == "" {
		code := parsed.ErrorCode
		if code == 0 {
			code = parsed.Code
		}
		return "", &APIError{Status: resp.StatusCode, Code: code, Message: parsed.Message}
	}
	seconds := int64(parsed.ExpiresIn)
	if seconds <= 0 {
		seconds = 7200
	}
	c.token = parsed.AccessToken
	c.expiresAt = c.now().Add(time.Duration(seconds) * time.Second)
	return c.token, nil
}

// BotMe is GET /users/@me. It proves a pasted AppID/AppSecret pair works and
// yields the bot's display name for the management UI.
type BotMe struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Bot      bool   `json:"bot"`
}

// Gateway returns the WebSocket gateway URL for this bot.
func (c *Client) Gateway(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := c.do(ctx, http.MethodGet, "/gateway", nil, &out); err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", ErrProtocol
	}
	return out.URL, nil
}

func (c *Client) Me(ctx context.Context) (BotMe, error) {
	var me BotMe
	if err := c.do(ctx, http.MethodGet, "/users/@me", nil, &me); err != nil {
		return BotMe{}, err
	}
	if me.ID == "" {
		return BotMe{}, ErrProtocol
	}
	return me, nil
}

// SendText posts a text message. msgID is the event/message being answered:
// when set the platform treats the message as a passive reply (60-minute
// window, limited replies per id); an empty msgID is an active message.
// msgSeq must be unique per msgID across parts of one answer.
func (c *Client) SendText(ctx context.Context, chatType channel.ChatType, chatID, msgID string, msgSeq int, text string) (string, error) {
	if chatID == "" {
		return "", ErrProtocol
	}
	endpoint := "/v2/users/" + url.PathEscape(chatID) + "/messages"
	if chatType == channel.ChatTypeGroup {
		endpoint = "/v2/groups/" + url.PathEscape(chatID) + "/messages"
	}
	body := map[string]any{"msg_type": 0, "content": text}
	if msgID != "" {
		body["msg_id"] = msgID
		if msgSeq > 0 {
			body["msg_seq"] = msgSeq
		}
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := c.do(ctx, http.MethodPost, endpoint, body, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", ErrProtocol
	}
	return out.ID, nil
}

func (c *Client) do(ctx context.Context, method, endpoint string, body any, out any) error {
	token, err := c.AccessToken(ctx)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+endpoint, reader)
	if err != nil {
		return ErrProtocol
	}
	req.Header.Set("Authorization", "QQBot "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var envelope struct {
		ErrCode int    `json:"err_code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || envelope.ErrCode != 0 {
		return &APIError{Status: resp.StatusCode, Code: envelope.ErrCode, Message: envelope.Message}
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return ErrProtocol
		}
	}
	return nil
}
