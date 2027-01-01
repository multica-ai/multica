package connectedapps

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/composio"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
		{http.MethodPost, "/open-apis/mail/v1/user_mailboxes/me/drafts/d1/send", "feishu_mail_send_mail", ClassSend},
		{http.MethodPost, "/open-apis/mail/v1/user_mailboxes/me/drafts", "feishu_mail_create", ClassWrite},
		{http.MethodPost, "/open-apis/mail/v1/user_mailboxes/me/messages/batch_get", "feishu_mail_read", ClassRead},
		{http.MethodPost, "/open-apis/mail/v1/user_mailboxes/me/messages/batch_trash", "feishu_mail_delete", ClassDelete},
		{http.MethodPost, "/open-apis/mail/v1/user_mailboxes/me/threads/batch_trash", "feishu_mail_delete", ClassDelete},
		{http.MethodPost, "/open-apis/mail/v1/user_mailboxes/me/messages/m1/recall", "feishu_mail_delete", ClassDelete},
		{http.MethodPost, "/open-apis/contact/v3/user_profiles/batch_query", "feishu_contact_read", ClassRead},
		{http.MethodPost, "/open-apis/drive/v1/metas/batch_query", "feishu_drive_read", ClassRead},
		{http.MethodPost, "/open-apis/calendar/v4/calendars/primary", "feishu_calendar_read", ClassRead},
		{http.MethodPost, "/open-apis/calendar/v4/calendars/c1/events/search_event", "feishu_calendar_search", ClassRead},
		{http.MethodPost, "/open-apis/calendar/v4/calendars/c1/events/e1/share_info", "feishu_calendar_read", ClassRead},
		{http.MethodPost, "/open-apis/approval/v4/approvals/search_launchable", "feishu_approval_search", ClassRead},
		{http.MethodPost, "/open-apis/approval/v4/instances/recall", "feishu_approval_delete", ClassDelete},
		{http.MethodPost, "/open-apis/im/v1/messages/read_status", "feishu_im_read", ClassRead},
		// Sharing, permission, role, membership, and organizer-transfer mutations -> ClassShare.
		{http.MethodPatch, "/open-apis/base/v3/bases/b1/tables/t1/forms/f1/share", "feishu_base_update_permissions", ClassShare},
		{http.MethodPatch, "/open-apis/base/v3/bases/b1/dashboards/d1/share", "feishu_base_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/base/v3/bases/b1/tables/t1/records/share_links/batch", "feishu_base_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/base/v3/bases/b1/roles", "feishu_base_update_permissions", ClassShare},
		{http.MethodPut, "/open-apis/base/v3/bases/b1/roles/r1", "feishu_base_update_permissions", ClassShare},
		{http.MethodPut, "/open-apis/base/v3/bases/b1/advperm/enable?enable=true", "feishu_base_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/im/v1/chats/c1/managers/add_managers", "feishu_im_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/im/v1/chats/c1/managers/delete_managers", "feishu_im_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/im/v1/chats/c1/membership_applications/handle", "feishu_im_update_permissions", ClassShare},
		{http.MethodPut, "/open-apis/im/v1/chats/c1/moderation", "feishu_im_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/im/v1/chats/c1/link", "feishu_im_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/task/v2/tasklists/tl1/add_members", "feishu_task_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/task/v2/tasklists/tl1/remove_members", "feishu_task_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/task/v2/tasks/t1/add_members", "feishu_task_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/task/v2/tasks/t1/remove_members", "feishu_task_update_permissions", ClassShare},
		{http.MethodPost, "/open-apis/calendar/v4/calendars/primary/events/e1/transfer", "feishu_calendar_update_permissions", ClassShare},
		// Read-only GETs and ordinary writes on those resources remain ClassRead / ClassWrite.
		{http.MethodGet, "/open-apis/base/v3/bases/b1/tables/t1/forms/f1/share", "feishu_base_read", ClassRead},
		{http.MethodGet, "/open-apis/base/v3/bases/b1/dashboards/d1/share", "feishu_base_read", ClassRead},
		{http.MethodGet, "/open-apis/base/v3/bases/b1/roles", "feishu_base_read", ClassRead},
		{http.MethodDelete, "/open-apis/base/v3/bases/b1/roles/r1", "feishu_base_delete", ClassDelete},
		{http.MethodPost, "/open-apis/base/v3/bases/b1/tables/t1/records", "feishu_base_create", ClassWrite},
		{http.MethodPatch, "/open-apis/base/v3/bases/b1/tables/t1/forms/f1", "feishu_base_update", ClassWrite},
		{http.MethodPatch, "/open-apis/task/v2/tasklists/tl1", "feishu_task_update", ClassWrite},
		{http.MethodPut, "/open-apis/im/v1/chats/c1", "feishu_im_update", ClassWrite},
		{http.MethodPatch, "/open-apis/calendar/v4/calendars/primary/events/e1", "feishu_calendar_update", ClassWrite},
		// Non-calendar /primary stays fail-closed as ClassWrite.
		{http.MethodPost, "/open-apis/docx/v1/documents/primary", "feishu_docs_create", ClassWrite},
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

