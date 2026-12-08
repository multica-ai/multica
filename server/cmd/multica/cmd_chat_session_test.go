package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func executeNativeChat(args ...string) (string, error) {
	cmd := &cobra.Command{Use: "chat", SilenceUsage: true, SilenceErrors: true}
	cmd.AddCommand(newChatSessionCommand(), newChatMessageCommand())
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs(args)
	_, err := cmd.ExecuteC()
	return output.String(), err
}

func TestNativeChatCommands(t *testing.T) {
	const session = "11111111-1111-1111-1111-111111111111"
	const agent = "22222222-2222-2222-2222-222222222222"
	const key = "33333333-3333-3333-3333-333333333333"
	const cursor = `{"created_at":"2026-02-01T12:00:00+08:00","id":"` + key + `"}`
	const single = `{"id":"` + session + `","agent_id":"` + agent + `","title":"Review"}`
	const page = `{"messages":[],"has_more":true,"next_cursor":` + cursor + `}`
	const accepted = `{"message_id":"` + key + `","task_id":"` + session + `"}`
	path := chatSessionsPath + "/" + session

	for _, tc := range []struct {
		name, method, path, response, wantOutput string
		args                                     []string
		body                                     map[string]any
		query                                    url.Values
	}{
		{
			name: "filter", method: "GET", path: chatSessionsPath,
			args:       []string{"session", "list", "--search", "VIEW", "--agent", agent, "--output", "json"},
			response:   "[" + single + `,{"title":"Review"},{"agent_id":"` + agent + `","title":"Other"}]`,
			wantOutput: "[" + single + "]",
		},
		{
			name: "empty list", method: "GET", path: chatSessionsPath,
			args:     []string{"session", "list", "--search", "unknown"},
			response: "[" + single + "]", wantOutput: "[]",
		},
		{
			name: "detail", method: "GET", path: path,
			args: []string{"session", "get", session}, response: single, wantOutput: single,
		},
		{
			name: "create", method: "POST", path: chatSessionsPath,
			args:     []string{"session", "create", "--agent", agent, "--title", "Review"},
			body:     map[string]any{"agent_id": agent, "title": "Review"},
			response: single, wantOutput: single,
		},
		{
			name: "archive", method: "PATCH", path: path + "/archive",
			args: []string{"session", "archive", session}, body: map[string]any{"archived": true},
			response: `{"status":"archived"}`, wantOutput: `{"status":"archived"}`,
		},
		{
			name: "unarchive", method: "PATCH", path: path + "/archive",
			args: []string{"session", "unarchive", session}, body: map[string]any{"archived": false},
			response: `{"status":"active"}`, wantOutput: `{"status":"active"}`,
		},
		{
			name: "only archived", method: "GET", path: chatSessionsPath,
			args: []string{"session", "list", "--archived"}, query: url.Values{"status": {"all"}},
			response: `[{"status":"active"},{"status":"archived"}]`, wantOutput: `[{"status":"archived"}]`,
		},
		{
			name: "latest page", method: "GET", path: path + "/messages/page",
			args:  []string{"message", "list", session},
			query: url.Values{"limit": {"50"}}, response: page, wantOutput: page,
		},
		{
			name: "older page", method: "GET", path: path + "/messages/page",
			args:     []string{"message", "list", session, "--limit", "8", "--before", cursor},
			query:    url.Values{"limit": {"8"}, "before_id": {key}, "before_created_at": {"2026-02-01T12:00:00+08:00"}},
			response: page, wantOutput: page,
		},
		{
			name: "send", method: "POST", path: path + "/messages",
			args:     []string{"message", "send", session, "--content", "中文\ntext", "--idempotency-key", key},
			body:     map[string]any{"content": "中文\ntext", "steer": true, "submission_id": key},
			response: accepted, wantOutput: accepted,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.method || r.URL.Path != tc.path {
					t.Errorf("request = %s %s", r.Method, r.URL)
				}
				if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("X-Workspace-ID") != "test-workspace" {
					t.Error("missing caller credentials or workspace")
				}
				if tc.body != nil {
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, tc.body) {
						t.Errorf("body = %#v, err = %v", body, err)
					}
				}
				if got := r.URL.Query().Encode(); got != tc.query.Encode() {
					t.Errorf("query = %q, want %q", got, tc.query.Encode())
				}
				_, _ = w.Write([]byte(tc.response))
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_TOKEN", "test-token")
			t.Setenv("MULTICA_WORKSPACE_ID", "test-workspace")
			out, err := executeNativeChat(tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.wantOutput), &want); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("output = %s, want %s", out, tc.wantOutput)
			}
		})
	}
}

