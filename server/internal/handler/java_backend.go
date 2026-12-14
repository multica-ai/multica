package handler

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// JavaBackend is a local migration boundary. The Go router remains the only
// consumer of client credentials and the authority for workspace and project access.
type JavaBackend struct {
	client           *http.Client
	url              string
	key              []byte
	preferenceWrites bool
}

func NewJavaBackend(port, secret string, preferenceWrites bool) (*JavaBackend, error) {
	if port == "" {
		return nil, nil
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return nil, errors.New("invalid MULTICA_JAVA_PORT")
	}
	key, err := hex.DecodeString(secret)
	if err != nil || len(key) != sha256.Size {
		return nil, errors.New("MULTICA_JAVA_SECRET must encode 32 bytes as hex")
	}
	return &JavaBackend{
		client: &http.Client{
			Transport:     &http.Transport{MaxIdleConnsPerHost: 16, IdleConnTimeout: time.Minute},
			Timeout:       30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		url:              "http://127.0.0.1:" + strconv.FormatUint(number, 10) + "/internal/dispatch",
		key:              key,
		preferenceWrites: preferenceWrites,
	}, nil
}

type javaScope struct {
	UserID           string   `json:"user_id"`
	WorkspaceID      string   `json:"workspace_id,omitempty"`
	Role             string   `json:"role,omitempty"`
	ID               string   `json:"id,omitempty"`
	ResourceType     string   `json:"resource_type,omitempty"`
	HiddenProjectIDs []string `json:"hidden_project_ids"`
	IncludeGuests    bool     `json:"include_guests"`
}

type javaRequest struct {
	Body          []byte     `json:"body,omitempty"`
	Nonce         string     `json:"nonce,omitempty"`
	Operation     string     `json:"operation"`
	IssuedAt      int64      `json:"issued_at"`
	Context       javaScope  `json:"context"`
	PrivateViewer string     `json:"private_viewer,omitempty"`
	Query         url.Values `json:"query,omitempty"`
}

var errReadTooLarge = errors.New("read exceeds transfer limit")

// JavaRoute wraps selected handlers inside their existing authorization
// groups. The default path never contacts a second process.
func (h *Handler) JavaRoute(service *JavaBackend, operation string, original http.HandlerFunc) http.HandlerFunc {
	if service == nil || (!service.preferenceWrites && (operation == "put-preferences" || operation == "patch-preferences")) {
		return original
	}
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}
		read := javaRequest{Operation: operation}
		var projectScoped bool
		scope := javaScope{UserID: userID, HiddenProjectIDs: []string{}}
		switch operation {
		case "workspaces":
			if r.Header.Get("X-Actor-Source") == "task_token" {
				scope.WorkspaceID = r.Header.Get("X-Workspace-ID")
				if scope.WorkspaceID == "" {
					writeError(w, http.StatusForbidden, "missing task workspace")
					return
				}
			} else if pat, ok := middleware.PersonalAccessTokenFromContext(r.Context()); ok {
				scope.WorkspaceID = pat.WorkspaceID
			}
		case "invitations", "invitation":
			scope.ID = chi.URLParam(r, "id")
		default:
			member, ok := ctxMember(r.Context())
			if !ok || uuidToString(member.UserID) != userID {
				writeError(w, http.StatusNotFound, "workspace not found")
				return
			}
			scope.WorkspaceID, scope.Role = uuidToString(member.WorkspaceID), member.Role
			scope.ID = chi.URLParam(r, "id")
			// Keep catalog initialization with its current owner throughout a rolling migration.
			switch operation {
			case "issue-statuses", "issue-workflows", "issue-workflow":
				if _, ok := h.requireWorkspaceMember(w, r, scope.WorkspaceID, "workspace not found"); !ok {
					return
				}
				if operation == "issue-statuses" {
					if err := issuestatus.Ensure(r.Context(), h.Queries, member.WorkspaceID); err != nil {
						slog.Warn("failed to ensure issue status catalog", append(logger.RequestAttrs(r), "error", err)...)
					}
					read.Query = url.Values{"include_archived": {r.URL.Query().Get("include_archived")}}
				}
				if operation == "issue-workflows" {
					if _, err := issueworkflow.EnsureDefault(r.Context(), h.Queries, member.WorkspaceID); err != nil {
						writeError(w, http.StatusInternalServerError, "failed to list workflows")
						return
					}
				}
			}
			switch operation {
			case "workspace-members":
				if member.Role == "guest" {
					break
				}
				fallthrough
			case "labels", "workspace-invitations", "issue-unread", "issue-subscriptions", "issue-views", "issue-view",
				"projects", "project", "project-members", "project-progress", "issue-workflows", "issue-workflow":
				hidden, err := h.hiddenProjects(r, scope.WorkspaceID)
				if err != nil {
					if operation == "issue-workflow" {
						original(w, r)
						return
					}
					writeProjectAccessError(w, r, scope.WorkspaceID, err)
					return
				}
				scope.HiddenProjectIDs = uuidStringsOrEmpty(hidden.IDs())
				projectScoped = true
			}
			switch operation {
			case "workspace-members", "workspace-invitations":
				scope.IncludeGuests = clientRendersGuestRole(r)
			case "labels":
				scope.ResourceType = r.URL.Query().Get("resource_type")
			case "issue-unread":
				read.Query = url.Values{"cursor": {r.URL.Query().Get("cursor")}}
			case "docs":
				docScope, ok := parseDocScope(r)
				if !ok {
					writeError(w, http.StatusBadRequest, "scope must be all, workspace, or private")
					return
				}
				read.PrivateViewer = h.privateViewerID(r)
				read.Query = url.Values{"scope": {docScope}}
			case "doc":
				if h.Collab != nil {
					// The Go handler owns live editor flushes and reloads.
					actor, _ := h.resolveActor(r, userID, scope.WorkspaceID)
					if actor == "agent" || r.URL.Query().Get("flush") == "true" {
						original(w, r)
						return
					}
				}
				read.PrivateViewer = h.privateViewerID(r)
			case "put-preferences", "patch-preferences":
				const maxBody = 2 << 20
				body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
				if err != nil {
					writeError(w, http.StatusBadRequest, "invalid request body")
					return
				}
				if len(body) > maxBody {
					// No request was issued yet. Preserve the entire stream for Go.
					r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
					original(w, r)
					return
				}
				read.Body = body
				read.Nonce = uuid.NewString()
			case "issue-views", "issue-view":
				read.PrivateViewer = h.privateViewerID(r)
				query := r.URL.Query()
				read.Query = url.Values{"scope_type": {query.Get("scope_type")}, "scope_id": {query.Get("scope_id")}}
			case "projects":
				query := r.URL.Query()
				read.Query = url.Values{}
				for _, key := range []string{"q", "status", "priority", "lead", "include_archived", "archived", "sort", "direction", "limit", "offset"} {
					if values, ok := query[key]; ok {
						read.Query[key] = values
					}
				}
			}
		}

		read.Context = scope
		status, data, err := service.fetch(r, read)
		if read.Nonce == "" && errors.Is(err, errReadTooLarge) {
			// Transfer bounds must not truncate large collections or change the API's limits.
			original(w, r)
			return
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, "Java backend unavailable")
			return
		}
		if projectScoped && status == http.StatusOK {
			// Visibility can change while Java reads the rows. Never return data
			// filtered against a stale set, including a newly private project.
			current, ok := h.requestHiddenProjects(w, r, scope.WorkspaceID)
			if !ok {
				return
			}
			before, after := scope.HiddenProjectIDs, uuidStringsOrEmpty(current.IDs())
			slices.Sort(before)
			slices.Sort(after)
			if !slices.Equal(before, after) {
				original(w, r)
				return
			}
		}
		// Signing keys and storage ownership checks stay with the API process.
		if status == http.StatusOK && operation == "workspace-members" {
			var members []MemberWithUserResponse
			if json.Unmarshal(data, &members) != nil || members == nil {
				writeError(w, http.StatusBadGateway, "invalid workspace members")
				return
			}
			for i := range members {
				if members[i].WorkspaceID != scope.WorkspaceID {
					writeError(w, http.StatusBadGateway, "invalid workspace member")
					return
				}
				members[i].AvatarURL = h.resolveAvatarURLPtr(members[i].AvatarURL)
			}
			writeJSON(w, status, members)
			return
		}
		if status == http.StatusOK && operation == "workspaces" {
			var rows []WorkspaceResponse
			if json.Unmarshal(data, &rows) != nil || rows == nil {
				writeError(w, http.StatusBadGateway, "invalid workspace list")
				return
			}
			for i := range rows {
				rows[i].AvatarURL = h.resolveAvatarURLPtr(rows[i].AvatarURL)
			}
			writeJSON(w, status, rows)
			return
		}
		if status == http.StatusOK && operation == "workspace" {
			var row WorkspaceResponse
			if json.Unmarshal(data, &row) != nil || row.ID != scope.WorkspaceID {
				writeError(w, http.StatusBadGateway, "invalid workspace")
				return
			}
			row.AvatarURL = h.resolveAvatarURLPtr(row.AvatarURL)
			writeJSON(w, status, row)
			return
		}
		writeJSON(w, status, json.RawMessage(data))
	}
}

func (s *JavaBackend) fetch(r *http.Request, read javaRequest) (int, []byte, error) {
	read.IssuedAt = time.Now().Unix()
	body, err := json.Marshal(read)
	if err != nil {
		return 0, nil, err
	}
	if len(body) > 4<<20 {
		return 0, nil, errReadTooLarge
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	mac := hmac.New(sha256.New, s.key)
	mac.Write(body)
	req.Header.Set("X-Multica-Signature", hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	const maxResponseBytes = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, err
	}
	if len(data) > maxResponseBytes {
		return 0, nil, errReadTooLarge
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError:
		if json.Valid(data) {
			return resp.StatusCode, data, nil
		}
	}
	return 0, nil, errors.New("unexpected Java backend response")
}