func TestClassifyLarkProxyRequestWithBody(t *testing.T) {
	cases := []struct {
		name        string
		method      string
		path        string
		body        string
		wantClasses []string
	}{
		// PUT /open-apis/im/v1/chats/{id}: ordinary rename vs owner/permission changes.
		{"im chat rename", http.MethodPut, "/open-apis/im/v1/chats/oc_1", `{"name":"New Name","description":"desc"}`, []string{ClassWrite}},
		{"im chat transfer owner", http.MethodPut, "/open-apis/im/v1/chats/oc_1", `{"owner_id":"ou_2"}`, []string{ClassShare}},
		{"im chat change add_member_permission", http.MethodPut, "/open-apis/im/v1/chats/oc_1", `{"add_member_permission":"all_members","share_card_permission":"allowed"}`, []string{ClassShare}},
		{"im chat change chat_type", http.MethodPut, "/open-apis/im/v1/chats/oc_1", `{"chat_type":"public"}`, []string{ClassShare}},
		{"im chat change restricted_mode_setting", http.MethodPut, "/open-apis/im/v1/chats/oc_1", `{"restricted_mode_setting":{"status":false}}`, []string{ClassShare}},
		{"im chat update malformed json fails closed", http.MethodPut, "/open-apis/im/v1/chats/oc_1", `{not-json`, []string{ClassShare}},

		// POST /open-apis/im/v1/chats: solo private chat vs inviting members / public / owner.
		{"im chat create solo private", http.MethodPost, "/open-apis/im/v1/chats", `{"name":"Solo","chat_type":"private","chat_mode":"group"}`, []string{ClassWrite}},
		{"im chat create invite users", http.MethodPost, "/open-apis/im/v1/chats", `{"name":"Team","chat_type":"private","chat_mode":"group","user_id_list":["ou_1"]}`, []string{ClassSend}},
		{"im chat create invite bots", http.MethodPost, "/open-apis/im/v1/chats", `{"name":"Bots","chat_type":"private","bot_id_list":["cli_1"]}`, []string{ClassSend}},
		{"im chat create public", http.MethodPost, "/open-apis/im/v1/chats", `{"name":"Public","chat_type":"public","chat_mode":"group"}`, []string{ClassShare}},
		{"im chat create public with invite", http.MethodPost, "/open-apis/im/v1/chats", `{"name":"Public","chat_type":"public","user_id_list":["ou_1"]}`, []string{ClassShare, ClassSend}},
		{"im chat create with owner", http.MethodPost, "/open-apis/im/v1/chats", `{"name":"Delegated","chat_type":"private","owner_id":"ou_2"}`, []string{ClassShare}},
		{"im chat create malformed json fails closed", http.MethodPost, "/open-apis/im/v1/chats", `{not-json`, []string{ClassShare, ClassSend}},

		// PATCH /open-apis/task/v2/tasklists/{id}: rename vs ownership transfer.
		{"tasklist rename", http.MethodPatch, "/open-apis/task/v2/tasklists/tl_1", `{"tasklist":{"name":"Renamed"},"update_fields":["name"]}`, []string{ClassWrite}},
		{"tasklist transfer owner via update_fields", http.MethodPatch, "/open-apis/task/v2/tasklists/tl_1", `{"tasklist":{"owner":{"id":"ou_2","type":"user"}},"update_fields":["owner"]}`, []string{ClassShare}},
		{"tasklist transfer owner via origin_owner_to_role", http.MethodPatch, "/open-apis/task/v2/tasklists/tl_1", `{"tasklist":{"name":"X"},"update_fields":["name"],"origin_owner_to_role":"editor"}`, []string{ClassShare}},
		{"tasklist patch malformed json fails closed", http.MethodPatch, "/open-apis/task/v2/tasklists/tl_1", `{not-json`, []string{ClassShare}},

		// POST /open-apis/task/v2/tasklists: without members vs granting member roles.
		{"tasklist create without members", http.MethodPost, "/open-apis/task/v2/tasklists", `{"name":"Personal"}`, []string{ClassWrite}},
		{"tasklist create empty members", http.MethodPost, "/open-apis/task/v2/tasklists", `{"name":"Personal","members":[]}`, []string{ClassWrite}},
		{"tasklist create with members", http.MethodPost, "/open-apis/task/v2/tasklists", `{"name":"Shared","members":[{"id":"ou_2","type":"user","role":"editor"}]}`, []string{ClassShare}},
		{"tasklist create malformed json fails closed", http.MethodPost, "/open-apis/task/v2/tasklists", `{not-json`, []string{ClassShare}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, got := classifyLarkProxyRequestClasses(tc.method, tc.path, []byte(tc.body))
			if strings.Join(got, ",") != strings.Join(tc.wantClasses, ",") {
				t.Fatalf("classifyLarkProxyRequestClasses(%s, %s, %s) = %v, want %v",
					tc.method, tc.path, tc.body, got, tc.wantClasses)
			}
			_, primary := ClassifyLarkProxyRequestWithBody(tc.method, tc.path, []byte(tc.body))
			if primary != tc.wantClasses[0] {
				t.Fatalf("ClassifyLarkProxyRequestWithBody primary = %q, want %q", primary, tc.wantClasses[0])
			}
		})
	}
}