func TestNativeChatRejectsInvalidInputBeforeRequest(t *testing.T) {
	const session = "11111111-1111-1111-1111-111111111111"
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("invalid command sent a request")
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	for _, args := range [][]string{
		{"session", "create"},
		{"session", "archive", session, "invalid"},
		{"session", "archive"},
		{"session", "create", "--agent", "invalid"},
		{"session", "get", "invalid"},
		{"message", "list", session, "--limit", "101"},
		{"message", "list", session, "--before", `{"created_at":"2026-01-01T00:00:00Z"}`},
		{"message", "send", session},
		{"message", "send", session, "--content", "x", "--content-stdin"},
		{"message", "send", session, "--content", "x", "--idempotency-key", "invalid"},
		{"message", "send", session, "--content", "x", "--output", "invalid"},
	} {
		if _, err := executeNativeChat(args...); err == nil {
			t.Errorf("expected error for %v", args)
		}
	}
}

func TestNativeChatTaskPermissionDenied(t *testing.T) {
	const session = "11111111-1111-1111-1111-111111111111"
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if got := r.Header.Get("Authorization"); got != "Bearer mat_test" {
			t.Errorf("authorization = %q", got)
		}
		http.Error(w, "chat access denied", http.StatusForbidden)
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_test")
	t.Setenv("MULTICA_TASK_ID", session)
	out, err := executeNativeChat("message", "send", session, "--content", "text")
	if err == nil || !strings.Contains(err.Error(), "403") || out != "" || calls != 1 {
		t.Fatalf("out = %q, err = %v, requests = %d", out, err, calls)
	}
}

func TestNativeChatSessionDelete(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	const deleted = `{"id":"` + id + `","deleted":true}`
	const preview = `{"id":"` + id + `","title":"Review","status":"archived","dry_run":true}`
	for _, tc := range []struct {
		name        string
		flags       []string
		status      string
		input       string
		readError   int
		deleteError int
		wantPrompt  bool
		wantDelete  bool
		wantOutput  string
		wantError   string
	}{
		{name: "preview", status: "archived", flags: []string{"--dry-run", "--yes"}, wantOutput: preview},
		{name: "skip prompt", status: "archived", flags: []string{"--yes"}, wantDelete: true, wantOutput: deleted},
		{name: "confirm", status: "archived", input: "yes\n", wantPrompt: true, wantDelete: true, wantOutput: deleted},
		{name: "decline", status: "archived", input: "n\n", wantPrompt: true},
		{name: "no input", status: "archived", wantPrompt: true, wantError: "no confirmation"},
		{name: "still active", status: "active", flags: []string{"--yes"}, wantError: "archive the session first"},
		{name: "unavailable", readError: 404, flags: []string{"--yes"}, wantError: "404"},
		{name: "delete refused", status: "archived", flags: []string{"--yes"}, wantDelete: true, deleteError: 403, wantError: "403"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests = append(requests, r.Method)
				if r.URL.Path != "/api/chat/sessions/"+id {
					t.Errorf("unexpected path %s", r.URL.Path)
				}
				switch r.Method {
				case http.MethodGet:
					if tc.readError != 0 {
						http.Error(w, "unavailable", tc.readError)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "title": "Review", "status": tc.status})
				case http.MethodDelete:
					if tc.deleteError != 0 {
						http.Error(w, "denied", tc.deleteError)
						return
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected method %s", r.Method)
				}
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "test-workspace")
			t.Setenv("MULTICA_TOKEN", "test-token")

			cmd := newChatSessionCommand()
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			var out, stderr bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			cmd.SetIn(strings.NewReader(tc.input))
			cmd.SetArgs(append([]string{"delete", id}, tc.flags...))
			err := cmd.Execute()
			if tc.wantError == "" && err != nil {
				t.Fatal(err)
			}
			if tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("expected error containing %q, got %v", tc.wantError, err)
			}
			wantRequests := []string{"GET"}
			if tc.wantDelete {
				wantRequests = append(wantRequests, "DELETE")
			}
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Errorf("requests = %v, want %v", requests, wantRequests)
			}
			if prompted := strings.Contains(stderr.String(), "[y/N]"); prompted != tc.wantPrompt {
				t.Errorf("unexpected confirmation output: %q", stderr.String())
			}
			if tc.wantOutput == "" {
				if out.Len() != 0 {
					t.Errorf("unexpected stdout: %s", out.String())
				}
				return
			}
			var got, want map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.wantOutput), &want); err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("output = %s, want %s", out.String(), tc.wantOutput)
			}
		})
	}
}

