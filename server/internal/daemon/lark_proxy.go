package daemon

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
)

const (
	// daemonLarkCALifetime is the validity window of the daemon-level ephemeral
	// root CA used by the shared Lark CONNECT proxy. Decoupling the long-lived
	// root CA from short-lived leaf certificates ensures that rotating the leaf
	// cert never breaks in-flight clients holding the CA bundle in memory.
	daemonLarkCALifetime = 365 * 24 * time.Hour
	// daemonLarkCAPrestageAhead publishes a dual-CA bundle (active + next CA)
	// well ahead of CA expiry so newly activated clients trust the upcoming CA
	// before leaf signing switches over.
	daemonLarkCAPrestageAhead = 7 * 24 * time.Hour
	// daemonLarkCAPromoteAhead switches leaf signing to the pre-staged next CA
	// before activeCA expires while retaining prevCA in the bundle until expiry.
	daemonLarkCAPromoteAhead = 24 * time.Hour

	// daemonLarkCertLifetime is the validity window of the proxy's TLS leaf
	// certificate signed by activeCA.
	daemonLarkCertLifetime = 24 * time.Hour
	// daemonLarkCertRotateAhead rotates the leaf certificate before expiry so a
	// long-running daemon never serves an expired leaf cert.
	daemonLarkCertRotateAhead = 2 * time.Hour
)

type daemonLarkCA struct {
	cert      *x509.Certificate
	der       []byte
	pem       []byte
	key       *ecdsa.PrivateKey
	expiresAt time.Time
}

type larkTaskRoute struct {
	taskID           string
	placeholderToken string
	proxyURL         string
	gatewayToken     string
	ctx              context.Context
	cancel           context.CancelFunc

	activeMu    sync.Mutex
	closed      bool
	activeConns map[net.Conn]struct{}
	activeInner map[*http.Server]struct{}
}

func (r *larkTaskRoute) trackConn(c net.Conn) bool {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return false
	}
	if r.activeConns == nil {
		r.activeConns = make(map[net.Conn]struct{})
	}
	r.activeConns[c] = struct{}{}
	return true
}

func (r *larkTaskRoute) untrackConn(c net.Conn) {
	r.activeMu.Lock()
	delete(r.activeConns, c)
	r.activeMu.Unlock()
}

func (r *larkTaskRoute) trackInnerServer(s *http.Server) bool {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return false
	}
	if r.activeInner == nil {
		r.activeInner = make(map[*http.Server]struct{})
	}
	r.activeInner[s] = struct{}{}
	return true
}

func (r *larkTaskRoute) untrackInnerServer(s *http.Server) {
	r.activeMu.Lock()
	delete(r.activeInner, s)
	r.activeMu.Unlock()
}

func (r *larkTaskRoute) closeTunnels() {
	r.activeMu.Lock()
	r.closed = true
	conns := make([]net.Conn, 0, len(r.activeConns))
	for c := range r.activeConns {
		conns = append(conns, c)
	}
	servers := make([]*http.Server, 0, len(r.activeInner))
	for s := range r.activeInner {
		servers = append(servers, s)
	}
	r.activeMu.Unlock()

	for _, s := range servers {
		_ = s.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
}

type larkProxyBinding struct {
	ProxyAddress     string
	CACertPath       string
	PlaceholderToken string
}

// daemonLarkProxy is a single lazily-started daemon-level loopback HTTP CONNECT
// proxy shared across all tasks that actually invoke `multica app feishu`.
//
// Zero-call turns pay zero cost: no TLS keys, CA files, loopback ports, or
// goroutines are created until the first real Feishu CLI activation. When
// active, each task receives a unique random 256-bit placeholder token bound
// strictly to that task's server-minted gateway token and lifetime context,
// providing full multi-user / multi-task isolation and immediate fail-closed
// revocation on task completion.
type daemonLarkProxy struct {
	mu            sync.RWMutex
	closed        bool
	listener      net.Listener
	server        *http.Server
	addr          string
	caDir         string
	caCertPath    string
	prevCA        *daemonLarkCA
	activeCA      *daemonLarkCA
	nextCA        *daemonLarkCA
	leafCert      tls.Certificate
	certExpiresAt time.Time
	routesByToken map[string]*larkTaskRoute
	routesByTask  map[string]*larkTaskRoute
	client        *http.Client
	logger        *slog.Logger
	now           func() time.Time
}

func newDaemonLarkProxy(httpClient *http.Client, logger *slog.Logger) *daemonLarkProxy {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 65 * time.Second, Transport: newAPITransport()}
	}
	return &daemonLarkProxy{
		routesByToken: make(map[string]*larkTaskRoute),
		routesByTask:  make(map[string]*larkTaskRoute),
		client:        httpClient,
		logger:        logger,
		now:           time.Now,
	}
}