func TestResolveLarkScopesAndDomains(t *testing.T) {
	def := ResolveLarkScopes(nil, nil, "")
	for _, want := range []string{
		"offline_access",
		"docx:document:create",
		"docx:document:readonly",
		"search:docs:read",
		"base:record:read",
		"contact:user:search",
		"search:message",
		"im:message.group_msg:get_as_user",
	} {
		if !strings.Contains(def, want) {
			t.Fatalf("default scopes missing %q: %q", want, def)
		}
	}
	domains := DomainsFromScopes(def)
	if len(domains) != 9 {
		t.Fatalf("default domains count = %d (%v), want 9", len(domains), domains)
	}

	merged := ResolveLarkScopes([]string{"mail"}, []string{"okr:okr:readonly"}, def)
	for _, want := range []string{
		"mail:user_mailbox.message:readonly",
		"mail:user_mailbox.message.subject:read",
		"mail:user_mailbox.message.address:read",
		"mail:user_mailbox.message.body:read",
		"mail:user_mailbox.message:modify",
		"mail:user_mailbox:readonly",
		"okr:okr:readonly",
		"docx:document:create",
	} {
		if !strings.Contains(merged, want) {
			t.Fatalf("merged scopes missing %q: %q", want, merged)
		}
	}
	mergedDomains := DomainsFromScopes(merged)
	if len(mergedDomains) != 11 {
		t.Fatalf("merged domains = %v, want 11", mergedDomains)
	}
}

