package publicmcp

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

const (
	resourceMimeMarkdown = "text/markdown"
	resourceListIssues   = 10
	resourceListDocs     = 5
	resourceListProjects = 5
)

type parsedResourceURI struct {
	workspaceSlug string
	kind          string // "issues" | "docs" | "projects"
	ref           string
}

func resourceTemplates() []map[string]any {
	return []map[string]any{
		{
			"uriTemplate": "multica://w/{slug}/issues/{identifier}",
			"name":        "Multica Issue",
			"description": "Read a Multica issue (metadata, description, pinned comments, and recent discussion summaries) as Markdown.",
			"mimeType":    resourceMimeMarkdown,
		},
		{
			"uriTemplate": "multica://w/{slug}/docs/{id}",
			"name":        "Multica Doc",
			"description": "Read a Multica document's full Markdown content and metadata.",
			"mimeType":    resourceMimeMarkdown,
		},
		{
			"uriTemplate": "multica://w/{slug}/projects/{id}",
			"name":        "Multica Project",
			"description": "Read a Multica project overview including linked resources and active issues as Markdown.",
			"mimeType":    resourceMimeMarkdown,
		},
	}
}

func parseResourceURI(raw string) (parsedResourceURI, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "multica://") {
		return parsedResourceURI{}, fmt.Errorf("unsupported resource URI %q (expected multica://w/{slug}/{issues|docs|projects}/{id})", raw)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return parsedResourceURI{}, fmt.Errorf("invalid resource URI %q", raw)
	}
	if !strings.EqualFold(u.Host, "w") {
		return parsedResourceURI{}, fmt.Errorf("invalid resource URI %q (expected multica://w/{slug}/...)", raw)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return parsedResourceURI{}, fmt.Errorf("invalid resource URI %q (expected multica://w/{slug}/{issues|docs|projects}/{id})", raw)
	}
	kind := strings.ToLower(parts[1])
	switch kind {
	case "issues", "docs", "projects":
	default:
		return parsedResourceURI{}, fmt.Errorf("unsupported resource kind %q (expected issues, docs, or projects)", parts[1])
	}
	slug, err := url.PathUnescape(parts[0])
	if err != nil || strings.TrimSpace(slug) == "" {
		return parsedResourceURI{}, fmt.Errorf("invalid workspace slug in resource URI %q", raw)
	}
	ref, err := url.PathUnescape(parts[2])
	if err != nil || strings.TrimSpace(ref) == "" {
		return parsedResourceURI{}, fmt.Errorf("invalid entity identifier in resource URI %q", raw)
	}
	return parsedResourceURI{
		workspaceSlug: slug,
		kind:          kind,
		ref:           ref,
	}, nil
}

