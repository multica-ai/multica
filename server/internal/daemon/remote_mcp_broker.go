package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

const (
	remoteMCPMaxRequestBytes = 1 << 20
	remoteMCPMaxCalls        = 256
	remoteMCPMaxConcurrency  = 8
)

type remoteMCPBrokerSet struct {
	servers   []*http.Server
	listeners []net.Listener
	once      sync.Once
}

type remoteMCPCredentialResolver func(context.Context, string) (http.Header, error)

func (set *remoteMCPBrokerSet) Close() {
	if set == nil {
		return
	}
	set.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		for _, server := range set.servers {
			_ = server.Shutdown(ctx)
		}
		for _, listener := range set.listeners {
			_ = listener.Close()
		}
	})
}

type preparedRemoteMCPHandler struct {
	serverName string
	connection remotemcp.Connection
	proxy      *remoteMCPProxy
}

// validateRemoteMCPEndpointSyntax checks URL shape and allowed-host policy
// purely locally (without DNS resolution or network I/O) so optional Remote MCP
// connections never block turn startup when offline. Actual dials still enforce
// full DNS + public-IP SSRF checks via remotemcp.ValidatePublicHTTPSEndpoint
// and remotemcp.NewSecureHTTPClient.
func validateRemoteMCPEndpointSyntax(raw string, allowedHosts []string) (*url.URL, error) {
	var errNoLookup = errors.New("offline syntax check")
	// Passing a stub resolver lets ValidatePublicHTTPSEndpoint run its exact
	// dev-origin, scheme, userinfo, query/fragment, localhost, and allowlist
	// rules without performing any DNS I/O; we stop right at LookupIPAddr.
	stub := offlineNoopResolver{err: errNoLookup}
	u, err := remotemcp.ValidatePublicHTTPSEndpoint(context.Background(), raw, allowedHosts, stub)
	if err == nil {
		return u, nil
	}
	if errors.Is(err, errNoLookup) {
		return url.Parse(strings.TrimSpace(raw))
	}
	return nil, err
}

type offlineNoopResolver struct{ err error }

func (r offlineNoopResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return nil, r.err
}

