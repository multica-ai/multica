package plugincontract

import (
	"encoding/json"
	"strings"
	"testing"
)

func extensionManifestJSON() []byte {
	return []byte(`{
		"manifest_version": 1,
		"key": "ai.multica.qa-suite",
		"name": "QA Suite",
		"version": "1.0.0",
		"author": {"name": "multica", "url": "https://multica.ai"},
		"scopes": ["issues:read", "tasks:read", "tasks:write", "agents:read", "members:read", "data:read", "data:write"],
		"contributes": {
			"surfaces": [{"key": "main", "type": "page", "name": "QA Suite", "entry": "ui/main.js", "platforms": ["web", "desktop"]}],
			"entities": [
				{
					"key": "test_case",
					"name": "Test Case",
					"fields": [
						{"key": "title", "type": "string", "required": true, "index": true},
						{"key": "issue_id", "type": "reference", "ref_type": "issue", "index": true}
					]
				}
			],
			"agents": [{"key": "triage", "name": "QA Triage", "instructions": "Triage bugs and test cases."}]
		}
	}`)
}

func TestParseManifestAcceptsExtensions(t *testing.T) {
	manifest, canonical, err := ParseManifest(extensionManifestJSON())
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if len(canonical) == 0 {
		t.Fatal("expected canonical manifest bytes")
	}
	if got := manifest.PageSurfaces(); len(got) != 1 || got[0].Key != "main" {
		t.Fatalf("PageSurfaces = %+v", got)
	}
	if _, ok := manifest.EntityByKey("test_case"); !ok {
		t.Fatal("test_case entity missing")
	}
	if _, ok := manifest.AgentByKey("triage"); !ok {
		t.Fatal("triage agent missing")
	}
	if err := manifest.CheckCapabilities(HostCapabilities()); err != nil {
		t.Fatalf("CheckCapabilities: %v", err)
	}
	if got := PluginAgentSystemKey(manifest.Key, "triage"); got != "plugin:ai.multica.qa-suite:triage" {
		t.Fatalf("PluginAgentSystemKey = %q", got)
	}
	for _, scope := range []string{ScopeDataRead, ScopeDataWrite} {
		if err := ValidateScope(scope); err != nil {
			t.Fatalf("ValidateScope(%q): %v", scope, err)
		}
	}
}

func TestParseManifestRejectsInvalidExtensions(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{
			name: "reserved entity field",
			mutate: func(m map[string]any) {
				entity := m["contributes"].(map[string]any)["entities"].([]any)[0].(map[string]any)
				entity["fields"] = []any{map[string]any{"key": "id", "type": "string"}}
			},
			want: "reserved for host-managed columns",
		},
		{
			name: "reference without ref_type",
			mutate: func(m map[string]any) {
				entity := m["contributes"].(map[string]any)["entities"].([]any)[0].(map[string]any)
				entity["fields"] = []any{map[string]any{"key": "issue", "type": "reference"}}
			},
			want: "ref_type must be one of",
		},
		{
			name: "agent tools must reference agent hooks",
			mutate: func(m map[string]any) {
				agent := m["contributes"].(map[string]any)["agents"].([]any)[0].(map[string]any)
				agent["tools"] = []string{"unknown_hook"}
			},
			want: "is not an agent-trigger hook",
		},
		{
			name: "agent permission_mode must be public_to",
			mutate: func(m map[string]any) {
				agent := m["contributes"].(map[string]any)["agents"].([]any)[0].(map[string]any)
				agent["permission_mode"] = "private"
			},
			want: "permission_mode must be public_to",
		},
		{
			name: "entity key too long for generated table name",
			mutate: func(m map[string]any) {
				entity := m["contributes"].(map[string]any)["entities"].([]any)[0].(map[string]any)
				entity["key"] = strings.Repeat("a", 31)
			},
			want: "at most 30 bytes",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var payload map[string]any
			if err := json.Unmarshal(extensionManifestJSON(), &payload); err != nil {
				t.Fatal(err)
			}
			tt.mutate(payload)
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = ParseManifest(raw)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected error containing %q, got %v", tt.want, err)
			}
		})
	}
}
