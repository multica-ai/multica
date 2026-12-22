package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
)

func offlineStubLarkInstaller(binPath string) *larkCLIInstaller {
	return &larkCLIInstaller{
		goos:   "darwin",
		goarch: "arm64",
		manifest: larkCLIManifest{
			Version:    "1.0.101",
			MinVersion: "1.0.0",
		},
		cacheDir: func() (string, error) { return "", errors.New("offline") },
		probeBinary: func(context.Context, string) (string, error) {
			return "v1.0.101", nil
		},
		lookPath: func(string) (string, error) {
			if binPath == "" {
				return "", errors.New("not found")
			}
			return binPath, nil
		},
		getenv: func(string) string { return "" },
		now:    time.Now,
	}
}

func TestLarkSidecar_ProxyPluginConnectAndForward(t *testing.T) {
	var gotAuth, gotTarget, gotMethod, gotPath, gotIdentity, gotAuthHeader, gotBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotTarget = r.Header.Get(connectedapps.HeaderLarkProxyTarget)
		gotMethod = r.Header.Get(connectedapps.HeaderLarkProxyMethod)
		gotPath = r.Header.Get(connectedapps.HeaderLarkProxyPath)
		gotIdentity = r.Header.Get(connectedapps.HeaderLarkProxyIdentity)
		gotAuthHeader = r.Header.Get(connectedapps.HeaderLarkProxyAuthHeader)
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(connectedapps.HeaderLarkMissingScopes, "mail:user_mailbox.message:readonly")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0,"data":{"ok":true}}`))
	}))
	defer upstream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	fakeBin := t.TempDir() + "/lark-cli"
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	apps := []runtimeapps.ConnectedApp{{
		Provider:      connectedapps.CLIProvider,
		ServerName:    "lark-cli",
		ToolkitSlug:   connectedapps.LarkAppSlug,
		ToolkitName:   connectedapps.LarkAppName,
		AccountScope:  connectedapps.ScopePersonal,
		AccountStatus: "connected",
		CLIBrand:      connectedapps.LarkBrandFeishu,
		CLIAppID:      "cli_test123",
		CLIProxyURL:   upstream.URL,
	}}
	broker, err := startTaskLarkSidecar(ctx, "task-1", apps, "run-tok-xyz", "", upstream.Client(), nil, larkSidecarOptions{
		TaskTempDir: t.TempDir(),
		Installer:   offlineStubLarkInstaller(fakeBin),
	})
	if err != nil || broker == nil {
		t.Fatalf("startTaskLarkSidecar failed: broker=%v err=%v", broker, err)
	}
	defer broker.Close()

	env := broker.EnvVars()
	if env["LARKSUITE_CLI_PROXY_ENABLE"] != "1" ||
		env["LARKSUITE_CLI_APP_ID"] != "cli_test123" ||
		env["LARKSUITE_CLI_BRAND"] != "feishu" ||
		env["LARKSUITE_CLI_STRICT_MODE"] != "user" ||
		env["LARKSUITE_CLI_DEFAULT_AS"] != "user" ||
		env["LARK_CLI_PATH"] != fakeBin ||
		!strings.HasPrefix(env["LARKSUITE_CLI_USER_ACCESS_TOKEN"], "multica-proxy-") {
		t.Fatalf("unexpected env vars: %+v", env)
	}
	if _, hasLegacy := env["LARKSUITE_CLI_AUTH_PROXY"]; hasLegacy {
		t.Fatalf("Proxy-Plugin mode must not export LARKSUITE_CLI_AUTH_PROXY (would trip official binary fail-closed guard)")
	}

	// Build an HTTP client configured identically to official lark-cli's
	// internal/transport/config.go Proxy-Plugin mode (fixed loopback proxy +
	// custom root CA from LARKSUITE_CLI_CA_PATH).
	caBytes, err := os.ReadFile(env["LARKSUITE_CLI_CA_PATH"])
	if err != nil {
		t.Fatalf("read CA PEM: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		t.Fatal("failed to parse ephemeral CA PEM")
	}
	proxyURL, err := url.Parse(env["LARKSUITE_CLI_PROXY_ADDRESS"])
	if err != nil {
		t.Fatalf("parse proxy addr: %v", err)
	}
	cliClient := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				MinVersion: tls.VersionTLS12,
			},
		},
	}

	// 1. OpenAPI request carrying Authorization: Bearer <placeholder>
	reqBody := []byte(`{"receive_id":"oc_123"}`)
	pathAndQuery := "/open-apis/im/v1/messages?receive_id_type=chat_id"
	req, _ := http.NewRequest(http.MethodPost, "https://open.feishu.cn"+pathAndQuery, bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+env["LARKSUITE_CLI_USER_ACCESS_TOKEN"])

	resp, err := cliClient.Do(req)
	if err != nil {
		t.Fatalf("Proxy-Plugin OpenAPI request failed: %v", err)
	}
	respBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(respBody) != `{"code":0,"data":{"ok":true}}` {
		t.Fatalf("response = %d %s", resp.StatusCode, respBody)
	}
	if resp.Header.Get(connectedapps.HeaderLarkMissingScopes) != "mail:user_mailbox.message:readonly" {
		t.Fatalf("missing scopes header not forwarded: %q", resp.Header.Get(connectedapps.HeaderLarkMissingScopes))
	}
	if gotAuth != "Bearer run-tok-xyz" || gotTarget != "https://open.feishu.cn" ||
		gotMethod != http.MethodPost || gotPath != pathAndQuery ||
		gotIdentity != "user" || gotAuthHeader != "Authorization" || gotBody != string(reqBody) {
		t.Fatalf("upstream saw auth=%q target=%q method=%q path=%q id=%q hdr=%q body=%q",
			gotAuth, gotTarget, gotMethod, gotPath, gotIdentity, gotAuthHeader, gotBody)
	}

	// 2. MCP request carrying X-Lark-MCP-UAT: <placeholder>
	mcpReq, _ := http.NewRequest(http.MethodPost, "https://mcp.feishu.cn/mcp", bytes.NewReader([]byte(`{"jsonrpc":"2.0"}`)))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set(hdrLarkMCPUAT, env["LARKSUITE_CLI_USER_ACCESS_TOKEN"])
	mcpResp, err := cliClient.Do(mcpReq)
	if err != nil {
		t.Fatalf("Proxy-Plugin MCP request failed: %v", err)
	}
	_ = mcpResp.Body.Close()
	if mcpResp.StatusCode != http.StatusOK || gotTarget != "https://mcp.feishu.cn" || gotAuthHeader != hdrLarkMCPUAT {
		t.Fatalf("MCP forward got status=%d target=%q hdr=%q", mcpResp.StatusCode, gotTarget, gotAuthHeader)
	}

	// 3. Negative check: missing or wrong placeholder token is rejected with 401.
	badTokReq, _ := http.NewRequest(http.MethodGet, "https://open.feishu.cn/open-apis/im/v1/chats", nil)
	badTokReq.Header.Set("Authorization", "Bearer wrong-token")
	badTokResp, err := cliClient.Do(badTokReq)
	if err != nil {
		t.Fatalf("bad token request err: %v", err)
	}
	_ = badTokResp.Body.Close()
	if badTokResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong placeholder status = %d, want 401", badTokResp.StatusCode)
	}

	// 4. Negative check: non-allowlisted host CONNECT is rejected with 403.
	ssrfReq, _ := http.NewRequest(http.MethodGet, "https://evil.example/secret", nil)
	ssrfReq.Header.Set("Authorization", "Bearer "+env["LARKSUITE_CLI_USER_ACCESS_TOKEN"])
	if _, err := cliClient.Do(ssrfReq); err == nil || !strings.Contains(err.Error(), "Forbidden") {
		t.Fatalf("non-allowlisted CONNECT error = %v, want Forbidden", err)
	}

	// 5. Close removes the ephemeral CA cert file cleanly.
	caPath := env["LARKSUITE_CLI_CA_PATH"]
	broker.Close()
	if _, err := os.Stat(caPath); !os.IsNotExist(err) {
		t.Fatalf("expected CA cert %q to be removed on Close, stat err=%v", caPath, err)
	}
}

func TestLarkSidecar_CloseTerminatesHijackedKeepAliveTunnel(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer upstream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	fakeBin := t.TempDir() + "/lark-cli"
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	apps := []runtimeapps.ConnectedApp{{
		Provider:      connectedapps.CLIProvider,
		ServerName:    "lark-cli",
		ToolkitSlug:   connectedapps.LarkAppSlug,
		AccountScope:  connectedapps.ScopePersonal,
		AccountStatus: "connected",
		CLIBrand:      connectedapps.LarkBrandFeishu,
		CLIAppID:      "cli_test123",
		CLIProxyURL:   upstream.URL,
	}}
	broker, err := startTaskLarkSidecar(ctx, "task-close", apps, "run-tok-xyz", "", upstream.Client(), nil, larkSidecarOptions{
		TaskTempDir: t.TempDir(),
		Installer:   offlineStubLarkInstaller(fakeBin),
	})
	if err != nil || broker == nil {
		t.Fatalf("startTaskLarkSidecar failed: %v", err)
	}
	defer broker.Close()

	env := broker.EnvVars()
	caBytes, err := os.ReadFile(env["LARKSUITE_CLI_CA_PATH"])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caBytes)
	proxyURL, _ := url.Parse(env["LARKSUITE_CLI_PROXY_ADDRESS"])
	cliClient := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{
				RootCAs:    pool,
				MinVersion: tls.VersionTLS12,
			},
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     30 * time.Second,
		},
	}

	// First request establishes a hijacked TLS keep-alive tunnel and succeeds.
	req1, _ := http.NewRequest(http.MethodGet, "https://open.feishu.cn/open-apis/calendar/v4/calendars", nil)
	req1.Header.Set("Authorization", "Bearer "+env["LARKSUITE_CLI_USER_ACCESS_TOKEN"])
	resp1, err := cliClient.Do(req1)
	if err != nil {
		t.Fatalf("first request failed: %v", err)
	}
	_, _ = io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || upstreamHits.Load() != 1 {
		t.Fatalf("first request got status=%d hits=%d", resp1.StatusCode, upstreamHits.Load())
	}

	// Cancel task lifetime and close broker; existing keep-alive tunnel must be terminated immediately.
	cancel()
	broker.Close()

	req2, _ := http.NewRequest(http.MethodGet, "https://open.feishu.cn/open-apis/calendar/v4/calendars", nil)
	req2.Header.Set("Authorization", "Bearer "+env["LARKSUITE_CLI_USER_ACCESS_TOKEN"])
	resp2, err := cliClient.Do(req2)
	if err == nil {
		_ = resp2.Body.Close()
		t.Fatalf("expected second request over closed keep-alive tunnel to fail, got status %d", resp2.StatusCode)
	}
	if got := upstreamHits.Load(); got != 1 {
		t.Fatalf("closed sidecar forwarded post-close request to upstream (hits=%d, want 1)", got)
	}
}

func TestLarkSidecar_LegacyHMACStillWorks(t *testing.T) {
	var gotTarget string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTarget = r.Header.Get(connectedapps.HeaderLarkProxyTarget)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":0}`))
	}))
	defer upstream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	apps := []runtimeapps.ConnectedApp{{
		Provider:      connectedapps.CLIProvider,
		ServerName:    "lark-cli",
		ToolkitSlug:   connectedapps.LarkAppSlug,
		AccountScope:  connectedapps.ScopePersonal,
		AccountStatus: "connected",
		CLIBrand:      connectedapps.LarkBrandFeishu,
		CLIAppID:      "cli_test123",
		CLIProxyURL:   upstream.URL,
	}}
	broker, err := startTaskLarkSidecar(ctx, "task-legacy", apps, "run-tok-xyz", "", upstream.Client(), nil, larkSidecarOptions{
		TaskTempDir: t.TempDir(),
		Installer:   offlineStubLarkInstaller(""),
	})
	if err != nil || broker == nil {
		t.Fatalf("startTaskLarkSidecar failed: %v", err)
	}
	defer broker.Close()

	proxyBase := "http://" + broker.listener.Addr().String()
	reqBody := []byte(`{"receive_id":"oc_123"}`)
	sum := sha256.Sum256(reqBody)
	bodyHex := hex.EncodeToString(sum[:])
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	pathAndQuery := "/open-apis/im/v1/messages"
	sig := signLarkSidecarHMAC([]byte(broker.proxyKey), larkSidecarCanonical{
		Version:      larkSidecarProtocolV1,
		Method:       http.MethodPost,
		Host:         "open.feishu.cn",
		PathAndQuery: pathAndQuery,
		BodySHA256:   bodyHex,
		Timestamp:    ts,
		Identity:     "user",
		AuthHeader:   "Authorization",
	})

	req, _ := http.NewRequest(http.MethodPost, proxyBase+pathAndQuery, bytes.NewReader(reqBody))
	req.Header.Set(hdrLarkProxyVersion, larkSidecarProtocolV1)
	req.Header.Set(hdrLarkProxyTarget, "https://open.feishu.cn")
	req.Header.Set(hdrLarkProxyIdentity, "user")
	req.Header.Set(hdrLarkProxyAuthHeader, "Authorization")
	req.Header.Set(hdrLarkProxyTimestamp, ts)
	req.Header.Set(hdrLarkBodySHA256, bodyHex)
	req.Header.Set(hdrLarkProxySignature, sig)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("legacy HMAC request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || gotTarget != "https://open.feishu.cn" {
		t.Fatalf("legacy HMAC got status=%d target=%q", resp.StatusCode, gotTarget)
	}

	// Negative check: tampered signature rejected with 401.
	badReq, _ := http.NewRequest(http.MethodPost, proxyBase+pathAndQuery, bytes.NewReader(reqBody))
	badReq.Header = req.Header.Clone()
	badReq.Header.Set(hdrLarkProxySignature, "deadbeef")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("bad sig err: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad sig status = %d, want 401", badResp.StatusCode)
	}

	// Negative checks: malformed or non-allowlisted targets rejected with 403.
	for _, badTarget := range []string{
		"https://evil.example",
		"https://user:pass@open.feishu.cn",
		"https://open.feishu.cn/open-apis/im/v1/messages",
		"https://open.feishu.cn?x=1",
		"https://open.feishu.cn#frag",
	} {
		ssrfReq, _ := http.NewRequest(http.MethodPost, proxyBase+pathAndQuery, bytes.NewReader(reqBody))
		ssrfReq.Header = req.Header.Clone()
		ssrfReq.Header.Set(hdrLarkProxyTarget, badTarget)
		ssrfResp, err := http.DefaultClient.Do(ssrfReq)
		if err != nil {
			t.Fatalf("ssrf (%s) err: %v", badTarget, err)
		}
		_ = ssrfResp.Body.Close()
		if ssrfResp.StatusCode != http.StatusForbidden {
			t.Fatalf("target %q status = %d, want 403", badTarget, ssrfResp.StatusCode)
		}
	}
}

