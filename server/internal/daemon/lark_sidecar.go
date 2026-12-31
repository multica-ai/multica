package daemon

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// larksuite/cli/sidecar Protocol V1 constants (retained for backward-compatible
// legacy -tags authsidecar callers while Proxy-Plugin mode serves official
// unmodified lark-cli binaries out of the box).
const (
	larkSidecarProtocolV1   = "v1"
	larkSidecarMaxDriftSecs = 60
	larkSidecarMaxBodyBytes = 25 << 20

	hdrLarkProxyVersion    = "X-Lark-Proxy-Version"
	hdrLarkProxyTarget     = "X-Lark-Proxy-Target"
	hdrLarkProxyIdentity   = "X-Lark-Proxy-Identity"
	hdrLarkProxySignature  = "X-Lark-Proxy-Signature"
	hdrLarkProxyTimestamp  = "X-Lark-Proxy-Timestamp"
	hdrLarkBodySHA256      = "X-Lark-Body-SHA256"
	hdrLarkProxyAuthHeader = "X-Lark-Proxy-Auth-Header"
	hdrLarkMCPUAT          = "X-Lark-MCP-UAT"
)

var allowedLarkSidecarHosts = map[string]bool{
	"open.feishu.cn":    true,
	"mcp.feishu.cn":     true,
	"open.larksuite.com": true,
	"mcp.larksuite.com":  true,
}

var allowedLarkSidecarHostList = []string{
	"open.feishu.cn",
	"mcp.feishu.cn",
	"open.larksuite.com",
	"mcp.larksuite.com",
}

type larkSidecarOptions struct {
	TaskTempDir string
	Installer   *larkCLIInstaller
	OnProgress  func(protocol.CLIToolStatus)
}

type larkSidecarBroker struct {
	server           *http.Server
	handler          *larkSidecarHandler
	listener         net.Listener
	cancel           context.CancelFunc
	proxyKey         string
	placeholderToken string
	caCertPath       string
	ownedCADir       string
	appID            string
	brand            string
	cliBinary        string
	once             sync.Once
}

func (b *larkSidecarBroker) Close() {
	if b == nil {
		return
	}
	b.once.Do(func() {
		if b.cancel != nil {
			b.cancel()
		}
		if b.handler != nil {
			b.handler.closeActiveTunnels()
		}
		_ = b.server.Close()
		_ = b.listener.Close()
		if b.caCertPath != "" {
			_ = os.Remove(b.caCertPath)
		}
		if b.ownedCADir != "" {
			_ = os.RemoveAll(b.ownedCADir)
		}
	})
}

// EnvVars returns the environment variables that configure the official
// unmodified lark-cli binary in Proxy-Plugin + Env-Credential mode.
// Real Feishu tokens never leave the Multica server; the agent sandbox only
// sees the loopback proxy address, task-ephemeral CA certificate, and a
// meaningless per-task placeholder bearer token.
func (b *larkSidecarBroker) EnvVars() map[string]string {
	if b == nil {
		return nil
	}
	env := map[string]string{
		"LARKSUITE_CLI_PROXY_ENABLE":      "1",
		"LARKSUITE_CLI_PROXY_ADDRESS":     "http://" + b.listener.Addr().String(),
		"LARKSUITE_CLI_CA_PATH":           b.caCertPath,
		"LARKSUITE_CLI_USER_ACCESS_TOKEN": b.placeholderToken,
		"LARKSUITE_CLI_APP_ID":            b.appID,
		"LARKSUITE_CLI_BRAND":             b.brand,
		"LARKSUITE_CLI_STRICT_MODE":       "user",
		"LARKSUITE_CLI_DEFAULT_AS":        "user",
	}
	if b.cliBinary != "" {
		env["LARK_CLI_PATH"] = b.cliBinary
	}
	return env
}

// AnnotateConnectedApps marks the Feishu / Lark CLI entry when the CLI is not
// usable in this run so the runtime brief surfaces an actionable hint instead
// of an invocation: a connected account whose sidecar did not start (nil
// broker) is proxy-unavailable, and a running sidecar without a resolved
// lark-cli is binary-missing. A not-connected account has no sidecar by
// design and keeps its own connection hint.
func (b *larkSidecarBroker) AnnotateConnectedApps(apps []runtimeapps.ConnectedApp) {
	if b != nil && b.cliBinary != "" {
		return
	}
	for i := range apps {
		if apps[i].Provider != connectedapps.CLIProvider ||
			!strings.EqualFold(apps[i].ToolkitSlug, connectedapps.LarkAppSlug) {
			continue
		}
		if b != nil {
			apps[i].CLIBinaryMissing = true
		} else if apps[i].AccountStatus != "not_connected" {
			apps[i].CLIProxyUnavailable = true
		}
	}
}