func (p *daemonLarkProxy) ensureStartedLocked() error {
	if p.closed {
		return errors.New("daemon lark proxy closed")
	}
	if err := p.ensureFreshTLSLocked(); err != nil {
		return err
	}
	if p.listener != nil && p.addr != "" {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("daemon lark proxy: listen loopback: %w", err)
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
			p.logger.Warn("daemon lark proxy stopped unexpectedly", "error", serveErr)
		}
	}()
	return nil
}

func generateDaemonLarkCA(now time.Time, lifetime time.Duration) (*daemonLarkCA, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	caSerial, err := randomCertSerial()
	if err != nil {
		return nil, err
	}
	expiresAt := now.Add(lifetime)
	caTmpl := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "Multica Daemon Lark Proxy CA"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              expiresAt,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	return &daemonLarkCA{
		cert:      caCert,
		der:       caDER,
		pem:       pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		key:       caKey,
		expiresAt: expiresAt,
	}, nil
}

func generateDaemonLarkLeaf(now time.Time, lifetime time.Duration, ca *daemonLarkCA) (tls.Certificate, time.Time, error) {
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, time.Time{}, err
	}
	leafSerial, err := randomCertSerial()
	if err != nil {
		return tls.Certificate{}, time.Time{}, err
	}
	expiresAt := now.Add(lifetime)
	if expiresAt.After(ca.expiresAt) {
		expiresAt = ca.expiresAt
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: leafSerial,
		Subject:      pkix.Name{CommonName: "open.feishu.cn"},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     expiresAt,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     allowedLarkSidecarHostList,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca.cert, &leafKey.PublicKey, ca.key)
	if err != nil {
		return tls.Certificate{}, time.Time{}, err
	}
	return tls.Certificate{
		Certificate: [][]byte{leafDER, ca.der},
		PrivateKey:  leafKey,
	}, expiresAt, nil
}

func (p *daemonLarkProxy) caBundlePEMLocked() []byte {
	var buf bytes.Buffer
	if p.prevCA != nil && p.now().Before(p.prevCA.expiresAt) {
		buf.Write(p.prevCA.pem)
	}
	if p.activeCA != nil {
		buf.Write(p.activeCA.pem)
	}
	if p.nextCA != nil {
		buf.Write(p.nextCA.pem)
	}
	return buf.Bytes()
}

func (p *daemonLarkProxy) ensureFreshTLSLocked() error {
	now := p.now()
	caChanged := false
	leafNeedsRefresh := len(p.leafCert.Certificate) == 0 || !now.Add(daemonLarkCertRotateAhead).Before(p.certExpiresAt)

	if p.prevCA != nil && !now.Before(p.prevCA.expiresAt) {
		p.prevCA = nil
		caChanged = true
	}

	if p.activeCA == nil || !now.Before(p.activeCA.expiresAt) {
		if p.nextCA != nil && now.Before(p.nextCA.expiresAt) {
			p.prevCA = nil
			p.activeCA = p.nextCA
			p.nextCA = nil
		} else {
			ca, err := generateDaemonLarkCA(now, daemonLarkCALifetime)
			if err != nil {
				return fmt.Errorf("daemon lark proxy: generate ca: %w", err)
			}
			p.prevCA = nil
			p.activeCA = ca
			p.nextCA = nil
		}
		caChanged = true
		leafNeedsRefresh = true
	} else {
		// Pre-stage a successor CA into the dual-CA bundle ahead of expiry so
		// clients activated during the overlap window trust both CAs seamlessly.
		if p.nextCA == nil && !now.Add(daemonLarkCAPrestageAhead).Before(p.activeCA.expiresAt) {
			nextCA, err := generateDaemonLarkCA(now, daemonLarkCALifetime)
			if err != nil {
				return fmt.Errorf("daemon lark proxy: generate next ca: %w", err)
			}
			p.nextCA = nextCA
			caChanged = true
		}
		// Promote the pre-staged CA before activeCA enters its final 24h window.
		if p.nextCA != nil && !now.Add(daemonLarkCAPromoteAhead).Before(p.activeCA.expiresAt) {
			p.prevCA = p.activeCA
			p.activeCA = p.nextCA
			p.nextCA = nil
			caChanged = true
			leafNeedsRefresh = true
		}
	}

	if leafNeedsRefresh {
		leafCert, leafExpiresAt, err := generateDaemonLarkLeaf(now, daemonLarkCertLifetime, p.activeCA)
		if err != nil {
			return fmt.Errorf("daemon lark proxy: generate leaf cert: %w", err)
		}
		p.leafCert = leafCert
		p.certExpiresAt = leafExpiresAt
	}

	caFileMissing := p.caCertPath == ""
	if !caFileMissing {
		if _, err := os.Stat(p.caCertPath); err != nil {
			caFileMissing = true
		}
	}
	if !caChanged && !caFileMissing {
		return nil
	}

	if p.caDir == "" {
		dir, mkErr := os.MkdirTemp("", "multica-daemon-lark-ca-*")
		if mkErr != nil {
			return fmt.Errorf("daemon lark proxy: create ca dir: %w", mkErr)
		}
		if resolved, evalErr := filepath.EvalSymlinks(dir); evalErr == nil && resolved != "" {
			dir = resolved
		}
		p.caDir = dir
	}
	caPath := filepath.Join(p.caDir, "lark-proxy-ca.pem")
	caPEM := p.caBundlePEMLocked()
	// Write atomically via temp + rename so concurrent lark-cli invocations
	// never observe a partially written PEM file during rotation.
	tmp, err := os.CreateTemp(p.caDir, ".lark-ca-*.tmp")
	if err != nil {
		return fmt.Errorf("daemon lark proxy: create temp ca file: %w", err)
	}
	tmpPath := tmp.Name()
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return fmt.Errorf("daemon lark proxy: chmod temp ca file: %w", err)
		}
	}
	if _, err := tmp.Write(caPEM); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("daemon lark proxy: write temp ca file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("daemon lark proxy: close temp ca file: %w", err)
	}
	if err := os.Rename(tmpPath, caPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("daemon lark proxy: replace ca file: %w", err)
	}
	p.caCertPath = caPath
	return nil
}

