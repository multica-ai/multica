package publicmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type workspaceSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	IssuePrefix string `json:"issue_prefix,omitempty"`
}

func (s *Service) runTool(ctx context.Context, cc *callContext, name string, args map[string]any) (any, workspaceSummary, error) {
	if name == toolListWorkspaces {
		res, ws, err := s.handleListWorkspaces(ctx, cc)
		return res, ws, err
	}

	ws, err := s.resolveWorkspace(ctx, cc, stringArg(args, "workspace"))
	if err != nil {
		return nil, workspaceSummary{}, err
	}

	var res any
	switch name {
	case toolSearch:
		res, err = s.handleSearch(ctx, cc, ws, args)
	case toolGetProjectContext:
		res, err = s.handleGetProjectContext(ctx, cc, ws, args)
	case toolListIssues:
		res, err = s.handleListIssues(ctx, cc, ws, args)
	case toolGetIssue:
		res, err = s.handleGetIssue(ctx, cc, ws, args)
	case toolListDocs:
		res, err = s.handleListDocs(ctx, cc, ws, args)
	case toolGetDoc:
		res, err = s.handleGetDoc(ctx, cc, ws, args)
	case toolListAgentsAndSquads:
		res, err = s.handleListAgentsAndSquads(ctx, cc, ws)
	case toolListMembers:
		res, err = s.handleListMembers(ctx, cc, ws, args)
	case toolCreateIssue:
		res, err = s.handleCreateIssue(ctx, cc, ws, args)
	case toolUpdateIssue:
		res, err = s.handleUpdateIssue(ctx, cc, ws, args)
	case toolAddComment:
		res, err = s.handleAddComment(ctx, cc, ws, args)
	case toolCreateDoc:
		res, err = s.handleCreateDoc(ctx, cc, ws, args)
	case toolEditDoc:
		res, err = s.handleEditDoc(ctx, cc, ws, args)
	default:
		err = fmt.Errorf("unknown tool: %s", name)
	}
	return res, ws, err
}

func (s *Service) invokeBackend(ctx context.Context, cc *callContext, method, path string, workspaceID string, body any, extraHeaders map[string]string) (int, http.Header, []byte, error) {
	if s.backend == nil {
		return 0, nil, nil, fmt.Errorf("MCP backend is not configured")
	}
	var bodyReader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, nil, fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	} else {
		bodyReader = bytes.NewReader(nil)
	}

	innerCtx := context.WithValue(ctx, chi.RouteCtxKey, chi.NewRouteContext())
	innerCtx = middleware.WithPersonalAccessToken(innerCtx, cc.pat)
	innerCtx = middleware.WithMCPClientLabel(innerCtx, resolveMCPClientLabel(cc))
	req, err := http.NewRequestWithContext(innerCtx, method, path, bodyReader)
	if err != nil {
		return 0, nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-User-ID", cc.pat.UserID)
	req.Header.Set("X-Actor-Source", "mcp")
	if workspaceID != "" {
		req.Header.Set("X-Workspace-ID", workspaceID)
	}
	for k, v := range extraHeaders {
		if v != "" {
			req.Header.Set(k, v)
		}
	}

	rec := httptest.NewRecorder()
	s.backend.ServeHTTP(rec, req)
	return rec.Code, rec.Header(), rec.Body.Bytes(), nil
}

func (s *Service) invokeJSON(ctx context.Context, cc *callContext, method, path string, workspaceID string, body any, extraHeaders map[string]string, out any) error {
	_, err := s.invokeJSONHeader(ctx, cc, method, path, workspaceID, body, extraHeaders, out)
	return err
}

// invokeJSONHeader is invokeJSON for callers that also read the response
// headers, such as the comment list's paging cursor.
func (s *Service) invokeJSONHeader(ctx context.Context, cc *callContext, method, path string, workspaceID string, body any, extraHeaders map[string]string, out any) (http.Header, error) {
	status, header, raw, err := s.invokeBackend(ctx, cc, method, path, workspaceID, body, extraHeaders)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("%s", extractAPIError(status, raw))
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return header, nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return header, nil
}

