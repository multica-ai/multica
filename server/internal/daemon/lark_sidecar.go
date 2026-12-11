package daemon

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
)

// larksuite/cli/sidecar Protocol V1 constants (mirrored so the daemon stays
// decoupled from larksuite/cli's go.mod while speaking its exact wire format).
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
)

var allowedLarkSidecarHosts = map[string]bool{
	"open.feishu.cn":    true,
	"mcp.feishu.cn":     true,
	"open.larksuite.com": true,
	"mcp.larksuite.com":  true,
}

type larkSidecarBroker struct {
	server    *http.Server
	listener  net.Listener
	proxyKey  string
	appID     string
	brand     string
	cliBinary string
	once      sync.Once
}

func (b *larkSidecarBroker) Close() {
	if b == nil {
		return
	}
	b.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = b.server.Shutdown(ctx)
		_ = b.listener.Close()
	})
}

func (b *larkSidecarBroker) EnvVars() map[string]string {
	if b == nil {
		return nil
	}
	env := map[string]string{
		"LARKSUITE_CLI_AUTH_PROXY":  "http://" + b.listener.Addr().String(),
		"LARKSUITE_CLI_PROXY_KEY":   b.proxyKey,
		"LARKSUITE_CLI_APP_ID":      b.appID,
		"LARKSUITE_CLI_BRAND":       b.brand,
		"LARKSUITE_CLI_STRICT_MODE": "user",
		"LARKSUITE_CLI_DEFAULT_AS":  "user",
	}
	if b.cliBinary != "" {
		env["LARK_CLI_PATH"] = b.cliBinary
	}
	return env
}

// AnnotateConnectedApps marks the Feishu / Lark CLI entry when lark-cli was not
// found on the daemon host so the runtime brief surfaces an actionable hint.
func (b *larkSidecarBroker) AnnotateConnectedApps(apps []runtimeapps.ConnectedApp) {
	if b == nil || b.cliBinary != "" {
		return
	}
	for i := range apps {
		if apps[i].Provider == connectedapps.CLIProvider &&
			strings.EqualFold(apps[i].ToolkitSlug, connectedapps.LarkAppSlug) {
			apps[i].CLIBinaryMissing = true
		}
	}
}

// startTaskLarkSidecar starts a task-scoped loopback auth sidecar whenever the
// run has a connected Feishu / Lark CLI app. The agent sandbox receives only
// the loopback URL + ephemeral HMAC key; real Feishu tokens never leave the
// Multica server.
func startTaskLarkSidecar(
	lifetimeCtx context.Context,
	taskID string,
	apps []runtimeapps.ConnectedApp,
	gatewayToken string,
	serverBaseURL string,
	httpClient *http.Client,
	logger *slog.Logger,
) (*larkSidecarBroker, error) {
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

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("lark sidecar: listen loopback: %w", err)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 65 * time.Second}
	}
	brand := connectedapps.NormalizeLarkBrand(larkApp.CLIBrand)
	handler := &larkSidecarHandler{
		taskID:       taskID,
		key:          []byte(proxyKey),
		proxyURL:     proxyURL,
		gatewayToken: gatewayToken,
		client:       httpClient,
		logger:       logger,
		now:          time.Now,
	}
	cliBinary := resolveLarkCLIBinary()
	if cliBinary == "" && logger != nil {
		logger.Warn("lark-cli binary not found on daemon host; install a -tags authsidecar build of lark-cli or set MULTICA_LARK_CLI_PATH", "task_id", taskID)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	broker := &larkSidecarBroker{
		server:    server,
		listener:  listener,
		proxyKey:  proxyKey,
		appID:     strings.TrimSpace(larkApp.CLIAppID),
		brand:     brand,
		cliBinary: cliBinary,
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

type larkSidecarHandler struct {
	taskID       string
	key          []byte
	proxyURL     string
	gatewayToken string
	client       *http.Client
	logger       *slog.Logger
	now          func() time.Time
}

func (h *larkSidecarHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, h.proxyURL, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "failed to construct proxy request", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Authorization", "Bearer "+h.gatewayToken)
	req.Header.Set(connectedapps.HeaderLarkProxyTarget, "https://"+strings.ToLower(targetURL.Host))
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
	if explicit := strings.TrimSpace(os.Getenv("MULTICA_LARK_CLI_PATH")); explicit != "" {
		if info, err := os.Stat(explicit); err == nil && !info.IsDir() {
			return explicit
		}
	}
	binName := "lark-cli"
	if runtime.GOOS == "windows" {
		binName = "lark-cli.exe"
	}
	if selfBin, err := resolveSelfExecutable(); err == nil {
		sibling := filepath.Join(filepath.Dir(selfBin), binName)
		if info, err := os.Stat(sibling); err == nil && !info.IsDir() {
			return sibling
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cached := filepath.Join(home, ".multica", "bin", binName)
		if info, err := os.Stat(cached); err == nil && !info.IsDir() {
			return cached
		}
	}
	if p, err := exec.LookPath(binName); err == nil {
		return p
	}
	return ""
}