func (s *Service) handleListResources(ctx context.Context, cc *callContext) (map[string]any, *rpcError) {
	start := time.Now()
	ws, err := s.resolveWorkspaceForResourceList(ctx, cc)
	if err != nil {
		// When the token is unbound and has multiple workspaces, return an empty
		// static list and rely on resources/templates/list rather than failing.
		return map[string]any{"resources": []map[string]any{}}, nil
	}

	var (
		issueRes   []map[string]any
		docRes     []map[string]any
		projectRes []map[string]any
	)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		params := url.Values{}
		params.Set("status_categories", "unstarted,started")
		params.Set("limit", fmt.Sprintf("%d", resourceListIssues))
		var resp struct {
			Issues []map[string]any `json:"issues"`
		}
		if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/issues?"+params.Encode(), ws.ID, nil, nil, &resp); err == nil {
			for _, it := range resp.Issues {
				identifier := stringVal(it["identifier"])
				if identifier == "" {
					identifier = stringVal(it["id"])
				}
				if identifier == "" {
					continue
				}
				title := stringVal(it["title"])
				status := stringVal(it["status"])
				name := identifier
				if title != "" {
					name = fmt.Sprintf("%s: %s", identifier, title)
				}
				desc := fmt.Sprintf("Issue in %s", ws.Name)
				if status != "" {
					desc = fmt.Sprintf("Issue (%s) in %s", status, ws.Name)
				}
				issueRes = append(issueRes, map[string]any{
					"uri":         fmt.Sprintf("multica://w/%s/issues/%s", url.PathEscape(ws.Slug), url.PathEscape(identifier)),
					"name":        name,
					"description": desc,
					"mimeType":    resourceMimeMarkdown,
				})
			}
		}
		return nil
	})

	g.Go(func() error {
		var resp struct {
			Docs []map[string]any `json:"docs"`
		}
		if err := s.invokeJSON(gctx, cc, http.MethodGet, "/api/docs", ws.ID, nil, nil, &resp); err == nil {
			for _, d := range resp.Docs {
				if len(docRes) >= resourceListDocs {
					break
				}
				id := stringVal(d["id"])
				if id == "" {
					continue
				}
				title := stringVal(d["title"])
				if title == "" {
					title = "Untitled Doc"
				}
				docRes = append(docRes, map[string]any{
					"uri":         fmt.Sprintf("multica://w/%s/docs/%s", url.PathEscape(ws.Slug), url.PathEscape(id)),
					"name":        title,
					"description": fmt.Sprintf("Document in %s", ws.Name),
					"mimeType":    resourceMimeMarkdown,
				})
			}
		}
		return nil
	})

	g.Go(func() error {
		var resp struct {
			Projects []map[string]any `json:"projects"`
		}
		if err := s.invokeJSON(gctx, cc, http.MethodGet, fmt.Sprintf("/api/projects?limit=%d", resourceListProjects), ws.ID, nil, nil, &resp); err == nil {
			for _, p := range resp.Projects {
				if len(projectRes) >= resourceListProjects {
					break
				}
				id := stringVal(p["id"])
				if id == "" {
					continue
				}
				title := stringVal(p["title"])
				if title == "" {
					title = id
				}
				projectRes = append(projectRes, map[string]any{
					"uri":         fmt.Sprintf("multica://w/%s/projects/%s", url.PathEscape(ws.Slug), url.PathEscape(id)),
					"name":        title,
					"description": fmt.Sprintf("Project in %s", ws.Name),
					"mimeType":    resourceMimeMarkdown,
				})
			}
		}
		return nil
	})

	_ = g.Wait()

	resources := make([]map[string]any, 0, len(issueRes)+len(docRes)+len(projectRes))
	resources = append(resources, issueRes...)
	resources = append(resources, docRes...)
	resources = append(resources, projectRes...)
	s.recordToolCall(ctx, cc, ws, "resources/list", "read", "ok", "", time.Since(start).Milliseconds(), callLogMeta{
		TargetType: "resource",
		Summary:    fmt.Sprintf("%d resources", len(resources)),
	})
	return map[string]any{"resources": resources}, nil
}

func (s *Service) resolveWorkspaceForResourceList(ctx context.Context, cc *callContext) (workspaceSummary, error) {
	if ws, err := s.resolveWorkspace(ctx, cc, ""); err == nil {
		return ws, nil
	}
	return workspaceSummary{}, fmt.Errorf("ambiguous workspace")
}