// The brief prints a lark-cli invocation only when the sidecar runs with a
// verified binary; every other state is annotated here (MUL-11230).
func TestLarkSidecarAnnotateConnectedAppsByReadiness(t *testing.T) {
	t.Parallel()
	lark := func(status string) []runtimeapps.ConnectedApp {
		return []runtimeapps.ConnectedApp{
			{Provider: connectedapps.CLIProvider, ToolkitSlug: connectedapps.LarkAppSlug, AccountStatus: status},
			{Provider: "multica", ToolkitSlug: "gmail", AccountStatus: "connected"},
		}
	}
	cases := []struct {
		name        string
		broker      *larkSidecarBroker
		status      string
		wantMissing bool
		wantProxy   bool
	}{
		{"ready", &larkSidecarBroker{cliBinary: "/bin/lark-cli"}, "connected", false, false},
		{"binary missing", &larkSidecarBroker{}, "connected", true, false},
		{"sidecar did not start", nil, "connected", false, true},
		{"not connected", nil, "not_connected", false, false},
	}
	for _, tc := range cases {
		apps := lark(tc.status)
		tc.broker.AnnotateConnectedApps(apps)
		if apps[0].CLIBinaryMissing != tc.wantMissing || apps[0].CLIProxyUnavailable != tc.wantProxy {
			t.Errorf("%s: CLIBinaryMissing=%v CLIProxyUnavailable=%v, want %v %v",
				tc.name, apps[0].CLIBinaryMissing, apps[0].CLIProxyUnavailable, tc.wantMissing, tc.wantProxy)
		}
		if apps[1].CLIBinaryMissing || apps[1].CLIProxyUnavailable {
			t.Errorf("%s: non-CLI app was annotated: %+v", tc.name, apps[1])
		}
	}
}
