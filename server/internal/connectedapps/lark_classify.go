package connectedapps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// Lark/Feishu OpenAPI error codes used for server-side token refresh and
// incremental scope recovery.
const (
	larkErrInvalidUAT       = 99991663
	larkErrExpiredUAT       = 99991664
	larkErrInvalidUserToken = 99991668
	larkErrTokenExpired     = 99991677
	larkErrMissingScope     = 99991679
	larkErrNoPermission     = 99991672
)

// IsLarkMCPRequest reports whether a proxied request targets Feishu / Lark
// MCP: the MCP host, the /mcp endpoint, or an MCP auth header. MCP carries
// every tool call in one JSON-RPC POST, so its action class cannot be derived
// from the method and path. The proxy applies per-class account rules to
// OpenAPI calls and refuses MCP until each MCP tool has its own
// classification (MUL-11143).
func IsLarkMCPRequest(rawTarget, rawPath, authHeader string) bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(authHeader)), "x-lark-mcp-") {
		return true
	}
	if u, err := url.Parse(strings.TrimSpace(rawTarget)); err == nil &&
		strings.HasPrefix(strings.ToLower(u.Hostname()), "mcp.") {
		return true
	}
	pathOnly := rawPath
	if idx := strings.IndexAny(pathOnly, "?#"); idx >= 0 {
		pathOnly = pathOnly[:idx]
	}
	if decoded, err := url.PathUnescape(pathOnly); err == nil {
		pathOnly = decoded
	}
	cleaned := strings.ToLower(path.Clean("/" + pathOnly))
	return cleaned == "/mcp" || strings.HasPrefix(cleaned, "/mcp/")
}

// AllowedLarkTarget validates that rawTarget is the exact HTTPS OpenAPI origin
// for the given brand ("feishu" or "lark"). Rejects every other host, scheme,
// port, path, or credential to prevent SSRF via the auth sidecar proxy. The
// MCP hosts are not allowed; see IsLarkMCPRequest.
func AllowedLarkTarget(brand, rawTarget string) (string, error) {
	rawTarget = strings.TrimSpace(rawTarget)
	u, err := url.Parse(rawTarget)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" {
		return "", fmt.Errorf("connectedapps: invalid lark proxy target %q", rawTarget)
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("connectedapps: lark proxy target must not contain a path")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("connectedapps: lark proxy target must not contain query or fragment")
	}
	host := strings.ToLower(u.Host)
	switch brand {
	case LarkBrandFeishu:
		if host == "open.feishu.cn" {
			return "https://" + host, nil
		}
	case LarkBrandLark:
		if host == "open.larksuite.com" {
			return "https://" + host, nil
		}
	}
	return "", fmt.Errorf("connectedapps: lark proxy target %q is not allowed for brand %q", rawTarget, brand)
}

// ValidateLarkProxyPath checks that a proxied path targets an OpenAPI endpoint
// and does not attempt path traversal, percent-encoding or case bypasses,
// fragment/scheme smuggling, or raw token minting under /open-apis/auth/. MCP
// paths are not allowed; see IsLarkMCPRequest.
func ValidateLarkProxyPath(rawPath string) error {
	if rawPath == "" {
		return errors.New("connectedapps: empty lark proxy path")
	}
	if hasUnsafeLarkPathChars(rawPath) {
		return errors.New("connectedapps: invalid characters in lark proxy path")
	}
	if strings.ContainsRune(rawPath, '#') {
		return errors.New("connectedapps: fragments are not allowed in lark proxy path")
	}
	pathOnly := rawPath
	if idx := strings.IndexByte(pathOnly, '?'); idx >= 0 {
		pathOnly = pathOnly[:idx]
	}
	if !strings.HasPrefix(pathOnly, "/") {
		return fmt.Errorf("connectedapps: unsupported lark proxy path %q", pathOnly)
	}
	if strings.Contains(pathOnly, "..") || strings.Contains(pathOnly, "//") {
		return errors.New("connectedapps: path traversal is not allowed")
	}
	decoded, err := url.PathUnescape(pathOnly)
	if err != nil {
		return errors.New("connectedapps: malformed percent-encoding in lark proxy path")
	}
	if hasUnsafeLarkPathChars(decoded) || strings.ContainsRune(decoded, '#') {
		return errors.New("connectedapps: invalid characters in decoded lark proxy path")
	}
	if strings.Contains(decoded, "..") || strings.Contains(decoded, "//") {
		return errors.New("connectedapps: path traversal is not allowed")
	}
	cleaned := strings.ToLower(path.Clean(decoded))
	if !strings.HasPrefix(cleaned, "/open-apis/") {
		return fmt.Errorf("connectedapps: unsupported lark proxy path %q", pathOnly)
	}
	if cleaned == "/open-apis/auth" || strings.HasPrefix(cleaned, "/open-apis/auth/") {
		return errors.New("connectedapps: auth token endpoints are blocked on the proxy")
	}
	return nil
}

func hasUnsafeLarkPathChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f || c == '\\' {
			return true
		}
	}
	return false
}

// ClassifyLarkProxyRequest maps an upstream Feishu/Lark OpenAPI HTTP method
// and path to a human-readable tool slug and Multica action class.
func ClassifyLarkProxyRequest(method, pathAndQuery string) (toolSlug string, actionClass string) {
	slug, classes := classifyLarkProxyRequestClasses(method, pathAndQuery, nil)
	return slug, classes[0]
}

// ClassifyLarkProxyRequestWithBody extends ClassifyLarkProxyRequest by
// inspecting the JSON request body on reused Lark OpenAPI routes where the
// payload distinguishes ordinary writes from permission/ownership changes or
// member invitations (im.chats.update, im.chats.create, task.tasklists.patch,
// task.tasklists.create).
func ClassifyLarkProxyRequestWithBody(method, pathAndQuery string, body []byte) (toolSlug string, actionClass string) {
	slug, classes := classifyLarkProxyRequestClasses(method, pathAndQuery, body)
	return slug, classes[0]
}

// classifyLarkProxyRequestClasses returns the derived tool slug and all
// Multica action classes required by the request (normally one; two only when
// a single request both modifies sharing/ownership and sends invitations, or
// carries unparseable JSON on a route that can do both).
func classifyLarkProxyRequestClasses(method, pathAndQuery string, body []byte) (toolSlug string, actionClasses []string) {
	method = strings.ToUpper(strings.TrimSpace(method))
	pathOnly := pathAndQuery
	if idx := strings.IndexByte(pathOnly, '?'); idx >= 0 {
		pathOnly = pathOnly[:idx]
	}
	if decoded, err := url.PathUnescape(pathOnly); err == nil {
		pathOnly = path.Clean(decoded)
	}
	trimmed := strings.TrimPrefix(strings.ToLower(pathOnly), "/open-apis/")
	segments := strings.Split(strings.Trim(trimmed, "/"), "/")

	domain := "api"
	if len(segments) > 0 && segments[0] != "" {
		domain = normalizeLarkDomainSegment(segments[0])
	}
	lastSeg := ""
	if len(segments) > 0 {
		lastSeg = strings.ToLower(segments[len(segments)-1])
	}

	actionClass := classifyLarkActionClass(method, pathOnly, lastSeg)
	classes := []string{actionClass}
	if actionClass == ClassWrite {
		if bodyClasses := classifyLarkBodyActionClasses(method, segments, body); len(bodyClasses) > 0 {
			classes = bodyClasses
			actionClass = bodyClasses[0]
		}
	}
	actionName := deriveLarkActionName(method, domain, pathOnly, lastSeg, actionClass)
	return "feishu_" + domain + "_" + actionName, classes
}

// imChatShareFields lists body fields on PUT /open-apis/im/v1/chats/{chat_id}
// (and POST /open-apis/im/v1/chats) that transfer ownership or change group
// access, visibility, or permission settings.
var imChatShareFields = []string{
	"owner_id",
	"add_member_permission",
	"share_card_permission",
	"at_all_permission",
	"edit_permission",
	"membership_approval",
	"join_message_visibility",
	"leave_message_visibility",
	"hide_member_count_setting",
	"pin_manage_setting",
	"urgent_setting",
	"video_conference_setting",
	"restricted_mode_setting",
	"external",
}