func TestLarkDomainPresetsInvariants(t *testing.T) {
	seenKeys := map[string]bool{}
	allPresetScopes := map[string]bool{}
	byKey := map[string]map[string]bool{}

	for _, preset := range LarkDomainPresets {
		if preset.Key == "" {
			t.Fatal("preset has empty key")
		}
		if seenKeys[preset.Key] {
			t.Fatalf("duplicate preset key %q", preset.Key)
		}
		seenKeys[preset.Key] = true
		if len(preset.Scopes) == 0 {
			t.Fatalf("preset %q has no scopes", preset.Key)
		}
		set := map[string]bool{}
		for i, sc := range preset.Scopes {
			if sc == "" || strings.ContainsAny(sc, " \t\r\n") || !strings.Contains(sc, ":") {
				t.Fatalf("preset %q has malformed scope %q", preset.Key, sc)
			}
			if set[sc] {
				t.Fatalf("preset %q has duplicate scope %q", preset.Key, sc)
			}
			if i > 0 && preset.Scopes[i-1] > sc {
				t.Fatalf("preset %q scopes not sorted: %q before %q", preset.Key, preset.Scopes[i-1], sc)
			}
			set[sc] = true
			allPresetScopes[sc] = true
		}
		byKey[preset.Key] = set

		// Every domain authorized on its own must round-trip to itself only,
		// proving cross-domain helper scopes never falsely match another domain.
		resolved := ResolveLarkScopes([]string{preset.Key}, nil, "")
		got := DomainsFromScopes(resolved)
		if len(got) != 1 || got[0] != preset.Key {
			t.Fatalf("DomainsFromScopes(ResolveLarkScopes([%q])) = %v, want [%q]", preset.Key, got, preset.Key)
		}
	}

	// Mail preset must carry all 4 field-level read scopes required by
	// mail.user_mailbox.messages.get/batch_get plus draft/folder/contact/profile
	// scopes, while excluding proxy-unsupported, cross-domain, and rule:write.
	for _, want := range []string{
		"mail:user_mailbox:readonly",
		"mail:user_mailbox.message:readonly",
		"mail:user_mailbox.message.subject:read",
		"mail:user_mailbox.message.address:read",
		"mail:user_mailbox.message.body:read",
		"mail:user_mailbox.message:modify",
		"mail:user_mailbox.message:send",
		"mail:user_mailbox.folder:read",
		"mail:user_mailbox.folder:write",
		"mail:user_mailbox.mail_contact:read",
		"mail:user_mailbox.mail_contact:write",
		"mail:user_mailbox.rule:read",
	} {
		if !byKey["mail"][want] {
			t.Errorf("mail preset missing %q", want)
		}
	}
	for _, forbid := range []string{
		"mail:user_mailbox.rule:write",
		"mail:event",
		"mail:user_mailbox.event.mail_address:read",
		"im:message",
	} {
		if byKey["mail"][forbid] {
			t.Errorf("mail preset must not include %q", forbid)
		}
	}

	// IM must never batch-request im:message.send_as_user (upstream batch exclusion).
	if byKey["im"]["im:message.send_as_user"] {
		t.Error("im preset must not include im:message.send_as_user")
	}

	// Previously read-only optional domains stay read-only by default.
	for domain, forbidden := range map[string][]string{
		"approval": {"approval:instance:write", "approval:task:write"},
		"minutes":  {"minutes:minutes:update", "minutes:minutes.upload:write", "minutes:permission:apply", "vc:meeting.interaction:write", "vc:meeting.message:write"},
		"okr":      {"okr:okr.content:writeonly", "okr:okr.comment.writeonly", "okr:okr.comment.delete", "okr:okr.progress:writeonly", "okr:okr.progress:delete", "okr:okr.progress.file:upload"},
	} {
		for _, sc := range forbidden {
			if byKey[domain][sc] {
				t.Errorf("read-only preset %q must not include write scope %q", domain, sc)
			}
		}
	}

	// Legacy scopes stay disjoint from current presets and across domains.
	seenLegacy := map[string]string{}
	for domain, scopes := range larkLegacyDomainScopes {
		if !seenKeys[domain] {
			t.Fatalf("legacy scopes reference unknown domain %q", domain)
		}
		for _, sc := range scopes {
			if allPresetScopes[sc] {
				t.Errorf("legacy scope %q for %q overlaps with current LarkDomainPresets", sc, domain)
			}
			if prev, dup := seenLegacy[sc]; dup {
				t.Errorf("legacy scope %q listed under both %q and %q", sc, prev, domain)
			}
			seenLegacy[sc] = domain
		}
	}
}

