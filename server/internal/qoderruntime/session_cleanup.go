package qoderruntime

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// RemoteSession is the subset of a Qoder Cloud Agents session the cleanup
// supervisor needs: its lifecycle state, archive marker and ownership metadata.
type RemoteSession struct {
	ID         string            `json:"id"`
	Status     string            `json:"status"`
	ArchivedAt *string           `json:"archived_at"`
	Metadata   map[string]string `json:"metadata"`
}

func sessionPath(sessionID string) string {
	return "/sessions/" + url.PathEscape(sessionID)
}

// GetRemoteSession reads one session. A 404 means the session is already gone.
func GetRemoteSession(ctx context.Context, baseURL, token, sessionID string) (RemoteSession, error) {
	if strings.TrimSpace(sessionID) == "" {
		return RemoteSession{}, errors.New("session id is required")
	}
	api, err := newAPI(baseURL, token, "")
	if err != nil {
		return RemoteSession{}, err
	}
	var session RemoteSession
	if err := api.call(ctx, http.MethodGet, sessionPath(sessionID), nil, &session); err != nil {
		return RemoteSession{}, err
	}
	return session, nil
}

// ArchiveRemoteSession marks a session archived. Qoder's default session list
// omits archived sessions, which is what stops a deleted chat or issue from
// leaving an idle session behind. Repeating the call is safe.
func ArchiveRemoteSession(ctx context.Context, baseURL, token, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session id is required")
	}
	api, err := newAPI(baseURL, token, "")
	if err != nil {
		return err
	}
	return api.call(ctx, http.MethodPost, sessionPath(sessionID)+"/archive", map[string]any{}, nil)
}

// DeleteRemoteSession permanently removes a session. It is reserved for an
// explicit delete policy; a 404 means the session is already gone and is
// therefore treated as success by the caller.
func DeleteRemoteSession(ctx context.Context, baseURL, token, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session id is required")
	}
	api, err := newAPI(baseURL, token, "")
	if err != nil {
		return err
	}
	return api.call(ctx, http.MethodDelete, sessionPath(sessionID), nil, nil)
}

// RemoteErrorStatus reports the HTTP status of a Qoder API error. It lets the
// cleanup supervisor separate "already gone" (404), re-authentication (401/403),
// throttling (429) and transient failures without exposing the response body.
func RemoteErrorStatus(err error) (int, bool) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		return apiErr.Status, true
	}
	return 0, false
}
