package connectedapps

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	composiointeg "github.com/multica-ai/multica/server/internal/integrations/composio"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Native Lark/Feishu CLI app constants (MUL-11014).
const (
	// CLIProvider tags CLI-backed apps (e.g. Feishu / Lark via lark-cli) in a
	// run's connected-app metadata.
	CLIProvider = "multica_cli"

	LarkAppSlug     = "feishu"
	LarkAppName     = "Feishu / Lark"
	LarkAppCategory = "collaboration"
	LarkProxyPath   = "/api/apps/lark/proxy"

	LarkBrandFeishu = "feishu"
	LarkBrandLark   = "lark"

	larkSessionTTL      = 15 * time.Minute
	larkRefreshSkew     = 2 * time.Minute
	larkRefreshTimeout  = 40 * time.Second
	maxLarkProxyBody    = 25 << 20 // 25 MiB for Drive/IM media uploads
	larkProxyHTTPClient = 60 * time.Second

	larkRegistrationPath = "/oauth/v1/app/registration"
	larkDeviceAuthPath   = "/oauth/v1/device_authorization"
	larkTokenV3Path      = "/oauth/v3/token"
	larkUserInfoPath     = "/open-apis/authen/v1/user_info"
)

// Proxy headers shared between the daemon's local Lark sidecar and
// /api/apps/lark/proxy.
const (
	HeaderLarkProxyTarget     = "X-Lark-Proxy-Target"
	HeaderLarkProxyMethod     = "X-Lark-Proxy-Method"
	HeaderLarkProxyPath       = "X-Lark-Proxy-Path"
	HeaderLarkProxyIdentity   = "X-Lark-Proxy-Identity"
	HeaderLarkProxyAuthHeader = "X-Lark-Proxy-Auth-Header"
	HeaderLarkMissingScopes   = "X-Multica-Lark-Missing-Scopes"
)

// ErrLarkSessionInvalid means a sealed registration/auth session token is
// malformed, tampered with, expired, or does not belong to the caller.
var ErrLarkSessionInvalid = errors.New("connectedapps: invalid lark connect session")

// errLarkAuthorizationChanged means the account was disconnected, reconnected,
// or authorized again after a proxied request started. The request keeps to
// the authorization it started with, so it is not retried on newer tokens.
var errLarkAuthorizationChanged = errors.New("connectedapps: lark authorization changed during the request")

// ErrLarkAppNotConfigured means the user has not completed Step 1 (PersonalAgent
// registration or manual app credentials) before requesting OAuth device login.
var ErrLarkAppNotConfigured = errors.New("connectedapps: lark app credentials not configured")

// ErrLarkScopeUnsupported means a caller requested a scope (such as team) that
// is not supported in Phase 1.
var ErrLarkScopeUnsupported = errors.New("connectedapps: team account is not yet supported for Feishu / Lark")

// CLIApp describes a built-in native CLI app served through Multica's sidecar
// proxy architecture.
type CLIApp struct {
	Slug     string
	Name     string
	Category string
}

// BuiltinCLIApps lists native CLI apps enabled whenever SecretBox & DB are
// configured.
var BuiltinCLIApps = []CLIApp{
	{Slug: LarkAppSlug, Name: LarkAppName, Category: LarkAppCategory},
}

// LarkDomainPreset defines one selectable Feishu/Lark business domain in the
// authorization dialog.
type LarkDomainPreset struct {
	Key         string   `json:"key"`
	Recommended bool     `json:"recommended"`
	Scopes      []string `json:"scopes"`
}

// LarkDomainPresets is the ordered catalog of Feishu/Lark domains presented in
// the connect and manage-scopes dialogs (9 recommended + 4 optional).
//
// Scopes are aligned with upstream larksuite/cli's published scopes.json
// user_scopes so every built-in shortcut works out of the box, with two
// intentional guardrails:
//   - Previously read-only optional domains (approval, minutes, okr) stay
//     read-only by default; callers can still request write scopes on demand.
//   - High-risk or proxy-unsupported scopes are omitted from batch presets
//     (e.g. im:message.send_as_user, mail:user_mailbox.rule:write, mail:event).
var LarkDomainPresets = []LarkDomainPreset{
	{
		Key:         "docs",
		Recommended: true,
		Scopes: []string{
			"board:whiteboard:node:create",
			"board:whiteboard:node:read",
			"docs:document.media:download",
			"docs:document.media:upload",
			"docs:permission.member:auth",
			"docx:document:create",
			"docx:document:readonly",
			"docx:document:write_only",
			"search:docs:read",
			"wiki:node:retrieve",
		},
	},
	{
		Key:         "drive",
		Recommended: true,
		Scopes: []string{
			"base:app:update",
			"docs:document.comment:create",
			"docs:document.comment:delete",
			"docs:document.comment:read",
			"docs:document.comment:update",
			"docs:document.comment:write_only",
			"docs:document.content:read",
			"docs:document.media:upload",
			"docs:document:copy",
			"docs:document:export",
			"docs:document:import",
			"docs:permission.member:apply",
			"docs:permission.member:auth",
			"docs:permission.member:create",
			"docs:permission.member:delete",
			"docs:permission.member:retrieve",
			"docs:permission.member:transfer",
			"docs:permission.setting:read",
			"docs:permission.setting:write_only",
			"docs:secure_label:readonly",
			"docs:secure_label:write_only",
			"docx:document:readonly",
			"drive:drive.metadata:readonly",
			"drive:file:download",
			"drive:file:upload",
			"drive:file:view_record:readonly",
			"drive:quota_detail:read_one",
			"search:docs:read",
			"space:document:delete",
			"space:document:move",
			"space:document:retrieve",
			"space:document:shortcut",
			"space:folder:create",
			"wiki:node:read",
			"wiki:node:retrieve",
		},
	},
	{
		Key:         "calendar",
		Recommended: true,
		Scopes: []string{
			"calendar:calendar.event:create",
			"calendar:calendar.event:delete",
			"calendar:calendar.event:join",
			"calendar:calendar.event:read",
			"calendar:calendar.event:reply",
			"calendar:calendar.event:transfer",
			"calendar:calendar.event:update",
			"calendar:calendar.free_busy:read",
			"calendar:calendar:create",
			"calendar:calendar:delete",
			"calendar:calendar:read",
			"calendar:calendar:update",
		},
	},
	{
		Key:         "im",
		Recommended: true,
		Scopes: []string{
			"im:chat.managers:write_only",
			"im:chat.members:read",
			"im:chat.members:write_only",
			"im:chat.membership_application:read",
			"im:chat.membership_application:write",
			"im:chat.moderation:read",
			"im:chat.nickname:read",
			"im:chat.nickname:write",
			"im:chat.user_setting:read",
			"im:chat.user_setting:write",
			"im:chat:create_by_user",
			"im:chat:moderation:write_only",
			"im:chat:read",
			"im:chat:update",
			"im:feed.flag:read",
			"im:feed.flag:write",
			"im:feed.shortcut:read",
			"im:feed.shortcut:write",
			"im:feed_group_v1:read",
			"im:feed_group_v1:write",
			"im:message",
			"im:message.group_msg:get_as_user",
			"im:message.p2p_msg:get_as_user",
			"im:message.pins:read",
			"im:message.pins:write_only",
			"im:message.reactions:read",
			"im:message.reactions:write_only",
			"im:message:readonly",
			"im:message:recall",
			"im:message:update",
			"im:resource",
			"search:message",
		},
	},
	{
		Key:         "base",
		Recommended: true,
		Scopes: []string{
			"base:app:copy",
			"base:app:create",
			"base:app:read",
			"base:app:update",
			"base:appmode:create",
			"base:appmode:read",
			"base:appmode_block:create",
			"base:appmode_block:read",
			"base:appmode_block:update",
			"base:appmode_page:create",
			"base:appmode_page:delete",
			"base:appmode_page:read",
			"base:appmode_page:update",
			"base:block:create",
			"base:block:delete",
			"base:block:read",
			"base:block:update",
			"base:dashboard:create",
			"base:dashboard:delete",
			"base:dashboard:read",
			"base:dashboard:update",
			"base:field:create",
			"base:field:delete",
			"base:field:read",
			"base:field:update",
			"base:form:create",
			"base:form:delete",
			"base:form:read",
			"base:form:update",
			"base:history:read",
			"base:record:create",
			"base:record:delete",
			"base:record:read",
			"base:record:update",
			"base:role:create",
			"base:role:delete",
			"base:role:read",
			"base:role:update",
			"base:table:create",
			"base:table:delete",
			"base:table:read",
			"base:table:update",
			"base:template:read",
			"base:view:read",
			"base:view:write_only",
			"base:workflow:create",
			"base:workflow:read",
			"base:workflow:update",
			"base:workspace:create",
			"base:workspace:read",
			"base:workspace:update",
			"docs:document.media:download",
			"docs:document.media:upload",
			"search:docs:read",
			"wiki:node:retrieve",
		},
	},
	{
		Key:         "sheets",
		Recommended: true,
		Scopes: []string{
			"docs:document.media:upload",
			"docs:document:export",
			"docs:document:import",
			"drive:drive.metadata:readonly",
			"drive:file:upload",
			"sheets:spreadsheet.meta:read",
			"sheets:spreadsheet.meta:write_only",
			"sheets:spreadsheet:create",
			"sheets:spreadsheet:read",
			"sheets:spreadsheet:write_only",
		},
	},
	{
		Key:         "task",
		Recommended: true,
		Scopes: []string{
			"task:attachment:write",
			"task:comment:read",
			"task:comment:write",
			"task:custom_field:read",
			"task:custom_field:write",
			"task:section:read",
			"task:section:write",
			"task:task:read",
			"task:task:write",
			"task:tasklist:read",
			"task:tasklist:write",
		},
	},
	{
		Key:         "wiki",
		Recommended: true,
		Scopes: []string{
			"space:document:move",
			"wiki:member:create",
			"wiki:member:retrieve",
			"wiki:member:update",
			"wiki:node:copy",
			"wiki:node:create",
			"wiki:node:move",
			"wiki:node:read",
			"wiki:node:retrieve",
			"wiki:space:read",
			"wiki:space:retrieve",
			"wiki:space:write_only",
		},
	},
	{
		Key:         "contact",
		Recommended: true,
		Scopes: []string{
			"contact:user.basic_profile:readonly",
			"contact:user:search",
			"profile:user_profile:read",
			"search:bot",
		},
	},
	{
		Key:         "mail",
		Recommended: false,
		Scopes: []string{
			"mail:user_mailbox.folder:read",
			"mail:user_mailbox.folder:write",
			"mail:user_mailbox.mail_contact:read",
			"mail:user_mailbox.mail_contact:write",
			"mail:user_mailbox.message.address:read",
			"mail:user_mailbox.message.body:read",
			"mail:user_mailbox.message.subject:read",
			"mail:user_mailbox.message:modify",
			"mail:user_mailbox.message:readonly",
			"mail:user_mailbox.message:send",
			"mail:user_mailbox.rule:read",
			"mail:user_mailbox:readonly",
		},
	},
	{
		Key:         "approval",
		Recommended: false,
		Scopes: []string{
			"approval:approval:read",
			"approval:instance:read",
			"approval:task:read",
		},
	},
	{
		Key:         "minutes",
		Recommended: false,
		Scopes: []string{
			"minutes:minutes.artifacts:read",
			"minutes:minutes.basic:read",
			"minutes:minutes.media:export",
			"minutes:minutes.search:read",
			"minutes:minutes:readonly",
			"vc:meeting.meetingevent:read",
			"vc:meeting.realtime:read",
			"vc:meeting.search:read",
			"vc:note:read",
			"vc:record:readonly",
		},
	},
	{
		Key:         "okr",
		Recommended: false,
		Scopes: []string{
			"okr:okr.comment.readonly",
			"okr:okr.content:readonly",
			"okr:okr.period:readonly",
			"okr:okr.progress:readonly",
			"okr:okr.setting:read",
		},
	},
}

