package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/pkg/remotemcp"
)

const (
	defaultSessionMCPProxyIdleTTL = 20 * time.Minute
	maxSessionMCPProxyBodyBytes   = 2 << 20 // 2 MiB; gateway caps at 1 MiB
	remoteMCPDiscoveryCacheTTL    = 10 * time.Minute
	remoteMCPDiscoveryCacheMax    = 256
)

var errSessionSlotBusy = errors.New("session MCP proxy: slot already bound to an active turn")

// sessionProcKey identifies one actual parked warm-pool process instance
// (provider + sessionID). Slots are NEVER shared by issue/chat scope across
// distinct fresh processes: a brand-new process always receives a brand-new
// slot token so a parked older process on the same issue can never reuse the
// new run's local MCP endpoint.
type sessionProcKey struct {
	Provider  string
	SessionID string
}

type sessionMCPRouteKind int

const (
	sessionMCPRouteAppsGateway sessionMCPRouteKind = iota + 1
	sessionMCPRouteHandler
)

type sessionMCPRoute struct {
	kind            sessionMCPRouteKind
	serverName      string
	upstreamURL     string
	upstreamHeaders map[string]string
	handler         http.Handler
}

type sessionMCPTurn struct {
	taskID string
	ctx    context.Context
	cancel context.CancelFunc
	routes map[string]sessionMCPRoute // routePath -> route
}

type sessionMCPSlot struct {
	token string

	mu        sync.RWMutex
	active    *sessionMCPTurn
	attached  *sessionProcKey
	idleTimer *time.Timer
	released  bool
}

// daemonSessionMCPProxy is a single daemon-level loopback HTTP proxy that
// decouples session-static Agent MCP configs from volatile per-task tokens and
// ephemeral per-task ports.
//
// Security & isolation invariants:
//   - Every fresh provider process receives its own unique random 256-bit slot
//     token. Only an actually parked warm-pool process resumed under its exact
//     (provider, sessionID) reuses its slot token.
//   - BindTurn fails closed (errSessionSlotBusy) if the slot already has an
//     active turn so overlapping runs never overwrite or cancel each other.
//   - UnbindTurn runs via ExecOptions.OnBeforePark BEFORE the process returns
//     to WarmSessionPool, clearing all credentials so idle processes fail closed
//     with 503.
//   - Evicting or closing a parked process in WarmSessionPool invokes
//     DetachSession, permanently destroying its slot token.
//   - Upstream requests reuse newAPITransport() so self-hosted MULTICA_CA_BUNDLE
//     and TLS settings match the main daemon API client.
type daemonSessionMCPProxy struct {
	mu             sync.Mutex
	persistent     bool
	idleTTL        time.Duration
	closed         bool
	listener       net.Listener
	server         *http.Server
	addr           string
	slotsByToken   map[string]*sessionMCPSlot
	sessionSlots   map[sessionProcKey]*sessionMCPSlot
	httpClient     *http.Client
	discoveryCache *remoteMCPDiscoveryCache
	logger         *slog.Logger
	now            func() time.Time
}

func newDaemonSessionMCPProxy(persistent bool, logger *slog.Logger) *daemonSessionMCPProxy {
	return &daemonSessionMCPProxy{
		persistent:     persistent,
		idleTTL:        defaultSessionMCPProxyIdleTTL,
		slotsByToken:   make(map[string]*sessionMCPSlot),
		sessionSlots:   make(map[sessionProcKey]*sessionMCPSlot),
		httpClient:     &http.Client{Timeout: 90 * time.Second, Transport: newAPITransport()},
		discoveryCache: newRemoteMCPDiscoveryCache(remoteMCPDiscoveryCacheTTL, remoteMCPDiscoveryCacheMax),
		logger:         logger,
		now:            time.Now,
	}
}

func (d *Daemon) ensureSessionMCPProxy() *daemonSessionMCPProxy {
	d.sessionMCPProxyMu.Lock()
	defer d.sessionMCPProxyMu.Unlock()
	if d.sessionMCPProxy == nil {
		d.sessionMCPProxy = newDaemonSessionMCPProxy(d.warmPool != nil, d.logger)
		if d.warmPool != nil {
			proxy := d.sessionMCPProxy
			d.warmPool.SetOnEvict(func(provider, sessionID string) {
				proxy.DetachSession(provider, sessionID)
			})
		}
	}
	return d.sessionMCPProxy
}

