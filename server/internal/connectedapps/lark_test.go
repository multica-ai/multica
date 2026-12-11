package connectedapps

import (
	"net/http"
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
		{LarkBrandFeishu, "https://mcp.feishu.cn", "https://mcp.feishu.cn"},
		{LarkBrandLark, "https://open.larksuite.com", "https://open.larksuite.com"},
		{LarkBrandLark, "https://mcp.larksuite.com", "https://mcp.larksuite.com"},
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
		"/mcp",
		"/mcp/v1",
	} {
		if err := ValidateLarkProxyPath(good); err != nil {
			t.Fatalf("ValidateLarkProxyPath(%q) unexpected error: %v", good, err)
		}
	}

	for _, bad := range []string{
		"",
		"/open-apis/auth/v3/tenant_access_token/internal",
		"/open-apis/auth/v3/app_access_token/internal",
		"/open-apis/im/../auth/v3/tenant_access_token",
		"//open.feishu.cn/open-apis/im/v1/messages",
		"/oauth/v3/token",
		"/open-apis/im/v1/messages\r\nX-Injected: 1",
	} {
		if err := ValidateLarkProxyPath(bad); err == nil {
			t.Fatalf("ValidateLarkProxyPath(%q) expected error, got nil", bad)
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