// startTaskLarkSidecar starts a task-scoped loopback proxy whenever the run
// has a connected Feishu / Lark CLI app. Official unmodified lark-cli binaries
// connect via Proxy-Plugin mode (HTTP CONNECT + task-ephemeral TLS CA +
// per-task placeholder token); real Feishu tokens never leave the Multica server.
func startTaskLarkSidecar(
	lifetimeCtx context.Context,
	taskID string,
	apps []runtimeapps.ConnectedApp,
	gatewayToken string,
	serverBaseURL string,
	httpClient *http.Client,
	logger *slog.Logger,
	opts ...larkSidecarOptions,
) (*larkSidecarBroker, error) {
	var opt larkSidecarOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	var larkApp *runtimeapps.ConnectedApp
	for i := range apps {
		if apps[i].Provider == connectedapps.CLIProvider &&
			strings.EqualFold(apps[i].ToolkitSlug, connectedapps.LarkAppSlug) &&
			apps[i].AccountStatus == "connected" &&
			strings.TrimSpace(apps[i].CLIAppID) != "" {
			larkApp = &apps[i]
			break
		}
	}
	if larkApp == nil || strings.TrimSpace(gatewayToken) == "" {
		return nil, nil
	}
	proxyURL := strings.TrimSpace(larkApp.CLIProxyURL)
	if proxyURL == "" {
		base := strings.TrimRight(strings.TrimSpace(serverBaseURL), "/")
		if base == "" {
			return nil, errors.New("lark sidecar: missing server proxy URL")
		}
		proxyURL = base + connectedapps.LarkProxyPath
	}

	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		return nil, fmt.Errorf("lark sidecar: generate key: %w", err)
	}
	proxyKey := hex.EncodeToString(keyBytes)

	placeholderBytes := make([]byte, 32)
	if _, err := rand.Read(placeholderBytes); err != nil {
		return nil, fmt.Errorf("lark sidecar: generate placeholder token: %w", err)
	}
	placeholderToken := "multica-proxy-" + hex.EncodeToString(placeholderBytes)

	caPEM, leafCert, err := generateTaskLarkSidecarTLS()
	if err != nil {
		return nil, fmt.Errorf("lark sidecar: generate tls material: %w", err)
	}

	caDir := strings.TrimSpace(opt.TaskTempDir)
	ownedCADir := ""
	if caDir == "" {
		tmpDir, mkErr := os.MkdirTemp("", "multica-lark-ca-*")
		if mkErr != nil {
			return nil, fmt.Errorf("lark sidecar: create ca temp dir: %w", mkErr)
		}
		caDir = tmpDir
		ownedCADir = tmpDir
	}
	if resolvedDir, evalErr := filepath.EvalSymlinks(caDir); evalErr == nil && resolvedDir != "" {
		caDir = resolvedDir
	}
	caCertPath := filepath.Join(caDir, "lark-sidecar-ca.pem")
	if err := os.WriteFile(caCertPath, caPEM, 0o600); err != nil {
		if ownedCADir != "" {
			_ = os.RemoveAll(ownedCADir)
		}
		return nil, fmt.Errorf("lark sidecar: write ca cert: %w", err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = os.Remove(caCertPath)
		if ownedCADir != "" {
			_ = os.RemoveAll(ownedCADir)
		}
		return nil, fmt.Errorf("lark sidecar: listen loopback: %w", err)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 65 * time.Second}
	}

	installer := opt.Installer
	if installer == nil {
		installer = defaultLarkCLIInstaller
	}
	cliBinary := ""
	if res, ensureErr := installer.Ensure(lifetimeCtx, opt.OnProgress, logger); ensureErr == nil {
		cliBinary = res.Path
	} else if logger != nil {
		logger.Warn("lark-cli unavailable after on-demand ensure; agent will surface diagnostic hint", "task_id", taskID, "error", ensureErr)
	}

	brokerCtx, brokerCancel := context.WithCancel(lifetimeCtx)
	brand := connectedapps.NormalizeLarkBrand(larkApp.CLIBrand)
	handler := &larkSidecarHandler{
		ctx:              brokerCtx,
		taskID:           taskID,
		key:              []byte(proxyKey),
		placeholderToken: placeholderToken,
		leafCert:         leafCert,
		proxyURL:         proxyURL,
		gatewayToken:     gatewayToken,
		client:           httpClient,
		logger:           logger,
		now:              time.Now,
		activeConns:      make(map[net.Conn]struct{}),
		activeInner:      make(map[*http.Server]struct{}),
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return brokerCtx },
	}
	broker := &larkSidecarBroker{
		server:           server,
		handler:          handler,
		listener:         listener,
		cancel:           brokerCancel,
		proxyKey:         proxyKey,
		placeholderToken: placeholderToken,
		caCertPath:       caCertPath,
		ownedCADir:       ownedCADir,
		appID:            strings.TrimSpace(larkApp.CLIAppID),
		brand:            brand,
		cliBinary:        cliBinary,
	}
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && logger != nil {
			logger.Warn("lark sidecar stopped unexpectedly", "task_id", taskID, "error", serveErr)
		}
	}()
	go func() {
		<-lifetimeCtx.Done()
		broker.Close()
	}()
	return broker, nil
}