// RegisterTask lazily ensures the shared proxy and TLS certificate are ready,
// then binds (or reuses) a task-scoped placeholder token for taskID.
func (p *daemonLarkProxy) RegisterTask(lifetimeCtx context.Context, taskID, proxyURL, gatewayToken string) (larkProxyBinding, error) {
	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(proxyURL) == "" || strings.TrimSpace(gatewayToken) == "" {
		return larkProxyBinding{}, errors.New("daemon lark proxy: missing task route parameters")
	}
	if lifetimeCtx == nil {
		lifetimeCtx = context.Background()
	}
	if lifetimeCtx.Err() != nil {
		return larkProxyBinding{}, errors.New("daemon lark proxy: task already finished")
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.ensureStartedLocked(); err != nil {
		return larkProxyBinding{}, err
	}
	if existing, ok := p.routesByTask[taskID]; ok && existing.ctx.Err() == nil && existing.gatewayToken == gatewayToken && existing.proxyURL == proxyURL {
		return larkProxyBinding{
			ProxyAddress:     "http://" + p.addr,
			CACertPath:       p.caCertPath,
			PlaceholderToken: existing.placeholderToken,
		}, nil
	}

	placeholderBytes := make([]byte, 32)
	if _, err := rand.Read(placeholderBytes); err != nil {
		return larkProxyBinding{}, fmt.Errorf("daemon lark proxy: generate placeholder token: %w", err)
	}
	placeholderToken := "multica-proxy-" + hex.EncodeToString(placeholderBytes)

	routeCtx, routeCancel := context.WithCancel(lifetimeCtx)
	route := &larkTaskRoute{
		taskID:           taskID,
		placeholderToken: placeholderToken,
		proxyURL:         proxyURL,
		gatewayToken:     gatewayToken,
		ctx:              routeCtx,
		cancel:           routeCancel,
		activeConns:      make(map[net.Conn]struct{}),
		activeInner:      make(map[*http.Server]struct{}),
	}

	if old, ok := p.routesByTask[taskID]; ok {
		delete(p.routesByToken, old.placeholderToken)
		old.cancel()
		go old.closeTunnels()
	}
	p.routesByTask[taskID] = route
	p.routesByToken[placeholderToken] = route

	context.AfterFunc(lifetimeCtx, func() {
		p.unregisterExactRoute(route)
	})

	return larkProxyBinding{
		ProxyAddress:     "http://" + p.addr,
		CACertPath:       p.caCertPath,
		PlaceholderToken: placeholderToken,
	}, nil
}

// UnregisterTask immediately revokes taskID's placeholder token and closes any
// open CONNECT tunnels owned by taskID.
func (p *daemonLarkProxy) UnregisterTask(taskID string) {
	if p == nil || taskID == "" {
		return
	}
	p.mu.Lock()
	route, ok := p.routesByTask[taskID]
	if ok {
		delete(p.routesByTask, taskID)
		delete(p.routesByToken, route.placeholderToken)
	}
	p.mu.Unlock()
	if ok {
		route.cancel()
		route.closeTunnels()
	}
}

func (p *daemonLarkProxy) unregisterExactRoute(target *larkTaskRoute) {
	if p == nil || target == nil {
		return
	}
	p.mu.Lock()
	cur, ok := p.routesByTask[target.taskID]
	if !ok || cur != target {
		p.mu.Unlock()
		return
	}
	delete(p.routesByTask, target.taskID)
	delete(p.routesByToken, target.placeholderToken)
	p.mu.Unlock()
	target.cancel()
	target.closeTunnels()
}

// Close shuts down the shared listener, closes all active tunnels, and removes
// the temporary CA directory.
func (p *daemonLarkProxy) Close() {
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
	caDir := p.caDir
	p.server = nil
	p.listener = nil
	p.addr = ""
	p.caDir = ""
	p.caCertPath = ""
	p.prevCA = nil
	p.activeCA = nil
	p.nextCA = nil
	p.leafCert = tls.Certificate{}
	p.certExpiresAt = time.Time{}
	routes := make([]*larkTaskRoute, 0, len(p.routesByTask))
	for id, route := range p.routesByTask {
		delete(p.routesByTask, id)
		delete(p.routesByToken, route.placeholderToken)
		routes = append(routes, route)
	}
	p.mu.Unlock()

	for _, route := range routes {
		route.cancel()
		route.closeTunnels()
	}
	if srv != nil {
		_ = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if caDir != "" {
		_ = os.RemoveAll(caDir)
	}
}

func (p *daemonLarkProxy) isStarted() bool {
	if p == nil {
		return false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.listener != nil && !p.closed
}

func (p *daemonLarkProxy) currentLeafCert() (tls.Certificate, bool) {
	p.mu.RLock()
	if p.closed {
		p.mu.RUnlock()
		return tls.Certificate{}, false
	}
	now := p.now()
	if len(p.leafCert.Certificate) > 0 && now.Add(daemonLarkCertRotateAhead).Before(p.certExpiresAt) {
		cert := p.leafCert
		p.mu.RUnlock()
		return cert, true
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return tls.Certificate{}, false
	}
	if err := p.ensureFreshTLSLocked(); err != nil {
		if len(p.leafCert.Certificate) > 0 && p.now().Before(p.certExpiresAt) {
			return p.leafCert, true
		}
		return tls.Certificate{}, false
	}
	return p.leafCert, true
}

func (p *daemonLarkProxy) resolveRoute(r *http.Request) (route *larkTaskRoute, identity, authHeader string, ok bool) {
	var candidate string
	if auth := r.Header.Get("Authorization"); auth != "" {
		if tok, cut := strings.CutPrefix(auth, "Bearer "); cut && tok != "" {
			candidate = tok
			identity = "user"
			authHeader = "Authorization"
		}
	}
	if candidate == "" {
		if mcpUAT := r.Header.Get(hdrLarkMCPUAT); mcpUAT != "" {
			candidate = mcpUAT
			identity = "user"
			authHeader = hdrLarkMCPUAT
		}
	}
	if candidate == "" {
		return nil, "", "", false
	}

	p.mu.RLock()
	found := p.routesByToken[candidate]
	p.mu.RUnlock()
	if found == nil {
		return nil, "", "", false
	}
	if !hmac.Equal([]byte(candidate), []byte(found.placeholderToken)) {
		return nil, "", "", false
	}
	if found.ctx.Err() != nil {
		return nil, "", "", false
	}
	return found, identity, authHeader, true
}

func (p *daemonLarkProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	host, port, err := net.SplitHostPort(strings.TrimSpace(r.Host))
	if err != nil {
		http.Error(w, "invalid connect target", http.StatusBadRequest)
		return
	}
	targetHost := strings.ToLower(strings.TrimSpace(host))
	if port != "443" || !allowedLarkSidecarHosts[targetHost] {
		http.Error(w, "target host not allowed", http.StatusForbidden)
		return
	}
	leafCert, ok := p.currentLeafCert()
	if !ok {
		http.Error(w, "lark proxy unavailable", http.StatusServiceUnavailable)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "proxy hijacking unsupported", http.StatusInternalServerError)
		return
	}
	rawConn, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = rawConn.Close() }()

	if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}

	tlsConn := tls.Server(rawConn, &tls.Config{
		Certificates: []tls.Certificate{leafCert},
		MinVersion:   tls.VersionTLS12,
	})
	handshakeCtx, handshakeCancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = tlsConn.HandshakeContext(handshakeCtx)
	handshakeCancel()
	if err != nil {
		_ = tlsConn.Close()
		return
	}
	defer func() { _ = tlsConn.Close() }()

	var (
		boundMu    sync.Mutex
		boundRoute *larkTaskRoute
	)
	var innerSrv *http.Server
	innerSrv = &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(iw http.ResponseWriter, ir *http.Request) {
			route, identity, authHeader, valid := p.resolveRoute(ir)
			if !valid {
				http.Error(iw, "unauthorized", http.StatusUnauthorized)
				return
			}
			boundMu.Lock()
			if boundRoute == nil {
				if !route.trackConn(rawConn) || !route.trackInnerServer(innerSrv) {
					boundMu.Unlock()
					http.Error(iw, "sidecar closed", http.StatusServiceUnavailable)
					return
				}
				boundRoute = route
			} else if boundRoute != route {
				// Never allow one TLS tunnel to switch identities mid-connection.
				boundMu.Unlock()
				http.Error(iw, "unauthorized", http.StatusUnauthorized)
				return
			}
			boundMu.Unlock()

			body, readErr := io.ReadAll(io.LimitReader(ir.Body, larkSidecarMaxBodyBytes+1))
			if readErr != nil || len(body) > larkSidecarMaxBodyBytes {
				http.Error(iw, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			p.forwardToMulticaProxy(iw, ir, route, targetHost, identity, authHeader, body)
		}),
	}
	defer func() {
		boundMu.Lock()
		r := boundRoute
		boundMu.Unlock()
		if r != nil {
			r.untrackInnerServer(innerSrv)
			r.untrackConn(rawConn)
		}
		_ = innerSrv.Close()
	}()
	_ = innerSrv.Serve(newSingleConnListener(tlsConn))
}