func (d *Daemon) closeSessionMCPProxy() {
	d.sessionMCPProxyMu.Lock()
	proxy := d.sessionMCPProxy
	d.sessionMCPProxy = nil
	d.sessionMCPProxyMu.Unlock()
	if proxy != nil {
		proxy.Close()
	}
}

func (p *daemonSessionMCPProxy) ensureStartedLocked() (string, error) {
	if p.closed {
		return "", errors.New("session MCP proxy closed")
	}
	if p.listener != nil && p.addr != "" {
		return p.addr, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen daemon session MCP proxy: %w", err)
	}
	srv := &http.Server{
		Handler:           p,
		ReadHeaderTimeout: 5 * time.Second,
	}
	p.listener = ln
	p.server = srv
	p.addr = ln.Addr().String()
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && p.logger != nil {
			p.logger.Warn("daemon session MCP proxy stopped unexpectedly", "error", serveErr)
		}
	}()
	return p.addr, nil
}

// Close shuts down the loopback listener and cancels every active turn binding.
func (p *daemonSessionMCPProxy) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	srv := p.server
	ln := p.listener
	p.server = nil
	p.listener = nil
	p.addr = ""
	slots := make([]*sessionMCPSlot, 0, len(p.slotsByToken))
	for tok, s := range p.slotsByToken {
		delete(p.slotsByToken, tok)
		slots = append(slots, s)
	}
	clear(p.sessionSlots)
	p.mu.Unlock()

	for _, slot := range slots {
		slot.mu.Lock()
		slot.released = true
		slot.attached = nil
		if slot.idleTimer != nil {
			slot.idleTimer.Stop()
			slot.idleTimer = nil
		}
		if slot.active != nil {
			slot.active.cancel()
			slot.active = nil
		}
		slot.mu.Unlock()
	}
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

func (p *daemonSessionMCPProxy) maybeStopEphemeralLocked() {
	if p.persistent || len(p.slotsByToken) > 0 || p.server == nil {
		return
	}
	srv := p.server
	ln := p.listener
	p.server = nil
	p.listener = nil
	p.addr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
		if ln != nil {
			_ = ln.Close()
		}
	}()
}

// PeekParkedSlot returns the proxy address and existing idle slot token
// attached to a parked warm process for (provider, priorSessionID), WITHOUT
// activating or binding credentials on it and WITHOUT allocating a fresh slot.
// Backends use this to build the tentative fingerprint-matching MCP config,
// then activate the slot via BindTurn ONLY after WarmSessionPool.Acquire
// confirms that exact process was checked out.
func (p *daemonSessionMCPProxy) PeekParkedSlot(provider, priorSessionID string) (addr, slotToken string, ok bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	addr, err = p.ensureStartedLocked()
	if err != nil {
		return "", "", false, err
	}
	if provider == "" || priorSessionID == "" {
		return addr, "", false, nil
	}
	procKey := sessionProcKey{Provider: provider, SessionID: priorSessionID}
	existing, exists := p.sessionSlots[procKey]
	if !exists {
		return addr, "", false, nil
	}
	existing.mu.RLock()
	usable := !existing.released && existing.active == nil
	tok := existing.token
	existing.mu.RUnlock()
	if !usable {
		return addr, "", false, nil
	}
	return addr, tok, true, nil
}

// AcquireSlotForRun returns a local proxy address and slot token for one task
// run. When warmEligible is true and priorSessionID matches an idle slot
// already attached to a parked warm process, that exact slot is reused so
// WarmSessionPool fingerprints stay identical. Fresh runs (empty
// priorSessionID), non-warm runs, or runs whose target slot is currently busy
// with an overlapping task always receive a brand-new unique 256-bit slot.
func (p *daemonSessionMCPProxy) AcquireSlotForRun(provider, priorSessionID string, warmEligible bool) (addr, slotToken string, reused bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	addr, err = p.ensureStartedLocked()
	if err != nil {
		return "", "", false, err
	}
	if warmEligible && provider != "" && priorSessionID != "" {
		procKey := sessionProcKey{Provider: provider, SessionID: priorSessionID}
		if existing, ok := p.sessionSlots[procKey]; ok {
			existing.mu.Lock()
			if !existing.released && existing.active == nil {
				if existing.idleTimer != nil {
					existing.idleTimer.Stop()
					existing.idleTimer = nil
				}
				tok := existing.token
				existing.mu.Unlock()
				return addr, tok, true, nil
			}
			existing.mu.Unlock()
		}
	}

	token, err := p.newFreshSlotLocked()
	if err != nil {
		return "", "", false, err
	}
	return addr, token, false, nil
}