// larkLegacyDomainScopes maps each domain preset to the coarse scopes used by
// earlier versions of LarkDomainPresets. These are never requested for new
// authorizations, but DomainsFromScopes still recognizes them so existing
// connections keep their selected domains when upgrading via "Manage domains".
var larkLegacyDomainScopes = map[string][]string{
	"docs":     {"docx:document", "docs:doc:readonly"},
	"drive":    {"drive:drive", "drive:drive:readonly"},
	"calendar": {"calendar:calendar", "calendar:calendar:readonly"},
	"im":       {"im:chat:readonly"},
	"base":     {"bitable:app", "bitable:app:readonly"},
	"sheets":   {"sheets:spreadsheet", "sheets:spreadsheet:readonly"},
	"wiki":     {"wiki:wiki", "wiki:wiki:readonly"},
	"contact":  {"contact:user.base:readonly", "contact:contact.base:readonly"},
	"approval": {"approval:approval:readonly"},
	"minutes":  {"vc:meeting:readonly"},
	"okr":      {"okr:okr:readonly"},
}

// larkLegacySharedDomainOwners maps scopes that were exclusive to one domain in
// earlier LarkDomainPresets but are now also shared as helper scopes by another
// preset (docx:document:readonly in docs+drive; drive:file:upload in
// drive+sheets). When such a scope is present on an existing connection without
// any preset containing it already matched via exclusive/legacy scopes, it
// still resolves to its original owner domain so "Manage domains" does not fall
// back to all 9 recommended domains.
var larkLegacySharedDomainOwners = map[string]string{
	"docx:document:readonly": "docs",
	"drive:file:upload":      "drive",
}

// NormalizeLarkBrand normalizes a brand string to "feishu" or "lark".
func NormalizeLarkBrand(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case LarkBrandLark, "larksuite", "intl", "international":
		return LarkBrandLark
	default:
		return LarkBrandFeishu
	}
}

func larkAccountsBase(brand string) string {
	if NormalizeLarkBrand(brand) == LarkBrandLark {
		return "https://accounts.larksuite.com"
	}
	return "https://accounts.feishu.cn"
}

func larkOpenBase(brand string) string {
	if NormalizeLarkBrand(brand) == LarkBrandLark {
		return "https://open.larksuite.com"
	}
	return "https://open.feishu.cn"
}

// ResolveLarkScopes expands selected domain keys plus explicit scopes and
// existing granted scopes into a deduplicated, space-separated OAuth scope
// string that always includes offline_access.
func ResolveLarkScopes(domains, extraScopes []string, existingScopeStr string) string {
	seen := map[string]bool{"offline_access": true}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			seen[s] = true
		}
	}
	for _, s := range strings.Fields(existingScopeStr) {
		add(s)
	}
	if len(domains) == 0 && len(extraScopes) == 0 && strings.TrimSpace(existingScopeStr) == "" {
		for _, preset := range LarkDomainPresets {
			if preset.Recommended {
				for _, sc := range preset.Scopes {
					add(sc)
				}
			}
		}
	} else {
		byKey := map[string]LarkDomainPreset{}
		for _, p := range LarkDomainPresets {
			byKey[p.Key] = p
		}
		for _, d := range domains {
			if preset, ok := byKey[strings.ToLower(strings.TrimSpace(d))]; ok {
				for _, sc := range preset.Scopes {
					add(sc)
				}
			}
		}
		for _, sc := range extraScopes {
			for _, tok := range strings.Fields(sc) {
				add(tok)
			}
		}
	}
	out := make([]string, 0, len(seen))
	for sc := range seen {
		out = append(out, sc)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// DomainsFromScopes returns the domain preset keys represented by scopeStr,
// preserving catalog order. A preset matches in pass 1 when scopeStr contains
// at least one scope exclusive to that preset (so cross-domain helper scopes
// such as wiki:node:retrieve or search:docs:read never falsely enable unrelated
// domains) or one of its legacy coarse scopes from earlier releases. Pass 2
// resolves any remaining legacy single-scope grants whose scope is now shared
// (e.g. docx:document:readonly or drive:file:upload) to their original owner
// domain whenever no preset containing that scope already matched in pass 1.
func DomainsFromScopes(scopeStr string) []string {
	granted := map[string]bool{}
	for _, tok := range strings.Fields(scopeStr) {
		granted[tok] = true
	}
	if len(granted) == 0 {
		return nil
	}
	scopeDomains := map[string][]string{}
	for _, preset := range LarkDomainPresets {
		for _, sc := range preset.Scopes {
			scopeDomains[sc] = append(scopeDomains[sc], preset.Key)
		}
	}
	pass1 := map[string]bool{}
	for _, preset := range LarkDomainPresets {
		matched := false
		for _, sc := range preset.Scopes {
			if len(scopeDomains[sc]) == 1 && granted[sc] {
				matched = true
				break
			}
		}
		if !matched {
			for _, sc := range larkLegacyDomainScopes[preset.Key] {
				if granted[sc] {
					matched = true
					break
				}
			}
		}
		if matched {
			pass1[preset.Key] = true
		}
	}
	matched := make(map[string]bool, len(pass1))
	for k := range pass1 {
		matched[k] = true
	}
	for sc, owner := range larkLegacySharedDomainOwners {
		if !granted[sc] {
			continue
		}
		explained := false
		for _, dom := range scopeDomains[sc] {
			if pass1[dom] {
				explained = true
				break
			}
		}
		if !explained {
			matched[owner] = true
		}
	}
	var out []string
	for _, preset := range LarkDomainPresets {
		if matched[preset.Key] {
			out = append(out, preset.Key)
		}
	}
	return out
}

// LarkRegistrationBegin is the upstream PersonalAgent registration response.
type LarkRegistrationBegin struct {
	DeviceCode              string
	UserCode                string
	VerificationURIComplete string
	ExpiresIn               int
	Interval                int
}

// LarkRegistrationPoll is one poll response from PersonalAgent registration.
type LarkRegistrationPoll struct {
	ClientID     string
	ClientSecret string
	OpenID       string
	TenantBrand  string
	Error        string
	ErrorDesc    string
}

// LarkDeviceAuthBegin is the upstream OAuth device authorization response.
type LarkDeviceAuthBegin struct {
	DeviceCode              string
	UserCode                string
	VerificationURIComplete string
	ExpiresIn               int
	Interval                int
}

// LarkTokenResponse is the upstream OAuth v3 token/refresh response.
type LarkTokenResponse struct {
	Code             int
	AccessToken      string
	RefreshToken     string
	ExpiresIn        int
	RefreshExpiresIn int
	Scope            string
	Error            string
	ErrorDesc        string
}

// LarkUserInfo is a best-effort profile lookup for display in Apps overview.
type LarkUserInfo struct {
	Name   string
	OpenID string
}

// LarkProxyResponse is the raw upstream OpenAPI response forwarded to lark-cli.
type LarkProxyResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}