func classifyLarkBodyActionClasses(method string, segments []string, body []byte) []string {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	isIMChatUpdate := method == http.MethodPut && len(segments) == 4 && segments[0] == "im" && segments[2] == "chats"
	isIMChatCreate := method == http.MethodPost && len(segments) == 3 && segments[0] == "im" && segments[2] == "chats"
	isTasklistPatch := method == http.MethodPatch && len(segments) == 4 && segments[0] == "task" && segments[2] == "tasklists"
	isTasklistCreate := method == http.MethodPost && len(segments) == 3 && segments[0] == "task" && segments[2] == "tasklists"
	if !isIMChatUpdate && !isIMChatCreate && !isTasklistPatch && !isTasklistCreate {
		return nil
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
		// Fail closed on malformed JSON on reused permission/invite routes.
		if isIMChatCreate {
			return []string{ClassShare, ClassSend}
		}
		return []string{ClassShare}
	}

	switch {
	case isIMChatUpdate:
		if larkJSONHasAnyNonEmpty(payload, imChatShareFields...) || larkJSONHasNonEmpty(payload["chat_type"]) {
			return []string{ClassShare}
		}
	case isIMChatCreate:
		hasShare := larkJSONHasAnyNonEmpty(payload, imChatShareFields...)
		if ct, ok := payload["chat_type"].(string); ok {
			if norm := strings.ToLower(strings.TrimSpace(ct)); norm != "" && norm != "private" {
				hasShare = true
			}
		}
		hasInvite := larkJSONHasNonEmpty(payload["user_id_list"]) || larkJSONHasNonEmpty(payload["bot_id_list"])
		switch {
		case hasShare && hasInvite:
			return []string{ClassShare, ClassSend}
		case hasShare:
			return []string{ClassShare}
		case hasInvite:
			return []string{ClassSend}
		}
	case isTasklistPatch:
		if larkJSONHasNonEmpty(payload["origin_owner_to_role"]) {
			return []string{ClassShare}
		}
		if fields, ok := payload["update_fields"].([]any); ok {
			for _, f := range fields {
				if s, ok := f.(string); ok && strings.EqualFold(strings.TrimSpace(s), "owner") {
					return []string{ClassShare}
				}
			}
		}
		if tl, ok := payload["tasklist"].(map[string]any); ok && larkJSONHasNonEmpty(tl["owner"]) {
			return []string{ClassShare}
		}
	case isTasklistCreate:
		if larkJSONHasNonEmpty(payload["members"]) {
			return []string{ClassShare}
		}
	}
	return nil
}

func larkJSONHasAnyNonEmpty(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if larkJSONHasNonEmpty(m[k]) {
			return true
		}
	}
	return false
}

func larkJSONHasNonEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(x) != ""
	case bool:
		return x
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}

func normalizeLarkDomainSegment(seg string) string {
	switch strings.ToLower(seg) {
	case "docx", "docs_ai", "doc":
		return "docs"
	case "bitable", "base":
		return "base"
	case "sheets":
		return "sheets"
	case "im", "message":
		return "im"
	case "calendar":
		return "calendar"
	case "drive":
		return "drive"
	case "wiki":
		return "wiki"
	case "task":
		return "task"
	case "mail":
		return "mail"
	case "contact", "authen":
		return "contact"
	case "vc", "minutes":
		return "minutes"
	case "approval":
		return "approval"
	case "okr":
		return "okr"
	case "slides":
		return "slides"
	case "board":
		return "whiteboard"
	case "search":
		return "search"
	default:
		clean := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				return r
			}
			return '_'
		}, strings.ToLower(seg))
		clean = strings.Trim(clean, "_")
		if clean == "" {
			return "api"
		}
		return clean
	}
}

func classifyLarkActionClass(method, pathOnly, lastSeg string) string {
	lowerPath := strings.ToLower(pathOnly)
	switch method {
	case http.MethodGet, http.MethodHead:
		return ClassRead
	case http.MethodDelete:
		return ClassDelete
	}

	// Read-only POST endpoints used across Feishu OpenAPI (docs_ai fetch,
	// search, bitable record search, calendar freebusy/primary/search_event,
	// contact batch_get_id/batch_query, approval search_launchable, im read_status).
	if method == http.MethodPost {
		switch lastSeg {
		case "fetch", "search", "query", "list", "mget", "batch_get", "batch_get_id",
			"batch_query", "freebusy", "instance_view", "check", "preview", "find",
			"search_event", "search_launchable":
			return ClassRead
		}
		if strings.Contains(lowerPath, "/search/") || strings.HasSuffix(lowerPath, "/search") {
			return ClassRead
		}
		if strings.HasPrefix(lowerPath, "/open-apis/calendar/") &&
			(lastSeg == "primary" || lastSeg == "share_info") {
			return ClassRead
		}
		if strings.HasPrefix(lowerPath, "/open-apis/im/") && lastSeg == "read_status" {
			return ClassRead
		}
	}

	// Destructive POST endpoints.
	switch lastSeg {
	case "batch_delete", "batch_trash", "delete", "trash", "remove", "cancel", "archive", "revert", "recall":
		return ClassDelete
	}

	// Sharing & permission mutations.
	if strings.Contains(lowerPath, "/permission") ||
		strings.Contains(lowerPath, "/members") ||
		strings.Contains(lowerPath, "/collaborator") ||
		strings.Contains(lowerPath, "/transfer_owner") ||
		strings.Contains(lowerPath, "/public") {
		return ClassShare
	}
	if (strings.HasPrefix(lowerPath, "/open-apis/base/") || strings.HasPrefix(lowerPath, "/open-apis/bitable/")) &&
		(lastSeg == "share" ||
			hasPathSegment(lowerPath, "share_links") ||
			hasPathSegment(lowerPath, "roles") ||
			hasPathSegment(lowerPath, "advperm")) {
		return ClassShare
	}
	if strings.HasPrefix(lowerPath, "/open-apis/im/") &&
		(hasPathSegment(lowerPath, "managers") ||
			hasPathSegment(lowerPath, "membership_applications") ||
			lastSeg == "moderation" ||
			lastSeg == "link") {
		return ClassShare
	}
	if strings.HasPrefix(lowerPath, "/open-apis/task/") &&
		(lastSeg == "add_members" || lastSeg == "remove_members") {
		return ClassShare
	}
	if strings.HasPrefix(lowerPath, "/open-apis/calendar/") && lastSeg == "transfer" {
		return ClassShare
	}

	// Outward messaging, mail sending, calendar invites.
	if strings.HasPrefix(lowerPath, "/open-apis/im/") &&
		(strings.HasSuffix(lowerPath, "/messages") ||
			lastSeg == "reply" || lastSeg == "forward" || lastSeg == "merge_forward" ||
			strings.HasPrefix(lastSeg, "urgent")) {
		return ClassSend
	}
	if strings.HasPrefix(lowerPath, "/open-apis/message/") &&
		(lastSeg == "batch_send" || lastSeg == "send") {
		return ClassSend
	}
	if strings.HasPrefix(lowerPath, "/open-apis/mail/") &&
		(lastSeg == "send" || lastSeg == "reply" || lastSeg == "forward") {
		return ClassSend
	}
	if strings.HasPrefix(lowerPath, "/open-apis/calendar/") &&
		(strings.Contains(lowerPath, "/attendees") || strings.HasSuffix(lowerPath, "/events")) {
		return ClassSend
	}

	return ClassWrite
}