func extractAPIError(status int, raw []byte) string {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil {
		if strings.TrimSpace(e.Error) != "" {
			return fmt.Sprintf("API error (%d): %s", status, e.Error)
		}
		if strings.TrimSpace(e.Message) != "" {
			return fmt.Sprintf("API error (%d): %s", status, e.Message)
		}
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed != "" && len(trimmed) < 300 {
		return fmt.Sprintf("API error (%d): %s", status, trimmed)
	}
	return fmt.Sprintf("API error (%d)", status)
}

func (s *Service) listAccessibleWorkspaces(ctx context.Context, cc *callContext) ([]workspaceSummary, error) {
	var all []workspaceSummary
	if err := s.invokeJSON(ctx, cc, http.MethodGet, "/api/workspaces", "", nil, nil, &all); err != nil {
		return nil, err
	}
	if cc.pat.WorkspaceID != "" {
		filtered := make([]workspaceSummary, 0, 1)
		for _, ws := range all {
			if ws.ID == cc.pat.WorkspaceID {
				filtered = append(filtered, ws)
			}
		}
		all = filtered
	}
	if cc.urlWorkspace != "" {
		filtered := make([]workspaceSummary, 0, 1)
		for _, ws := range all {
			if strings.EqualFold(ws.Slug, cc.urlWorkspace) || ws.ID == cc.urlWorkspace {
				filtered = append(filtered, ws)
			}
		}
		if len(filtered) == 0 {
			return nil, fmt.Errorf("workspace %q is not accessible with this token", cc.urlWorkspace)
		}
		all = filtered
	}
	return all, nil
}

func (s *Service) resolveWorkspace(ctx context.Context, cc *callContext, argWorkspace string) (workspaceSummary, error) {
	workspaces, err := s.listAccessibleWorkspaces(ctx, cc)
	if err != nil {
		return workspaceSummary{}, err
	}
	if len(workspaces) == 0 {
		return workspaceSummary{}, fmt.Errorf("no accessible workspaces found for this token")
	}

	matchWorkspace := func(selector string) (workspaceSummary, bool) {
		for _, ws := range workspaces {
			if ws.ID == selector || strings.EqualFold(ws.Slug, selector) {
				return ws, true
			}
		}
		return workspaceSummary{}, false
	}

	// If URL or PAT pins the session to a single workspace, enforce it and reject conflicting arg selectors.
	if cc.urlWorkspace != "" || cc.pat.WorkspaceID != "" {
		pinned := workspaces[0]
		if argWorkspace != "" && argWorkspace != pinned.ID && !strings.EqualFold(argWorkspace, pinned.Slug) {
			return workspaceSummary{}, fmt.Errorf("this MCP connection is locked to workspace %q (%s); cannot access %q", pinned.Slug, pinned.ID, argWorkspace)
		}
		return pinned, nil
	}

	if argWorkspace != "" {
		if ws, ok := matchWorkspace(argWorkspace); ok {
			return ws, nil
		}
		return workspaceSummary{}, fmt.Errorf("workspace %q not found or not accessible; available workspaces: %s", argWorkspace, formatWorkspaceSlugs(workspaces))
	}

	if cc.headerWorkspace != "" {
		if ws, ok := matchWorkspace(cc.headerWorkspace); ok {
			return ws, nil
		}
	}

	if len(workspaces) == 1 {
		return workspaces[0], nil
	}
	return workspaceSummary{}, fmt.Errorf("multiple workspaces available (%s); pass the workspace parameter or connect to /w/{slug}/mcp", formatWorkspaceSlugs(workspaces))
}

func formatWorkspaceSlugs(list []workspaceSummary) string {
	slugs := make([]string, len(list))
	for i, ws := range list {
		slugs[i] = ws.Slug
	}
	return strings.Join(slugs, ", ")
}

func (s *Service) issueURL(wsSlug, identifier string) string {
	if s.appURL == "" || wsSlug == "" || identifier == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/issues/%s", s.appURL, wsSlug, identifier)
}

func (s *Service) docURL(wsSlug, docID string) string {
	if s.appURL == "" || wsSlug == "" || docID == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/docs/%s", s.appURL, wsSlug, docID)
}

func (s *Service) projectURL(wsSlug, projectID string) string {
	if s.appURL == "" || wsSlug == "" || projectID == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/projects/%s", s.appURL, wsSlug, projectID)
}

func (s *Service) handleListWorkspaces(ctx context.Context, cc *callContext) (any, workspaceSummary, error) {
	list, err := s.listAccessibleWorkspaces(ctx, cc)
	if err != nil {
		return nil, workspaceSummary{}, err
	}
	var ws workspaceSummary
	if len(list) == 1 {
		ws = list[0]
	}
	return map[string]any{
		"workspaces":       list,
		"locked_workspace": cc.urlWorkspace != "" || cc.pat.WorkspaceID != "",
	}, ws, nil
}

func (s *Service) handleSearch(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	query := strings.TrimSpace(stringArg(args, "query"))
	if query == "" {
		return nil, fmt.Errorf("query is required")
	}
	limit := clampInt(intArg(args, "limit", 10), 1, 25)
	includeClosed := boolArg(args, "include_closed", false)

	wantIssues, wantDocs, wantProjects := true, true, true
	if rawTypes := stringSliceArg(args, "types"); len(rawTypes) > 0 {
		wantIssues, wantDocs, wantProjects = false, false, false
		for _, t := range rawTypes {
			switch strings.ToLower(strings.TrimSpace(t)) {
			case "issue", "issues":
				wantIssues = true
			case "doc", "docs":
				wantDocs = true
			case "project", "projects":
				wantProjects = true
			default:
				return nil, fmt.Errorf("unsupported search type %q (expected issues, docs, or projects)", t)
			}
		}
	}

	var (
		issueItems   []map[string]any
		docItems     []map[string]any
		projectItems []map[string]any
	)

	g, gctx := errgroup.WithContext(ctx)
	if wantIssues {
		g.Go(func() error {
			params := url.Values{}
			params.Set("q", query)
			params.Set("limit", strconv.Itoa(limit))
			if includeClosed {
				params.Set("include_closed", "true")
			}
			var resp struct {
				Issues []map[string]any `json:"issues"`
			}
			if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/issues/search?"+params.Encode(), ws.ID, nil, nil, &resp); err != nil {
				return err
			}
			issueItems = compactIssueList(resp.Issues, func(id string) string { return s.issueURL(ws.Slug, id) })
			return nil
		})
	}
	if wantDocs {
		g.Go(func() error {
			params := url.Values{}
			params.Set("q", query)
			params.Set("limit", strconv.Itoa(limit))
			var resp struct {
				Docs []map[string]any `json:"docs"`
			}
			if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/docs/search?"+params.Encode(), ws.ID, nil, nil, &resp); err != nil {
				return err
			}
			docItems = make([]map[string]any, 0, len(resp.Docs))
			for _, d := range resp.Docs {
				item := pickFields(d, "id", "title", "visibility", "folder_id", "revision", "updated_at", "match_source", "matched_snippet")
				if u := s.docURL(ws.Slug, stringVal(d["id"])); u != "" {
					item["url"] = u
				}
				docItems = append(docItems, item)
			}
			return nil
		})
	}
	if wantProjects {
		g.Go(func() error {
			params := url.Values{}
			params.Set("q", query)
			params.Set("limit", strconv.Itoa(limit))
			var resp struct {
				Projects []map[string]any `json:"projects"`
			}
			if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/projects/search?"+params.Encode(), ws.ID, nil, nil, &resp); err != nil {
				return err
			}
			projectItems = make([]map[string]any, 0, len(resp.Projects))
			for _, p := range resp.Projects {
				item := pickFields(p, "id", "title", "status", "priority", "visibility", "issue_count", "done_count", "updated_at")
				if u := s.projectURL(ws.Slug, stringVal(p["id"])); u != "" {
					item["url"] = u
				}
				projectItems = append(projectItems, item)
			}
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	out := map[string]any{
		"workspace": ws.Slug,
		"query":     query,
	}
	if wantIssues {
		out["issues"] = nonNilSlice(issueItems)
	}
	if wantDocs {
		out["docs"] = nonNilSlice(docItems)
	}
	if wantProjects {
		out["projects"] = nonNilSlice(projectItems)
	}
	return out, nil
}

var docMentionPattern = regexp.MustCompile(`mention://doc/([0-9a-fA-F-]{36})`)

func (s *Service) handleGetProjectContext(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	selector := strings.TrimSpace(stringArg(args, "project"))
	if selector == "" {
		return nil, fmt.Errorf("project is required")
	}
	includeClosed := boolArg(args, "include_closed_issues", false)
	maxIssues := clampInt(intArg(args, "max_issues", 25), 1, 50)

	projectID := selector
	var project map[string]any
	if err := s.invokeJSON(ctx, cc, http.MethodGet, "/api/projects/"+url.PathEscape(projectID), ws.ID, nil, nil, &project); err != nil {
		// Fall back to resolving by project title (case-insensitive).
		var listResp struct {
			Projects []map[string]any `json:"projects"`
		}
		if listErr := s.invokeJSON(ctx, cc, http.MethodGet, "/api/projects?limit=200", ws.ID, nil, nil, &listResp); listErr != nil {
			return nil, err
		}
		var matches []map[string]any
		for _, p := range listResp.Projects {
			title := stringVal(p["title"])
			if strings.EqualFold(title, selector) {
				matches = []map[string]any{p}
				break
			}
			if strings.Contains(strings.ToLower(title), strings.ToLower(selector)) {
				matches = append(matches, p)
			}
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("project %q not found in workspace %s", selector, ws.Slug)
		}
		if len(matches) > 1 {
			names := make([]string, 0, len(matches))
			for _, m := range matches {
				names = append(names, fmt.Sprintf("%s (%s)", stringVal(m["title"]), stringVal(m["id"])))
			}
			return nil, fmt.Errorf("multiple projects match %q: %s", selector, strings.Join(names, ", "))
		}
		projectID = stringVal(matches[0]["id"])
		if err := s.invokeJSON(ctx, cc, http.MethodGet, "/api/projects/"+url.PathEscape(projectID), ws.ID, nil, nil, &project); err != nil {
			return nil, err
		}
	}

	if u := s.projectURL(ws.Slug, projectID); u != "" {
		project["url"] = u
	}

	var (
		resources  []map[string]any
		issues     []map[string]any
		linkedDocs []map[string]any
	)

	// Extract any docs explicitly mentioned in the project description.
	desc := stringVal(project["description"])
	mentionedDocIDs := extractMentionedDocIDs(desc, 5)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var resp struct {
			Resources []map[string]any `json:"resources"`
		}
		if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/projects/"+url.PathEscape(projectID)+"/resources", ws.ID, nil, nil, &resp); err == nil {
			resources = resp.Resources
		}
		return nil
	})
	g.Go(func() error {
		params := url.Values{}
		params.Set("project_id", projectID)
		params.Set("limit", strconv.Itoa(maxIssues))
		if !includeClosed {
			// Use status_categories rather than open_only=true so the backend
			// applies limit/offset pagination and avoids unbounded full scans.
			params.Set("status_categories", "unstarted,started")
		}
		var resp struct {
			Issues []map[string]any `json:"issues"`
		}
		if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/issues?"+params.Encode(), ws.ID, nil, nil, &resp); err != nil {
			return err
		}
		issues = compactIssueList(resp.Issues, func(id string) string { return s.issueURL(ws.Slug, id) })
		return nil
	})
	g.Go(func() error {
		docs := make([]map[string]any, 0, len(mentionedDocIDs))
		for _, docID := range mentionedDocIDs {
			var doc map[string]any
			if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/docs/"+url.PathEscape(docID), ws.ID, nil, nil, &doc); err == nil {
				item := pickFields(doc, "id", "title", "visibility", "revision", "updated_at")
				content := stringVal(doc["content"])
				if len(content) > 2500 {
					item["excerpt"] = truncateUTF8(content, 2500) + "\n... [use get_doc for full content]"
				} else {
					item["excerpt"] = content
				}
				if u := s.docURL(ws.Slug, docID); u != "" {
					item["url"] = u
				}
				docs = append(docs, item)
			}
		}
		linkedDocs = docs
		return nil
	})

	if err := g.Wait(); err != nil {
		return nil, err
	}

	return map[string]any{
		"workspace":   ws.Slug,
		"project":     project,
		"resources":   nonNilSlice(resources),
		"linked_docs": nonNilSlice(linkedDocs),
		"issues":      nonNilSlice(issues),
	}, nil
}

