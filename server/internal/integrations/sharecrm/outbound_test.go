package sharecrm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type fakeOutboundQueries struct {
	task        db.AgentTaskQueue
	ingested    bool
	delivery    db.ChannelTaskDelivery
	deliveryErr error
	inst        db.ChannelInstallation
	ws          db.Workspace
}

func (f *fakeOutboundQueries) GetAgentTask(context.Context, pgtype.UUID) (db.AgentTaskQueue, error) {
	return f.task, nil
}

func (f *fakeOutboundQueries) TaskHasChannelIngestedMessages(context.Context, pgtype.UUID) (bool, error) {
	return f.ingested, nil
}

func (f *fakeOutboundQueries) GetChannelTaskDelivery(context.Context, pgtype.UUID) (db.ChannelTaskDelivery, error) {
	if f.deliveryErr != nil {
		return db.ChannelTaskDelivery{}, f.deliveryErr
	}
	return f.delivery, nil
}

func (f *fakeOutboundQueries) GetChannelInstallation(context.Context, db.GetChannelInstallationParams) (db.ChannelInstallation, error) {
	return f.inst, nil
}

func (f *fakeOutboundQueries) GetWorkspace(context.Context, pgtype.UUID) (db.Workspace, error) {
	return f.ws, nil
}

func TestOutbound_SkipsWebOriginatedTaskEvenWithDeliveryRow(t *testing.T) {
	var sent int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	var taskID, sessionID, wsID, instID, bindingID pgtype.UUID
	taskID.Bytes[0], sessionID.Bytes[0], wsID.Bytes[0], instID.Bytes[0], bindingID.Bytes[0] = 1, 2, 3, 4, 5
	taskID.Valid, sessionID.Valid, wsID.Valid, instID.Valid, bindingID.Valid = true, true, true, true, true

	cfg, _ := json.Marshal(installConfig{
		AppID:              "app",
		AppSecretEncrypted: base64.StdEncoding.EncodeToString([]byte("secret")),
		GatewayBaseURL:     srv.URL,
	})
	q := &fakeOutboundQueries{
		task:     db.AgentTaskQueue{ID: taskID, ChatSessionID: sessionID, ChatInputTaskID: taskID},
		ingested: false,
		delivery: db.ChannelTaskDelivery{
			BindingID:      bindingID,
			InstallationID: instID,
			ChannelType:    string(TypeShareCRM),
			ChannelChatID:  "chat-1",
			ChatType:       string(channel.ChatTypeGroup),
		},
		inst: db.ChannelInstallation{ID: instID, WorkspaceID: wsID, Status: "active", Config: cfg},
	}

	out := NewOutbound(q, nil, newFastTestClient(srv.Client()), nil)
	err := out.processEvent(context.Background(), events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        "01000000-0000-0000-0000-000000000000",
		ChatSessionID: "02000000-0000-0000-0000-000000000000",
		Payload:       protocol.ChatDonePayload{Content: "should not reach sharecrm"},
	})
	if err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	if sent != 0 {
		t.Fatalf("sent = %d, web-originated task must not reach ShareCRM", sent)
	}
}