// generateTaskLarkSidecarTLS mints an ephemeral ECDSA P-256 root CA and a leaf
// certificate valid solely for the four allowlisted Feishu / Lark API hosts.
// Only the public CA PEM is written to disk (0o600); both private keys stay in
// daemon memory for the lifetime of this task.
func generateTaskLarkSidecarTLS() (caPEM []byte, leafCert tls.Certificate, err error) {
	now := time.Now()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, tls.Certificate{}, err
	}
	caSerial, err := randomCertSerial()
	if err != nil {
		return nil, tls.Certificate{}, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "Multica Task Lark Proxy CA"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, tls.Certificate{}, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, tls.Certificate{}, err
	}
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, tls.Certificate{}, err
	}
	leafSerial, err := randomCertSerial()
	if err != nil {
		return nil, tls.Certificate{}, err
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: leafSerial,
		Subject:      pkix.Name{CommonName: "open.feishu.cn"},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     allowedLarkSidecarHostList,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, tls.Certificate{}, err
	}
	leafCert = tls.Certificate{
		Certificate: [][]byte{leafDER, caDER},
		PrivateKey:  leafKey,
	}
	return caPEM, leafCert, nil
}

func randomCertSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	return rand.Int(rand.Reader, limit)
}

type larkSidecarHandler struct {
	ctx              context.Context
	taskID           string
	key              []byte
	placeholderToken string
	leafCert         tls.Certificate
	proxyURL         string
	gatewayToken     string
	client           *http.Client
	logger           *slog.Logger
	now              func() time.Time

	activeMu    sync.Mutex
	closed      bool
	activeConns map[net.Conn]struct{}
	activeInner map[*http.Server]struct{}
}

func (h *larkSidecarHandler) lifetimeContext() context.Context {
	if h.ctx != nil {
		return h.ctx
	}
	return context.Background()
}

func (h *larkSidecarHandler) trackConn(c net.Conn) bool {
	h.activeMu.Lock()
	defer h.activeMu.Unlock()
	if h.closed || h.lifetimeContext().Err() != nil {
		return false
	}
	if h.activeConns == nil {
		h.activeConns = make(map[net.Conn]struct{})
	}
	h.activeConns[c] = struct{}{}
	return true
}

func (h *larkSidecarHandler) untrackConn(c net.Conn) {
	h.activeMu.Lock()
	delete(h.activeConns, c)
	h.activeMu.Unlock()
}

func (h *larkSidecarHandler) trackInnerServer(s *http.Server) bool {
	h.activeMu.Lock()
	defer h.activeMu.Unlock()
	if h.closed || h.lifetimeContext().Err() != nil {
		return false
	}
	if h.activeInner == nil {
		h.activeInner = make(map[*http.Server]struct{})
	}
	h.activeInner[s] = struct{}{}
	return true
}

func (h *larkSidecarHandler) untrackInnerServer(s *http.Server) {
	h.activeMu.Lock()
	delete(h.activeInner, s)
	h.activeMu.Unlock()
}

func (h *larkSidecarHandler) closeActiveTunnels() {
	h.activeMu.Lock()
	h.closed = true
	conns := make([]net.Conn, 0, len(h.activeConns))
	for c := range h.activeConns {
		conns = append(conns, c)
	}
	servers := make([]*http.Server, 0, len(h.activeInner))
	for s := range h.activeInner {
		servers = append(servers, s)
	}
	h.activeMu.Unlock()

	for _, s := range servers {
		_ = s.Close()
	}
	for _, c := range conns {
		_ = c.Close()
	}
}