func TestLarkLegacyScopesCompatibilityAndUpgrade(t *testing.T) {
	legacyAll := strings.Join([]string{
		"offline_access",
		"docx:document",
		"drive:drive",
		"calendar:calendar",
		"im:message",
		"im:chat:readonly",
		"bitable:app",
		"sheets:spreadsheet",
		"task:task:read",
		"wiki:wiki",
		"contact:user.base:readonly",
		"mail:user_mailbox.message:readonly",
		"mail:user_mailbox.message:send",
		"approval:approval:readonly",
		"minutes:minutes:readonly",
		"vc:meeting:readonly",
		"okr:okr:readonly",
	}, " ")

	gotDomains := DomainsFromScopes(legacyAll)
	if len(gotDomains) != len(LarkDomainPresets) {
		t.Fatalf("legacy DomainsFromScopes = %v (%d), want all %d domains", gotDomains, len(gotDomains), len(LarkDomainPresets))
	}

	// Re-authorizing via "Manage domains" (replaceScopes=false) keeps existing
	// grants and merges in every newly added scope for the selected domains.
	upgraded := ResolveLarkScopes(gotDomains, nil, legacyAll)
	for _, want := range []string{
		"mail:user_mailbox.message.subject:read",
		"mail:user_mailbox.message.address:read",
		"mail:user_mailbox.message.body:read",
		"mail:user_mailbox.message:modify",
		"mail:user_mailbox:readonly",
		"approval:approval:read",
		"approval:instance:read",
		"approval:task:read",
		"okr:okr.content:readonly",
		"contact:user:search",
		"base:record:read",
		"search:docs:read",
		"search:message",
	} {
		if !strings.Contains(upgraded, want) {
			t.Errorf("upgraded scopes missing %q", want)
		}
	}

	// Replacing scopes (toggle in "Manage domains") drops legacy coarse scopes.
	replaced := ResolveLarkScopes([]string{"mail", "approval"}, nil, "")
	if strings.Contains(replaced, "approval:approval:readonly") {
		t.Errorf("replaceScopes=true unexpectedly retained legacy scope: %q", replaced)
	}
	if got := DomainsFromScopes(replaced); len(got) != 2 || got[0] != "mail" || got[1] != "approval" {
		t.Fatalf("replaced DomainsFromScopes = %v, want [mail approval]", got)
	}

	// Legacy single-scope connections whose scope is now also shared as a helper
	// by another preset (docx:document:readonly in docs+drive, drive:file:upload
	// in drive+sheets) must still resolve to their original owner domain so
	// "Manage domains" does not fall back to all 9 recommended domains.
	for _, tc := range []struct {
		scopes string
		want   []string
	}{
		{"offline_access docx:document:readonly", []string{"docs"}},
		{"offline_access drive:file:upload", []string{"drive"}},
		{"offline_access docx:document:readonly drive:file:upload", []string{"docs", "drive"}},
		{"offline_access docx:document:readonly mail:user_mailbox.message:readonly", []string{"docs", "mail"}},
		{"offline_access drive:file:upload im:message", []string{"drive", "im"}},
		// New presets that carry those scopes as cross-domain helpers must NOT bleed.
		{ResolveLarkScopes([]string{"drive"}, nil, ""), []string{"drive"}},
		{ResolveLarkScopes([]string{"sheets"}, nil, ""), []string{"sheets"}},
	} {
		got := DomainsFromScopes(tc.scopes)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("DomainsFromScopes(%q) = %v, want %v", tc.scopes, got, tc.want)
		}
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
	for _, want := range []string{"multica app feishu", "LARK_CLI_PATH", "never `lark-cli` from `PATH`", "apps_request_connection", "unavailable"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, "directly in your shell") || strings.Contains(text, "`lark-cli skills list`") {
		t.Errorf("hint must not point at an unverified lark-cli: %q", text)
	}
}