const idleChatResponse = `{"supports_queue":true,"can_supplement":false}`

func chatArchiveChecks(t *testing.T, sessions any, target http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == chatSessionsPath {
			_ = json.NewEncoder(w).Encode(sessions)
			return
		}
		target(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_WORKSPACE_ID", "test-workspace")
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
}

func TestNativeChatArchiveProtected(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000001"
	const other = "aaaaaaaa-0000-4000-8000-000000000002"
	for _, tc := range []struct {
		name                 string
		fields               map[string]any
		task, wakeup, reason string
	}{
		{"pinned and busy", map[string]any{"pinned": true}, "running", "", "pinned"},
		{"current route", map[string]any{"channel_source": map[string]string{"channel_type": "slack"}, "is_current_channel_route": true}, "", "", "channel_bound"},
		{"retired route", map[string]any{"channel_source": map[string]string{"channel_type": "slack"}, "is_current_channel_route": false}, "", "", "channel_bound"},
		{"source only", map[string]any{"channel_source": map[string]string{"channel_type": "slack"}}, "", "", "channel_bound"},
		{"queued", nil, "queued", "", "running"},
		{"dispatched", nil, "dispatched", "", "running"},
		{"running", nil, "running", "", "running"},
		{"waiting", nil, "waiting_local_directory", "", "running"},
		{"awaiting two-step verification", nil, "deferred", "", "running"},
		{"active wakeup", nil, "", "active", "active_wakeup"},
		{"ended wakeup", nil, "", "cancelled", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := map[string]any{"id": id, "pinned": false, "status": "active"}
			for k, v := range tc.fields {
				first[k] = v
			}
			sessions := []map[string]any{first, {"id": other, "pinned": false, "status": "active"}}
			var patched []string
			chatArchiveChecks(t, sessions, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET " + chatSessionsPath + "/" + id + "/pending-task":
					if tc.task == "" {
						fmt.Fprint(w, idleChatResponse)
						return
					}
					pending := map[string]any{"task_id": "bbbbbbbb-0000-4000-8000-000000000001", "status": tc.task, "supports_queue": true}
					if tc.task == "deferred" {
						pending["needs_verification_from"] = "cccccccc-0000-4000-8000-000000000001"
					}
					_ = json.NewEncoder(w).Encode(pending)
				case "GET " + chatSessionsPath + "/" + other + "/pending-task":
					fmt.Fprint(w, idleChatResponse)
				case "GET " + chatSessionsPath + "/" + id + "/wakeups":
					fmt.Fprintf(w, `[{"chat_session_id":%q,"status":%q}]`, id, tc.wakeup)
				case "GET " + chatSessionsPath + "/" + other + "/wakeups":
					fmt.Fprint(w, "[]")
				case "PATCH " + chatSessionsPath + "/" + id + "/archive", "PATCH " + chatSessionsPath + "/" + other + "/archive":
					patched = append(patched, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, chatSessionsPath+"/"), "/archive"))
					fmt.Fprint(w, `{"status":"archived"}`)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
			})
			out, err := executeNativeChat("session", "archive", id, other, strings.ToUpper(id))
			want := []string{other}
			if tc.reason == "" {
				want = []string{id, other}
			}
			if (err != nil) != (tc.reason != "") || !reflect.DeepEqual(patched, want) {
				t.Fatalf("patched %v, want %v, err=%v, output=%s", patched, want, err, out)
			}
			var rows []chatArchiveResult
			if json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 2 || rows[0].ID != id || rows[0].Reason != tc.reason ||
				rows[0].Skipped != (tc.reason != "") || rows[0].Error != "" || (rows[0].Session == nil) != rows[0].Skipped ||
				rows[1].ID != other || rows[1].Session == nil || rows[1].Skipped {
				t.Fatalf("unexpected results: %s", out)
			}
		})
	}
}