func (h *larkSidecarHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.lifetimeContext().Err() != nil {
		http.Error(w, "sidecar closed", http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodConnect {
		h.serveConnect(w, r)
		return
	}
	h.serveLegacyHMAC(w, r)
}

func (h *larkSidecarHandler) serveConnect(w http.ResponseWriter, r *http.Request) {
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
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "proxy hijacking unsupported", http.StatusInternalServerError)
		return
	}
	rawConn, rw, err := hijacker.Hijack()
	if err != nil {
		return
	}
	if !h.trackConn(rawConn) {
		_ = rawConn.Close()
		return
	}
	defer func() {
		h.untrackConn(rawConn)
		_ = rawConn.Close()
	}()

	if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}

	tlsConn := tls.Server(rawConn, &tls.Config{
		Certificates: []tls.Certificate{h.leafCert},
		MinVersion:   tls.VersionTLS12,
	})
	handshakeCtx, handshakeCancel := context.WithTimeout(h.lifetimeContext(), 10*time.Second)
	err = tlsConn.HandshakeContext(handshakeCtx)
	handshakeCancel()
	if err != nil {
		_ = tlsConn.Close()
		return
	}
	defer func() { _ = tlsConn.Close() }()

	innerSrv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return h.lifetimeContext() },
		Handler: http.HandlerFunc(func(iw http.ResponseWriter, ir *http.Request) {
			h.serveDecryptedProxyRequest(iw, ir, targetHost)
		}),
	}
	if !h.trackInnerServer(innerSrv) {
		return
	}
	defer func() {
		h.untrackInnerServer(innerSrv)
		_ = innerSrv.Close()
	}()
	_ = innerSrv.Serve(newSingleConnListener(tlsConn))
}

func (h *larkSidecarHandler) serveDecryptedProxyRequest(w http.ResponseWriter, r *http.Request, targetHost string) {
	if h.lifetimeContext().Err() != nil {
		http.Error(w, "sidecar closed", http.StatusServiceUnavailable)
		return
	}
	identity, authHeader, ok := h.verifyPlaceholderAuth(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, larkSidecarMaxBodyBytes+1))
	if err != nil || len(body) > larkSidecarMaxBodyBytes {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	h.forwardToMulticaProxy(w, r, targetHost, identity, authHeader, body)
}

func (h *larkSidecarHandler) verifyPlaceholderAuth(r *http.Request) (identity, authHeader string, ok bool) {
	if h.placeholderToken == "" {
		return "", "", false
	}
	want := []byte(h.placeholderToken)
	if auth := r.Header.Get("Authorization"); auth != "" {
		if tok, cut := strings.CutPrefix(auth, "Bearer "); cut && hmac.Equal([]byte(tok), want) {
			return "user", "Authorization", true
		}
	}
	if mcpUAT := r.Header.Get(hdrLarkMCPUAT); mcpUAT != "" && hmac.Equal([]byte(mcpUAT), want) {
		return "user", hdrLarkMCPUAT, true
	}
	return "", "", false
}

