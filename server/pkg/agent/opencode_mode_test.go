package agent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpencodeACPSelectMode(t *testing.T) {
	t.Parallel()
	modern := `{"configOptions":[{"id":"mode","type":"select","currentValue":"build","options":[{"value":"build"},{"value":"plan"},{"group":"custom","options":[{"value":"reviewer"}]}]},{"id":"other","type":"boolean","currentValue":true}]}`
	selected := `{"configOptions":[{"id":"mode","type":"select","currentValue":"plan","options":[{"value":"plan"}]},{"id":"model","currentValue":"provider/new"}]}`
	legacy := `{"modes":{"currentModeId":"build","availableModes":[{"id":"build"},{"id":"plan"}]}}`
	cases := []struct {
		name, mode, catalog, response, method, errText string
		requestErr                                     error
	}{
		{name: "unset preserves session", catalog: modern},
		{name: "current mode needs no switch", mode: "build", catalog: modern},
		{name: "advertised selection", mode: "plan", catalog: modern, response: selected, method: "session/set_config_option"},
		{name: "grouped custom mode", mode: "reviewer", catalog: modern, response: `{"configOptions":[{"id":"mode","currentValue":"reviewer"}]}`, method: "session/set_config_option"},
		{name: "unavailable mode", mode: "missing", catalog: modern, errText: "not advertised"},
		{name: "no catalog", mode: "plan", catalog: `{}`, errText: "does not advertise"},
		{name: "malformed catalog", mode: "plan", catalog: `{"configOptions":`, errText: "mode"},
		{name: "wrong selector type", mode: "plan", catalog: `{"configOptions":[{"id":"mode","type":"boolean","currentValue":true}]}`, errText: "mode"},
		{name: "refused selection has no fallback", mode: "plan", catalog: modern, method: "session/set_config_option", requestErr: errors.New("selection refused"), errText: "selection refused"},
		{name: "different confirmed mode", mode: "plan", catalog: modern, response: `{"configOptions":[{"id":"mode","currentValue":"build"}]}`, method: "session/set_config_option", errText: "kept"},
		{name: "missing confirmation", mode: "plan", catalog: modern, response: `{}`, method: "session/set_config_option", errText: "confirm"},
		{name: "legacy advertised modes", mode: "plan", catalog: legacy, response: `{}`, method: "session/set_mode"},
		{name: "legacy unknown mode", mode: "reviewer", catalog: legacy, errText: "not advertised"},
		{name: "modern selection takes precedence", mode: "plan", catalog: strings.TrimSuffix(modern, "}") + `,"modes":{"currentModeId":"build","availableModes":[{"id":"plan"}]}}`, response: selected, method: "session/set_config_option"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			request := func(_ context.Context, method string, params any) (json.RawMessage, error) {
				calls++
				if calls != 1 || method != tc.method {
					t.Fatalf("unexpected request %d: %s", calls, method)
				}
				data, err := json.Marshal(params)
				if err != nil {
					t.Fatal(err)
				}
				var p map[string]string
				if err := json.Unmarshal(data, &p); err != nil {
					t.Fatal(err)
				}
				if p["sessionId"] != "session-1" {
					t.Fatalf("wrong session: %s", data)
				}
				if method == "session/set_config_option" {
					if p["configId"] != "mode" || p["value"] != tc.mode {
						t.Fatalf("wrong config selection: %s", data)
					}
				} else if p["modeId"] != tc.mode {
					t.Fatalf("wrong legacy mode selection: %s", data)
				}
				return json.RawMessage(tc.response), tc.requestErr
			}
			got, err := opencodeACPSelectMode(context.Background(), request, "session-1", tc.mode, json.RawMessage(tc.catalog))
			if tc.errText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Fatalf("error = %v, want %q", err, tc.errText)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				want := tc.catalog
				if tc.method == "session/set_config_option" {
					want = tc.response
				}
				if string(got) != want {
					t.Fatalf("configuration = %s, want %s", got, want)
				}
			}
			wantCalls := 0
			if tc.method != "" {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Fatalf("requests = %d, want %d", calls, wantCalls)
			}
		})
	}
}

func TestOpencodeModeDoesNotFallBackToRun(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		cfg    Config
		custom []string
	}{
		{name: "forced run", cfg: Config{BuiltinRuntime: true, CLIVersion: "2.2.0", Env: map[string]string{opencodeTransportEnv: "run"}}},
		{name: "run arguments", cfg: Config{BuiltinRuntime: true, CLIVersion: "2.2.0"}, custom: []string{"--agent", "plan"}},
		{name: "old runtime", cfg: Config{BuiltinRuntime: true, CLIVersion: "1.14.9"}},
		{name: "custom profile", cfg: Config{CLIVersion: "2.2.0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.ExecutablePath = filepath.Join(t.TempDir(), "missing-opencode")
			backend := &opencodeBackend{cfg: tc.cfg}
			session, err := backend.Execute(context.Background(), "must not run", ExecOptions{
				OpenCodeMode: "plan", CustomArgs: tc.custom,
			})
			if session != nil || err == nil || !strings.Contains(err.Error(), "mode selection requires ACP") {
				t.Fatalf("session=%v error=%v; want mode rejection before executable lookup", session, err)
			}
		})
	}
}
