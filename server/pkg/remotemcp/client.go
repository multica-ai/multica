// Package remotemcp implements the security boundary shared by Remote MCP
// Plugin discovery and the daemon's task-scoped broker.
package remotemcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/pkg/httptransport"
)

const (
	MaxResponseBytes = 4 << 20
	ConnectTimeout   = 10 * time.Second
	CallTimeout      = 30 * time.Second
)

type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

func ValidatePublicHTTPSEndpoint(ctx context.Context, raw string, allowedHosts []string, resolver Resolver) (*url.URL, error) {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("parse endpoint: %w", err)
	}
	// An operator-named dev origin skips the public-internet requirement and
	// nothing else: the net: scope below still applies, so a Plugin still
	// cannot reach a destination the administrator did not consent to.
	if isDevOrigin(endpoint) {
		devHost := strings.ToLower(strings.TrimSuffix(endpoint.Hostname(), "."))
		if len(allowedHosts) > 0 && !hostAllowed(devHost, allowedHosts) {
			return nil, errors.New("endpoint host is outside the Plugin endpoint policy")
		}
		return endpoint, nil
	}
	if endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" || endpoint.RawQuery != "" {
		return nil, errors.New("endpoint must be a public HTTPS URL without userinfo, query, or fragment")
	}
	host := strings.ToLower(strings.TrimSuffix(endpoint.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil, errors.New("endpoint host is not public")
	}
	if len(allowedHosts) > 0 && !hostAllowed(host, allowedHosts) {
		return nil, errors.New("endpoint host is outside the Plugin endpoint policy")
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	addresses, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addresses) == 0 {
		return nil, fmt.Errorf("resolve endpoint host: %w", err)
	}
	for _, address := range addresses {
		if !isPublicAddress(address.Unmap()) {
			return nil, fmt.Errorf("endpoint host resolves to non-public address %s", address)
		}
	}
	return endpoint, nil
}

func hostAllowed(host string, policies []string) bool {
	for _, policy := range policies {
		policy = strings.ToLower(strings.TrimSuffix(policy, "."))
		if host == policy {
			return true
		}
		if strings.HasPrefix(policy, "*.") {
			suffix := strings.TrimPrefix(policy, "*")
			if strings.HasSuffix(host, suffix) && host != strings.TrimPrefix(suffix, ".") {
				return true
			}
		}
	}
	return false
}

// nonPublicEndpointPrefixes lists IANA special-purpose and IPv6 transition
// ranges that netip classifies as global unicast but must never be dialed as a
// public remote MCP or plugin hook endpoint.
var nonPublicEndpointPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	// IPv6 transition mechanisms can encapsulate a non-public IPv4 destination
	// in an address that netip treats as global unicast. Fail closed on these
	// ranges instead of letting loopback, RFC1918, or metadata slip through.
	netip.MustParsePrefix("::/96"),          // deprecated IPv4-compatible
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64 (RFC 8215)
	netip.MustParsePrefix("100::/64"),       // discard-only (RFC 6666)
	netip.MustParsePrefix("2001::/32"),      // Teredo (RFC 4380)
	netip.MustParsePrefix("2001:2::/48"),    // benchmarking (RFC 5180)
	netip.MustParsePrefix("2001:db8::/32"),  // documentation (RFC 3849)
	netip.MustParsePrefix("2001:10::/28"),   // deprecated ORCHID
	netip.MustParsePrefix("2001:20::/28"),   // ORCHIDv2 (RFC 7343)
	netip.MustParsePrefix("2002::/16"),      // 6to4 (RFC 3056)
	netip.MustParsePrefix("3fff::/20"),      // documentation (RFC 9637)
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// wellKnownNAT64Prefix (RFC 6052) carries an IPv4 address in its low 32 bits.
// IPv6-only clusters reach public IPv4 endpoints through it, so unwrap the
// embedded IPv4 address and apply the full IPv4 policy rather than blocking the
// whole prefix.
var wellKnownNAT64Prefix = netip.MustParsePrefix("64:ff9b::/96")

func isPublicAddress(address netip.Addr) bool {
	address = address.Unmap()
	// netip.Prefix.Contains never matches a zoned address, and a public
	// endpoint never carries an IPv6 zone identifier.
	if address.Zone() != "" {
		return false
	}
	if !address.IsValid() || address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsMulticast() || address.IsUnspecified() {
		return false
	}
	if wellKnownNAT64Prefix.Contains(address) {
		raw := address.As16()
		return isPublicAddress(netip.AddrFrom4([4]byte(raw[12:16])))
	}
	for _, prefix := range nonPublicEndpointPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return address.IsGlobalUnicast()
}

