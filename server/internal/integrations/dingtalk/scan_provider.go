package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const dingTalkRegistrationURL = "https://oapi.dingtalk.com/app/registration"

var ErrScanProvider = errors.New("dingtalk: robot registration is unavailable")

type registrationClient struct {
	baseURL string
	http    *http.Client
	source  string
}

type registrationReply struct {
	ErrorCode  *int   `json:"errcode"`
	Nonce      string `json:"nonce"`
	DeviceCode string `json:"device_code"`
	QRCodeURL  string `json:"verification_uri_complete"`
	ExpiresIn  int64  `json:"expires_in"`
	Interval   int64  `json:"interval"`
	Status     string `json:"status"`
	AppKey     string `json:"client_id"`
	AppSecret  string `json:"client_secret"`
}

// The QR provider is opt-in: only use a source issued by DingTalk for this
// integration. The official OpenClaw connector is a reference implementation,
// not evidence of a supported public contract for Multica.
func (c registrationClient) begin(ctx context.Context) (registrationReply, error) {
	if strings.TrimSpace(c.source) == "" {
		return registrationReply{}, ErrScanProvider
	}
	init, err := c.request(ctx, "init", map[string]string{"source": c.source})
	if err != nil || init.Nonce == "" {
		return registrationReply{}, ErrScanProvider
	}
	begin, err := c.request(ctx, "begin", map[string]string{"nonce": init.Nonce})
	if err != nil || begin.DeviceCode == "" || !isDingTalkRegistrationURL(begin.QRCodeURL) ||
		begin.ExpiresIn <= 0 || begin.ExpiresIn > 7200 || begin.Interval <= 0 || begin.Interval > 60 {
		return registrationReply{}, ErrScanProvider
	}
	return begin, nil
}

func (c registrationClient) poll(ctx context.Context, deviceCode string) (registrationReply, error) {
	return c.request(ctx, "poll", map[string]string{"device_code": deviceCode})
}

func isDingTalkRegistrationURL(raw string) bool {
	link, err := url.Parse(raw)
	if err != nil || link.Scheme != "https" || link.User != nil || link.Port() != "" {
		return false
	}
	host := strings.ToLower(link.Hostname())
	return host == "dingtalk.com" || strings.HasSuffix(host, ".dingtalk.com")
}

func (c registrationClient) request(ctx context.Context, action string, payload map[string]string) (registrationReply, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return registrationReply{}, ErrScanProvider
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/"+action, bytes.NewReader(body))
	if err != nil {
		return registrationReply{}, ErrScanProvider
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return registrationReply{}, ErrScanProvider
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return registrationReply{}, ErrScanProvider
	}
	// This registration envelope only carries short-lived codes and credentials.
	// Never forward its body or error text to a browser or a log.
	var result registrationReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil ||
		result.ErrorCode == nil || *result.ErrorCode != 0 {
		return registrationReply{}, ErrScanProvider
	}
	return result, nil
}
