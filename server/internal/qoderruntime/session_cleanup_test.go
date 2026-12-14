package qoderruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRemoteSessionCleanupCalls(t *testing.T) {
	var gotGet, gotArchive, gotDelete string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("missing bearer credential: %q", r.Header.Get("Authorization"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/sessions/sess_1":
			gotGet = r.URL.Path
			json.NewEncoder(w).Encode(map[string]any{
				"id": "sess_1", "status": "idle",
				"metadata": map[string]string{"source": "multica", "multica_workspace_id": "ws_1"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/sessions/sess_1/archive":
			gotArchive = r.URL.Path
			json.NewEncoder(w).Encode(map[string]any{"id": "sess_1", "archived_at": "2026-12-13T00:00:00Z"})
		case r.Method == http.MethodDelete && r.URL.Path == "/sessions/sess_1":
			gotDelete = r.URL.Path
			json.NewEncoder(w).Encode(map[string]string{"type": "session_deleted"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	session, err := GetRemoteSession(ctx, server.URL, "token", "sess_1")
	if err != nil {
		t.Fatalf("GetRemoteSession: %v", err)
	}
	if session.Status != "idle" || session.Metadata["multica_workspace_id"] != "ws_1" {
		t.Fatalf("unexpected session: %+v", session)
	}
	if err := ArchiveRemoteSession(ctx, server.URL, "token", "sess_1"); err != nil {
		t.Fatalf("ArchiveRemoteSession: %v", err)
	}
	if err := DeleteRemoteSession(ctx, server.URL, "token", "sess_1"); err != nil {
		t.Fatalf("DeleteRemoteSession: %v", err)
	}
	if gotGet != "/sessions/sess_1" || gotArchive != "/sessions/sess_1/archive" || gotDelete != "/sessions/sess_1" {
		t.Fatalf("unexpected calls: get=%q archive=%q delete=%q", gotGet, gotArchive, gotDelete)
	}
}

func TestRemoteErrorStatus(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusUnauthorized, http.StatusTooManyRequests} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "remote failure", status)
		}))
		_, err := GetRemoteSession(context.Background(), server.URL, "token", "sess_1")
		server.Close()
		got, ok := RemoteErrorStatus(err)
		if !ok || got != status {
			t.Fatalf("RemoteErrorStatus(%v) = %d, %v; want %d", err, got, ok, status)
		}
	}
	if _, ok := RemoteErrorStatus(context.Canceled); ok {
		t.Fatal("non-API error classified as a remote HTTP status")
	}
}