func TestNativeChatArchiveDuplicateIDsStillProtected(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000001"
	sessions := []map[string]any{{"id": id, "status": "active", "pinned": true}}
	chatArchiveChecks(t, sessions, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
	})
	out, err := executeNativeChat("session", "archive", id, strings.ToUpper(id))
	var rows []map[string]any
	if err == nil || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 ||
		rows[0]["skipped"] != true || rows[0]["reason"] != "pinned" || rows[0]["id"] != id {
		t.Fatalf("unexpected results: %s, err=%v", out, err)
	}
}

func TestNativeChatArchiveUnlisted(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000001"
	const other = "aaaaaaaa-0000-4000-8000-000000000002"
	for _, code := range []int{200, 403, 404} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			chatArchiveChecks(t, []any{}, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || (r.URL.Path != chatSessionsPath+"/"+id && r.URL.Path != chatSessionsPath+"/"+other) {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					return
				}
				if strings.HasSuffix(r.URL.Path, id) && code != 200 {
					http.Error(w, http.StatusText(code), code)
					return
				}
				fmt.Fprintf(w, `{"id":%q,"status":"archived"}`, strings.TrimPrefix(r.URL.Path, chatSessionsPath+"/"))
			})
			out, err := executeNativeChat("session", "archive", id, other)
			var rows []chatArchiveResult
			if (err != nil) != (code != 200) || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 2 ||
				(rows[0].Error != "") != (code != 200) || !rows[1].Skipped || rows[1].Reason != "already_archived" {
				t.Fatalf("unexpected results: %s, err=%v", out, err)
			}
		})
	}
}

func TestNativeChatArchivePreflightFailureNeverWrites(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000001"
	const other = "aaaaaaaa-0000-4000-8000-000000000002"
	const last = chatSessionsPath + "/" + other + "/wakeups"
	const pending = chatSessionsPath + "/" + other + "/pending-task"
	for _, tc := range []struct {
		name, path, body string
		code             int
	}{
		{"sessions unavailable", chatSessionsPath, "", 500},
		{"sessions null", chatSessionsPath, "null", 200},
		{"missing pinned", chatSessionsPath, `[{"id":"` + id + `","status":"active"}]`, 200},
		{"pending unsupported", pending, "", 404},
		{"pending unavailable", pending, "", 500},
		{"pending missing", pending, "{}", 200},
		{"pending null", pending, "null", 200},
		{"pending malformed", pending, `{"task_id":1}`, 200},
		{"wakeup unavailable", last, "", 404},
		{"wakeup null", last, "null", 200},
		{"wakeup malformed", last, "[{}]", 200},
		{"wakeup wrong session", last, `[{"chat_session_id":"` + id + `","status":"cancelled"}]`, 200},
		{"wakeup unknown status", last, `[{"chat_session_id":"` + other + `","status":"unknown"}]`, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hit := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected write: %s %s", r.Method, r.URL)
					return
				}
				switch r.URL.Path {
				case tc.path:
					hit = true
					w.WriteHeader(tc.code)
					fmt.Fprint(w, tc.body)
				case chatSessionsPath:
					fmt.Fprintf(w, `[{"id":%q,"pinned":false,"status":"active"},{"id":%q,"pinned":false,"status":"active"}]`, id, other)
				case chatSessionsPath + "/" + id + "/pending-task", pending:
					fmt.Fprint(w, idleChatResponse)
				case chatSessionsPath + "/" + id + "/wakeups":
					fmt.Fprint(w, "[]")
				default:
					t.Errorf("unexpected GET %s", r.URL)
				}
			}))
			defer srv.Close()
			t.Setenv("MULTICA_TOKEN", "test-token")
			t.Setenv("MULTICA_WORKSPACE_ID", "test-workspace")
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			out, err := executeNativeChat("session", "archive", id, other)
			if !hit || err == nil || !strings.Contains(err.Error(), "preflight") || out != "" {
				t.Fatalf("hit=%v, out=%q, err=%v", hit, out, err)
			}
		})
	}
}