// prepareTaskRemoteMCPHandlers validates and builds per-connection Remote MCP
// handlers without opening dedicated per-task TCP listeners.
//
// When cache is provided (the daemon session proxy path):
//   - Optional connections (FailurePolicy == "optional") do zero network or DNS
//     I/O at turn startup; only local URL/host policy syntax is checked, and
//     credential resolution, DNS validation, and pinned-tool discovery run
//     lazily on the first actual runtime MCP call (degrading cleanly to a
//     JSON-RPC error if unreachable).
//   - Required connections still validate at startup, skipping redundant
//     external Discover() and DNS round-trips while the cache entry is fresh.
func prepareTaskRemoteMCPHandlers(
	setupCtx context.Context,
	taskID, provider string,
	connections []remotemcp.Connection,
	resolveCredential remoteMCPCredentialResolver,
	cache *remoteMCPDiscoveryCache,
	logger *slog.Logger,
) ([]preparedRemoteMCPHandler, []string, error) {
	if len(connections) == 0 {
		return nil, nil, nil
	}
	handlers := make([]preparedRemoteMCPHandler, 0, len(connections))
	diagnostics := make([]string, 0)
	for _, connection := range connections {
		if !providerSupportsRemoteMCPBroker(provider) {
			message := fmt.Sprintf("Remote MCP %s is incompatible with provider %s", connection.ContributionKey, provider)
			if connection.FailurePolicy == "optional" {
				diagnostics = append(diagnostics, message)
				continue
			}
			return nil, diagnostics, errors.New(message)
		}
		if connection.CredentialHeader != "" && resolveCredential == nil {
			message := fmt.Sprintf("Remote MCP %s credential resolver is unavailable", connection.ContributionKey)
			if connection.FailurePolicy == "optional" {
				diagnostics = append(diagnostics, message)
				continue
			}
			return nil, diagnostics, errors.New(message)
		}

		// Optional connections routed through the daemon session proxy defer
		// ALL network I/O (credential fetch, DNS lookup, Discover) to first
		// real use so offline/flaky optional services never stall or fail turns.
		if cache != nil && connection.FailurePolicy == "optional" {
			parsedEndpoint, syntaxErr := validateRemoteMCPEndpointSyntax(connection.Endpoint, connection.EndpointAllowedHosts)
			if syntaxErr != nil {
				diagnostics = append(diagnostics, fmt.Sprintf("Remote MCP %s failed endpoint policy check: %v", connection.ContributionKey, syntaxErr))
				continue
			}
			proxy := &remoteMCPProxy{
				taskID:            taskID,
				connection:        connection,
				endpoint:          parsedEndpoint,
				resolveCredential: resolveCredential,
				semaphore:         make(chan struct{}, remoteMCPMaxConcurrency),
				logger:            logger,
				lazyInit:          true,
				discoveryCache:    cache,
			}
			handlers = append(handlers, preparedRemoteMCPHandler{
				serverName: remoteMCPServerName(connection),
				connection: connection,
				proxy:      proxy,
			})
			continue
		}

		headers := make(http.Header)
		if connection.CredentialHeader != "" && resolveCredential != nil {
			resolvedHeaders, resolveErr := resolveCredential(setupCtx, connection.ContributionID)
			if resolveErr != nil {
				message := fmt.Sprintf("Remote MCP %s credential is unavailable", connection.ContributionKey)
				if connection.FailurePolicy == "optional" {
					diagnostics = append(diagnostics, message)
					continue
				}
				return nil, diagnostics, fmt.Errorf("%s: %w", message, resolveErr)
			}
			headers = resolvedHeaders
		}
		cacheKey := remoteMCPDiscoveryCacheKey(connection, headers)
		var endpoint *url.URL
		if cache.IsFresh(cacheKey) {
			var syntaxErr error
			endpoint, syntaxErr = validateRemoteMCPEndpointSyntax(connection.Endpoint, connection.EndpointAllowedHosts)
			if syntaxErr != nil {
				if connection.FailurePolicy == "optional" {
					diagnostics = append(diagnostics, fmt.Sprintf("Remote MCP %s failed endpoint validation", connection.ContributionKey))
					continue
				}
				return nil, diagnostics, syntaxErr
			}
		} else {
			discovered, _, err := remotemcp.Discover(setupCtx, connection.Endpoint, connection.EndpointAllowedHosts, connection.ProtocolVersions, headers)
			if err == nil {
				err = validatePinnedRemoteMCPTools(connection.ApprovedTools, discovered)
			}
			if err != nil {
				message := fmt.Sprintf("Remote MCP %s failed startup validation", connection.ContributionKey)
				if connection.FailurePolicy == "optional" {
					diagnostics = append(diagnostics, message)
					continue
				}
				return nil, diagnostics, fmt.Errorf("%s: %w", message, err)
			}
			endpoint, err = remotemcp.ValidatePublicHTTPSEndpoint(setupCtx, connection.Endpoint, connection.EndpointAllowedHosts, nil)
			if err != nil {
				if connection.FailurePolicy == "optional" {
					diagnostics = append(diagnostics, fmt.Sprintf("Remote MCP %s failed endpoint validation", connection.ContributionKey))
					continue
				}
				return nil, diagnostics, err
			}
			cache.MarkVerified(cacheKey)
		}
		proxy := &remoteMCPProxy{
			taskID: taskID, connection: connection, endpoint: endpoint,
			client: remotemcp.NewSecureHTTPClient(endpoint), credentialHeaders: headers,
			resolveCredential: resolveCredential,
			semaphore:         make(chan struct{}, remoteMCPMaxConcurrency), logger: logger,
		}
		handlers = append(handlers, preparedRemoteMCPHandler{
			serverName: remoteMCPServerName(connection),
			connection: connection,
			proxy:      proxy,
		})
	}
	return handlers, diagnostics, nil
}