func (h *larkSidecarHandler) serveLegacyHMAC(w http.ResponseWriter, r *http.Request) {
	version := r.Header.Get(hdrLarkProxyVersion)
	if version != larkSidecarProtocolV1 {
		http.Error(w, "unsupported lark sidecar protocol version", http.StatusBadRequest)
		return
	}
	rawTarget := strings.TrimSpace(r.Header.Get(hdrLarkProxyTarget))
	targetURL, err := url.Parse(rawTarget)
	if err != nil || targetURL.Scheme != "https" || targetURL.User != nil ||
		(targetURL.Path != "" && targetURL.Path != "/") ||
		targetURL.RawQuery != "" || targetURL.Fragment != "" ||
		!allowedLarkSidecarHosts[strings.ToLower(targetURL.Host)] {
		http.Error(w, "target host not allowed", http.StatusForbidden)
		return
	}
	identity := strings.TrimSpace(r.Header.Get(hdrLarkProxyIdentity))
	authHeader := strings.TrimSpace(r.Header.Get(hdrLarkProxyAuthHeader))
	timestamp := strings.TrimSpace(r.Header.Get(hdrLarkProxyTimestamp))
	bodySHA := strings.TrimSpace(r.Header.Get(hdrLarkBodySHA256))
	signature := strings.TrimSpace(r.Header.Get(hdrLarkProxySignature))

	body, err := io.ReadAll(io.LimitReader(r.Body, larkSidecarMaxBodyBytes+1))
	if err != nil || len(body) > larkSidecarMaxBodyBytes {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	actualSum := sha256.Sum256(body)
	actualHex := hex.EncodeToString(actualSum[:])
	if !hmac.Equal([]byte(strings.ToLower(bodySHA)), []byte(actualHex)) {
		http.Error(w, "body digest mismatch", http.StatusUnauthorized)
		return
	}
	if err := verifyLarkSidecarHMAC(h.key, h.now(), larkSidecarCanonical{
		Version:      version,
		Method:       r.Method,
		Host:         targetURL.Host,
		PathAndQuery: r.URL.RequestURI(),
		BodySHA256:   actualHex,
		Timestamp:    timestamp,
		Identity:     identity,
		AuthHeader:   authHeader,
	}, signature); err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	h.forwardToMulticaProxy(w, r, strings.ToLower(targetURL.Host), identity, authHeader, body)
}

func (h *larkSidecarHandler) forwardToMulticaProxy(
	w http.ResponseWriter,
	r *http.Request,
	targetHost, identity, authHeader string,
	body []byte,
) {
	if h.lifetimeContext().Err() != nil {
		http.Error(w, "sidecar closed", http.StatusServiceUnavailable)
		return
	}
	fwdCtx, fwdCancel := context.WithCancel(r.Context())
	defer fwdCancel()
	stopWatch := context.AfterFunc(h.lifetimeContext(), fwdCancel)
	defer stopWatch()

	req, err := http.NewRequestWithContext(fwdCtx, http.MethodPost, h.proxyURL, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "failed to construct proxy request", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Authorization", "Bearer "+h.gatewayToken)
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

	resp, err := h.client.Do(req)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("lark sidecar forward failed", "task_id", h.taskID, "error", err)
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

// singleConnListener hands one pre-established TLS connection to http.Server
// and then signals EOF on the next Accept once that connection closes.
type singleConnListener struct {
	connCh   chan net.Conn
	closedCh chan struct{}
	once     sync.Once
	addr     net.Addr
}

func newSingleConnListener(conn net.Conn) *singleConnListener {
	l := &singleConnListener{
		connCh:   make(chan net.Conn, 1),
		closedCh: make(chan struct{}),
		addr:     conn.LocalAddr(),
	}
	l.connCh <- &notifyCloseConn{Conn: conn, onClose: l.closeDone}
	return l
}

func (l *singleConnListener) closeDone() {
	l.once.Do(func() { close(l.closedCh) })
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.connCh:
		return c, nil
	case <-l.closedCh:
		return nil, io.EOF
	}
}

func (l *singleConnListener) Close() error {
	l.closeDone()
	return nil
}

func (l *singleConnListener) Addr() net.Addr { return l.addr }

type notifyCloseConn struct {
	net.Conn
	onClose func()
}

func (c *notifyCloseConn) Close() error {
	err := c.Conn.Close()
	c.onClose()
	return err
}

type larkSidecarCanonical struct {
	Version      string
	Method       string
	Host         string
	PathAndQuery string
	BodySHA256   string
	Timestamp    string
	Identity     string
	AuthHeader   string
}

func signLarkSidecarHMAC(key []byte, c larkSidecarCanonical) string {
	canonical := strings.Join([]string{
		c.Version,
		c.Method,
		c.Host,
		c.PathAndQuery,
		c.BodySHA256,
		c.Timestamp,
		c.Identity,
		c.AuthHeader,
	}, "\n")
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyLarkSidecarHMAC(key []byte, now time.Time, c larkSidecarCanonical, signature string) error {
	ts, err := strconv.ParseInt(c.Timestamp, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid timestamp: %w", err)
	}
	if math.Abs(float64(now.Unix()-ts)) > larkSidecarMaxDriftSecs {
		return errors.New("timestamp drift exceeded")
	}
	expected := signLarkSidecarHMAC(key, c)
	if !hmac.Equal([]byte(expected), []byte(strings.ToLower(signature))) {
		return errors.New("signature mismatch")
	}
	return nil
}

func resolveLarkCLIBinary() string {
	res, ok := defaultLarkCLIInstaller.ResolveExisting(context.Background())
	if !ok {
		return ""
	}
	return res.Path
}