func NewSecureHTTPClient(endpoint *url.URL) *http.Client {
	// Decided once, here, rather than inside the dialer: the endpoint is fixed
	// for this client's lifetime, so a per-dial lookup could only differ if the
	// environment changed mid-task, and honouring that would be a way to widen
	// the guard after the connection was approved.
	devOrigin := isDevOrigin(endpoint)
	dialer := &net.Dialer{Timeout: ConnectTimeout, KeepAlive: 30 * time.Second}
	transport := httptransport.CloneDefault().(*http.Transport)
	transport.Proxy = nil
	if devOrigin {
		// Trust an extra CA for this origin, never skip verification: a plugin
		// author's local MCP server still presents a certificate.
		if config := devTLSConfig(); config != nil {
			transport.TLSClientConfig = config
		}
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(strings.TrimSuffix(host, "."), strings.TrimSuffix(endpoint.Hostname(), ".")) {
			return nil, errors.New("remote MCP redirect changed endpoint host")
		}
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(addresses) == 0 {
			return nil, fmt.Errorf("resolve endpoint host: %w", err)
		}
		for _, candidate := range addresses {
			candidate = candidate.Unmap()
			// The host pin above still holds for a dev origin, so a redirect
			// pointing somewhere else is refused either way. What this skips is
			// only "the address must be on the public internet".
			if !devOrigin && !isPublicAddress(candidate) {
				return nil, errors.New("remote MCP endpoint resolved to a non-public address")
			}
			connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.String(), port))
			if dialErr == nil {
				return connection, nil
			}
		}
		return nil, errors.New("connect to remote MCP endpoint failed")
	}
	return &http.Client{
		Timeout:   CallTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("remote MCP redirects are not allowed")
		},
	}
}

// ErrResponseTooLarge reports a remote MCP answer over MaxResponseBytes.
var ErrResponseTooLarge = errors.New("remote MCP response exceeds size limit")