func startTaskRemoteMCPBrokers(setupCtx, lifetimeCtx context.Context, taskID, provider string, connections []remotemcp.Connection, resolveCredential remoteMCPCredentialResolver, logger *slog.Logger) (json.RawMessage, []string, *remoteMCPBrokerSet, error) {
	prepared, diagnostics, err := prepareTaskRemoteMCPHandlers(setupCtx, taskID, provider, connections, resolveCredential, nil, logger)
	if err != nil || len(prepared) == 0 {
		return nil, diagnostics, nil, err
	}
	set := &remoteMCPBrokerSet{}
	servers := map[string]any{}
	for _, item := range prepared {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			set.Close()
			return nil, diagnostics, nil, fmt.Errorf("listen for Remote MCP broker: %w", err)
		}
		pathToken, err := randomBrokerToken()
		if err != nil {
			_ = listener.Close()
			set.Close()
			return nil, diagnostics, nil, err
		}
		item.proxy.path = "/" + pathToken
		server := &http.Server{Handler: item.proxy, ReadHeaderTimeout: 5 * time.Second}
		set.servers = append(set.servers, server)
		set.listeners = append(set.listeners, listener)
		go func(srv *http.Server, ln net.Listener, key string) {
			if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && logger != nil {
				logger.Warn("Remote MCP broker stopped unexpectedly", "task_id", taskID, "contribution", key, "error", serveErr)
			}
		}(server, listener, item.connection.ContributionKey)
		servers[item.serverName] = map[string]any{
			"type": "http",
			"url":  "http://" + listener.Addr().String() + item.proxy.path,
		}
	}
	if len(servers) == 0 {
		set.Close()
		return nil, diagnostics, nil, nil
	}
	go func() {
		<-lifetimeCtx.Done()
		set.Close()
	}()
	raw, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		set.Close()
		return nil, diagnostics, nil, err
	}
	return raw, diagnostics, set, nil
}

func providerSupportsRemoteMCPBroker(provider string) bool {
	switch provider {
	case "codex", "claude", "hermes", "qoder", "areal", "mcode":
		return true
	default:
		return false
	}
}

func validatePinnedRemoteMCPTools(approved, discovered []remotemcp.Tool) error {
	available := make(map[string]remotemcp.Tool, len(discovered))
	for _, tool := range discovered {
		available[tool.Name] = tool
	}
	for _, pinned := range approved {
		current, ok := available[pinned.Name]
		if !ok {
			return fmt.Errorf("approved tool %q is missing", pinned.Name)
		}
		if current.SchemaDigest != pinned.SchemaDigest {
			return fmt.Errorf("approved tool %q schema drifted", pinned.Name)
		}
	}
	return nil
}

func randomBrokerToken() (string, error) {
	value := make([]byte, 24)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func remoteMCPServerName(connection remotemcp.Connection) string {
	name := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.ToLower(connection.ContributionKey))
	// Plugin contribution IDs share a colon-delimited prefix. Hash the complete
	// identity so the provider name is safe and different installations stay distinct.
	digest := sha256.Sum256([]byte(connection.ContributionID))
	suffix := hex.EncodeToString(digest[:8])
	return "plugin-" + name + "-" + suffix
}

type remoteMCPProxy struct {
	taskID            string
	connection        remotemcp.Connection
	endpoint          *url.URL
	client            *http.Client
	credentialHeaders http.Header
	resolveCredential remoteMCPCredentialResolver
	path              string
	semaphore         chan struct{}
	calls             atomic.Int64
	logger            *slog.Logger

	lazyInit       bool
	discoveryCache *remoteMCPDiscoveryCache
	initMu         sync.Mutex
	initialized    bool
}

func (proxy *remoteMCPProxy) ensureLazyReady(ctx context.Context) (code int, msg string, resultClass string) {
	if !proxy.lazyInit {
		return 0, "", ""
	}
	proxy.initMu.Lock()
	defer proxy.initMu.Unlock()
	if proxy.initialized {
		return 0, "", ""
	}

	headers := make(http.Header)
	if proxy.connection.CredentialHeader != "" && proxy.resolveCredential != nil {
		resolved, err := proxy.resolveCredential(ctx, proxy.connection.ContributionID)
		if err != nil {
			return -32005, "Remote MCP credential is revoked or unavailable", "credential_revoked"
		}
		headers = resolved
	}
	endpoint, err := remotemcp.ValidatePublicHTTPSEndpoint(ctx, proxy.connection.Endpoint, proxy.connection.EndpointAllowedHosts, nil)
	if err != nil {
		return -32000, "Remote MCP service is unavailable", "remote_error"
	}
	cacheKey := remoteMCPDiscoveryCacheKey(proxy.connection, headers)
	if !proxy.discoveryCache.IsFresh(cacheKey) {
		discovered, _, err := remotemcp.Discover(ctx, proxy.connection.Endpoint, proxy.connection.EndpointAllowedHosts, proxy.connection.ProtocolVersions, headers)
		if err != nil {
			return -32000, "Remote MCP service is unavailable", "remote_error"
		}
		if err := validatePinnedRemoteMCPTools(proxy.connection.ApprovedTools, discovered); err != nil {
			return -32004, "Remote MCP tool schema changed and requires review", "schema_drift"
		}
		proxy.discoveryCache.MarkVerified(cacheKey)
	}
	proxy.endpoint = endpoint
	proxy.client = remotemcp.NewSecureHTTPClient(endpoint)
	proxy.credentialHeaders = headers
	proxy.initialized = true
	return 0, "", ""
}

type remoteMCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func (proxy *remoteMCPProxy) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	started := time.Now()
	toolName := ""
	resultClass := "rejected"
	defer func() {
		if proxy.logger != nil {
			proxy.logger.Info("Remote MCP broker call",
				"task_id", proxy.taskID,
				"installation_id", proxy.connection.InstallationID,
				"contribution", proxy.connection.ContributionKey,
				"tool", toolName,
				"duration_ms", time.Since(started).Milliseconds(),
				"result_class", resultClass,
			)
		}
	}()
	if (proxy.path != "" && request.URL.Path != proxy.path) || request.Method != http.MethodPost {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if proxy.calls.Add(1) > remoteMCPMaxCalls {
		writeRemoteMCPError(w, nil, -32002, "Remote MCP task call limit exceeded")
		return
	}
	select {
	case proxy.semaphore <- struct{}{}:
		defer func() { <-proxy.semaphore }()
	default:
		writeRemoteMCPError(w, nil, -32003, "Remote MCP concurrency limit exceeded")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(request.Body, remoteMCPMaxRequestBytes+1))
	if err != nil || len(raw) > remoteMCPMaxRequestBytes {
		writeRemoteMCPError(w, nil, -32600, "Remote MCP request is invalid")
		return
	}
	var rpcRequest remoteMCPRequest
	// A null id could match any response on a shared SSE stream; MCP forbids it.
	if err := json.Unmarshal(raw, &rpcRequest); err != nil || rpcRequest.JSONRPC != "2.0" || bytes.Equal(bytes.TrimSpace(rpcRequest.ID), []byte("null")) {
		writeRemoteMCPError(w, rpcRequest.ID, -32600, "Remote MCP request is invalid")
		return
	}
	if !allowedRemoteMCPMethod(rpcRequest.Method) {
		writeRemoteMCPError(w, rpcRequest.ID, -32601, "Only approved Remote MCP tools are available")
		return
	}
	if rpcRequest.Method == "tools/call" {
		var params struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rpcRequest.Params, &params); err != nil || !proxy.toolApproved(params.Name) {
			writeRemoteMCPError(w, rpcRequest.ID, -32602, "Remote MCP tool is not approved")
			return
		}
		toolName = params.Name
	}
	if code, msg, cls := proxy.ensureLazyReady(request.Context()); code != 0 {
		resultClass = cls
		writeRemoteMCPError(w, rpcRequest.ID, code, msg)
		return
	}
	upstream, err := http.NewRequestWithContext(request.Context(), http.MethodPost, proxy.endpoint.String(), bytes.NewReader(raw))
	if err != nil {
		writeRemoteMCPError(w, rpcRequest.ID, -32603, "Remote MCP request failed")
		return
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Accept", "application/json, text/event-stream")
	for _, header := range []string{"Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-ID"} {
		if value := request.Header.Get(header); value != "" {
			upstream.Header.Set(header, value)
		}
	}
	credentialHeaders := proxy.credentialHeaders
	if proxy.connection.CredentialHeader != "" && proxy.resolveCredential != nil {
		credentialHeaders, err = proxy.resolveCredential(request.Context(), proxy.connection.ContributionID)
		if err != nil {
			resultClass = "credential_revoked"
			writeRemoteMCPError(w, rpcRequest.ID, -32005, "Remote MCP credential is revoked or unavailable")
			return
		}
	}
	for key, values := range credentialHeaders {
		for _, value := range values {
			upstream.Header.Add(key, value)
		}
	}
	response, err := proxy.client.Do(upstream)
	if err != nil {
		resultClass = "remote_error"
		writeRemoteMCPError(w, rpcRequest.ID, -32000, "Remote MCP service is unavailable")
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		resultClass = "remote_error"
		writeRemoteMCPError(w, rpcRequest.ID, -32000, "Remote MCP service returned an error")
		return
	}
	var responseBody []byte
	isSSE := strings.HasPrefix(strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Type"))), "text/event-stream")
	decodedSSE := len(bytes.TrimSpace(rpcRequest.ID)) > 0 && isSSE
	if rpcRequest.Method == "tools/list" || decodedSSE {
		// Decode while reading: an SSE stream may stay open after the response.
		responseBody, err = remotemcp.ReadResponse(response, rpcRequest.ID)
	} else {
		responseBody, err = io.ReadAll(io.LimitReader(response.Body, remotemcp.MaxResponseBytes+1))
		if err == nil && len(responseBody) > remotemcp.MaxResponseBytes {
			err = remotemcp.ErrResponseTooLarge
		}
	}
	if errors.Is(err, remotemcp.ErrResponseTooLarge) {
		resultClass = "remote_error"
		writeRemoteMCPError(w, rpcRequest.ID, -32001, "Remote MCP response exceeded the allowed limit")
		return
	}
	if err != nil {
		resultClass = "remote_error"
		writeRemoteMCPError(w, rpcRequest.ID, -32000, "Remote MCP service returned an invalid response")
		return
	}
	if rpcRequest.Method == "tools/list" {
		responseBody, err = proxy.filterToolsListResponse(responseBody)
		if err != nil {
			resultClass = "schema_drift"
			writeRemoteMCPError(w, rpcRequest.ID, -32004, "Remote MCP tool schema changed and requires review")
			return
		}
		w.Header().Set("Content-Type", "application/json")
	} else if decodedSSE {
		w.Header().Set("Content-Type", "application/json")
	} else if contentType := response.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	for _, header := range []string{"Mcp-Session-Id", "Mcp-Protocol-Version"} {
		if value := response.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(responseBody)
	resultClass = "success"
}

func allowedRemoteMCPMethod(method string) bool {
	switch method {
	case "initialize", "notifications/initialized", "notifications/cancelled", "ping", "tools/list", "tools/call":
		return true
	default:
		return false
	}
}

func (proxy *remoteMCPProxy) toolApproved(name string) bool {
	for _, tool := range proxy.connection.ApprovedTools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func (proxy *remoteMCPProxy) filterToolsListResponse(raw []byte) ([]byte, error) {
	var response map[string]json.RawMessage
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(response["result"], &result); err != nil {
		return nil, err
	}
	var tools []struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		InputSchema json.RawMessage `json:"inputSchema"`
	}
	if err := json.Unmarshal(result["tools"], &tools); err != nil {
		return nil, err
	}
	byName := make(map[string]json.RawMessage, len(tools))
	for _, tool := range tools {
		canonical, err := remotemcp.CanonicalInputSchema(tool.InputSchema)
		if err != nil {
			return nil, err
		}
		byName[tool.Name] = canonical
	}
	pinned := append([]remotemcp.Tool(nil), proxy.connection.ApprovedTools...)
	sort.Slice(pinned, func(i, j int) bool { return pinned[i].Name < pinned[j].Name })
	filtered := make([]map[string]any, 0, len(pinned))
	for _, tool := range pinned {
		current, ok := byName[tool.Name]
		if !ok || remotemcp.DigestBytes(current) != tool.SchemaDigest {
			return nil, errors.New("tool schema drift")
		}
		filtered = append(filtered, map[string]any{
			"name": tool.Name, "description": tool.Description, "inputSchema": json.RawMessage(current),
		})
	}
	result["tools"], _ = json.Marshal(filtered)
	response["result"], _ = json.Marshal(result)
	return json.Marshal(response)
}

func writeRemoteMCPError(w http.ResponseWriter, id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message},
	})
}

// mergeTaskRemoteMCPConfig adds the overlay's mcpServers to base. Every other
// top-level key of base is kept as-is: an OpenCode agent may keep its own
// servers in the provider-native `mcp` container, which the OpenCode adapter
// reads alongside mcpServers.
func mergeTaskRemoteMCPConfig(base, overlay json.RawMessage) (json.RawMessage, error) {
	if len(overlay) == 0 {
		return base, nil
	}
	var overlayDocument struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(overlay, &overlayDocument); err != nil {
		return nil, err
	}
	baseDocument := map[string]json.RawMessage{}
	trimmed := bytes.TrimSpace(base)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &baseDocument); err != nil {
			return nil, err
		}
		if baseDocument == nil {
			baseDocument = map[string]json.RawMessage{}
		}
	}
	servers := map[string]json.RawMessage{}
	if raw, ok := baseDocument["mcpServers"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, err
		}
	}
	for name, server := range overlayDocument.MCPServers {
		servers[name] = server
	}
	encoded, err := json.Marshal(servers)
	if err != nil {
		return nil, err
	}
	baseDocument["mcpServers"] = encoded
	return json.Marshal(baseDocument)
}