func extractMentionedDocIDs(text string, maxCount int) []string {
	matches := docMentionPattern.FindAllStringSubmatch(text, -1)
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		id := m[1]
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if len(out) >= maxCount {
			break
		}
	}
	return out
}

func (s *Service) handleListIssues(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	params := url.Values{}
	if v := stringArg(args, "project_id"); v != "" {
		params.Set("project_id", v)
	}
	if v := stringArg(args, "status"); v != "" {
		params.Set("statuses", v)
	}
	if v := stringArg(args, "priority"); v != "" {
		params.Set("priorities", v)
	}
	if v := stringArg(args, "assignee_id"); v != "" {
		params.Set("assignee_id", v)
	}
	if boolArg(args, "open_only", false) {
		// Use status_categories so limit, offset, status, and priority filters
		// are all honored together (the backend's open_only shortcut ignores them).
		params.Set("status_categories", "unstarted,started")
	}
	limit := clampInt(intArg(args, "limit", 25), 1, 50)
	offset := clampInt(intArg(args, "offset", 0), 0, 10000)
	params.Set("limit", strconv.Itoa(limit))
	params.Set("offset", strconv.Itoa(offset))

	var resp struct {
		Issues []map[string]any `json:"issues"`
		Total  int              `json:"total"`
	}
	if err := s.invokeJSON(ctx, cc, http.MethodGet, "/api/issues?"+params.Encode(), ws.ID, nil, nil, &resp); err != nil {
		return nil, err
	}
	return map[string]any{
		"workspace": ws.Slug,
		"total":     resp.Total,
		"limit":     limit,
		"offset":    offset,
		"issues":    compactIssueList(resp.Issues, func(id string) string { return s.issueURL(ws.Slug, id) }),
	}, nil
}

