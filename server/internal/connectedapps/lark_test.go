package connectedapps

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAllowedLarkTarget(t *testing.T) {
	okCases := []struct {
		brand  string
		target string
		want   string
	}{
		{LarkBrandFeishu, "https://open.feishu.cn", "https://open.feishu.cn"},
		{LarkBrandLark, "https://open.larksuite.com", "https://open.larksuite.com"},
	}
	for _, tc := range okCases {
		got, err := AllowedLarkTarget(tc.brand, tc.target)
		if err != nil || got != tc.want {
			t.Fatalf("AllowedLarkTarget(%q, %q) = (%q, %v), want (%q, nil)", tc.brand, tc.target, got, err, tc.want)
		}
	}

	badCases := [][2]string{
		{LarkBrandFeishu, "http://open.feishu.cn"},
		{LarkBrandFeishu, "https://open.larksuite.com"},
		{LarkBrandLark, "https://open.feishu.cn"},
		{LarkBrandFeishu, "https://evil.example"},
		{LarkBrandFeishu, "https://open.feishu.cn:8443"},
		{LarkBrandFeishu, "https://user:pass@open.feishu.cn"},
		{LarkBrandFeishu, "https://open.feishu.cn/open-apis/im/v1/messages"},
		{LarkBrandFeishu, "https://open.feishu.cn?x=1"},
		// MCP is refused until each MCP tool can be classified (MUL-11143).
		{LarkBrandFeishu, "https://mcp.feishu.cn"},
		{LarkBrandLark, "https://mcp.larksuite.com"},
	}
	for _, tc := range badCases {
		if got, err := AllowedLarkTarget(tc[0], tc[1]); err == nil {
			t.Fatalf("AllowedLarkTarget(%q, %q) unexpectedly allowed as %q", tc[0], tc[1], got)
		}
	}
}

func TestValidateLarkProxyPath(t *testing.T) {
	for _, good := range []string{
		"/open-apis/calendar/v4/calendars?page_size=20",
		"/open-apis/docs_ai/v1/documents/doc123/fetch",
		"/open-apis/im/v1/messages",
	} {
		if err := ValidateLarkProxyPath(good); err != nil {
			t.Fatalf("ValidateLarkProxyPath(%q) unexpected error: %v", good, err)
		}
	}

	for _, bad := range []string{
		"",
		"/open-apis/auth/v3/tenant_access_token/internal",
		"/open-apis/auth/v3/app_access_token/internal",
		"/open-apis/Auth/v3/tenant_access_token/internal",
		"/open-apis/%61uth/v3/tenant_access_token/internal",
		"/open-apis/auth",
		"/open-apis/im/../auth/v3/tenant_access_token",
		"/open-apis/im/%2e%2e/auth/v3/tenant_access_token",
		"/open-apis/im/v1/messages#frag",
		"/open-apis/im/v1/%zz",
		"/open-apis/im\\v1/messages",
		"//open.feishu.cn/open-apis/im/v1/messages",
		"/oauth/v3/token",
		"/open-apis/im/v1/messages\r\nX-Injected: 1",
		"/mcp",
		"/mcp/v1",
		"/MCP",
	} {
		if err := ValidateLarkProxyPath(bad); err == nil {
			t.Fatalf("ValidateLarkProxyPath(%q) expected error, got nil", bad)
		}
	}
}

