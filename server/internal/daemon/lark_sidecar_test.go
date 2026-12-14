package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
)

func TestLarkSidecar_VerifyAndForward(t *testing.T) {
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
	broker, err := startTaskLarkSidecar(ctx, "task-1", apps, "run-tok-xyz", "", upstream.Client(), nil)
	if err != nil || broker == nil {
		t.Fatalf("startTaskLarkSidecar failed: broker=%v err=%v", broker, err)
	}
	defer broker.Close()

	env := broker.EnvVars()
	if env["LARKSUITE_CLI_APP_ID"] != "cli_test123" || env["LARKSUITE_CLI_BRAND"] != "feishu" || env["LARKSUITE_CLI_STRICT_MODE"] != "user" {
		t.Fatalf("unexpected env vars: %+v", env)
	}

	reqBody := []byte(`{"receive_id":"oc_123"}`)
	sum := sha256.Sum256(reqBody)
	bodyHex := hex.EncodeToString(sum[:])
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	pathAndQuery := "/open-apis/im/v1/messages?receive_id_type=chat_id"
	sig := signLarkSidecarHMAC([]byte(env["LARKSUITE_CLI_PROXY_KEY"]), larkSidecarCanonical{
		Version:      larkSidecarProtocolV1,
		Method:       http.MethodPost,
		Host:         "open.feishu.cn",
		PathAndQuery: pathAndQuery,
		BodySHA256:   bodyHex,
		Timestamp:    ts,
		Identity:     "user",
		AuthHeader:   "Authorization",
	})

	req, _ := http.NewRequest(http.MethodPost, env["LARKSUITE_CLI_AUTH_PROXY"]+pathAndQuery, bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(hdrLarkProxyVersion, larkSidecarProtocolV1)
	req.Header.Set(hdrLarkProxyTarget, "https://open.feishu.cn")
	req.Header.Set(hdrLarkProxyIdentity, "user")
	req.Header.Set(hdrLarkProxyAuthHeader, "Authorization")
	req.Header.Set(hdrLarkProxyTimestamp, ts)
	req.Header.Set(hdrLarkBodySHA256, bodyHex)
	req.Header.Set(hdrLarkProxySignature, sig)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("sidecar request failed: %v", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(respBody) != `{"code":0,"data":{"ok":true}}` {
		t.Fatalf("sidecar response = %d %s", resp.StatusCode, respBody)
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

	// Negative check: tampered signature is rejected with 401.
	badReq, _ := http.NewRequest(http.MethodPost, env["LARKSUITE_CLI_AUTH_PROXY"]+pathAndQuery, bytes.NewReader(reqBody))
	badReq.Header = req.Header.Clone()
	badReq.Header.Set(hdrLarkProxySignature, "deadbeef")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("tampered request err: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tampered signature status = %d, want 401", badResp.StatusCode)
	}

	// Negative checks: non-allowlisted target host or malformed target origin is rejected with 403.
	for _, badTarget := range []string{
		"https://evil.example",
		"https://user:pass@open.feishu.cn",
		"https://open.feishu.cn/open-apis/im/v1/messages",
		"https://open.feishu.cn?x=1",
		"https://open.feishu.cn#frag",
	} {
		ssrfReq, _ := http.NewRequest(http.MethodPost, env["LARKSUITE_CLI_AUTH_PROXY"]+pathAndQuery, bytes.NewReader(reqBody))
		ssrfReq.Header = req.Header.Clone()
		ssrfReq.Header.Set(hdrLarkProxyTarget, badTarget)
		ssrfResp, err := http.DefaultClient.Do(ssrfReq)
		if err != nil {
			t.Fatalf("ssrf request (%s) err: %v", badTarget, err)
		}
		_ = ssrfResp.Body.Close()
		if ssrfResp.StatusCode != http.StatusForbidden {
			t.Fatalf("target %q status = %d, want 403", badTarget, ssrfResp.StatusCode)
		}
	}
}