func (s *Service) handleListDocs(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	params := url.Values{}
	if scope := strings.TrimSpace(stringArg(args, "scope")); scope != "" {
		params.Set("scope", scope)
	}
	path := "/api/docs"
	if encoded := params.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var tree struct {
		Folders []map[string]any `json:"folders"`
		Docs    []map[string]any `json:"docs"`
	}
	if err := s.invokeJSON(ctx, cc, http.MethodGet, path, ws.ID, nil, nil, &tree); err != nil {
		return nil, err
	}
	offset := intArg(args, "offset", 0)
	if offset < 0 || offset > len(tree.Docs) {
		return nil, fmt.Errorf("offset %d is outside the doc list (%d docs)", offset, len(tree.Docs))
	}
	docs := tree.Docs[offset:]
	for _, m := range docs {
		if u := s.docURL(ws.Slug, stringVal(m["id"])); u != "" {
			m["url"] = u
		}
	}
	out := map[string]any{
		"workspace":  ws.Slug,
		"folders":    nonNilSlice(tree.Folders),
		"docs":       []map[string]any{},
		"total_docs": len(tree.Docs),
	}
	noRoom := fmt.Errorf("the %d folders leave no room for docs; pass scope to list fewer", len(tree.Folders))
	// First try the rest of the list without a cursor, so a last page that
	// fits exactly is not refused for a next_offset it would never carry.
	kept, err := countFitting(out, docs)
	if err != nil {
		return nil, err
	}
	if kept < len(docs) {
		// Sized with the largest possible value so that only docs give way.
		out["next_offset"] = len(tree.Docs)
		if kept, err = countFitting(out, docs); err != nil {
			return nil, err
		}
		if kept == 0 {
			return nil, noRoom
		}
		out["next_offset"] = offset + kept
	}
	out["docs"] = nonNilSlice(docs[:kept])
	// countFitting only measures docs against the budget; an empty page
	// (no docs left) whose folders alone pass it must fail here with noRoom
	// instead of reaching the generic result budget in encodeToolResult.
	if kept == 0 {
		encoded, err := marshalToolJSON(out)
		if err != nil {
			return nil, err
		}
		if len(encoded) > maxToolResultBytes {
			return nil, noRoom
		}
	}
	return out, nil
}