func hasPathSegment(lowerPath, seg string) bool {
	return strings.HasSuffix(lowerPath, "/"+seg) || strings.Contains(lowerPath, "/"+seg+"/")
}

func deriveLarkActionName(method, domain, pathOnly, lastSeg, class string) string {
	lowerPath := strings.ToLower(pathOnly)
	switch {
	case domain == "docs" && lastSeg == "fetch":
		return "fetch_doc"
	case domain == "docs" && method == http.MethodPost && strings.HasSuffix(lowerPath, "/documents"):
		return "create_doc"
	case domain == "drive" && strings.Contains(lowerPath, "upload"):
		return "upload_media"
	case domain == "drive" && strings.Contains(lowerPath, "download"):
		return "download_file"
	case domain == "im" && class == ClassSend:
		if lastSeg == "reply" {
			return "reply_message"
		}
		return "send_message"
	case domain == "mail" && class == ClassSend:
		return "send_mail"
	case domain == "calendar" && class == ClassSend:
		return "create_event"
	case class == ClassRead:
		if lastSeg == "search" || strings.Contains(lowerPath, "/search") {
			return "search"
		}
		return "read"
	case class == ClassDelete:
		return "delete"
	case class == ClassShare:
		return "update_permissions"
	default:
		if method == http.MethodPost {
			return "create"
		}
		return "update"
	}
}

// IsLarkTokenExpiredError reports whether an upstream Feishu/Lark response
// indicates an expired or invalid user access token that warrants one refresh.
func IsLarkTokenExpiredError(statusCode int, body []byte) bool {
	if statusCode == http.StatusUnauthorized {
		return true
	}
	var env struct {
		Code int `json:"code"`
	}
	if json.Unmarshal(body, &env) != nil {
		return false
	}
	switch env.Code {
	case larkErrInvalidUAT, larkErrExpiredUAT, larkErrInvalidUserToken, larkErrTokenExpired:
		return true
	default:
		return false
	}
}

// ExtractLarkMissingScopes inspects a Feishu/Lark OpenAPI error response for
// missing OAuth scope errors (e.g. code 99991679 / 99991672) and returns any
// declared permission subjects.
func ExtractLarkMissingScopes(body []byte) (code int, missingScopes []string, ok bool) {
	var env struct {
		Code  int    `json:"code"`
		Msg   string `json:"msg"`
		Error struct {
			PermissionViolations []struct {
				Type    string `json:"type"`
				Subject string `json:"subject"`
			} `json:"permission_violations"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) != nil {
		return 0, nil, false
	}
	if env.Code != larkErrMissingScope && env.Code != larkErrNoPermission {
		return env.Code, nil, false
	}
	seen := map[string]bool{}
	for _, v := range env.Error.PermissionViolations {
		s := strings.TrimSpace(v.Subject)
		if s != "" && !seen[s] {
			seen[s] = true
			missingScopes = append(missingScopes, s)
		}
	}
	return env.Code, missingScopes, true
}
