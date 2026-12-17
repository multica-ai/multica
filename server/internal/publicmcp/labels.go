package publicmcp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/multica-ai/multica/server/internal/util"
)

const workspaceLabelsPath = "/api/labels?resource_type=issue"

const maxLabelsPerPage = 100

// Keep descriptions and other unbounded REST metadata out of MCP results.
type issueLabel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type labelResult struct {
	Labels        []issueLabel `json:"labels"`
	IssueRevision *int64       `json:"issue_revision"`
}

func (r labelResult) envelope(ws workspaceSummary) map[string]any {
	out := map[string]any{"workspace": ws.Slug}
	if r.IssueRevision != nil {
		out["issue_revision"] = *r.IssueRevision
	}
	return out
}

func issueLabelsPath(args map[string]any) (string, error) {
	issue := strings.TrimSpace(stringArg(args, "issue"))
	if issue == "" || issue == "." || issue == ".." || strings.ContainsAny(issue, "/\\") {
		return "", fmt.Errorf("issue identifier or UUID is required")
	}
	return "/api/issues/" + url.PathEscape(issue) + "/labels", nil
}

func (s *Service) handleListLabels(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	path := workspaceLabelsPath
	if _, specified := args["issue"]; specified {
		var err error
		path, err = issueLabelsPath(args)
		if err != nil {
			return nil, err
		}
	}
	var result labelResult
	if err := s.invokeJSON(ctx, cc, http.MethodGet, path, ws.ID, nil, nil, &result); err != nil {
		return nil, err
	}
	if result.Labels == nil {
		return nil, fmt.Errorf("empty label list response")
	}
	total := len(result.Labels)
	offset := clampInt(intArg(args, "offset", 0), 0, total)
	limit := clampInt(intArg(args, "limit", maxLabelsPerPage), 1, maxLabelsPerPage)
	out := result.envelope(ws)
	out["total"] = total
	// Measure the exact envelope before the protocol can cut JSON mid-record.
	// Halve an oversized page until it fits, always advancing next_offset.
	for count := min(limit, total-offset); ; count /= 2 {
		end := offset + count
		out["labels"] = result.Labels[offset:end]
		out["truncated"] = end < total
		if end < total {
			out["next_offset"] = end
		}
		encoded, err := marshalToolJSON(out)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= maxToolResultBytes {
			return out, nil
		}
		if count <= 1 {
			return nil, fmt.Errorf("label exceeds tool result size limit")
		}
	}
}

func (s *Service) handleCreateLabel(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	name, color := stringArg(args, "name"), stringArg(args, "color")
	if strings.TrimSpace(name) == "" || strings.TrimSpace(color) == "" {
		return nil, fmt.Errorf("name and color are required")
	}
	// Keep name and color validation in the REST handler.
	body := map[string]any{"resource_type": "issue", "name": name, "color": color}
	var label map[string]any
	if err := s.invokeJSON(ctx, cc, http.MethodPost, "/api/labels", ws.ID, body, nil, &label); err != nil {
		return nil, err
	}
	return map[string]any{"workspace": ws.Slug, "label": label}, nil
}

func (s *Service) resolveIssueLabel(ctx context.Context, cc *callContext, ws workspaceSummary, ref string) (string, error) {
	if ref == "" {
		return "", fmt.Errorf("label name or UUID is required")
	}
	// A 32-character hex string can itself be a label name. Only a
	// hyphenated UUID bypasses name lookup. REST checks its workspace and type.
	// A multibyte label name can also be 36 bytes.
	if len(ref) == 36 {
		if id, err := util.ParseUUID(ref); err == nil && strings.EqualFold(util.UUIDToString(id), ref) {
			return ref, nil
		}
	}
	// Name lookup and ambiguity checks must see the whole REST catalog.
	var result labelResult
	if err := s.invokeJSON(ctx, cc, http.MethodGet, workspaceLabelsPath, ws.ID, nil, nil, &result); err != nil {
		return "", err
	}
	var id string
	for _, label := range result.Labels {
		if strings.EqualFold(label.Name, ref) {
			if id != "" {
				return "", fmt.Errorf("ambiguous label name, use a label UUID")
			}
			if _, err := util.ParseUUID(label.ID); err != nil {
				return "", fmt.Errorf("invalid issue label ID")
			}
			id = label.ID
		}
	}
	if id == "" {
		return "", fmt.Errorf("issue label not found")
	}
	return id, nil
}

func (s *Service) handleIssueLabel(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any, tool string) (any, error) {
	path, err := issueLabelsPath(args)
	if err != nil {
		return nil, err
	}
	id, err := s.resolveIssueLabel(ctx, cc, ws, strings.TrimSpace(stringArg(args, "label")))
	if err != nil {
		return nil, err
	}
	var result labelResult
	switch tool {
	case toolAttachLabel:
		err = s.invokeJSON(ctx, cc, http.MethodPost, path, ws.ID, map[string]any{"label_id": id}, nil, &result)
	case toolDetachLabel:
		err = s.invokeJSON(ctx, cc, http.MethodDelete, path+"/"+url.PathEscape(id), ws.ID, nil, nil, &result)
	default:
		return nil, fmt.Errorf("unknown issue label operation")
	}
	if err != nil {
		return nil, err
	}
	// A successful write can return {} if the label list could not be refreshed.
	// Preserve the distinction between an absent list and an empty list.
	out := result.envelope(ws)
	out["label_id"] = id
	if result.Labels == nil {
		return out, nil
	}
	if len(result.Labels) <= maxLabelsPerPage {
		out["labels"] = result.Labels
		encoded, err := marshalToolJSON(out)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= maxToolResultBytes {
			return out, nil
		}
		delete(out, "labels")
	}
	out["truncated"] = true
	out["hint"] = "Use list_labels with the issue to page through its labels."
	return out, nil
}