// A limit must fit any one UTF-8 code point so a caller can always advance.
// Zero is reserved for calls that omit max_bytes.
func contentByteLimit(args map[string]any) (int, error) {
	raw, present := args["max_bytes"]
	if !present {
		return 0, nil
	}
	n, ok := raw.(float64)
	if !ok || n < utf8.UTFMax || n > maxToolResultBytes || n != float64(int(n)) {
		return 0, fmt.Errorf("max_bytes must be an integer between %d and %d", utf8.UTFMax, maxToolResultBytes)
	}
	return int(n), nil
}

func (s *Service) handleGetDoc(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	maxBytes, err := contentByteLimit(args)
	if err != nil {
		return nil, err
	}
	doc, err := s.fetchDoc(ctx, cc, ws, args)
	if err != nil {
		return nil, err
	}
	content := stringVal(doc["content"])
	offset := intArg(args, "offset", 0)
	if offset < 0 || offset > len(content) {
		return nil, fmt.Errorf("offset %d is outside the doc content (%d bytes)", offset, len(content))
	}
	out := map[string]any{
		"workspace": ws.Slug,
		"doc":       doc,
	}
	if err := fillContentPart(out, doc, content, offset, maxBytes); err != nil {
		return nil, err
	}
	return out, nil
}

// fillContentPart limits the source bytes first, then fits the escaped text
// and metadata into the JSON result. Offsets refer to the full source.
func fillContentPart(out, holder map[string]any, content string, offset, maxBytes int) error {
	for offset < len(content) && !utf8.RuneStart(content[offset]) {
		offset--
	}
	total := len(content)
	if maxBytes > 0 {
		out["total_bytes"] = total
		content = content[:offset+len(truncateUTF8(content[offset:], maxBytes))]
	}
	// A rest that fits without a cursor comes back whole, exactly as before.
	holder["content"] = ""
	base, err := marshalToolJSON(out)
	if err != nil {
		return err
	}
	end, err := fittingContentEnd(content, offset, maxToolResultBytes-len(base))
	if err != nil {
		return err
	}
	if end < total {
		// Size the envelope with the largest possible next_offset so that only
		// content gives way, never the revision or title an edit needs.
		out["next_offset"] = total
		if base, err = marshalToolJSON(out); err != nil {
			return err
		}
		if end, err = fittingContentEnd(content, offset, maxToolResultBytes-len(base)); err != nil {
			return err
		}
		if end == offset {
			return errResultTooLarge
		}
		out["next_offset"] = end
	}
	holder["content"] = content[offset:end]
	return nil
}