// StatusError is a non-2xx HTTP answer from a remote MCP endpoint.
type StatusError struct {
	Code int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("remote MCP returned HTTP %d", e.Code)
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type discoveredTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// SupportedProtocolVersions is the MCP protocol revisions this build speaks,
// most preferred first. Discover offers the first and accepts any of them.
func SupportedProtocolVersions() []string {
	return []string{"2025-03-26", "2024-11-05"}
}

func Discover(ctx context.Context, rawEndpoint string, allowedHosts, protocolVersions []string, headers http.Header) ([]Tool, string, error) {
	endpoint, err := ValidatePublicHTTPSEndpoint(ctx, rawEndpoint, allowedHosts, nil)
	if err != nil {
		return nil, "", err
	}
	client := NewSecureHTTPClient(endpoint)
	sessionID := ""
	// An empty list means "whatever this build supports", not "nothing is
	// acceptable". The response is checked against this same slice further
	// down, so leaving it empty rejected every server that answered correctly —
	// which is exactly what it did to the first plugin that used this path.
	if len(protocolVersions) == 0 {
		protocolVersions = SupportedProtocolVersions()
	}
	protocolVersion := protocolVersions[0]
	initialize := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "multica-plugin-review", "version": "1"},
		},
	}
	initializeResponse, responseHeaders, err := call(ctx, client, endpoint, headers, sessionID, initialize)
	if err != nil {
		return nil, "", fmt.Errorf("initialize remote MCP: %w", err)
	}
	sessionID = responseHeaders.Get("Mcp-Session-Id")
	var initialized struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(initializeResponse.Result, &initialized); err != nil || !containsString(protocolVersions, initialized.ProtocolVersion) {
		return nil, "", fmt.Errorf("remote MCP negotiated unsupported protocol version %q", initialized.ProtocolVersion)
	}
	if err := notify(ctx, client, endpoint, headers, sessionID, map[string]any{
		"jsonrpc": "2.0", "method": "notifications/initialized", "params": map[string]any{},
	}); err != nil {
		return nil, "", fmt.Errorf("confirm remote MCP initialization: %w", err)
	}
	toolsResponse, _, err := call(ctx, client, endpoint, headers, sessionID, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{},
	})
	if err != nil {
		return nil, "", fmt.Errorf("list remote MCP tools: %w", err)
	}
	var result struct {
		Tools []discoveredTool `json:"tools"`
	}
	if err := json.Unmarshal(toolsResponse.Result, &result); err != nil {
		return nil, "", fmt.Errorf("decode tools/list result: %w", err)
	}
	tools := make([]Tool, 0, len(result.Tools))
	seen := map[string]bool{}
	for _, tool := range result.Tools {
		if strings.TrimSpace(tool.Name) == "" || seen[tool.Name] {
			return nil, "", errors.New("remote MCP returned an invalid or duplicate tool name")
		}
		seen[tool.Name] = true
		canonical, err := CanonicalInputSchema(tool.InputSchema)
		if err != nil {
			return nil, "", fmt.Errorf("tool %q input schema: %w", tool.Name, err)
		}
		tools = append(tools, Tool{
			Name: tool.Name, Description: tool.Description, InputSchema: canonical,
			SchemaDigest: DigestBytes(canonical),
		})
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	digest, err := ToolSetDigest(tools)
	if err != nil {
		return nil, "", err
	}
	return tools, digest, nil
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func notify(ctx context.Context, client *http.Client, endpoint *url.URL, headers http.Header, sessionID string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	for key, values := range headers {
		for _, value := range values {
			request.Header.Add(key, value)
		}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		request.Header.Set("Mcp-Session-Id", sessionID)
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return &StatusError{Code: response.StatusCode}
	}
	written, err := io.Copy(io.Discard, io.LimitReader(response.Body, MaxResponseBytes+1))
	if err != nil {
		return err
	}
	if written > MaxResponseBytes {
		return ErrResponseTooLarge
	}
	return nil
}

func call(ctx context.Context, client *http.Client, endpoint *url.URL, headers http.Header, sessionID string, payload any) (rpcResponse, http.Header, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return rpcResponse{}, nil, err
	}
	var outgoing struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal(body, &outgoing)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return rpcResponse{}, nil, err
	}
	for key, values := range headers {
		for _, value := range values {
			request.Header.Add(key, value)
		}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		request.Header.Set("Mcp-Session-Id", sessionID)
	}
	response, err := client.Do(request)
	if err != nil {
		return rpcResponse{}, nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return rpcResponse{}, response.Header, &StatusError{Code: response.StatusCode}
	}
	raw, err := ReadResponse(response, outgoing.ID)
	if err != nil {
		return rpcResponse{}, response.Header, err
	}
	var decoded rpcResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return rpcResponse{}, response.Header, fmt.Errorf("decode JSON-RPC response: %w", err)
	}
	if decoded.Error != nil {
		return rpcResponse{}, response.Header, fmt.Errorf("remote MCP error %d: %s", decoded.Error.Code, decoded.Error.Message)
	}
	return decoded, response.Header, nil
}