// LarkUpstream abstracts network calls to Feishu/Lark Open Platform so tests
// can exercise every auth, refresh, and proxy path deterministically.
type LarkUpstream interface {
	BeginAppRegistration(ctx context.Context, brand string) (LarkRegistrationBegin, error)
	PollAppRegistration(ctx context.Context, brand, deviceCode string) (LarkRegistrationPoll, error)
	BeginDeviceAuth(ctx context.Context, brand, appID, appSecret, scope string) (LarkDeviceAuthBegin, error)
	PollDeviceToken(ctx context.Context, brand, appID, appSecret, deviceCode string) (LarkTokenResponse, error)
	RefreshUserToken(ctx context.Context, brand, appID, appSecret, refreshToken string) (LarkTokenResponse, error)
	GetUserInfo(ctx context.Context, brand, accessToken string) (LarkUserInfo, error)
	ForwardProxy(ctx context.Context, method, targetURL string, headers http.Header, body []byte) (LarkProxyResponse, error)
}

type httpLarkUpstream struct {
	client *http.Client
}

func newHTTPLarkUpstream() LarkUpstream {
	return &httpLarkUpstream{
		client: &http.Client{
			Timeout: larkProxyHTTPClient,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (u *httpLarkUpstream) BeginAppRegistration(ctx context.Context, brand string) (LarkRegistrationBegin, error) {
	brand = NormalizeLarkBrand(brand)
	form := url.Values{}
	form.Set("action", "begin")
	form.Set("archetype", "PersonalAgent")
	form.Set("auth_method", "client_secret")
	form.Set("request_user_info", "open_id tenant_brand")
	// Bootstrap endpoint is always Feishu; verification host follows brand.
	endpoint := larkAccountsBase(LarkBrandFeishu) + larkRegistrationPath
	data, status, err := u.postFormJSON(ctx, endpoint, form, "")
	if err != nil {
		return LarkRegistrationBegin{}, err
	}
	if status >= 400 || strVal(data, "error") != "" {
		return LarkRegistrationBegin{}, fmt.Errorf("lark registration begin failed: %s", firstNonEmpty(strVal(data, "error_description"), strVal(data, "error"), fmt.Sprintf("HTTP %d", status)))
	}
	deviceCode := strVal(data, "device_code")
	userCode := strVal(data, "user_code")
	if deviceCode == "" {
		return LarkRegistrationBegin{}, errors.New("lark registration begin: missing device_code")
	}
	expiresIn := intVal(data, "expire_in", intVal(data, "expires_in", 600))
	interval := intVal(data, "interval", 5)
	verificationURL := fmt.Sprintf("%s/page/cli?user_code=%s&from=cli", larkOpenBase(brand), url.QueryEscape(userCode))
	if raw := strVal(data, "verification_uri_complete"); raw != "" && userCode == "" {
		verificationURL = raw
	}
	return LarkRegistrationBegin{
		DeviceCode:              deviceCode,
		UserCode:                userCode,
		VerificationURIComplete: verificationURL,
		ExpiresIn:               expiresIn,
		Interval:                interval,
	}, nil
}

func (u *httpLarkUpstream) PollAppRegistration(ctx context.Context, brand, deviceCode string) (LarkRegistrationPoll, error) {
	form := url.Values{}
	form.Set("action", "poll")
	form.Set("device_code", deviceCode)
	endpoint := larkAccountsBase(brand) + larkRegistrationPath
	data, _, err := u.postFormJSON(ctx, endpoint, form, "")
	if err != nil {
		return LarkRegistrationPoll{}, err
	}
	out := LarkRegistrationPoll{
		ClientID:     strVal(data, "client_id"),
		ClientSecret: strVal(data, "client_secret"),
		Error:        strVal(data, "error"),
		ErrorDesc:    strVal(data, "error_description"),
	}
	if ui, ok := data["user_info"].(map[string]any); ok {
		out.OpenID = strVal(ui, "open_id")
		out.TenantBrand = strVal(ui, "tenant_brand")
	}
	return out, nil
}

func (u *httpLarkUpstream) BeginDeviceAuth(ctx context.Context, brand, appID, appSecret, scope string) (LarkDeviceAuthBegin, error) {
	form := url.Values{}
	form.Set("client_id", appID)
	form.Set("scope", scope)
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(appID+":"+appSecret))
	endpoint := larkAccountsBase(brand) + larkDeviceAuthPath
	data, status, err := u.postFormJSON(ctx, endpoint, form, basic)
	if err != nil {
		return LarkDeviceAuthBegin{}, err
	}
	if status >= 400 || strVal(data, "error") != "" {
		return LarkDeviceAuthBegin{}, fmt.Errorf("lark device auth failed: %s", firstNonEmpty(strVal(data, "error_description"), strVal(data, "error"), fmt.Sprintf("HTTP %d", status)))
	}
	deviceCode := strVal(data, "device_code")
	if deviceCode == "" {
		return LarkDeviceAuthBegin{}, errors.New("lark device auth: missing device_code")
	}
	verifyURL := firstNonEmpty(strVal(data, "verification_uri_complete"), strVal(data, "verification_uri"))
	return LarkDeviceAuthBegin{
		DeviceCode:              deviceCode,
		UserCode:                strVal(data, "user_code"),
		VerificationURIComplete: verifyURL,
		ExpiresIn:               intVal(data, "expires_in", 240),
		Interval:                intVal(data, "interval", 5),
	}, nil
}

func (u *httpLarkUpstream) PollDeviceToken(ctx context.Context, brand, appID, appSecret, deviceCode string) (LarkTokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
	form.Set("device_code", deviceCode)
	form.Set("client_id", appID)
	form.Set("client_secret", appSecret)
	endpoint := larkAccountsBase(brand) + larkTokenV3Path
	return u.postTokenForm(ctx, endpoint, form)
}

func (u *httpLarkUpstream) RefreshUserToken(ctx context.Context, brand, appID, appSecret, refreshToken string) (LarkTokenResponse, error) {
	// Match upstream larksuite/cli/internal/auth/uat_client.go: refresh sends
	// JSON to /oauth/v3/token and inspects both numeric `code` and OAuth `error`.
	payload := map[string]string{
		"grant_type":    "refresh_token",
		"refresh_token": refreshToken,
		"client_id":     appID,
		"client_secret": appSecret,
	}
	endpoint := larkAccountsBase(brand) + larkTokenV3Path
	return u.postTokenJSON(ctx, endpoint, payload)
}

func (u *httpLarkUpstream) postTokenForm(ctx context.Context, endpoint string, form url.Values) (LarkTokenResponse, error) {
	data, _, err := u.postFormJSON(ctx, endpoint, form, "")
	if err != nil {
		return LarkTokenResponse{}, err
	}
	return parseLarkTokenMap(data), nil
}

func (u *httpLarkUpstream) postTokenJSON(ctx context.Context, endpoint string, payload any) (LarkTokenResponse, error) {
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return LarkTokenResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return LarkTokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	resp, err := u.client.Do(req)
	if err != nil {
		return LarkTokenResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return LarkTokenResponse{}, err
	}
	data := map[string]any{}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &data)
	}
	return parseLarkTokenMap(data), nil
}