func (s *Service) fetchDoc(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (map[string]any, error) {
	docID := strings.TrimSpace(stringArg(args, "doc_id"))
	if docID == "" {
		return nil, fmt.Errorf("doc_id is required")
	}
	var doc map[string]any
	if err := s.invokeJSON(ctx, cc, http.MethodGet, "/api/docs/"+url.PathEscape(docID), ws.ID, nil, nil, &doc); err != nil {
		return nil, err
	}
	if u := s.docURL(ws.Slug, stringVal(doc["id"])); u != "" {
		doc["url"] = u
	}
	return doc, nil
}

// fittingContentEnd returns the largest rune-aligned end such that
// content[offset:end], JSON-encoded, adds at most budget bytes. JSON escapes
// each rune on its own, so the encoded length is the sum over runes.
func fittingContentEnd(content string, offset, budget int) (int, error) {
	used := 0
	for i := offset; i < len(content); {
		_, size := utf8.DecodeRuneInString(content[i:])
		n := 1
		if c := content[i]; c < 0x20 || c >= utf8.RuneSelf || c == '"' || c == '\\' {
			b, err := marshalToolJSON(content[i : i+size])
			if err != nil {
				return 0, err
			}
			n = len(b) - len(`""`)
		}
		if used+n > budget {
			return i, nil
		}
		used += n
		i += size
	}
	return len(content), nil
}

func (s *Service) handleListAgentsAndSquads(ctx context.Context, cc *callContext, ws workspaceSummary) (any, error) {
	var (
		agents []map[string]any
		squads []map[string]any
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var raw []map[string]any
		if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/agents", ws.ID, nil, nil, &raw); err != nil {
			return err
		}
		agents = make([]map[string]any, 0, len(raw))
		for _, a := range raw {
			agents = append(agents, pickFields(a, "id", "name", "description", "status", "runtime_mode", "permission_mode"))
		}
		return nil
	})
	g.Go(func() error {
		var raw []map[string]any
		if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/squads", ws.ID, nil, nil, &raw); err != nil {
			return err
		}
		squads = make([]map[string]any, 0, len(raw))
		for _, sq := range raw {
			squads = append(squads, pickFields(sq, "id", "name", "description", "leader_id", "member_count"))
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return map[string]any{
		"workspace": ws.Slug,
		"agents":    nonNilSlice(agents),
		"squads":    nonNilSlice(squads),
	}, nil
}

func marshalToolJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// countFitting returns how many leading items fit in the still empty list of
// out without the encoded result exceeding maxToolResultBytes, so
// encodeToolResult never has to shorten the list.
func countFitting(out map[string]any, items []map[string]any) (int, error) {
	baseBytes, err := marshalToolJSON(out)
	if err != nil {
		return 0, err
	}
	usedBytes := len(baseBytes)
	for i, item := range items {
		itemBytes, err := marshalToolJSON(item)
		if err != nil {
			return 0, err
		}
		usedBytes += len(itemBytes)
		if i > 0 {
			usedBytes++ // JSON array comma separator
		}
		if usedBytes > maxToolResultBytes {
			return i, nil
		}
	}
	return len(items), nil
}

func (s *Service) handleListMembers(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	var raw []map[string]any
	headers := map[string]string{
		"X-Client-Capabilities": protocol.AppCapabilityWorkspaceGuestsV1,
	}
	if err := s.invokeJSON(ctx, cc, http.MethodGet, "/api/workspaces/"+url.PathEscape(ws.ID)+"/members", ws.ID, nil, headers, &raw); err != nil {
		return nil, err
	}
	query := strings.ToLower(strings.TrimSpace(stringArg(args, "query")))
	limit := clampInt(intArg(args, "limit", 50), 1, 100)

	matched := make([]map[string]any, 0, len(raw))
	for _, m := range raw {
		if query != "" {
			nameMatch := strings.Contains(strings.ToLower(stringVal(m["name"])), query)
			emailMatch := strings.Contains(strings.ToLower(stringVal(m["email"])), query)
			if !nameMatch && !emailMatch {
				continue
			}
		}
		matched = append(matched, pickFields(m, "user_id", "name", "email", "role"))
	}
	total := len(matched)
	truncated := total > limit
	candidates := matched
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	// Reserve the worst-case envelope size ("truncated": false is 1 byte longer
	// than true) and only include complete member objects that fit.
	out := map[string]any{
		"workspace": ws.Slug,
		"total":     total,
		"truncated": false,
		"members":   []map[string]any{},
	}
	if cc != nil && cc.pat.UserID != "" {
		out["current_user_id"] = cc.pat.UserID
	}
	baseBytes, err := marshalToolJSON(out)
	if err != nil {
		return nil, err
	}
	usedBytes := len(baseBytes)
	kept := make([]map[string]any, 0, len(candidates))
	for _, m := range candidates {
		itemBytes, err := marshalToolJSON(m)
		if err != nil {
			return nil, err
		}
		extra := len(itemBytes)
		if len(kept) > 0 {
			extra++ // JSON array comma separator
		}
		if usedBytes+extra > maxToolResultBytes {
			truncated = true
			break
		}
		kept = append(kept, m)
		usedBytes += extra
	}
	out["members"] = kept
	out["truncated"] = truncated
	return out, nil
}

func (s *Service) handleCreateIssue(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	title := strings.TrimSpace(stringArg(args, "title"))
	if title == "" {
		return nil, fmt.Errorf("title is required")
	}
	payload := map[string]any{"title": title}
	copyStringArg(args, payload, "description")
	copyStringArg(args, payload, "status")
	copyStringArg(args, payload, "priority")
	copyStringArg(args, payload, "project_id")
	copyStringArg(args, payload, "parent_issue_id")
	copyStringArg(args, payload, "assignee_type")
	copyStringArg(args, payload, "assignee_id")
	copyStringArg(args, payload, "start_date")
	copyStringArg(args, payload, "due_date")

	var created map[string]any
	if err := s.invokeJSON(ctx, cc, http.MethodPost, "/api/issues", ws.ID, payload, nil, &created); err != nil {
		return nil, err
	}
	if u := s.issueURL(ws.Slug, stringVal(created["identifier"])); u != "" {
		created["url"] = u
	}
	return map[string]any{
		"workspace": ws.Slug,
		"issue":     created,
	}, nil
}

func (s *Service) handleUpdateIssue(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	issueRef := strings.TrimSpace(stringArg(args, "issue"))
	if issueRef == "" {
		return nil, fmt.Errorf("issue is required")
	}

	var updated map[string]any
	// null counts as not sent, the same in both steps below.
	hasExpectedRevision := args["expected_revision"] != nil

	// Apply targeted description edits first if provided.
	if rawEdits, hasEdits := args["description_edits"]; hasEdits && rawEdits != nil {
		edits, err := parseTextEdits(rawEdits)
		if err != nil {
			return nil, fmt.Errorf("invalid description_edits: %w", err)
		}
		if len(edits) > 0 {
			editPayload := map[string]any{"edits": edits}
			if hasExpectedRevision {
				editPayload["expected_revision"] = intArg(args, "expected_revision", 0)
			}
			if err := s.invokeJSON(ctx, cc, http.MethodPost, "/api/issues/"+url.PathEscape(issueRef)+"/description/edits", ws.ID, editPayload, nil, &updated); err != nil {
				return nil, err
			}
		}
	}

	payload := map[string]any{}
	nullableFields := map[string]bool{
		"project_id":      true,
		"parent_issue_id": true,
		"assignee_type":   true,
		"assignee_id":     true,
		"due_date":        true,
		"start_date":      true,
	}
	for _, field := range []string{"title", "status", "priority", "project_id", "parent_issue_id", "assignee_type", "assignee_id", "due_date", "start_date", "description"} {
		if val, exists := args[field]; exists {
			if nullableFields[field] {
				if s, ok := val.(string); ok && strings.TrimSpace(s) == "" {
					payload[field] = nil
					continue
				}
			}
			payload[field] = val
		}
	}
	// If the caller explicitly clears either assignee_id or assignee_type without
	// setting the other side, clear both so backend pair validation unassigns cleanly.
	assigneeTypeVal, hasAssigneeType := payload["assignee_type"]
	assigneeIDVal, hasAssigneeID := payload["assignee_id"]
	if hasAssigneeID && assigneeIDVal == nil && !hasAssigneeType {
		payload["assignee_type"] = nil
	} else if hasAssigneeType && assigneeTypeVal == nil && !hasAssigneeID {
		payload["assignee_id"] = nil
	}
	if _, exists := args["description_base_revision"]; exists {
		payload["description_base_revision"] = intArg(args, "description_base_revision", 0)
	}
	// expected_revision pins the field update; with no fields to change,
	// edits alone need no second write.
	if hasExpectedRevision && len(payload) > 0 {
		expectedRev := intArg(args, "expected_revision", 0)
		// Step 1 (/description/edits) already checked the caller's revision;
		// carry forward the revision it wrote so step 2 does not self-409.
		if updated != nil {
			if newRev := intVal(updated["revision"]); newRev > 0 {
				expectedRev = newRev
			}
		}
		payload["expected_revision"] = expectedRev
	}

	if len(payload) == 0 && updated == nil {
		return nil, fmt.Errorf("at least one field or description_edits must be provided")
	}

	if len(payload) > 0 {
		if err := s.invokeJSON(ctx, cc, http.MethodPut, "/api/issues/"+url.PathEscape(issueRef), ws.ID, payload, nil, &updated); err != nil {
			return nil, err
		}
	}

	if u := s.issueURL(ws.Slug, stringVal(updated["identifier"])); u != "" {
		updated["url"] = u
	}
	return map[string]any{
		"workspace": ws.Slug,
		"issue":     updated,
	}, nil
}

func (s *Service) handleAddComment(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	issueRef := strings.TrimSpace(stringArg(args, "issue"))
	if issueRef == "" {
		return nil, fmt.Errorf("issue is required")
	}
	content := stringArg(args, "content")
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("content is required")
	}
	payload := map[string]any{"content": content}
	if parentID := strings.TrimSpace(stringArg(args, "parent_comment_id")); parentID != "" {
		payload["parent_id"] = parentID
	}
	headers := map[string]string{}
	if idemKey := strings.TrimSpace(stringArg(args, "idempotency_key")); idemKey != "" {
		headers["Idempotency-Key"] = idemKey
	}

	var comment map[string]any
	if err := s.invokeJSON(ctx, cc, http.MethodPost, "/api/issues/"+url.PathEscape(issueRef)+"/comments", ws.ID, payload, headers, &comment); err != nil {
		return nil, err
	}
	return map[string]any{
		"workspace": ws.Slug,
		"comment":   comment,
	}, nil
}