// AcquireFreshSlot always allocates a brand-new unique 256-bit slot token.
func (p *daemonSessionMCPProxy) AcquireFreshSlot() (addr, slotToken string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	addr, err = p.ensureStartedLocked()
	if err != nil {
		return "", "", err
	}
	token, err := p.newFreshSlotLocked()
	if err != nil {
		return "", "", err
	}
	return addr, token, nil
}

func (p *daemonSessionMCPProxy) newFreshSlotLocked() (string, error) {
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", fmt.Errorf("generate session proxy slot token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)
	p.slotsByToken[token] = &sessionMCPSlot{token: token}
	return token, nil
}

// BindTurn activates the route table for taskID on slotToken. It fails with
// errSessionSlotBusy rather than overwriting an overlapping live turn.
func (p *daemonSessionMCPProxy) BindTurn(
	lifetimeCtx context.Context,
	slotToken string,
	taskID string,
	routes map[string]sessionMCPRoute,
) (func(), error) {
	p.mu.Lock()
	slot, ok := p.slotsByToken[slotToken]
	p.mu.Unlock()
	if !ok {
		return nil, errors.New("session MCP proxy: unknown slot")
	}

	turnCtx, turnCancel := context.WithCancel(lifetimeCtx)
	turn := &sessionMCPTurn{
		taskID: taskID,
		ctx:    turnCtx,
		cancel: turnCancel,
		routes: maps.Clone(routes),
	}

	slot.mu.Lock()
	if slot.released {
		slot.mu.Unlock()
		turnCancel()
		return nil, errors.New("session MCP proxy: slot released")
	}
	if slot.active != nil {
		slot.mu.Unlock()
		turnCancel()
		return nil, errSessionSlotBusy
	}
	if slot.idleTimer != nil {
		slot.idleTimer.Stop()
		slot.idleTimer = nil
	}
	slot.active = turn
	slot.mu.Unlock()

	var once sync.Once
	unbind := func() {
		once.Do(func() {
			turnCancel()
			p.unbindTurn(slot, turn)
		})
	}
	stopWatch := context.AfterFunc(lifetimeCtx, unbind)
	return func() {
		stopWatch()
		unbind()
	}, nil
}

func (p *daemonSessionMCPProxy) unbindTurn(slot *sessionMCPSlot, target *sessionMCPTurn) {
	slot.mu.Lock()
	if slot.active != target {
		slot.mu.Unlock()
		return
	}
	slot.active = nil
	if slot.attached != nil && p.idleTTL > 0 {
		if slot.idleTimer != nil {
			slot.idleTimer.Stop()
		}
		slot.idleTimer = time.AfterFunc(p.idleTTL, func() {
			p.deleteSlotIfIdle(slot)
		})
	}
	slot.mu.Unlock()
}

// AttachParkedSession associates slotToken with a provider process that was
// just parked in WarmSessionPool under (provider, sessionID). Only a parked
// process keeps its slot alive for reuse; any previously attached idle slot
// for the same key is immediately destroyed.
func (p *daemonSessionMCPProxy) AttachParkedSession(slotToken, provider, sessionID string) {
	if p == nil || slotToken == "" || provider == "" || sessionID == "" {
		return
	}
	procKey := sessionProcKey{Provider: provider, SessionID: sessionID}

	p.mu.Lock()
	slot, ok := p.slotsByToken[slotToken]
	if !ok {
		p.mu.Unlock()
		return
	}
	var displaced *sessionMCPSlot
	if prev, hadPrev := p.sessionSlots[procKey]; hadPrev && prev != slot {
		displaced = prev
	}
	p.sessionSlots[procKey] = slot
	p.mu.Unlock()

	slot.mu.Lock()
	if !slot.released {
		keyCopy := procKey
		slot.attached = &keyCopy
		if slot.active == nil && p.idleTTL > 0 {
			if slot.idleTimer != nil {
				slot.idleTimer.Stop()
			}
			slot.idleTimer = time.AfterFunc(p.idleTTL, func() {
				p.deleteSlotIfIdle(slot)
			})
		}
	}
	slot.mu.Unlock()

	if displaced != nil {
		displaced.mu.Lock()
		if displaced.attached != nil && *displaced.attached == procKey {
			displaced.attached = nil
		}
		displaced.mu.Unlock()
		p.deleteSlotIfIdle(displaced)
	}
}