func (s *Service) handleReadResource(ctx context.Context, cc *callContext, rawURI string) (map[string]any, *rpcError) {
	start := time.Now()
	parsed, err := parseResourceURI(rawURI)
	if err != nil {
		ws := s.resolveDeniedWorkspace(ctx, cc, "")
		if ws.ID != "" {
			s.recordToolCall(ctx, cc, ws, "resources/read", "read", "error", err.Error(), time.Since(start).Milliseconds(), callLogMeta{
				TargetType: "resource",
				TargetID:   rawURI,
				Summary:    summarizeText(rawURI, maxSummaryRunes),
			})
		}
		return nil, &rpcError{Code: -32602, Message: err.Error()}
	}

	ws, err := s.resolveWorkspace(ctx, cc, parsed.workspaceSlug)
	if err != nil {
		slog.InfoContext(ctx, "publicmcp: resource read denied",
			"user_id", cc.pat.UserID,
			"token_prefix", cc.pat.TokenPrefix,
			"uri", rawURI,
			"client", cc.clientName,
			"error", err.Error(),
		)
		if auditWS := s.resolveDeniedWorkspace(ctx, cc, parsed.workspaceSlug); auditWS.ID != "" {
			s.recordToolCall(ctx, cc, auditWS, "resources/read", "read", "error", err.Error(), time.Since(start).Milliseconds(), callLogMeta{
				TargetType: "resource",
				TargetID:   rawURI,
				Summary:    summarizeText(rawURI, maxSummaryRunes),
			})
		}
		return nil, &rpcError{Code: -32002, Message: err.Error()}
	}

	var markdown string
	switch parsed.kind {
	case "issues":
		markdown, err = s.readIssueResourceMarkdown(ctx, cc, ws, parsed.ref)
	case "docs":
		markdown, err = s.readDocResourceMarkdown(ctx, cc, ws, parsed.ref)
	case "projects":
		markdown, err = s.readProjectResourceMarkdown(ctx, cc, ws, parsed.ref)
	}
	durationMS := time.Since(start).Milliseconds()
	meta := callLogMeta{
		TargetType: "resource",
		TargetID:   rawURI,
		Summary:    summarizeText(rawURI, maxSummaryRunes),
	}
	if err != nil {
		slog.InfoContext(ctx, "publicmcp: resource read failed",
			"user_id", cc.pat.UserID,
			"token_prefix", cc.pat.TokenPrefix,
			"workspace", ws.Slug,
			"uri", rawURI,
			"client", cc.clientName,
			"duration_ms", durationMS,
			"error", err.Error(),
		)
		s.recordToolCall(ctx, cc, ws, "resources/read", "read", "error", err.Error(), durationMS, meta)
		return nil, &rpcError{Code: -32002, Message: err.Error()}
	}

	if len(markdown) > maxToolResultBytes {
		markdown = truncateUTF8(markdown, maxToolResultBytes-100) + "\n\n... [truncated to fit context budget]"
	}

	slog.InfoContext(ctx, "publicmcp: resource read ok",
		"user_id", cc.pat.UserID,
		"token_prefix", cc.pat.TokenPrefix,
		"workspace", ws.Slug,
		"uri", rawURI,
		"client", cc.clientName,
		"duration_ms", durationMS,
	)
	s.recordToolCall(ctx, cc, ws, "resources/read", "read", "ok", "", durationMS, meta)

	return map[string]any{
		"contents": []map[string]any{
			{
				"uri":      rawURI,
				"mimeType": resourceMimeMarkdown,
				"text":     markdown,
			},
		},
	}, nil
}

func (s *Service) readIssueResourceMarkdown(ctx context.Context, cc *callContext, ws workspaceSummary, ref string) (string, error) {
	raw, err := s.handleGetIssue(ctx, cc, ws, map[string]any{
		"issue":            ref,
		"include_comments": true,
	})
	if err != nil {
		return "", err
	}
	payload, _ := raw.(map[string]any)
	issue, _ := payload["issue"].(map[string]any)

	var b strings.Builder
	identifier := stringVal(issue["identifier"])
	title := stringVal(issue["title"])
	fmt.Fprintf(&b, "# %s: %s\n\n", identifier, title)
	fmt.Fprintf(&b, "- **Workspace**: %s (`%s`)\n", ws.Name, ws.Slug)
	if v := stringVal(issue["status"]); v != "" {
		fmt.Fprintf(&b, "- **Status**: %s\n", v)
	}
	if v := stringVal(issue["priority"]); v != "" {
		fmt.Fprintf(&b, "- **Priority**: %s\n", v)
	}
	if v := stringVal(issue["url"]); v != "" {
		fmt.Fprintf(&b, "- **URL**: %s\n", v)
	}
	if desc := strings.TrimSpace(stringVal(issue["description"])); desc != "" {
		b.WriteString("\n## Description\n\n")
		b.WriteString(desc)
		b.WriteString("\n")
	}

	if pinned, ok := payload["pinned_comments"].([]map[string]any); ok && len(pinned) > 0 {
		b.WriteString("\n## Pinned Comments\n\n")
		for _, c := range pinned {
			content := strings.TrimSpace(stringVal(c["content"]))
			if content == "" {
				continue
			}
			fmt.Fprintf(&b, "- %s\n", content)
		}
	}

	if threads, ok := payload["comment_threads"].([]map[string]any); ok && len(threads) > 0 {
		b.WriteString("\n## Comment Threads\n\n")
		for _, c := range threads {
			content := strings.TrimSpace(stringVal(c["content"]))
			if content == "" {
				continue
			}
			id := stringVal(c["id"])
			fmt.Fprintf(&b, "- [%s] %s\n", id, content)
		}
	}
	return b.String(), nil
}