func (s *Service) handleCreateDoc(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	title := strings.TrimSpace(stringArg(args, "title"))
	if title == "" {
		return nil, fmt.Errorf("title is required")
	}
	payload := map[string]any{
		"title":   title,
		"content": stringArg(args, "content"),
	}
	copyStringArg(args, payload, "folder_id")
	copyStringArg(args, payload, "visibility")
	copyStringArg(args, payload, "message")

	var doc map[string]any
	if err := s.invokeJSON(ctx, cc, http.MethodPost, "/api/docs", ws.ID, payload, nil, &doc); err != nil {
		return nil, err
	}
	if u := s.docURL(ws.Slug, stringVal(doc["id"])); u != "" {
		doc["url"] = u
	}
	return map[string]any{
		"workspace": ws.Slug,
		"doc":       doc,
	}, nil
}

func (s *Service) handleEditDoc(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	docID := strings.TrimSpace(stringArg(args, "doc_id"))
	if docID == "" {
		return nil, fmt.Errorf("doc_id is required")
	}

	if rawEdits, hasEdits := args["edits"]; hasEdits && rawEdits != nil {
		edits, err := parseTextEdits(rawEdits)
		if err != nil {
			return nil, fmt.Errorf("invalid edits: %w", err)
		}
		if len(edits) == 0 {
			return nil, fmt.Errorf("edits must not be empty")
		}
		for _, field := range []string{"title", "content"} {
			if args[field] != nil {
				return nil, fmt.Errorf("edits cannot be combined with %s; update %s in a separate call with base_revision", field, field)
			}
		}
		payload := map[string]any{"edits": edits}
		copyStringArg(args, payload, "message")
		var doc map[string]any
		if err := s.invokeJSON(ctx, cc, http.MethodPost, "/api/docs/"+url.PathEscape(docID)+"/edits", ws.ID, payload, nil, &doc); err != nil {
			return nil, err
		}
		if u := s.docURL(ws.Slug, stringVal(doc["id"])); u != "" {
			doc["url"] = u
		}
		return map[string]any{
			"workspace": ws.Slug,
			"doc":       doc,
		}, nil
	}

	_, hasBaseRev := args["base_revision"]
	_, hasTitle := args["title"]
	_, hasContent := args["content"]
	if !hasTitle && !hasContent {
		return nil, fmt.Errorf("provide either edits or title/content with base_revision")
	}
	if !hasBaseRev {
		return nil, fmt.Errorf("base_revision (from get_doc) is required when updating title or content without edits")
	}
	payload := map[string]any{
		"base_revision": intArg(args, "base_revision", 0),
	}
	if hasTitle {
		payload["title"] = stringArg(args, "title")
	}
	if hasContent {
		payload["content"] = stringArg(args, "content")
	}
	copyStringArg(args, payload, "message")

	var doc map[string]any
	if err := s.invokeJSON(ctx, cc, http.MethodPatch, "/api/docs/"+url.PathEscape(docID), ws.ID, payload, nil, &doc); err != nil {
		return nil, err
	}
	if u := s.docURL(ws.Slug, stringVal(doc["id"])); u != "" {
		doc["url"] = u
	}
	return map[string]any{
		"workspace": ws.Slug,
		"doc":       doc,
	}, nil
}