func (p *daemonLarkProxy) forwardToMulticaProxy(
	w http.ResponseWriter,
	r *http.Request,
	route *larkTaskRoute,
	targetHost, identity, authHeader string,
	body []byte,
) {
	if route.ctx.Err() != nil {
		http.Error(w, "sidecar closed", http.StatusServiceUnavailable)
		return
	}
	fwdCtx, fwdCancel := context.WithCancel(r.Context())
	defer fwdCancel()
	stopWatch := context.AfterFunc(route.ctx, fwdCancel)
	defer stopWatch()

	req, err := http.NewRequestWithContext(fwdCtx, http.MethodPost, route.proxyURL, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "failed to construct proxy request", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Authorization", "Bearer "+route.gatewayToken)
	req.Header.Set(connectedapps.HeaderLarkProxyTarget, "https://"+targetHost)
	req.Header.Set(connectedapps.HeaderLarkProxyMethod, r.Method)
	req.Header.Set(connectedapps.HeaderLarkProxyPath, r.URL.RequestURI())
	req.Header.Set(connectedapps.HeaderLarkProxyIdentity, identity)
	req.Header.Set(connectedapps.HeaderLarkProxyAuthHeader, authHeader)
	for _, hdr := range []string{"Content-Type", "Accept", "Accept-Language", "User-Agent", "Mcp-Session-Id", "X-Lark-User-Agent"} {
		if v := r.Header.Get(hdr); v != "" {
			req.Header.Set(hdr, v)
		}
	}

	resp, err := p.client.Do(req)
	if err != nil {
		if p.logger != nil {
			p.logger.Warn("daemon lark proxy forward failed", "task_id", route.taskID, "error", err)
		}
		http.Error(w, "multica lark proxy unreachable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for _, hdr := range []string{"Content-Type", "Content-Disposition", "X-Tt-Logid", "Mcp-Session-Id", connectedapps.HeaderLarkMissingScopes} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, larkSidecarMaxBodyBytes))
}

func (d *Daemon) ensureLarkProxy() *daemonLarkProxy {
	d.larkProxyMu.Lock()
	defer d.larkProxyMu.Unlock()
	if d.larkProxy == nil {
		d.larkProxy = newDaemonLarkProxy(nil, d.logger)
	}
	return d.larkProxy
}

func (d *Daemon) unregisterLarkProxyTask(taskID string) {
	if taskID == "" {
		return
	}
	d.larkProxyMu.Lock()
	proxy := d.larkProxy
	d.larkProxyMu.Unlock()
	if proxy != nil {
		proxy.UnregisterTask(taskID)
	}
}

func (d *Daemon) closeLarkProxy() {
	d.larkProxyMu.Lock()
	proxy := d.larkProxy
	d.larkProxy = nil
	d.larkProxyMu.Unlock()
	if proxy != nil {
		proxy.Close()
	}
}
