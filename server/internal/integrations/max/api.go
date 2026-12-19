package max

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const providerBase = "https://platform-api2.max.ru"

var errProviderRejected = errors.New("MAX API rejected the request")

type httpStatusError int

func (e httpStatusError) Error() string { return fmt.Sprintf("MAX API returned HTTP %d", e) }

type rateLimitError struct{ wait time.Duration }

func (e *rateLimitError) Error() string { return "MAX API returned HTTP 429" }

func retryAfter(value string) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		const maxSeconds = uint64((1<<63 - 1) / time.Second)
		return time.Duration(min(seconds, maxSeconds)) * time.Second
	}
	if timeAt, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(timeAt))
	}
	return 750 * time.Millisecond
}

type botAPI struct {
	base   string
	token  string
	client *http.Client
}

func (a *botAPI) call(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var content io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		content = bytes.NewReader(data)
	}
	endpoint := a.base + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, content)
	if err != nil {
		return errors.New("invalid MAX API request")
	}
	req.Header.Set("Authorization", a.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return errors.New("MAX API request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return &rateLimitError{wait: retryAfter(resp.Header.Get("Retry-After"))}
	}
	if resp.StatusCode != http.StatusOK {
		return httpStatusError(resp.StatusCode)
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(bodyBytes) > 1<<20 || json.Unmarshal(bodyBytes, out) != nil {
		return errors.New("invalid MAX API response")
	}
	return nil
}

type providerUser struct {
	ID       int64  `json:"user_id"`
	Username string `json:"username"`
	IsBot    bool   `json:"is_bot"`
}

func (a *botAPI) me(ctx context.Context) (providerUser, error) {
	var out providerUser
	err := a.call(ctx, http.MethodGet, "/me", nil, nil, &out)
	return out, err
}

type subscription struct {
	URL         string   `json:"url"`
	Secret      string   `json:"secret,omitempty"`
	UpdateTypes []string `json:"update_types,omitempty"`
}

func (a *botAPI) subscriptions(ctx context.Context) ([]subscription, error) {
	var out struct {
		Subscriptions []subscription `json:"subscriptions"`
	}
	if err := a.call(ctx, http.MethodGet, "/subscriptions", nil, nil, &out); err != nil {
		return nil, err
	}
	if out.Subscriptions == nil {
		return nil, errors.New("MAX API response omitted subscriptions")
	}
	return out.Subscriptions, nil
}

func (a *botAPI) subscribe(ctx context.Context, webhookURL, secret string) error {
	return a.updateSubscription(ctx, http.MethodPost, nil, subscription{
		URL: webhookURL, Secret: secret, UpdateTypes: []string{"message_created", "bot_started"},
	})
}

func (a *botAPI) unsubscribe(ctx context.Context, webhookURL string) error {
	return a.updateSubscription(ctx, http.MethodDelete, url.Values{"url": {webhookURL}}, nil)
}

func (a *botAPI) updateSubscription(ctx context.Context, method string, query url.Values, body any) error {
	var out struct {
		Success bool `json:"success"`
	}
	if err := a.call(ctx, method, "/subscriptions", query, body, &out); err != nil {
		return err
	}
	if !out.Success {
		return errProviderRejected
	}
	return nil
}

type sendLink struct {
	Type string `json:"type"`
	MID  string `json:"mid"`
}

type sendMessage struct {
	Text string    `json:"text"`
	Link *sendLink `json:"link,omitempty"`
}

func (a *botAPI) send(ctx context.Context, recipientKind, recipientID, text, replyTo string) (string, error) {
	body := sendMessage{Text: text}
	if replyTo != "" {
		body.Link = &sendLink{Type: "reply", MID: replyTo}
	}
	var out struct {
		Message struct {
			Body struct {
				MID string `json:"mid"`
			} `json:"body"`
		} `json:"message"`
	}
	query := url.Values{recipientKind: {recipientID}, "disable_link_preview": {"true"}}
	err := a.call(ctx, http.MethodPost, "/messages", query, body, &out)
	var throttled *rateLimitError
	if errors.As(err, &throttled) && throttled.wait <= 3*time.Second {
		timer := time.NewTimer(throttled.wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return "", throttled
		case <-timer.C:
			if ctx.Err() != nil {
				return "", throttled
			}
			err = a.call(ctx, http.MethodPost, "/messages", query, body, &out)
		}
	}
	if err != nil {
		return "", err
	}

	if out.Message.Body.MID == "" {
		return "", errors.New("MAX API response omitted message ID")
	}
	return out.Message.Body.MID, nil
}