func TestIsLarkMCPRequest(t *testing.T) {
	const open, auth = "https://open.feishu.cn", "Authorization"
	for _, tc := range []struct {
		target, path, header string
	}{
		{"https://mcp.feishu.cn", "/mcp", "X-Lark-MCP-UAT"},
		{"https://mcp.feishu.cn", "/open-apis/im/v1/messages", auth},
		{"https://MCP.larksuite.com", "/open-apis/im/v1/messages", auth},
		{open, "/mcp", auth},
		{open, "/mcp/v1/tools/call", auth},
		{open, "/MCP?x=1", auth},
		{open, "/%6dcp", auth},
		{open, "//mcp", auth},
		{open, "/open-apis/im/v1/messages", "X-Lark-MCP-UAT"},
		{open, "/open-apis/im/v1/messages", "x-lark-mcp-tat"},
	} {
		if !IsLarkMCPRequest(tc.target, tc.path, tc.header) {
			t.Errorf("IsLarkMCPRequest(%q, %q, %q) = false, want true", tc.target, tc.path, tc.header)
		}
	}
	for _, tc := range [][3]string{
		{open, "/open-apis/im/v1/messages", auth},
		{open, "/open-apis/mcp/v1/x", auth},
		{"https://open.larksuite.com", "/open-apis/docx/v1/documents?mcp=1", auth},
	} {
		if IsLarkMCPRequest(tc[0], tc[1], tc[2]) {
			t.Errorf("IsLarkMCPRequest(%q, %q, %q) = true, want false", tc[0], tc[1], tc[2])
		}
	}
}

func TestClassifyLarkProxyRequest(t *testing.T) {
	cases := []struct {
		method string
		path   string
		slug   string
		class  string
	}{
		{http.MethodGet, "/open-apis/calendar/v4/calendars", "feishu_calendar_read", ClassRead},
		{http.MethodPost, "/open-apis/docs_ai/v1/documents/d1/fetch", "feishu_docs_fetch_doc", ClassRead},
		{http.MethodPost, "/open-apis/docs_ai/v1/documents", "feishu_docs_create_doc", ClassWrite},
		{http.MethodPost, "/open-apis/drive/v1/medias/upload_all", "feishu_drive_upload_media", ClassWrite},
		{http.MethodPost, "/open-apis/im/v1/messages?receive_id_type=chat_id", "feishu_im_send_message", ClassSend},
		{http.MethodPost, "/open-apis/im/v1/messages/om_1/reply", "feishu_im_reply_message", ClassSend},
		{http.MethodPost, "/open-apis/im/v1/messages/merge_forward", "feishu_im_send_message", ClassSend},
		{http.MethodPost, "/open-apis/message/v4/batch_send", "feishu_im_send_message", ClassSend},
		{http.MethodPost, "/open-apis/mail/v1/user_mailboxes/me/messages/send", "feishu_mail_send_mail", ClassSend},
		{http.MethodDelete, "/open-apis/task/v2/tasks/t1", "feishu_task_delete", ClassDelete},
		{http.MethodPost, "/open-apis/docx/v1/documents/d1/blocks/b1/children/batch_delete", "feishu_docs_delete", ClassDelete},
		{http.MethodPost, "/open-apis/drive/v1/permissions/doc1/members", "feishu_drive_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/bitable/v1/apps/a1/tables/t1/records/search", "feishu_base_search", ClassRead},
	}
	for _, tc := range cases {
		slug, class := ClassifyLarkProxyRequest(tc.method, tc.path)
		if slug != tc.slug || class != tc.class {
			t.Errorf("ClassifyLarkProxyRequest(%s, %s) = (%q, %q), want (%q, %q)",
				tc.method, tc.path, slug, class, tc.slug, tc.class)
		}
	}
}

func TestResolveLarkScopesAndDomains(t *testing.T) {
	def := ResolveLarkScopes(nil, nil, "")
	if !strings.Contains(def, "offline_access") || !strings.Contains(def, "docx:document") {
		t.Fatalf("default scopes missing expected entries: %q", def)
	}
	domains := DomainsFromScopes(def)
	if len(domains) != 9 {
		t.Fatalf("default domains count = %d (%v), want 9", len(domains), domains)
	}

	merged := ResolveLarkScopes([]string{"mail"}, []string{"okr:okr:readonly"}, def)
	if !strings.Contains(merged, "mail:user_mailbox.message:readonly") || !strings.Contains(merged, "okr:okr:readonly") || !strings.Contains(merged, "docx:document") {
		t.Fatalf("merged scopes = %q, missing incremental scopes", merged)
	}
	mergedDomains := DomainsFromScopes(merged)
	if len(mergedDomains) != 11 {
		t.Fatalf("merged domains = %v, want 11", mergedDomains)
	}
}