type textEdit struct {
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

func parseTextEdits(raw any) ([]textEdit, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var edits []textEdit
	if err := json.Unmarshal(encoded, &edits); err != nil {
		return nil, err
	}
	return edits, nil
}

func compactIssueList(items []map[string]any, urlFor func(identifier string) string) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		row := pickFields(it, "id", "identifier", "title", "status", "status_category", "priority", "assignee_type", "assignee_id", "project_id", "parent_issue_id", "updated_at")
		if u := urlFor(stringVal(it["identifier"])); u != "" {
			row["url"] = u
		}
		out = append(out, row)
	}
	return out
}

func pickFields(src map[string]any, keys ...string) map[string]any {
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		if v, ok := src[k]; ok && v != nil {
			out[k] = v
		}
	}
	return out
}

func nonNilSlice(in []map[string]any) []map[string]any {
	if in == nil {
		return []map[string]any{}
	}
	return in
}

func stringVal(v any) string {
	s, _ := v.(string)
	return s
}

func stringArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func copyStringArg(args, dst map[string]any, key string) {
	if v, ok := args[key]; ok && v != nil {
		if s, ok := v.(string); ok && s != "" {
			dst[key] = s
		}
	}
}

func boolArg(args map[string]any, key string, fallback bool) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return fallback
	}
	b, ok := v.(bool)
	if !ok {
		return fallback
	}
	return b
}

func intVal(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

func intArg(args map[string]any, key string, fallback int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return fallback
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return fallback
	}
}

func stringSliceArg(args map[string]any, key string) []string {
	v, ok := args[key]
	if !ok || v == nil {
		return nil
	}
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func clampInt(v, minVal, maxVal int) int {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}
