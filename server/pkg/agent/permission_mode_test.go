package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
)

func TestClaudePermissionFlagValue(t *testing.T) {
	cases := map[string]string{
		"":                      "bypassPermissions",
		"default":               "default",
		"accept_edits":          "acceptEdits",
		"plan":                  "plan",
		"bypass_permissions":    "bypassPermissions",
		"something_unsupported": "bypassPermissions",
	}
	for mode, want := range cases {
		if got := claudePermissionFlagValue(mode); got != want {
			t.Errorf("claudePermissionFlagValue(%q) = %q, want %q", mode, got, want)
		}
	}
}

// fakeACPRequest records session/set_mode calls.
type fakeACPRequest struct {
	calls []struct {
		method string
		params map[string]any
	}
	err error
}

func (f *fakeACPRequest) request(_ context.Context, method string, params any) (json.RawMessage, error) {
	p, _ := params.(map[string]any)
	f.calls = append(f.calls, struct {
		method string
		params map[string]any
	}{method, p})
	return json.RawMessage(`{}`), f.err
}

func TestApplyACPPermissionMode(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.DiscardHandler)

	sessionResult := json.RawMessage(`{
		"sessionId": "s1",
		"modes": {
			"currentModeId": "bypassPermissions",
			"availableModes": [
				{"id": "default", "name": "Default"},
				{"id": "acceptEdits", "name": "Accept Edits"},
				{"id": "plan", "name": "Plan"},
				{"id": "bypassPermissions", "name": "Bypass"}
			]
		}
	}`)

	t.Run("switches to the matching advertised mode", func(t *testing.T) {
		fake := &fakeACPRequest{}
		applyACPPermissionMode(ctx, fake.request, "opencode", logger, "s1", sessionResult, "accept_edits")
		if len(fake.calls) != 1 {
			t.Fatalf("expected exactly one set_mode call, got %d", len(fake.calls))
		}
		if fake.calls[0].method != "session/set_mode" {
			t.Fatalf("method = %q, want session/set_mode", fake.calls[0].method)
		}
		if fake.calls[0].params["modeId"] != "acceptEdits" {
			t.Fatalf("modeId = %v, want acceptEdits", fake.calls[0].params["modeId"])
		}
		if fake.calls[0].params["sessionId"] != "s1" {
			t.Fatalf("sessionId = %v, want s1", fake.calls[0].params["sessionId"])
		}
	})

	t.Run("no-ops when the session already sits on the mode", func(t *testing.T) {
		fake := &fakeACPRequest{}
		applyACPPermissionMode(ctx, fake.request, "opencode", logger, "s1", sessionResult, "bypass_permissions")
		if len(fake.calls) != 0 {
			t.Fatalf("expected no calls, got %d", len(fake.calls))
		}
	})

	t.Run("no-ops for the agent default", func(t *testing.T) {
		fake := &fakeACPRequest{}
		applyACPPermissionMode(ctx, fake.request, "opencode", logger, "s1", sessionResult, "")
		if len(fake.calls) != 0 {
			t.Fatalf("expected no calls, got %d", len(fake.calls))
		}
	})

	t.Run("leaves sessions without advertised modes alone", func(t *testing.T) {
		fake := &fakeACPRequest{}
		applyACPPermissionMode(ctx, fake.request, "opencode", logger, "s1",
			json.RawMessage(`{"sessionId":"s1","models":{}}`), "plan")
		if len(fake.calls) != 0 {
			t.Fatalf("expected no calls, got %d", len(fake.calls))
		}
	})

	t.Run("leaves the session alone when no advertised mode matches", func(t *testing.T) {
		fake := &fakeACPRequest{}
		applyACPPermissionMode(ctx, fake.request, "opencode", logger, "s1",
			json.RawMessage(`{"sessionId":"s1","modes":{"availableModes":[{"id":"yolo-mode"}]}}`),
			"accept_edits")
		if len(fake.calls) != 0 {
			t.Fatalf("expected no calls, got %d", len(fake.calls))
		}
	})

	t.Run("a refused switch does not error out the run", func(t *testing.T) {
		fake := &fakeACPRequest{err: &acpRPCError{Method: "session/set_mode", Code: -32601, Message: "not found"}}
		// Must not panic and must not retry.
		applyACPPermissionMode(ctx, fake.request, "opencode", logger, "s1", sessionResult, "plan")
		if len(fake.calls) != 1 {
			t.Fatalf("expected exactly one call, got %d", len(fake.calls))
		}
	})
}
