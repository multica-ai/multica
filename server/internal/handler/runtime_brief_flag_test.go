package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/featureflags"
)

func TestWithoutRuntimeBrief(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string // "" = the payload is omitted
	}{
		{name: "only the brief choice", raw: `{"runtime_brief":"minimal"}`, want: ""},
		{name: "other keys are kept", raw: `{"mode":"gateway","runtime_brief":"minimal","gateway":{"host":"gw","port":18789}}`, want: `{"mode":"gateway","gateway":{"host":"gw","port":18789}}`},
		{name: "key in another case", raw: `{"Runtime_Brief":"minimal","mode":"local"}`, want: `{"mode":"local"}`},
		{name: "both spellings", raw: `{"runtime_brief":"full","RUNTIME_BRIEF":"minimal"}`, want: ""},
		{name: "no brief choice", raw: `{"mode":"local"}`, want: `{"mode":"local"}`},
		{name: "nested key is not the setting", raw: `{"gateway":{"runtime_brief":"minimal"}}`, want: `{"gateway":{"runtime_brief":"minimal"}}`},
		{name: "not an object", raw: `["runtime_brief"]`, want: `["runtime_brief"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := withoutRuntimeBrief(json.RawMessage(tc.raw))
			if tc.want == "" {
				if got != nil {
					t.Fatalf("withoutRuntimeBrief(%s) = %s, want it omitted", tc.raw, got)
				}
				return
			}
			assertJSONEqual(t, got, tc.want)
		})
	}

	// A payload without the key is forwarded byte for byte.
	raw := json.RawMessage(`{ "mode" : "local" }`)
	if got := withoutRuntimeBrief(raw); string(got) != string(raw) {
		t.Fatalf("payload without the key was rewritten: %s", got)
	}
}

// The flag decides at the claim, where runtime_config reaches the daemon: an
// agent's saved choice only takes effect while minimal_runtime_brief is on.
func TestClaimTaskByRuntime_RuntimeBriefFollowsFlag(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	const saved = `{"mode":"local","runtime_brief":"minimal"}`

	claimRuntimeConfig := func(t *testing.T, name string) json.RawMessage {
		t.Helper()
		ctx := context.Background()
		runtimeID := setupWorkspaceMcpClaimFixture(t, ctx, name, "")
		if _, err := testPool.Exec(ctx, `UPDATE agent SET runtime_config = $1 WHERE runtime_id = $2`, []byte(saved), runtimeID); err != nil {
			t.Fatalf("setup: set runtime_config: %v", err)
		}
		code, task, body := claimTaskForTest(t, runtimeID)
		if code != http.StatusOK || task == nil || task.Agent == nil {
			t.Fatalf("claim: %d %s", code, body)
		}
		return task.Agent.RuntimeConfig
	}

	t.Run("off", func(t *testing.T) {
		withFeatureFlag(t, testHandler, featureflags.MinimalRuntimeBrief, false)
		assertJSONEqual(t, claimRuntimeConfig(t, "brief-flag-off"), `{"mode":"local"}`)
	})
	t.Run("on", func(t *testing.T) {
		withFeatureFlag(t, testHandler, featureflags.MinimalRuntimeBrief, true)
		assertJSONEqual(t, claimRuntimeConfig(t, "brief-flag-on"), saved)
	})
}

// Clients hide the "Minimal runtime brief" switch unless the server publishes
// the flag as on.
func TestGetConfigPublishesMinimalRuntimeBriefFlag(t *testing.T) {
	readFlag := func(t *testing.T, h *Handler) (enabled, published bool) {
		t.Helper()
		w := httptest.NewRecorder()
		h.GetConfig(w, httptest.NewRequest(http.MethodGet, "/api/config", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GetConfig: expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var cfg AppConfig
		if err := json.Unmarshal(w.Body.Bytes(), &cfg); err != nil {
			t.Fatalf("decode config: %v", err)
		}
		enabled, published = cfg.FeatureFlags[featureflags.MinimalRuntimeBrief]
		return enabled, published
	}

	h := &Handler{}
	if enabled, published := readFlag(t, h); enabled || !published {
		t.Fatalf("default: enabled=%v published=%v, want published and off", enabled, published)
	}
	withFeatureFlag(t, h, featureflags.MinimalRuntimeBrief, true)
	if enabled, _ := readFlag(t, h); !enabled {
		t.Fatal("minimal_runtime_brief: want true with flag enabled, got false")
	}
}