// ReleaseSlot destroys slotToken when its run did NOT park in WarmSessionPool.
// If slotToken is still active or attached to another session, this clears the
// attachment if it matches and deletes the slot once idle.
func (p *daemonSessionMCPProxy) ReleaseSlot(slotToken string) {
	if p == nil || slotToken == "" {
		return
	}
	p.mu.Lock()
	slot, ok := p.slotsByToken[slotToken]
	if !ok {
		p.mu.Unlock()
		return
	}
	slot.mu.Lock()
	if slot.active != nil {
		slot.active.cancel()
		slot.active = nil
	}
	if slot.idleTimer != nil {
		slot.idleTimer.Stop()
		slot.idleTimer = nil
	}
	if slot.attached != nil {
		if cur, exists := p.sessionSlots[*slot.attached]; exists && cur == slot {
			delete(p.sessionSlots, *slot.attached)
		}
		slot.attached = nil
	}
	slot.released = true
	slot.mu.Unlock()

	delete(p.slotsByToken, slotToken)
	p.maybeStopEphemeralLocked()
	p.mu.Unlock()
}

// DetachSession removes the (provider, sessionID) binding when WarmSessionPool
// evicts or closes that parked process. If no turn is actively using the slot,
// the slot token is destroyed immediately; if a fresh replacement turn is
// actively bound to it after a synchronous stale eviction, the session link is
// cleared and the caller will either re-attach or release it on turn end.
func (p *daemonSessionMCPProxy) DetachSession(provider, sessionID string) {
	if p == nil || provider == "" || sessionID == "" {
		return
	}
	procKey := sessionProcKey{Provider: provider, SessionID: sessionID}
	p.mu.Lock()
	slot, ok := p.sessionSlots[procKey]
	if !ok {
		p.mu.Unlock()
		return
	}
	delete(p.sessionSlots, procKey)
	p.mu.Unlock()

	slot.mu.Lock()
	if slot.attached != nil && *slot.attached == procKey {
		slot.attached = nil
	}
	slot.mu.Unlock()

	p.deleteSlotIfIdle(slot)
}

func (p *daemonSessionMCPProxy) deleteSlotIfIdle(slot *sessionMCPSlot) {
	p.mu.Lock()
	defer p.mu.Unlock()

	slot.mu.Lock()
	if slot.active != nil {
		slot.mu.Unlock()
		return
	}
	if slot.idleTimer != nil {
		slot.idleTimer.Stop()
		slot.idleTimer = nil
	}
	if slot.attached != nil {
		if cur, exists := p.sessionSlots[*slot.attached]; exists && cur == slot {
			delete(p.sessionSlots, *slot.attached)
		}
		slot.attached = nil
	}
	slot.released = true
	slot.mu.Unlock()

	if cur, ok := p.slotsByToken[slot.token]; ok && cur == slot {
		delete(p.slotsByToken, slot.token)
	}
	p.maybeStopEphemeralLocked()
}

func (p *daemonSessionMCPProxy) lookupSlot(token string) *sessionMCPSlot {
	if token == "" {
		return nil
	}
	p.mu.Lock()
	slot := p.slotsByToken[token]
	p.mu.Unlock()
	if slot == nil {
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(slot.token), []byte(token)) != 1 {
		return nil
	}
	return slot
}