// ReadResponse reads the JSON-RPC response to requestID from a 2xx remote MCP
// answer, either a plain JSON body or a Streamable HTTP SSE stream. On a
// stream it returns as soon as the matching event is complete, because the
// server may keep the connection open afterwards.
func ReadResponse(response *http.Response, requestID json.RawMessage) ([]byte, error) {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Type"))), "text/event-stream") {
		return readSSEResponse(response.Body, requestID)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxResponseBytes {
		return nil, ErrResponseTooLarge
	}
	return raw, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// readSSEResponse dispatches SSE events per the WHATWG framing and returns the
// first JSON-RPC response that answers requestID, looking inside batched
// events too. Notifications, server requests, other event types and responses
// to other IDs are skipped; data that is not a JSON-RPC message is an error.
func readSSEResponse(r io.Reader, requestID json.RawMessage) ([]byte, error) {
	wantID := bytes.TrimSpace(requestID)
	if isNullJSON(wantID) {
		wantID = nil
	}
	cr := &countingReader{r: io.LimitReader(r, MaxResponseBytes+1)}
	scanner := bufio.NewScanner(cr)
	scanner.Buffer(make([]byte, 4096), MaxResponseBytes+1)
	scanner.Split(scanSSELines())

	var (
		eventType   string
		dataLines   [][]byte
		sawInvalid  bool
		sawResponse bool
	)
	match := func(payload []byte) bool {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(payload, &msg); err != nil {
			sawInvalid = true
			return false
		}
		if msg.Method != "" {
			return false
		}
		if len(msg.Result) == 0 && len(msg.Error) == 0 {
			sawInvalid = true
			return false
		}
		if len(wantID) > 0 && !sameJSONRPCID(msg.ID, wantID) && !(isNullJSON(msg.ID) && len(bytes.TrimSpace(msg.Error)) > 0) {
			sawResponse = true
			return false
		}
		return true
	}
	dispatch := func() ([]byte, bool) {
		defer func() {
			eventType = ""
			dataLines = nil
		}()
		if len(dataLines) == 0 || (eventType != "" && eventType != "message") {
			return nil, false
		}
		payload := bytes.TrimSpace(bytes.Join(dataLines, []byte("\n")))
		if len(payload) == 0 {
			return nil, false
		}
		if payload[0] != '[' {
			return payload, match(payload)
		}
		// Protocol 2025-03-26 allows one event to carry a JSON-RPC batch.
		var batch []json.RawMessage
		if err := json.Unmarshal(payload, &batch); err != nil {
			sawInvalid = true
			return nil, false
		}
		for _, item := range batch {
			if item = bytes.TrimSpace(item); match(item) {
				return item, true
			}
		}
		return nil, false
	}

	for scanner.Scan() {
		if cr.n > MaxResponseBytes {
			return nil, ErrResponseTooLarge
		}
		line := scanner.Text()
		if line == "" {
			if payload, ok := dispatch(); ok {
				return payload, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			eventType = value
		case "data":
			dataLines = append(dataLines, []byte(value))
		}
	}
	if cr.n > MaxResponseBytes || errors.Is(scanner.Err(), bufio.ErrTooLong) {
		return nil, ErrResponseTooLarge
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if payload, ok := dispatch(); ok {
		return payload, nil
	}
	if sawInvalid {
		return nil, errors.New("remote MCP SSE response contained invalid JSON-RPC data")
	}
	if sawResponse {
		return nil, errors.New("remote MCP SSE response contained no matching JSON-RPC response")
	}
	return nil, errors.New("remote MCP SSE response contained no data")
}

// scanSSELines splits SSE lines on CRLF, LF or a lone CR. A CR is a line end
// on its own, so a stream left open after "\r\r" still dispatches; a LF that
// follows it is dropped when it arrives.
func scanSSELines() bufio.SplitFunc {
	afterCR := false
	return func(data []byte, atEOF bool) (int, []byte, error) {
		skip := 0
		if afterCR && len(data) > 0 {
			afterCR = false
			if data[0] == '\n' {
				skip = 1
			}
		}
		if i := bytes.IndexAny(data[skip:], "\r\n"); i >= 0 {
			end := skip + i
			afterCR = data[end] == '\r'
			return end + 1, data[skip:end], nil
		}
		if atEOF && len(data) > skip {
			return len(data), data[skip:], nil
		}
		return skip, nil, nil
	}
}

func isNullJSON(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func sameJSONRPCID(a, b json.RawMessage) bool {
	a = bytes.TrimSpace(a)
	b = bytes.TrimSpace(b)
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	if bytes.Equal(a, b) {
		return true
	}
	var av, bv any
	if err := json.Unmarshal(a, &av); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &bv); err != nil {
		return false
	}
	switch lhs := av.(type) {
	case string:
		rhs, ok := bv.(string)
		return ok && lhs == rhs
	case float64:
		rhs, ok := bv.(float64)
		return ok && lhs == rhs
	default:
		return false
	}
}

// CanonicalInputSchema is the one normalization approval digests are computed
// over; discovery and the daemon broker must share it. Omitted means any object.
func CanonicalInputSchema(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{"type":"object"}`)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(value)
	return json.RawMessage(canonical), err
}

func ToolSetDigest(tools []Tool) (string, error) {
	copyTools := append([]Tool(nil), tools...)
	for i := range copyTools {
		canonical, err := CanonicalInputSchema(copyTools[i].InputSchema)
		if err != nil {
			return "", fmt.Errorf("tool %q input schema: %w", copyTools[i].Name, err)
		}
		copyTools[i].InputSchema = canonical
	}
	sort.Slice(copyTools, func(i, j int) bool { return copyTools[i].Name < copyTools[j].Name })
	raw, err := json.Marshal(copyTools)
	if err != nil {
		return "", err
	}
	return DigestBytes(raw), nil
}