func TestNativeChatBatchArchive(t *testing.T) {
	ids := make([]string, 25)
	sessions := make([]map[string]any, len(ids))
	for i := range ids {
		ids[i] = fmt.Sprintf("aaaaaaaa-0000-4000-8000-%012d", i)
		sessions[i] = map[string]any{"id": ids[i], "pinned": false, "status": "active"}
	}
	for _, tc := range []struct {
		name   string
		failID string
	}{
		{name: "25 sessions"},
		{name: "continue after a failed request", failID: ids[1]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requested []string
			chatArchiveChecks(t, sessions, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pending-task") {
					fmt.Fprint(w, idleChatResponse)
					return
				}
				if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/wakeups") {
					fmt.Fprint(w, "[]")
					return
				}
				id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, chatSessionsPath+"/"), "/archive")
				var body map[string]bool
				if r.Method != http.MethodPatch || r.URL.Path != chatSessionsPath+"/"+id+"/archive" ||
					json.NewDecoder(r.Body).Decode(&body) != nil || !body["archived"] {
					t.Errorf("unexpected archive request: %s %s %#v", r.Method, r.URL, body)
				}
				requested = append(requested, id)
				if id == tc.failID {
					http.Error(w, "not found", http.StatusNotFound)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "status": "archived"})
			})
			args := append([]string{"session", "archive", strings.ToUpper(ids[0])}, ids...)
			out, err := executeNativeChat(args...)
			if tc.failID == "" && err != nil {
				t.Fatal(err)
			}
			if tc.failID != "" && (err == nil || !strings.Contains(err.Error(), "1 of 25")) {
				t.Fatalf("expected one failure, got %v", err)
			}
			if !reflect.DeepEqual(requested, ids) {
				t.Fatalf("requested IDs = %v, want %v", requested, ids)
			}
			var rows []struct {
				ID      string
				Session *struct{ ID, Status string }
				Error   string
			}
			if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != len(ids) {
				t.Fatalf("unexpected batch output: %s", out)
			}
			for i, row := range rows {
				if row.ID != ids[i] {
					t.Fatalf("result %d: got %s, want %s", i, row.ID, ids[i])
				}
				if row.ID == tc.failID {
					if row.Error == "" || row.Session != nil {
						t.Errorf("expected failed result: %+v", row)
					}
				} else if row.Error != "" || row.Session == nil || row.Session.ID != row.ID || row.Session.Status != "archived" {
					t.Errorf("expected archived session: %+v", row)
				}
			}
		})
	}
}

func TestNativeChatArchiveDryRun(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000000"
	const other = "bbbbbbbb-0000-4000-8000-000000000000"
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("archive preview contacted the server")
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	out, err := executeNativeChat("session", "archive", id, other, strings.ToUpper(id), "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	var preview struct {
		DryRun bool     `json:"dry_run"`
		IDs    []string `json:"ids"`
	}
	if err := json.Unmarshal([]byte(out), &preview); err != nil || !preview.DryRun || !reflect.DeepEqual(preview.IDs, []string{id, other}) {
		t.Fatalf("unexpected preview: %s", out)
	}
}