func (p *daemonSessionMCPProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Expected path: /s/<slotToken>/<routePath...>
	rest, ok := strings.CutPrefix(r.URL.Path, "/s/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	slotToken, routePath, ok := strings.Cut(rest, "/")
	if !ok || slotToken == "" || routePath == "" {
		http.NotFound(w, r)
		return
	}
	slot := p.lookupSlot(slotToken)
	if slot == nil {
		http.NotFound(w, r)
		return
	}

	slot.mu.RLock()
	active := slot.active
	slot.mu.RUnlock()
	if active == nil || active.ctx.Err() != nil {
		http.Error(w, "session MCP proxy inactive", http.StatusServiceUnavailable)
		return
	}

	route, ok := active.routes[routePath]
	if !ok {
		http.NotFound(w, r)
		return
	}

	fwdCtx, fwdCancel := context.WithCancel(r.Context())
	defer fwdCancel()
	stopWatch := context.AfterFunc(active.ctx, fwdCancel)
	defer stopWatch()

	switch route.kind {
	case sessionMCPRouteHandler:
		route.handler.ServeHTTP(w, r.WithContext(fwdCtx))
	case sessionMCPRouteAppsGateway:
		p.forwardAppsGateway(w, r.WithContext(fwdCtx), active.taskID, route)
	default:
		http.Error(w, "unsupported session proxy route", http.StatusInternalServerError)
	}
}

func (p *daemonSessionMCPProxy) forwardAppsGateway(w http.ResponseWriter, r *http.Request, taskID string, route sessionMCPRoute) {
	switch r.Method {
	case http.MethodPost, http.MethodGet, http.MethodDelete:
	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var body io.Reader
	if r.Body != nil && r.Method == http.MethodPost {
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxSessionMCPProxyBodyBytes+1))
		if err != nil {
			http.Error(w, "failed to read request body", http.StatusBadRequest)
			return
		}
		if len(raw) > maxSessionMCPProxyBodyBytes {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(r.Context(), r.Method, route.upstreamURL, body)
	if err != nil {
		http.Error(w, "failed to construct upstream request", http.StatusInternalServerError)
		return
	}
	for _, hdr := range []string{"Content-Type", "Accept", "Accept-Language", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-ID"} {
		if v := r.Header.Get(hdr); v != "" {
			req.Header.Set(hdr, v)
		}
	}
	// Apply server-minted upstream headers last so client headers can never
	// forge or override the active turn's Authorization bearer token.
	for k, v := range route.upstreamHeaders {
		req.Header.Set(k, v)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		if p.logger != nil {
			p.logger.Warn("session MCP proxy forward failed", "task_id", taskID, "server", route.serverName, "error", err)
		}
		http.Error(w, "upstream MCP server unreachable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for _, hdr := range []string{"Content-Type", "Mcp-Session-Id", "Mcp-Protocol-Version"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, remotemcp.MaxResponseBytes))
}

type parsedHTTPMCPServerEntry struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Command json.RawMessage   `json:"command"`
	Headers map[string]string `json:"headers"`
}

// hasNonEmptyJSONCommand handles both stdio string commands ("npx") and
// OpenCode array commands (["npx", "-y", "..."]) without failing JSON decode
// on sibling entries.
func hasNonEmptyJSONCommand(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var asStr string
	if err := json.Unmarshal(trimmed, &asStr); err == nil {
		return strings.TrimSpace(asStr) != ""
	}
	var asSlice []string
	if err := json.Unmarshal(trimmed, &asSlice); err == nil {
		return len(asSlice) > 0
	}
	return true
}

func remoteAppRouteStateDigest(app runtimeapps.ConnectedApp, initiatorID string) string {
	h := sha256.New()
	write := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	status := "not_connected"
	if app.AccountStatus == "connected" {
		status = "connected"
	}
	write(status)
	write(app.AccountScope)
	write(app.Level)
	write(app.PolicyDigest)
	// When running against an older server that omits PolicyDigest, still
	// distinguish personal accounts across distinct triggering users so a warm
	// process refreshes tools/list when the active user changes.
	if app.PolicyDigest == "" && app.AccountScope == connectedapps.ScopePersonal {
		write(initiatorID)
	}
	return status + "-" + hex.EncodeToString(h.Sum(nil))[:12]
}

func hasAppsOverlayHTTPServers(
	effectiveMcpConfig json.RawMessage,
	appsOverlayMerged bool,
	connectedApps []runtimeapps.ConnectedApp,
	serverBaseURL string,
) bool {
	if !appsOverlayMerged || len(bytes.TrimSpace(effectiveMcpConfig)) == 0 {
		return false
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(effectiveMcpConfig, &doc); err != nil || doc == nil {
		return false
	}
	rawServers, ok := doc["mcpServers"]
	if !ok || len(bytes.TrimSpace(rawServers)) == 0 || bytes.Equal(bytes.TrimSpace(rawServers), []byte("null")) {
		return false
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(rawServers, &servers); err != nil || len(servers) == 0 {
		return false
	}
	remoteNames := make(map[string]struct{})
	for _, app := range connectedApps {
		if app.Provider == connectedapps.RemoteProvider && app.ServerName != "" {
			remoteNames[app.ServerName] = struct{}{}
		}
	}
	gatewayPrefix := ""
	if base := strings.TrimRight(strings.TrimSpace(serverBaseURL), "/"); base != "" {
		gatewayPrefix = base + "/api/apps/mcp/"
	}
	for name, rawEntry := range servers {
		var entry parsedHTTPMCPServerEntry
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			continue
		}
		entryURL := strings.TrimSpace(entry.URL)
		if entryURL == "" || hasNonEmptyJSONCommand(entry.Command) {
			continue
		}
		if name == connectedapps.GatewayServerName {
			return true
		}
		if _, ok := remoteNames[name]; ok {
			return true
		}
		if gatewayPrefix != "" && strings.HasPrefix(entryURL, gatewayPrefix) {
			return true
		}
	}
	return false
}

// extractAppsOverlayProxyRoutes inspects effectiveMcpConfig entry-by-entry and
// rewrites Multica's Connected Apps gateway and direct remote-app HTTP entries
// to point at the daemon's local proxy URL, moving volatile per-task Bearer
// tokens out of the agent-facing MCP config and into routes.
func extractAppsOverlayProxyRoutes(
	effectiveMcpConfig json.RawMessage,
	appsOverlayMerged bool,
	connectedApps []runtimeapps.ConnectedApp,
	initiatorID string,
	serverBaseURL string,
	proxyAddr string,
	slotToken string,
	routes map[string]sessionMCPRoute,
) (json.RawMessage, bool, error) {
	if !appsOverlayMerged || len(bytes.TrimSpace(effectiveMcpConfig)) == 0 {
		return effectiveMcpConfig, false, nil
	}

	var doc map[string]json.RawMessage
	if err := json.Unmarshal(effectiveMcpConfig, &doc); err != nil || doc == nil {
		return effectiveMcpConfig, false, nil
	}
	rawServers, ok := doc["mcpServers"]
	if !ok || len(bytes.TrimSpace(rawServers)) == 0 || bytes.Equal(bytes.TrimSpace(rawServers), []byte("null")) {
		return effectiveMcpConfig, false, nil
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(rawServers, &servers); err != nil || len(servers) == 0 {
		return effectiveMcpConfig, false, nil
	}

	remoteApps := make(map[string]runtimeapps.ConnectedApp)
	for _, app := range connectedApps {
		if app.Provider == connectedapps.RemoteProvider && app.ServerName != "" {
			remoteApps[app.ServerName] = app
		}
	}
	gatewayPrefix := ""
	if base := strings.TrimRight(strings.TrimSpace(serverBaseURL), "/"); base != "" {
		gatewayPrefix = base + "/api/apps/mcp/"
	}

	rewritten := false
	for name, rawEntry := range servers {
		var entry parsedHTTPMCPServerEntry
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			continue
		}
		entryURL := strings.TrimSpace(entry.URL)
		if entryURL == "" || hasNonEmptyJSONCommand(entry.Command) {
			// User overrode the server with a stdio string/array command or non-HTTP entry.
			continue
		}
		isGateway := name == connectedapps.GatewayServerName
		remoteApp, isRemote := remoteApps[name]
		if !isGateway && !isRemote && gatewayPrefix != "" && strings.HasPrefix(entryURL, gatewayPrefix) {
			isRemote = true
			remoteApp = runtimeapps.ConnectedApp{
				Provider:      connectedapps.RemoteProvider,
				ServerName:    name,
				AccountStatus: "connected",
			}
		}
		if !isGateway && !isRemote {
			continue
		}
		var routePath string
		if isGateway {
			routePath = "apps/" + url.PathEscape(name)
		} else {
			// Include effective account/permission digest so OAuth connect,
			// read->write elevation, account-rule edits, or personal-user
			// switches refresh tools/list on the warm process while steady-state
			// turns remain byte-identical.
			routePath = "remote/" + url.PathEscape(name) + "/" + remoteAppRouteStateDigest(remoteApp, initiatorID)
		}
		routes[routePath] = sessionMCPRoute{
			kind:            sessionMCPRouteAppsGateway,
			serverName:      name,
			upstreamURL:     entryURL,
			upstreamHeaders: maps.Clone(entry.Headers),
		}
		localEntry, err := json.Marshal(map[string]any{
			"type": "http",
			"url":  "http://" + proxyAddr + "/s/" + slotToken + "/" + routePath,
		})
		if err != nil {
			return effectiveMcpConfig, false, err
		}
		servers[name] = localEntry
		rewritten = true
	}
	if !rewritten {
		return effectiveMcpConfig, false, nil
	}
	encodedServers, err := json.Marshal(servers)
	if err != nil {
		return effectiveMcpConfig, false, err
	}
	doc["mcpServers"] = encodedServers
	out, err := json.Marshal(doc)
	if err != nil {
		return effectiveMcpConfig, false, err
	}
	return out, true, nil
}

func pluginHookToolsDigest(tools []PluginHookTool) string {
	sorted := append([]PluginHookTool(nil), tools...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	h := sha256.New()
	for _, t := range sorted {
		_, _ = h.Write([]byte(t.Name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(t.Description))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(bytes.TrimSpace(t.InputSchema))
		_, _ = h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func remoteMCPConnectionDigest(conn remotemcp.Connection) string {
	approved := append([]remotemcp.Tool(nil), conn.ApprovedTools...)
	sort.Slice(approved, func(i, j int) bool { return approved[i].Name < approved[j].Name })
	h := sha256.New()
	_, _ = h.Write([]byte(strings.TrimSpace(conn.Endpoint)))
	_, _ = h.Write([]byte{0})
	for _, tool := range approved {
		_, _ = h.Write([]byte(tool.Name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(tool.SchemaDigest))
		_, _ = h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

type remoteMCPDiscoveryCacheEntry struct {
	verifiedAt time.Time
}

// remoteMCPDiscoveryCache avoids re-running external remotemcp.Discover() HTTP
// handshakes on every turn for connections whose endpoint, approved tool
// digests, and credentials were already verified within ttl. Runtime
// tools/list responses are still schema-validated on every call inside
// remoteMCPProxy.filterToolsListResponse.
type remoteMCPDiscoveryCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	maxSize int
	entries map[string]remoteMCPDiscoveryCacheEntry
	now     func() time.Time
}

func newRemoteMCPDiscoveryCache(ttl time.Duration, maxSize int) *remoteMCPDiscoveryCache {
	if ttl <= 0 {
		ttl = remoteMCPDiscoveryCacheTTL
	}
	if maxSize <= 0 {
		maxSize = remoteMCPDiscoveryCacheMax
	}
	return &remoteMCPDiscoveryCache{
		ttl:     ttl,
		maxSize: maxSize,
		entries: make(map[string]remoteMCPDiscoveryCacheEntry),
		now:     time.Now,
	}
}

func remoteMCPDiscoveryCacheKey(conn remotemcp.Connection, headers http.Header) string {
	h := sha256.New()
	write := func(s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	write(strings.TrimSpace(conn.Endpoint))
	hosts := append([]string(nil), conn.EndpointAllowedHosts...)
	sort.Strings(hosts)
	for _, host := range hosts {
		write(strings.ToLower(strings.TrimSpace(host)))
	}
	_, _ = h.Write([]byte{1})
	protos := append([]string(nil), conn.ProtocolVersions...)
	sort.Strings(protos)
	for _, proto := range protos {
		write(proto)
	}
	_, _ = h.Write([]byte{1})
	approved := append([]remotemcp.Tool(nil), conn.ApprovedTools...)
	sort.Slice(approved, func(i, j int) bool { return approved[i].Name < approved[j].Name })
	for _, tool := range approved {
		write(tool.Name)
		write(tool.SchemaDigest)
	}
	_, _ = h.Write([]byte{1})
	hdrKeys := make([]string, 0, len(headers))
	for k := range headers {
		hdrKeys = append(hdrKeys, k)
	}
	sort.Strings(hdrKeys)
	for _, k := range hdrKeys {
		write(strings.ToLower(k))
		vals := append([]string(nil), headers[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			write(v)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (c *remoteMCPDiscoveryCache) IsFresh(key string) bool {
	if c == nil || key == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return false
	}
	if c.now().Sub(entry.verifiedAt) > c.ttl {
		delete(c.entries, key)
		return false
	}
	return true
}

func (c *remoteMCPDiscoveryCache) MarkVerified(key string) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if len(c.entries) >= c.maxSize {
		var oldestKey string
		var oldestTime time.Time
		for k, e := range c.entries {
			if now.Sub(e.verifiedAt) > c.ttl {
				delete(c.entries, k)
				continue
			}
			if oldestKey == "" || e.verifiedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.verifiedAt
			}
		}
		if len(c.entries) >= c.maxSize && oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = remoteMCPDiscoveryCacheEntry{verifiedAt: now}
}