func parseLarkTokenMap(data map[string]any) LarkTokenResponse {
	return LarkTokenResponse{
		Code:             intVal(data, "code", 0),
		AccessToken:      strVal(data, "access_token"),
		RefreshToken:     strVal(data, "refresh_token"),
		ExpiresIn:        intVal(data, "expires_in", 7200),
		RefreshExpiresIn: intVal(data, "refresh_token_expires_in", intVal(data, "refresh_expires_in", 0)),
		Scope:            strVal(data, "scope"),
		Error:            strVal(data, "error"),
		ErrorDesc:        strVal(data, "error_description"),
	}
}

func (u *httpLarkUpstream) GetUserInfo(ctx context.Context, brand, accessToken string) (LarkUserInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, larkOpenBase(brand)+larkUserInfoPath, nil)
	if err != nil {
		return LarkUserInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := u.client.Do(req)
	if err != nil {
		return LarkUserInfo{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return LarkUserInfo{}, err
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			Name   string `json:"name"`
			EnName string `json:"en_name"`
			OpenID string `json:"open_id"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &env) != nil || env.Code != 0 {
		return LarkUserInfo{}, fmt.Errorf("lark user_info failed: HTTP %d", resp.StatusCode)
	}
	return LarkUserInfo{
		Name:   firstNonEmpty(env.Data.Name, env.Data.EnName),
		OpenID: env.Data.OpenID,
	}, nil
}

func (u *httpLarkUpstream) ForwardProxy(ctx context.Context, method, targetURL string, headers http.Header, body []byte) (LarkProxyResponse, error) {
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(body))
	if err != nil {
		return LarkProxyResponse{}, err
	}
	for k, vals := range headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return LarkProxyResponse{}, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxLarkProxyBody+1))
	if err != nil {
		return LarkProxyResponse{}, err
	}
	return LarkProxyResponse{
		StatusCode: resp.StatusCode,
		Headers:    resp.Header.Clone(),
		Body:       respBody,
	}, nil
}

func (u *httpLarkUpstream) postFormJSON(ctx context.Context, endpoint string, form url.Values, authHeader string) (map[string]any, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("lark upstream returned non-JSON HTTP %d", resp.StatusCode)
	}
	return data, resp.StatusCode, nil
}

func strVal(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func intVal(m map[string]any, key string, fallback int) int {
	switch v := m[key].(type) {
	case float64:
		if v > 0 {
			return int(v)
		}
	case int:
		if v > 0 {
			return v
		}
	}
	return fallback
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// larkSupport holds the server-side state for native Lark CLI app operations.
type larkSupport struct {
	box      Sealer
	db       TxStarter
	upstream LarkUpstream
	proxyURL string
}

func newLarkSupport(cfg Config, publicBase string) *larkSupport {
	if cfg.SecretBox == nil || cfg.DB == nil {
		return nil
	}
	upstream := cfg.LarkUpstream
	if upstream == nil {
		upstream = newHTTPLarkUpstream()
	}
	return &larkSupport{
		box:      cfg.SecretBox,
		db:       cfg.DB,
		upstream: upstream,
		proxyURL: publicBase + LarkProxyPath,
	}
}

// LarkAppEnabled reports whether the native Feishu / Lark CLI app is active.
func (s *Service) LarkAppEnabled() bool {
	return s.lark != nil
}

// IsBuiltinCLIApp reports whether slug names a built-in CLI app, regardless of
// whether MULTICA_APPS_SECRET_KEY is configured on this server.
func IsBuiltinCLIApp(slug string) bool {
	slug = NormalizeSlug(slug)
	for _, app := range BuiltinCLIApps {
		if NormalizeSlug(app.Slug) == slug {
			return true
		}
	}
	return false
}

// IsCLIApp reports whether slug is a built-in CLI app enabled on this server.
func (s *Service) IsCLIApp(slug string) bool {
	if s.lark == nil {
		return false
	}
	return NormalizeSlug(slug) == LarkAppSlug
}

// CLIApps lists the enabled native CLI apps in catalog order.
func (s *Service) CLIApps() []CLIApp {
	if s.lark == nil {
		return nil
	}
	return append([]CLIApp(nil), BuiltinCLIApps...)
}

func (s *Service) larkProxyURL() string {
	if s.lark == nil {
		return ""
	}
	return s.lark.proxyURL
}

// Sealed stateless connect session payload (replicated safely across instances).
type larkConnectSession struct {
	Kind       string `json:"k"` // "register" or "auth"
	DeviceCode string `json:"dc"`
	Brand      string `json:"b"`
	PollBrand  string `json:"pb"`
	Switched   bool   `json:"sw,omitempty"`
	Scope      string `json:"s"`
	Owner      string `json:"o"`
	Actor      string `json:"u"`
	Workspace  string `json:"w"`
	AppID      string `json:"aid,omitempty"`
	ConnID     string `json:"cid,omitempty"`
	Scopes     string `json:"sc,omitempty"`
	// AuthVersion is the connection's auth_version when an "auth" session
	// began; the session may only activate that version (MUL-11143).
	AuthVersion int64 `json:"av,omitempty"`
	Exp         int64 `json:"e"`
}

func (s *Service) sealLarkSession(st larkConnectSession) (string, error) {
	raw, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	sealed, err := s.lark.box.Seal(raw)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (s *Service) openLarkSession(token, expectedKind, expectedScope string, workspaceID, ownerID pgtype.UUID) (larkConnectSession, error) {
	if s.lark == nil || strings.TrimSpace(token) == "" {
		return larkConnectSession{}, ErrLarkSessionInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return larkConnectSession{}, ErrLarkSessionInvalid
	}
	plain, err := s.lark.box.Open(raw)
	if err != nil {
		return larkConnectSession{}, ErrLarkSessionInvalid
	}
	var st larkConnectSession
	if err := json.Unmarshal(plain, &st); err != nil {
		return larkConnectSession{}, ErrLarkSessionInvalid
	}
	if st.Kind != expectedKind || st.Scope != expectedScope ||
		st.Workspace != util.UUIDToString(workspaceID) ||
		st.Owner != util.UUIDToString(ownerID) ||
		st.Exp <= s.now().Unix() {
		return larkConnectSession{}, ErrLarkSessionInvalid
	}
	return st, nil
}

// LarkRegisterBeginResult is returned to the UI to display the Step 2a QR code.
type LarkRegisterBeginResult struct {
	SessionToken    string `json:"session_token"`
	VerificationURL string `json:"verification_url"`
	UserCode        string `json:"user_code"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	Brand           string `json:"brand"`
}

// LarkRegisterPollResult is returned while polling Step 2a PersonalAgent creation.
type LarkRegisterPollResult struct {
	Status       string `json:"status"` // "pending" | "ready" | "expired" | "denied" | "error"
	SessionToken string `json:"session_token,omitempty"`
	Brand        string `json:"brand,omitempty"`
	AppID        string `json:"app_id,omitempty"`
	Interval     int    `json:"interval,omitempty"`
	Message      string `json:"message,omitempty"`
}

// LarkAuthBeginResult is returned to the UI to display the Step 2b Device Flow QR.
type LarkAuthBeginResult struct {
	SessionToken    string   `json:"session_token"`
	VerificationURL string   `json:"verification_url"`
	UserCode        string   `json:"user_code"`
	ExpiresIn       int      `json:"expires_in"`
	Interval        int      `json:"interval"`
	Brand           string   `json:"brand"`
	AppID           string   `json:"app_id"`
	Scopes          []string `json:"scopes"`
	Domains         []string `json:"domains"`
}

// LarkAuthPollResult is returned while polling Step 2b Device Flow user login.
type LarkAuthPollResult struct {
	Status     string                `json:"status"` // "pending" | "connected" | "expired" | "denied" | "error"
	Interval   int                   `json:"interval,omitempty"`
	Message    string                `json:"message,omitempty"`
	Connection *db.LarkAppConnection `json:"-"`
}

// BeginLarkRegister starts Step 2a (RFC 8628 PersonalAgent QR app creation).
func (s *Service) BeginLarkRegister(ctx context.Context, scope string, workspaceID, ownerID, actorID pgtype.UUID, brand string) (LarkRegisterBeginResult, error) {
	if s.lark == nil {
		return LarkRegisterBeginResult{}, composiointeg.ErrToolkitNotSupported
	}
	if scope != ScopePersonal {
		return LarkRegisterBeginResult{}, ErrLarkScopeUnsupported
	}
	brand = NormalizeLarkBrand(brand)
	resp, err := s.lark.upstream.BeginAppRegistration(ctx, brand)
	if err != nil {
		return LarkRegisterBeginResult{}, err
	}
	ttl := time.Duration(resp.ExpiresIn) * time.Second
	if ttl <= 0 || ttl > larkSessionTTL {
		ttl = larkSessionTTL
	}
	token, err := s.sealLarkSession(larkConnectSession{
		Kind:       "register",
		DeviceCode: resp.DeviceCode,
		Brand:      brand,
		PollBrand:  LarkBrandFeishu, // bootstrap always polls feishu first
		Scope:      scope,
		Owner:      util.UUIDToString(ownerID),
		Actor:      util.UUIDToString(actorID),
		Workspace:  util.UUIDToString(workspaceID),
		Exp:        s.now().Add(ttl).Unix(),
	})
	if err != nil {
		return LarkRegisterBeginResult{}, err
	}
	return LarkRegisterBeginResult{
		SessionToken:    token,
		VerificationURL: resp.VerificationURIComplete,
		UserCode:        resp.UserCode,
		ExpiresIn:       resp.ExpiresIn,
		Interval:        resp.Interval,
		Brand:           brand,
	}, nil
}

// PollLarkRegister advances Step 2a by one poll. On cross-brand tenant_brand
// detection, it switches immediately and re-polls the discovered brand once.
func (s *Service) PollLarkRegister(ctx context.Context, scope string, workspaceID, ownerID, actorID pgtype.UUID, sessionToken string) (LarkRegisterPollResult, error) {
	st, err := s.openLarkSession(sessionToken, "register", scope, workspaceID, ownerID)
	if err != nil {
		return LarkRegisterPollResult{}, err
	}
	poll, err := s.lark.upstream.PollAppRegistration(ctx, st.PollBrand, st.DeviceCode)
	if err != nil {
		return LarkRegisterPollResult{}, err
	}
	if !st.Switched && poll.TenantBrand != "" {
		actual := NormalizeLarkBrand(poll.TenantBrand)
		if actual != st.PollBrand {
			st.PollBrand = actual
			st.Brand = actual
			st.Switched = true
			if next, err2 := s.lark.upstream.PollAppRegistration(ctx, st.PollBrand, st.DeviceCode); err2 == nil {
				poll = next
			}
		}
	}
	if poll.ClientID != "" && poll.ClientSecret != "" {
		sealedSecret, err := s.lark.box.Seal([]byte(poll.ClientSecret))
		if err != nil {
			return LarkRegisterPollResult{}, err
		}
		effectiveBrand := st.PollBrand
		if poll.TenantBrand != "" {
			effectiveBrand = NormalizeLarkBrand(poll.TenantBrand)
		}
		_, err = s.q.UpsertLarkAppCredentials(ctx, db.UpsertLarkAppCredentialsParams{
			AppSlug:     LarkAppSlug,
			Scope:       scope,
			OwnerID:     ownerID,
			WorkspaceID: workspaceID,
			ConnectedBy: actorID,
			Brand:       effectiveBrand,
			AppID:       poll.ClientID,
			AppSecret:   sealedSecret,
			OpenID:      poll.OpenID,
		})
		if err != nil {
			return LarkRegisterPollResult{}, fmt.Errorf("connectedapps: save lark app credentials: %w", err)
		}
		return LarkRegisterPollResult{
			Status: "ready",
			Brand:  effectiveBrand,
			AppID:  poll.ClientID,
		}, nil
	}
	switch poll.Error {
	case "", "authorization_pending":
		nextToken, err := s.sealLarkSession(st)
		if err != nil {
			return LarkRegisterPollResult{}, err
		}
		return LarkRegisterPollResult{Status: "pending", SessionToken: nextToken, Brand: st.PollBrand, Interval: 5}, nil
	case "slow_down":
		nextToken, err := s.sealLarkSession(st)
		if err != nil {
			return LarkRegisterPollResult{}, err
		}
		return LarkRegisterPollResult{Status: "pending", SessionToken: nextToken, Brand: st.PollBrand, Interval: 10}, nil
	case "expired_token", "invalid_grant":
		return LarkRegisterPollResult{Status: "expired", Message: poll.ErrorDesc}, nil
	case "access_denied":
		return LarkRegisterPollResult{Status: "denied", Message: poll.ErrorDesc}, nil
	default:
		return LarkRegisterPollResult{Status: "error", Message: firstNonEmpty(poll.ErrorDesc, poll.Error)}, nil
	}
}

// SaveLarkManualApp stores user-supplied enterprise self-built app credentials
// (App ID + App Secret) so the user can skip Step 2a and proceed straight to
// Device Flow user authorization.
func (s *Service) SaveLarkManualApp(ctx context.Context, scope string, workspaceID, ownerID, actorID pgtype.UUID, brand, appID, appSecret string) (db.LarkAppConnection, error) {
	if s.lark == nil {
		return db.LarkAppConnection{}, composiointeg.ErrToolkitNotSupported
	}
	if scope != ScopePersonal {
		return db.LarkAppConnection{}, ErrLarkScopeUnsupported
	}
	appID = strings.TrimSpace(appID)
	appSecret = strings.TrimSpace(appSecret)
	if appID == "" || appSecret == "" {
		return db.LarkAppConnection{}, errors.New("app_id and app_secret are required")
	}
	brand = NormalizeLarkBrand(brand)
	sealedSecret, err := s.lark.box.Seal([]byte(appSecret))
	if err != nil {
		return db.LarkAppConnection{}, err
	}
	return s.q.UpsertLarkAppCredentials(ctx, db.UpsertLarkAppCredentialsParams{
		AppSlug:     LarkAppSlug,
		Scope:       scope,
		OwnerID:     ownerID,
		WorkspaceID: workspaceID,
		ConnectedBy: actorID,
		Brand:       brand,
		AppID:       appID,
		AppSecret:   sealedSecret,
		OpenID:      "",
	})
}

// BeginLarkAuth starts Step 2b (OAuth Device Flow user authorization). Also
// used for incremental scope additions ("Manage scopes") and reconnecting an
// expired account without recreating the PersonalAgent app.
func (s *Service) BeginLarkAuth(ctx context.Context, scope string, workspaceID, ownerID, actorID pgtype.UUID, domains, extraScopes []string, replaceScopes bool) (LarkAuthBeginResult, error) {
	if s.lark == nil {
		return LarkAuthBeginResult{}, composiointeg.ErrToolkitNotSupported
	}
	if scope != ScopePersonal {
		return LarkAuthBeginResult{}, ErrLarkScopeUnsupported
	}
	conn, err := s.q.GetLarkAppConnectionForScope(ctx, db.GetLarkAppConnectionForScopeParams{
		AppSlug: LarkAppSlug, Scope: scope, OwnerID: ownerID, WorkspaceID: workspaceID,
	})
	if err != nil || conn.AppID == "" || len(conn.AppSecret) == 0 {
		return LarkAuthBeginResult{}, ErrLarkAppNotConfigured
	}
	secretBytes, err := s.lark.box.Open(conn.AppSecret)
	if err != nil || len(secretBytes) == 0 {
		return LarkAuthBeginResult{}, ErrLarkAppNotConfigured
	}
	existing := conn.GrantedScopes
	if replaceScopes {
		existing = ""
	}
	scopeStr := ResolveLarkScopes(domains, extraScopes, existing)
	resp, err := s.lark.upstream.BeginDeviceAuth(ctx, conn.Brand, conn.AppID, string(secretBytes), scopeStr)
	if err != nil {
		return LarkAuthBeginResult{}, err
	}
	ttl := time.Duration(resp.ExpiresIn) * time.Second
	if ttl <= 0 || ttl > larkSessionTTL {
		ttl = larkSessionTTL
	}
	token, err := s.sealLarkSession(larkConnectSession{
		Kind:        "auth",
		DeviceCode:  resp.DeviceCode,
		Brand:       conn.Brand,
		PollBrand:   conn.Brand,
		Scope:       scope,
		Owner:       util.UUIDToString(ownerID),
		Actor:       util.UUIDToString(actorID),
		Workspace:   util.UUIDToString(workspaceID),
		AppID:       conn.AppID,
		ConnID:      util.UUIDToString(conn.ID),
		Scopes:      scopeStr,
		AuthVersion: conn.AuthVersion,
		Exp:         s.now().Add(ttl).Unix(),
	})
	if err != nil {
		return LarkAuthBeginResult{}, err
	}
	return LarkAuthBeginResult{
		SessionToken:    token,
		VerificationURL: resp.VerificationURIComplete,
		UserCode:        resp.UserCode,
		ExpiresIn:       resp.ExpiresIn,
		Interval:        resp.Interval,
		Brand:           conn.Brand,
		AppID:           conn.AppID,
		Scopes:          strings.Fields(scopeStr),
		Domains:         DomainsFromScopes(scopeStr),
	}, nil
}

// larkAuthSessionCurrent reports whether an "auth" session still belongs to
// conn: same app and brand, same auth_version, and not disconnected since.
func larkAuthSessionCurrent(st larkConnectSession, conn db.LarkAppConnection) bool {
	return conn.Status != "revoked" &&
		conn.AuthVersion == st.AuthVersion &&
		conn.AppID == st.AppID &&
		conn.Brand == st.Brand
}

// PollLarkAuth advances Step 2b by one poll. On completion it seals UAT and
// refresh_token, activates the connection, and resumes any waiting agent runs.
// A session begun before a disconnect or an app switch reports "expired" and
// writes nothing: activation requires the connection version the session
// started from (MUL-11143).
func (s *Service) PollLarkAuth(ctx context.Context, scope string, workspaceID, ownerID, actorID pgtype.UUID, sessionToken string) (LarkAuthPollResult, error) {
	st, err := s.openLarkSession(sessionToken, "auth", scope, workspaceID, ownerID)
	if err != nil {
		return LarkAuthPollResult{}, err
	}
	connID, err := util.ParseUUID(st.ConnID)
	if err != nil {
		return LarkAuthPollResult{}, ErrLarkSessionInvalid
	}
	conn, err := s.q.GetLarkAppConnectionForOwner(ctx, db.GetLarkAppConnectionForOwnerParams{
		ID: connID, Scope: scope, OwnerID: ownerID,
	})
	if err != nil {
		return LarkAuthPollResult{}, ErrLarkAppNotConfigured
	}
	// Session version first: a disconnect clears the app secret, and a
	// session begun before it reports expired rather than a missing app.
	if !larkAuthSessionCurrent(st, conn) {
		return LarkAuthPollResult{Status: "expired"}, nil
	}
	if len(conn.AppSecret) == 0 {
		return LarkAuthPollResult{}, ErrLarkAppNotConfigured
	}
	secretBytes, err := s.lark.box.Open(conn.AppSecret)
	if err != nil {
		return LarkAuthPollResult{}, ErrLarkAppNotConfigured
	}
	tok, err := s.lark.upstream.PollDeviceToken(ctx, conn.Brand, conn.AppID, string(secretBytes), st.DeviceCode)
	if err != nil {
		return LarkAuthPollResult{}, err
	}
	if tok.AccessToken != "" {
		accessSealed, err := s.lark.box.Seal([]byte(tok.AccessToken))
		if err != nil {
			return LarkAuthPollResult{}, err
		}
		var refreshSealed []byte
		if tok.RefreshToken != "" {
			if refreshSealed, err = s.lark.box.Seal([]byte(tok.RefreshToken)); err != nil {
				return LarkAuthPollResult{}, err
			}
		}
		granted := firstNonEmpty(tok.Scope, st.Scopes)
		var name, openID string
		if ui, err := s.lark.upstream.GetUserInfo(ctx, conn.Brand, tok.AccessToken); err == nil {
			name, openID = ui.Name, ui.OpenID
		}
		// The upstream calls above can take seconds, and the account may be
		// disconnected or switched to another app meanwhile. The update
		// matches only the version this session started from; otherwise the
		// tokens are dropped and the session reports expired.
		updated, err := s.q.ActivateLarkAppConnection(ctx, db.ActivateLarkAppConnectionParams{
			ID:               conn.ID,
			AccessToken:      accessSealed,
			RefreshToken:     refreshSealed,
			ExpiresAt:        expiry(s.now(), int64(tok.ExpiresIn)),
			RefreshExpiresAt: expiry(s.now(), int64(tok.RefreshExpiresIn)),
			GrantedScopes:    granted,
			AccountName:      name,
			OpenID:           openID,
			AuthVersion:      st.AuthVersion,
			AppID:            st.AppID,
			Brand:            st.Brand,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			slog.InfoContext(ctx, "connectedapps: dropped lark authorization for a disconnected or replaced app",
				"connection_id", util.UUIDToString(conn.ID))
			return LarkAuthPollResult{Status: "expired"}, nil
		}
		if err != nil {
			return LarkAuthPollResult{}, fmt.Errorf("connectedapps: activate lark connection: %w", err)
		}
		s.ResolveConnectRequests(ctx, workspaceID, ownerID, LarkAppSlug)
		return LarkAuthPollResult{Status: "connected", Connection: &updated}, nil
	}
	switch tok.Error {
	case "", "authorization_pending":
		return LarkAuthPollResult{Status: "pending", Interval: 5}, nil
	case "slow_down":
		return LarkAuthPollResult{Status: "pending", Interval: 10}, nil
	case "expired_token", "invalid_grant":
		return LarkAuthPollResult{Status: "expired", Message: tok.ErrorDesc}, nil
	case "access_denied":
		return LarkAuthPollResult{Status: "denied", Message: tok.ErrorDesc}, nil
	default:
		return LarkAuthPollResult{Status: "error", Message: firstNonEmpty(tok.ErrorDesc, tok.Error)}, nil
	}
}

// DisconnectLark revokes a Lark CLI app account and wipes all stored secrets.
func (s *Service) DisconnectLark(ctx context.Context, id pgtype.UUID, scope string, owner pgtype.UUID) (db.LarkAppConnection, error) {
	if s.lark == nil {
		return db.LarkAppConnection{}, composiointeg.ErrConnectionNotFound
	}
	row, err := s.q.GetLarkAppConnectionForOwner(ctx, db.GetLarkAppConnectionForOwnerParams{ID: id, Scope: scope, OwnerID: owner})
	if err != nil {
		return db.LarkAppConnection{}, composiointeg.ErrConnectionNotFound
	}
	if row.Status == "revoked" {
		return row, nil
	}
	if err := s.q.SetLarkAppConnectionStatus(ctx, db.SetLarkAppConnectionStatusParams{ID: row.ID, Status: "revoked"}); err != nil {
		return row, fmt.Errorf("connectedapps: revoke lark account: %w", err)
	}
	row.Status = "revoked"
	return row, nil
}

func (s *Service) resolveLarkAccount(ctx context.Context, workspaceID, triggeredBy pgtype.UUID, scope string) (account, db.LarkAppConnection, error) {
	if s.lark == nil {
		return account{}, db.LarkAppConnection{}, ErrAccountMissing
	}
	var owner pgtype.UUID
	switch scope {
	case ScopeTeam:
		owner = workspaceID
	case ScopePersonal:
		if !triggeredBy.Valid {
			return account{}, db.LarkAppConnection{}, ErrAccountMissing
		}
		owner = triggeredBy
	default:
		return account{}, db.LarkAppConnection{}, ErrAccountMissing
	}
	row, err := s.q.GetActiveLarkAppConnection(ctx, db.GetActiveLarkAppConnectionParams{
		AppSlug: LarkAppSlug, Scope: scope, OwnerID: owner, WorkspaceID: workspaceID,
	})
	if err != nil {
		return account{}, db.LarkAppConnection{}, ErrAccountMissing
	}
	acct := account{scope: scope, connectionID: row.ID, cli: true}
	if scope == ScopePersonal {
		acct.owner = triggeredBy
	}
	return acct, row, nil
}

func (s *Service) larkTokenFresh(row db.LarkAppConnection) bool {
	return len(row.AccessToken) > 0 && (!row.ExpiresAt.Valid || row.ExpiresAt.Time.After(s.now().Add(larkRefreshSkew)))
}

// larkAccessToken returns a usable access token of authorization version
// authVersion and the connection row that holds it (its AccessToken is that
// token, sealed), refreshing when the stored token is stale or was just
// rejected upstream. A connection now on another version returns
// errLarkAuthorizationChanged.
func (s *Service) larkAccessToken(ctx context.Context, id pgtype.UUID, authVersion int64, stale string) (string, db.LarkAppConnection, error) {
	row, err := s.q.GetLarkAppConnection(ctx, id)
	if err != nil || row.Status != "active" {
		return "", row, ErrAccountMissing
	}
	if row.AuthVersion != authVersion {
		return "", row, errLarkAuthorizationChanged
	}
	if stale == "" && s.larkTokenFresh(row) {
		if plain, err := s.lark.box.Open(row.AccessToken); err == nil && len(plain) > 0 {
			return string(plain), row, nil
		}
	}
	return s.refreshLarkToken(ctx, id, authVersion, stale)
}

func (s *Service) refreshLarkToken(ctx context.Context, id pgtype.UUID, authVersion int64, stale string) (string, db.LarkAppConnection, error) {
	tx, err := s.lark.db.Begin(ctx)
	if err != nil {
		return "", db.LarkAppConnection{}, err
	}
	defer tx.Rollback(ctx)
	qtx := s.q.WithTx(tx)
	row, err := qtx.LockLarkAppConnection(ctx, id)
	if err != nil || row.Status != "active" {
		return "", row, ErrAccountMissing
	}
	if row.AuthVersion != authVersion {
		return "", row, errLarkAuthorizationChanged
	}
	if current, err := s.lark.box.Open(row.AccessToken); err == nil && len(current) > 0 && string(current) != stale && s.larkTokenFresh(row) {
		return string(current), row, tx.Commit(ctx)
	}
	expire := func(reason string) (string, db.LarkAppConnection, error) {
		slog.InfoContext(ctx, "connectedapps: lark account sign-in expired",
			"connection_id", util.UUIDToString(row.ID), "scope", row.Scope, "reason", reason)
		if err := qtx.SetLarkAppConnectionStatus(ctx, db.SetLarkAppConnectionStatusParams{ID: row.ID, Status: "expired"}); err != nil {
			return "", row, err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", row, err
		}
		return "", row, ErrAccountMissing
	}
	refreshBytes, err := s.lark.box.Open(row.RefreshToken)
	if err != nil || len(refreshBytes) == 0 {
		return expire("no_refresh_token")
	}
	secretBytes, err := s.lark.box.Open(row.AppSecret)
	if err != nil || len(secretBytes) == 0 {
		return expire("app_secret_missing")
	}
	// Refresh tokens rotate on use: keep saving even if the caller disconnects.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), larkRefreshTimeout)
	defer cancel()
	tok, err := s.lark.upstream.RefreshUserToken(saveCtx, row.Brand, row.AppID, string(secretBytes), string(refreshBytes))
	if err != nil {
		return "", row, fmt.Errorf("connectedapps: lark refresh token: %w", err)
	}
	if tok.Code != 0 || tok.Error != "" || tok.AccessToken == "" {
		if reason, terminal := larkRefreshTerminalReason(tok); terminal {
			return expire(reason)
		}
		return "", row, fmt.Errorf("connectedapps: lark refresh failed: %s",
			firstNonEmpty(tok.ErrorDesc, tok.Error, fmt.Sprintf("code %d", tok.Code)))
	}
	sealedAccess, err := s.lark.box.Seal([]byte(tok.AccessToken))
	if err != nil {
		return "", row, err
	}
	nextRefresh := row.RefreshToken
	if tok.RefreshToken != "" {
		if nextRefresh, err = s.lark.box.Seal([]byte(tok.RefreshToken)); err != nil {
			return "", row, err
		}
	}
	nextRefreshExp := row.RefreshExpiresAt
	if tok.RefreshExpiresIn > 0 {
		nextRefreshExp = expiry(s.now(), int64(tok.RefreshExpiresIn))
	}
	if err := qtx.UpdateLarkAppConnectionTokens(saveCtx, db.UpdateLarkAppConnectionTokensParams{
		ID:               row.ID,
		AccessToken:      sealedAccess,
		RefreshToken:     nextRefresh,
		ExpiresAt:        expiry(s.now(), int64(tok.ExpiresIn)),
		RefreshExpiresAt: nextRefreshExp,
	}); err != nil {
		return "", row, err
	}
	if err := tx.Commit(saveCtx); err != nil {
		return "", row, err
	}
	row.AccessToken, row.RefreshToken = sealedAccess, nextRefresh
	return tok.AccessToken, row, nil
}

// larkRefreshTerminalReason identifies non-retryable OAuth/Feishu refresh
// failures (matching larksuite/cli/internal/errclass/codemeta.go) so the
// account transitions to `expired` rather than looping on 502.
func larkRefreshTerminalReason(tok LarkTokenResponse) (string, bool) {
	switch tok.Error {
	case "invalid_grant", "expired_token", "invalid_client", "unauthorized_client", "access_denied":
		return "refresh_rejected:" + tok.Error, true
	}
	switch tok.Code {
	case 20026, // refresh_token v1 legacy / invalid
		20037,    // refresh_token expired
		20064,    // refresh_token revoked
		20073,    // refresh_token already used
		230027,   // user unauthorized
		99991662, // app disabled
		99991673, // app unavailable
		99991543, // invalid client
		10014:    // app secret invalid
		return fmt.Sprintf("refresh_rejected_code:%d", tok.Code), true
	}
	return "", false
}

// ServeLarkProxy handles POST /api/apps/lark/proxy from the daemon's local
// auth sidecar. It authenticates the task-scoped run token, enforces SSRF
// allowlists, action classification, workspace/account rules, rate limits,
// single-flight UAT refresh, missing-scope detection, and app_tool_call audit.
// It forwards OpenAPI calls only: MCP calls are refused because their action
// cannot be classified from the method and path (see IsLarkMCPRequest).
func (s *Service) ServeLarkProxy(w http.ResponseWriter, r *http.Request) {
	if s.lark == nil {
		http.Error(w, "lark cli app is not configured", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	taskID, err := VerifyTaskToken(s.secret, token, s.now())
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	rn, err := s.loadRun(r.Context(), taskID)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	agentApp, ok := rn.apps[LarkAppSlug]
	if !ok {
		writeLarkProxyError(w, http.StatusForbidden, "feishu_not_attached", "Feishu / Lark is not enabled for this agent")
		return
	}

	rawTarget := strings.TrimSpace(r.Header.Get(HeaderLarkProxyTarget))
	rawMethod := strings.ToUpper(strings.TrimSpace(r.Header.Get(HeaderLarkProxyMethod)))
	rawPath := r.Header.Get(HeaderLarkProxyPath)
	identity := strings.ToLower(strings.TrimSpace(r.Header.Get(HeaderLarkProxyIdentity)))
	authHeader := strings.TrimSpace(r.Header.Get(HeaderLarkProxyAuthHeader))
	if authHeader == "" {
		authHeader = "Authorization"
	}
	if identity == "" {
		identity = "user"
	}
	if IsLarkMCPRequest(rawTarget, rawPath, authHeader) {
		writeLarkProxyError(w, http.StatusForbidden, "mcp_not_supported",
			"Feishu / Lark MCP tools are not available through Multica, because their actions cannot be checked against this account's rules. Use lark-cli OpenAPI commands instead. Do not work around this.")
		return
	}
	if identity != "user" {
		writeLarkProxyError(w, http.StatusForbidden, "identity_not_allowed", "only user identity is permitted for Feishu / Lark personal accounts")
		return
	}
	if authHeader != "Authorization" {
		writeLarkProxyError(w, http.StatusBadRequest, "invalid_auth_header", "unsupported auth header")
		return
	}
	switch rawMethod {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
	default:
		writeLarkProxyError(w, http.StatusBadRequest, "invalid_method", "unsupported upstream HTTP method")
		return
	}
	if err := ValidateLarkProxyPath(rawPath); err != nil {
		writeLarkProxyError(w, http.StatusForbidden, "blocked_path", err.Error())
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxLarkProxyBody+1))
	if err != nil || len(body) > maxLarkProxyBody {
		writeLarkProxyError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds proxy limit")
		return
	}

	toolSlug, classes := classifyLarkProxyRequestClasses(rawMethod, rawPath, body)
	class := classes[0]
	call := toolCall{
		workspaceID: rn.workspaceID, taskID: rn.task.ID, agentID: rn.agent.ID,
		issueID: rn.task.IssueID, chatSessionID: rn.task.ChatSessionID, triggeredBy: rn.triggeredBy,
		toolkit: LarkAppSlug, tool: toolSlug, class: class,
	}

	acct, conn, err := s.resolveLarkAccount(r.Context(), rn.workspaceID, rn.triggeredBy, agentApp.AccountScope)
	if err != nil {
		writeLarkProxyError(w, http.StatusPreconditionFailed, "account_not_connected",
			larkProxyNotConnectedMessage)
		return
	}
	call.acct = acct

	targetBase, err := AllowedLarkTarget(conn.Brand, rawTarget)
	if err != nil {
		writeLarkProxyError(w, http.StatusForbidden, "target_not_allowed", err.Error())
		return
	}

	policy := PolicyAllow
	for _, c := range classes {
		p, _, err := s.policyFor(r.Context(), rn, agentApp, c)
		if err != nil {
			writeLarkProxyError(w, http.StatusPreconditionFailed, "account_not_connected",
				larkProxyNotConnectedMessage)
			return
		}
		if call.class == ClassRead && c != ClassRead {
			call.class = c
		}
		if p != PolicyAllow {
			policy = p
			class = c
			call.class = c
			break
		}
	}
	if len(classes) > 1 {
		call.class = strings.Join(classes, ",")
	}
	if refusal := s.refuseCall(r.Context(), rn, agentApp, &call, policy, []any{rawMethod, rawTarget, rawPath, body}); refusal != nil {
		status := http.StatusForbidden
		code := "policy_blocked"
		msg := fmt.Sprintf("blocked by Multica policy: %s calls (%s) are not allowed on Feishu / Lark. Do not work around this.", class, toolSlug)
		switch call.outcome {
		case "rate_limited":
			status = http.StatusTooManyRequests
			code = "rate_limited"
			msg = fmt.Sprintf("rate limited: this Feishu / Lark account exceeded %d calls per minute", s.perMinute)
		case "":
			code = "run_unauthorized"
			msg = "this run is no longer allowed to use this agent"
		}
		writeLarkProxyError(w, status, code, msg)
		return
	}

	// Build safe upstream headers (strip Multica/sidecar/hop-by-hop headers).
	forwardHeaders := http.Header{}
	for _, h := range []string{"Content-Type", "Accept", "Accept-Language", "User-Agent", "X-Lark-User-Agent"} {
		if v := r.Header.Get(h); v != "" {
			forwardHeaders.Set(h, v)
		}
	}

	targetURL := targetBase + rawPath
	var upstreamResp LarkProxyResponse
	tokenRejected, err := s.withLarkToken(r.Context(), acct, conn.AuthVersion, func(uat string) (LarkProxyResponse, error) {
		hdr := forwardHeaders.Clone()
		hdr.Set("Authorization", "Bearer "+uat)
		return s.lark.upstream.ForwardProxy(r.Context(), rawMethod, targetURL, hdr, body)
	}, &upstreamResp)
	s.touch(r.Context(), rn.workspaceID, acct)

	if errors.Is(err, ErrAccountMissing) {
		call.outcome, call.err = "error", "sign-in expired"
		s.recordCall(r.Context(), call)
		writeLarkProxyError(w, http.StatusUnauthorized, "sign_in_expired",
			larkProxySignInExpiredMessage)
		return
	}
	if errors.Is(err, errLarkAuthorizationChanged) {
		call.outcome, call.err = "error", "authorization changed during the call"
		s.recordCall(r.Context(), call)
		writeLarkProxyError(w, http.StatusConflict, "authorization_changed",
			"The Feishu / Lark account was reconnected or authorized again while this call was in flight, so the call was not retried with the new authorization. Check whether it still needs to run before running it again.")
		return
	}
	if err != nil {
		call.outcome, call.err = "error", truncate(err.Error(), 500)
		logExecutionFailure(r.Context(), call, "request_failed")
		s.recordCall(r.Context(), call)
		writeLarkProxyError(w, http.StatusBadGateway, "upstream_failed", "upstream Feishu / Lark request failed")
		return
	}

	call.outcome = "ok"
	if code, missing, hasMissing := ExtractLarkMissingScopes(upstreamResp.Body); hasMissing {
		call.outcome = "error"
		if len(missing) > 0 {
			call.err = truncate(fmt.Sprintf("missing scopes (%d): %s", code, strings.Join(missing, ", ")), 500)
			w.Header().Set(HeaderLarkMissingScopes, strings.Join(missing, ","))
		} else {
			call.err = fmt.Sprintf("missing Feishu / Lark scope (%d)", code)
		}
	} else if tokenRejected {
		call.outcome = "error"
		call.err = "upstream rejected the access token"
	} else if upstreamResp.StatusCode >= 400 {
		call.outcome = "error"
		call.err = fmt.Sprintf("upstream HTTP %d", upstreamResp.StatusCode)
	}
	s.recordCall(r.Context(), call)

	for _, h := range []string{"Content-Type", "Content-Disposition", "X-Tt-Logid"} {
		if v := upstreamResp.Headers.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(upstreamResp.StatusCode)
	_, _ = w.Write(upstreamResp.Body)
}

// withLarkToken runs fn with an access token of authorization version
// authVersion, refreshing and retrying once if upstream rejects the token.
// It never switches to another version's tokens mid-request. tokenRejected
// reports that the response stored in out still carries a token error, so
// callers need not parse the body again.
func (s *Service) withLarkToken(ctx context.Context, acct account, authVersion int64, fn func(token string) (LarkProxyResponse, error), out *LarkProxyResponse) (tokenRejected bool, err error) {
	tok, _, err := s.larkAccessToken(ctx, acct.connectionID, authVersion, "")
	if err != nil {
		return false, err
	}
	resp, err := fn(tok)
	if err != nil {
		return false, err
	}
	if !IsLarkTokenExpiredError(resp.StatusCode, resp.Body) {
		*out = resp
		return false, nil
	}
	tok, row, err := s.larkAccessToken(ctx, acct.connectionID, authVersion, tok)
	if err != nil {
		return false, err
	}
	resp, err = fn(tok)
	if err != nil {
		return false, err
	}
	tokenRejected = IsLarkTokenExpiredError(resp.StatusCode, resp.Body)
	if tokenRejected {
		// Expire only the authorization this request used. If the account
		// was disconnected and reconnected, or authorized again, during the
		// retry, the newer tokens stay and this one response carries the
		// upstream error back to the caller.
		n, err := s.q.ExpireLarkAppConnection(ctx, db.ExpireLarkAppConnectionParams{
			ID: row.ID, AuthVersion: row.AuthVersion, AccessToken: row.AccessToken,
		})
		if err != nil {
			return false, err
		}
		if n > 0 {
			return false, ErrAccountMissing
		}
	}
	*out = resp
	return tokenRejected, nil
}

// The proxy reports the account state only. What the agent does next depends
// on what its run can reach (a runtime that cannot load MCP has no
// `multica_apps`), and the Connected Apps brief already says that.
const (
	larkProxyNotConnectedMessage  = "Feishu / Lark account is not connected. Follow the Feishu / Lark instructions under Connected Apps and end your turn."
	larkProxySignInExpiredMessage = "Feishu / Lark sign-in expired. Follow the Feishu / Lark instructions under Connected Apps and end your turn."
)

func writeLarkProxyError(w http.ResponseWriter, status int, subtype, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": status,
		"msg":  message,
		"error": map[string]any{
			"type":    "multica_proxy",
			"subtype": subtype,
			"message": message,
		},
	})
}