func TestOutbound_GroupQuotesMessageIDAndResolvesReferences(t *testing.T) {
	var gotBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/im-gateway/auth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"accessToken": "tok", "expiresIn": 3600},
		})
	})
	mux.HandleFunc("/im-gateway/qixin/message/send", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "out-1"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var taskID, sessionID, wsID, instID, bindingID pgtype.UUID
	taskID.Bytes[0], sessionID.Bytes[0], wsID.Bytes[0], instID.Bytes[0], bindingID.Bytes[0] = 1, 2, 3, 4, 5
	taskID.Valid, sessionID.Valid, wsID.Valid, instID.Valid, bindingID.Valid = true, true, true, true, true

	cfg, _ := json.Marshal(installConfig{
		AppID:              "app",
		AppSecretEncrypted: base64.StdEncoding.EncodeToString([]byte("secret")),
		GatewayBaseURL:     srv.URL,
	})
	q := &fakeOutboundQueries{
		task:     db.AgentTaskQueue{ID: taskID, ChatSessionID: sessionID, ChatInputTaskID: taskID},
		ingested: true,
		delivery: db.ChannelTaskDelivery{
			BindingID:        bindingID,
			InstallationID:   instID,
			ChannelType:      string(TypeShareCRM),
			ChannelChatID:    "group-1",
			ChatType:         string(channel.ChatTypeGroup),
			ChannelMessageID: pgtype.Text{String: "123456", Valid: true},
		},
		inst: db.ChannelInstallation{ID: instID, WorkspaceID: wsID, Status: "active", Config: cfg},
		ws:   db.Workspace{ID: wsID, Slug: "acme", IssuePrefix: "MUL"},
	}

	out := NewOutbound(q, nil, newFastTestClient(srv.Client()), nil).WithAppURL("https://app.multica.ai")
	err := out.processEvent(context.Background(), events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        "01000000-0000-0000-0000-000000000000",
		ChatSessionID: "02000000-0000-0000-0000-000000000000",
		Payload:       protocol.ChatDonePayload{Content: "Fixed MUL-42 with @all"},
	})
	if err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	if gotBody["reply_message_id"] != float64(123456) {
		t.Fatalf("reply_message_id = %v, want 123456", gotBody["reply_message_id"])
	}
	wantText := "Fixed MUL-42 (https://app.multica.ai/acme/issues/MUL-42) with @all"
	if gotBody["text"] != wantText {
		t.Fatalf("text = %q, want %q", gotBody["text"], wantText)
	}

	// Missing delivery row stays silent.
	q.deliveryErr = pgx.ErrNoRows
	if err := out.processEvent(context.Background(), events.Event{
		Type:          protocol.EventChatDone,
		TaskID:        "01000000-0000-0000-0000-000000000000",
		ChatSessionID: "02000000-0000-0000-0000-000000000000",
		Payload:       protocol.ChatDonePayload{Content: "hi"},
	}); err != nil {
		t.Fatalf("missing delivery err = %v", err)
	}
}

func TestEventContent(t *testing.T) {
	cases := []struct {
		name  string
		event events.Event
		want  string
	}{
		{"chat done typed", events.Event{Type: protocol.EventChatDone, Payload: protocol.ChatDonePayload{Content: "reply"}}, "reply"},
		{"map round trip", events.Event{Type: protocol.EventChatDone, Payload: map[string]any{"content": "from map"}}, "from map"},
		{"empty map", events.Event{Type: protocol.EventChatDone, Payload: map[string]any{}}, ""},
		{"nil", events.Event{Type: protocol.EventChatDone}, ""},
		{
			"task failed with error",
			events.Event{Type: protocol.EventTaskFailed, Payload: map[string]any{"error": "task timed out", "retry_pending": false}},
			"⚠️ task timed out",
		},
		{
			// Retry-pending failures stay silent even if a mixed-version
			// publisher accidentally includes an error string.
			"task failed with retry pending",
			events.Event{Type: protocol.EventTaskFailed, Payload: map[string]any{"error": "task timed out", "failure_reason": "timeout", "retry_pending": true}},
			"",
		},
		{
			// Failure broadcasts without an error text have nothing safe to
			// deliver and stay silent.
			"task failed without error",
			events.Event{Type: protocol.EventTaskFailed, Payload: map[string]any{"failure_reason": "timeout", "retry_pending": false}},
			"",
		},
		{
			// task:failed payloads never carry "content"; it must not leak
			// through the chat-done branch.
			"task failed ignores content key",
			events.Event{Type: protocol.EventTaskFailed, Payload: map[string]any{"content": "not for delivery"}},
			"",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := eventContent(tc.event); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
