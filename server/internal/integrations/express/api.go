package express

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/httptransport"
)

const (
	jwtLifetime  = time.Minute
	maxTextRunes = 4096
	apiTimeout   = 12 * time.Second
)

type credentials struct {
	BotID     string
	ServerURL string
	Secret    string
}

var (
	ErrInvalidConfig        = errors.New("eXpress requires a bot UUID, secret and an HTTPS server URL")
	ErrRejectedCredentials  = errors.New("BotX rejected the bot credentials")
	ErrUnavailable          = errors.New("the BotX server could not be verified")
	errNotificationRejected = errors.New("BotX rejected the notification")
	errInvalidCallback      = errors.New("invalid BotX callback authorization")
)

func verifyCallback(header string, creds credentials, now time.Time) (string, error) {
	fields := strings.Fields(header)
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || len(fields[1]) > 4096 {
		return "", errInvalidCallback
	}
	server, err := url.Parse(creds.ServerURL)
	if err != nil || creds.Secret == "" {
		return "", errInvalidCallback
	}
	var claims jwt.RegisteredClaims
	_, err = jwt.ParseWithClaims(fields[1], &claims, func(*jwt.Token) (any, error) {
		return []byte(creds.Secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(server.Hostname()), jwt.WithAudience(creds.BotID),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil || claims.ID == "" || len(claims.ID) > 128 || claims.IssuedAt == nil || claims.NotBefore == nil ||
		!claims.NotBefore.Equal(claims.IssuedAt.Time) || claims.ExpiresAt.Sub(claims.IssuedAt.Time) != jwtLifetime {
		return "", errInvalidCallback
	}
	return claims.ID, nil
}

func outboundToken(creds credentials) (string, error) {
	server, err := url.Parse(creds.ServerURL)
	if err != nil {
		return "", ErrInvalidConfig
	}
	now := time.Now()
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	// The SDK sends a JSON string for the outbound audience, and BotX sends
	// a JSON array for the inbound audience. Keep the outbound wire shape.
	payload := jwt.MapClaims{
		"iss": creds.BotID, "aud": server.Hostname(), "jti": hex.EncodeToString(nonce[:]),
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(jwtLifetime).Unix(), "version": 2,
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, payload).SignedString([]byte(creds.Secret))
}

func validUUID(s string) bool {
	id, err := util.ParseUUID(s)
	return err == nil && id.Valid && util.UUIDToString(id) == s && s != "00000000-0000-0000-0000-000000000000"
}

func normalizeServer(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.ForceQuery ||
		u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return "", ErrInvalidConfig
	}
	host := strings.ToLower(u.Hostname())
	if !strings.Contains(host, ".") || strings.HasSuffix(host, ".") || strings.HasSuffix(host, ".localhost") {
		return "", ErrInvalidConfig
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", ErrInvalidConfig
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", ErrInvalidConfig
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", ErrInvalidConfig
			}
		}
	}
	port := u.Port()
	if port == "" || port == "443" {
		return "https://" + host, nil
	}
	// CTS documents TCP 443 and 8000–8100 for BotX connections.
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 8000 || portNumber > 8100 || strconv.Itoa(portNumber) != port {
		return "", ErrInvalidConfig
	}
	return "https://" + net.JoinHostPort(host, port), nil
}

var disallowedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
}

func isPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, block := range disallowedNetworks {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

func privateCTSHosts(raw string) map[string]struct{} {
	hosts := make(map[string]struct{})
	for _, value := range strings.Split(raw, ",") {
		host := strings.ToLower(strings.TrimSpace(value))
		origin := "https://" + host
		normalized, err := normalizeServer(origin)
		if err == nil && normalized == origin && !strings.Contains(host, ":") {
			hosts[host] = struct{}{}
		}
	}
	return hosts
}

func canDialCTS(host string, ips []netip.Addr, privateHosts map[string]struct{}) bool {
	if len(ips) == 0 {
		return false
	}
	_, privateAllowed := privateHosts[strings.ToLower(host)]
	for _, ip := range ips {
		ip = ip.Unmap()
		// An operator-named corporate host can resolve to RFC1918 or ULA
		// addresses. Loopback, link-local and metadata addresses stay barred.
		if !isPublicIP(ip) && !(privateAllowed && ip.IsPrivate()) {
			return false
		}
	}
	return true
}

func newHTTPClient(allowedHosts string) *http.Client {
	privateHosts := privateCTSHosts(allowedHosts)
	transport := httptransport.CloneDefault().(*http.Transport)
	transport.Proxy = nil
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrUnavailable
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || !canDialCTS(host, ips, privateHosts) {
			return nil, ErrUnavailable
		}
		for _, ip := range ips {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, ErrUnavailable
	}
	return &http.Client{
		Transport: transport, Timeout: apiTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type botAPI struct {
	credentials credentials
	client      *http.Client
}

type botxResponse struct {
	Status string          `json:"status"`
	Reason string          `json:"reason"`
	Result json.RawMessage `json:"result"`
}

type botxHTTPError int

func (code botxHTTPError) Error() string { return fmt.Sprintf("BotX returned HTTP %d", code) }

type botxRateLimitError struct {
	retryAfter time.Duration
}

func (botxRateLimitError) Error() string { return "BotX rate limit reached" }

func botxRetryAfter(value string, now time.Time) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 31); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, at.Sub(now))
	}
	return time.Second
}

func (a botAPI) call(ctx context.Context, method, path string, body []byte) (json.RawMessage, error) {
	token, err := outboundToken(a.credentials)
	if err != nil {
		return nil, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, method, a.credentials.ServerURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		// Do not propagate transport URLs into logs or management responses.
		return nil, ErrUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests && method == http.MethodPost {
		return nil, botxRateLimitError{retryAfter: botxRetryAfter(res.Header.Get("Retry-After"), time.Now())}
	}
	if res.StatusCode != http.StatusOK {
		return nil, botxHTTPError(res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 {
		return nil, ErrUnavailable
	}
	var answer botxResponse
	if json.Unmarshal(raw, &answer) != nil {
		return nil, ErrUnavailable
	}
	if answer.Status == "error" {
		switch answer.Reason {
		case "chat_not_found", "bot_is_not_a_chat_member", "stealth_mode_disabled", "event_recipients_list_is_empty":
			return nil, errNotificationRejected
		}
	}
	if answer.Status != "ok" {
		return nil, ErrUnavailable
	}
	return answer.Result, nil
}

func (a botAPI) verify(ctx context.Context) (string, error) {
	result, err := a.call(ctx, http.MethodGet, "/api/v1/botx/bots/catalog", nil)
	if err == botxHTTPError(http.StatusUnauthorized) || err == botxHTTPError(http.StatusForbidden) {
		return "", ErrRejectedCredentials
	}
	if err != nil {
		return "", ErrUnavailable
	}
	var catalog struct {
		Bots []struct {
			ID   string `json:"user_huid"`
			Name string `json:"name"`
		} `json:"bots"`
	}
	if json.Unmarshal(result, &catalog) != nil || catalog.Bots == nil {
		return "", ErrUnavailable
	}
	for _, bot := range catalog.Bots {
		if bot.ID == a.credentials.BotID {
			return bot.Name, nil
		}
	}
	// An administrator can hide a bot from the catalog.
	return "", nil
}

func (a botAPI) send(ctx context.Context, chatID, text string) (string, error) {
	type notification struct {
		Status string `json:"status"`
		Body   string `json:"body"`
	}
	body, err := json.Marshal(struct {
		ChatID       string       `json:"group_chat_id"`
		Notification notification `json:"notification"`
	}{chatID, notification{"ok", text}})
	if err != nil {
		return "", err
	}
	result, err := a.call(ctx, http.MethodPost, "/api/v4/botx/notifications/direct/sync", body)
	if err != nil {
		return "", err
	}
	var reply struct {
		SyncID string `json:"sync_id"`
	}
	if json.Unmarshal(result, &reply) != nil || !validUUID(reply.SyncID) {
		return "", ErrUnavailable
	}
	return reply.SyncID, nil
}