func (s *Service) readDocResourceMarkdown(ctx context.Context, cc *callContext, ws workspaceSummary, docID string) (string, error) {
	raw, err := s.handleGetDoc(ctx, cc, ws, map[string]any{"doc_id": docID})
	if err != nil {
		return "", err
	}
	payload, _ := raw.(map[string]any)
	doc, _ := payload["doc"].(map[string]any)

	var b strings.Builder
	title := stringVal(doc["title"])
	if title == "" {
		title = docID
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- **Workspace**: %s (`%s`)\n", ws.Name, ws.Slug)
	fmt.Fprintf(&b, "- **Doc ID**: `%s`\n", stringVal(doc["id"]))
	if v := stringVal(doc["visibility"]); v != "" {
		fmt.Fprintf(&b, "- **Visibility**: %s\n", v)
	}
	if v := stringVal(doc["url"]); v != "" {
		fmt.Fprintf(&b, "- **URL**: %s\n", v)
	}
	if content := strings.TrimSpace(stringVal(doc["content"])); content != "" {
		b.WriteString("\n---\n\n")
		b.WriteString(content)
		b.WriteString("\n")
	}
	return b.String(), nil
}

func (s *Service) readProjectResourceMarkdown(ctx context.Context, cc *callContext, ws workspaceSummary, projectRef string) (string, error) {
	raw, err := s.handleGetProjectContext(ctx, cc, ws, map[string]any{
		"project":    projectRef,
		"max_issues": 20,
	})
	if err != nil {
		return "", err
	}
	payload, _ := raw.(map[string]any)
	project, _ := payload["project"].(map[string]any)

	var b strings.Builder
	title := stringVal(project["title"])
	if title == "" {
		title = projectRef
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- **Workspace**: %s (`%s`)\n", ws.Name, ws.Slug)
	if v := stringVal(project["id"]); v != "" {
		fmt.Fprintf(&b, "- **Project ID**: `%s`\n", v)
	}
	if v := stringVal(project["status"]); v != "" {
		fmt.Fprintf(&b, "- **Status**: %s\n", v)
	}
	if v := stringVal(project["url"]); v != "" {
		fmt.Fprintf(&b, "- **URL**: %s\n", v)
	}
	if desc := strings.TrimSpace(stringVal(project["description"])); desc != "" {
		b.WriteString("\n## Overview\n\n")
		b.WriteString(desc)
		b.WriteString("\n")
	}

	if issues, ok := payload["issues"].([]map[string]any); ok && len(issues) > 0 {
		b.WriteString("\n## Active Issues\n\n")
		for _, it := range issues {
			fmt.Fprintf(&b, "- **%s** (%s): %s\n", stringVal(it["identifier"]), stringVal(it["status"]), stringVal(it["title"]))
		}
	}

	if docs, ok := payload["linked_docs"].([]map[string]any); ok && len(docs) > 0 {
		b.WriteString("\n## Linked Docs\n\n")
		for _, d := range docs {
			fmt.Fprintf(&b, "- **%s** (`multica://w/%s/docs/%s`)\n", stringVal(d["title"]), ws.Slug, stringVal(d["id"]))
		}
	}

	return b.String(), nil
}