// A run whose runtime cannot load MCP has no `multica_apps`, so the proxy must
// not name a tool there; the Connected Apps brief says what to do (MUL-11297).
func TestLarkProxyAuthMessagesLeaveNextStepToBrief(t *testing.T) {
	for _, message := range []string{larkProxyNotConnectedMessage, larkProxySignInExpiredMessage} {
		if strings.Contains(message, "multica_apps") || strings.Contains(message, "apps_request_connection") {
			t.Errorf("proxy message names a gateway tool: %q", message)
		}
		if !strings.Contains(message, "instructions under Connected Apps") {
			t.Errorf("proxy message does not point at the brief: %q", message)
		}
	}
}

func TestNewRequiresAnAppProvider(t *testing.T) {
	_, err := New(Config{
		Queries:       &db.Queries{},
		TokenSecret:   []byte("test-signing-key"),
		PublicBaseURL: "https://multica.example.test",
	})
	if err == nil {
		t.Fatal("gateway enabled without an app provider")
	}
}

// MUL-11839: when MULTICA_APPS_SECRET_KEY is not configured, built-in apps
// (feishu, mobbin) remain in curatedApps for display metadata when enabled,
// but must not be accepted by knownToolkit or apps_request_connection.
func TestDisabledBuiltinApps_RejectedWithoutSecretBox(t *testing.T) {
	disabled := &Service{composio: &composio.Service{}}
	for _, slug := range []string{"feishu", "FEISHU", "mobbin", "Mobbin"} {
		if disabled.AppConfigured(slug) {
			t.Fatalf("AppConfigured(%q) = true, want false when SecretBox is unset", slug)
		}
		known, err := disabled.knownToolkit(context.Background(), slug)
		if err != nil || known {
			t.Fatalf("knownToolkit(%q) = (%v, %v), want (false, nil) when disabled", slug, known, err)
		}
	}
	for _, slug := range []string{"gmail", "notion", "slack"} {
		if !disabled.AppConfigured(slug) {
			t.Fatalf("AppConfigured(%q) = false, want true for Composio app", slug)
		}
	}
	if known, err := disabled.knownToolkit(context.Background(), "gmail"); err != nil || !known {
		t.Fatalf("knownToolkit(gmail) = (%v, %v), want (true, nil)", known, err)
	}

	// Both unattached and already-attached disabled built-in apps must refuse
	// apps_request_connection without creating a dead-end connect card.
	for _, tc := range []struct {
		slug     string
		attached bool
		wantName string
	}{
		{"feishu", false, "Feishu / Lark"},
		{"feishu", true, "Feishu / Lark"},
		{"mobbin", false, "Mobbin"},
		{"mobbin", true, "Mobbin"},
	} {
		rn := &run{
			catalog: Catalog{Mode: CatalogAll},
			apps:    map[string]db.AgentApp{},
		}
		if tc.attached {
			rn.apps[tc.slug] = db.AgentApp{ToolkitSlug: tc.slug, AccountScope: ScopePersonal}
		}
		res := disabled.toolRequestConnection(context.Background(), rn, tc.slug, "need it", "")
		isErr, _ := res["isError"].(bool)
		text := res["content"].([]map[string]any)[0]["text"].(string)
		if !isErr || !strings.Contains(text, tc.wantName) || !strings.Contains(text, "not configured on this server") {
			t.Fatalf("toolRequestConnection(%q, attached=%v) = (isErr=%v, %q), want error mentioning %q and not configured", tc.slug, tc.attached, isErr, text, tc.wantName)
		}
	}

	// When SecretBox enables native apps, they are no longer disabled and are
	// recognized by knownToolkit.
	enabled := &Service{
		lark: &larkSupport{},
		remote: &remoteSupport{
			apps: map[string]RemoteApp{"mobbin": {Slug: "mobbin", Name: "Mobbin"}},
		},
	}
	for _, slug := range []string{"feishu", "mobbin"} {
		if !enabled.AppConfigured(slug) {
			t.Fatalf("AppConfigured(%q) = false when enabled, want true", slug)
		}
		if known, err := enabled.knownToolkit(context.Background(), slug); err != nil || !known {
			t.Fatalf("knownToolkit(%q) when enabled = (%v, %v), want (true, nil)", slug, known, err)
		}
	}
}