func TestLarkErrorDetectors(t *testing.T) {
	if !IsLarkTokenExpiredError(http.StatusUnauthorized, nil) {
		t.Fatal("expected HTTP 401 to be token expired")
	}
	if !IsLarkTokenExpiredError(http.StatusOK, []byte(`{"code":99991677,"msg":"token expired"}`)) {
		t.Fatal("expected 99991677 to be token expired")
	}
	if IsLarkTokenExpiredError(http.StatusOK, []byte(`{"code":0,"data":{}}`)) {
		t.Fatal("expected code 0 not to be token expired")
	}

	body := []byte(`{"code":99991679,"msg":"Unauthorized","error":{"permission_violations":[{"type":"action_scope_required","subject":"mail:user_mailbox.message:readonly"}]}}`)
	code, scopes, ok := ExtractLarkMissingScopes(body)
	if !ok || code != 99991679 || len(scopes) != 1 || scopes[0] != "mail:user_mailbox.message:readonly" {
		t.Fatalf("ExtractLarkMissingScopes = (%d, %v, %v)", code, scopes, ok)
	}
}

func TestLarkRefreshTerminalReasonAndJSONEncoding(t *testing.T) {
	if reason, terminal := larkRefreshTerminalReason(LarkTokenResponse{Code: 20037}); !terminal || !strings.Contains(reason, "20037") {
		t.Fatalf("code 20037 = (%q, %v), want terminal", reason, terminal)
	}
	if reason, terminal := larkRefreshTerminalReason(LarkTokenResponse{Code: 20064}); !terminal || !strings.Contains(reason, "20064") {
		t.Fatalf("code 20064 = (%q, %v), want terminal", reason, terminal)
	}
	if _, terminal := larkRefreshTerminalReason(LarkTokenResponse{Code: 20050}); terminal {
		t.Fatal("code 20050 (transient refresh error) must remain retryable")
	}

	var gotCT string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":20037,"error_description":"refresh token expired"}`))
	}))
	defer srv.Close()

	up := &httpLarkUpstream{client: srv.Client()}
	tok, err := up.postTokenJSON(context.Background(), srv.URL, map[string]string{
		"grant_type":    "refresh_token",
		"refresh_token": "rt_old",
		"client_id":     "cli_1",
		"client_secret": "sec_1",
	})
	if err != nil {
		t.Fatalf("postTokenJSON: %v", err)
	}
	if !strings.HasPrefix(gotCT, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", gotCT)
	}
	if gotBody["grant_type"] != "refresh_token" || gotBody["refresh_token"] != "rt_old" || gotBody["client_id"] != "cli_1" {
		t.Fatalf("unexpected JSON body: %+v", gotBody)
	}
	if tok.Code != 20037 || tok.ErrorDesc != "refresh token expired" {
		t.Fatalf("parsed token response = %+v, want code=20037", tok)
	}
}

// The gateway cannot see whether the daemon's sidecar and verified binary are
// ready, so its hint defers to Connected Apps and never sends the agent to
// `lark-cli` on PATH (MUL-11230).
func TestCLIAppHintDefersToVerifiedBinary(t *testing.T) {
	text := cliAppHint()["content"].([]map[string]any)[0]["text"].(string)
	for _, want := range []string{"LARK_CLI_PATH", "never `lark-cli` from `PATH`", "apps_request_connection", "unavailable"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, "directly in your shell") || strings.Contains(text, "`lark-cli skills list`") {
		t.Errorf("hint must not point at an unverified lark-cli: %q", text)
	}
}
