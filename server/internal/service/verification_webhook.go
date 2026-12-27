package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
)

// NewVerificationWebhookSender constructs the optional deployment-wide login
// sender. A nil sender preserves email delivery. Validate before serving traffic;
// neither configuration nor delivery errors include credentials or remote data.
// A nil transport uses the standard system TLS trust store.
func NewVerificationWebhookSender(endpoint, secret string, transport http.RoundTripper) (func(context.Context, string, string) error, error) {
	if endpoint == "" && secret == "" {
		return nil, nil
	}
	invalid := errors.New("VERIFICATION_WEBHOOK_URL and VERIFICATION_WEBHOOK_SECRET must both be set, with an absolute HTTPS URL without credentials and a valid bearer header")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || secret == "" || !httpguts.ValidHeaderFieldValue(secret) || strings.IndexFunc(secret, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
		return nil, invalid
	}
	client := &http.Client{
		Timeout:       5 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, email, code string) error {
		payload, err := json.Marshal(struct {
			Email            string `json:"email"`
			Code             string `json:"code"`
			Purpose          string `json:"purpose"`
			ExpiresInSeconds int    `json:"expires_in_seconds"`
		}{email, code, "login", 600})
		if err != nil {
			return errors.New("verification webhook delivery failed")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return errors.New("verification webhook delivery failed")
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, err := client.Do(req)
		if err != nil {
			return errors.New("verification webhook delivery failed")
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return errors.New("verification webhook delivery failed")
		}
		return nil
	}, nil
}
