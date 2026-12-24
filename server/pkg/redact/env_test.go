package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEnvPairs(t *testing.T) {
	for _, input := range []string{
		"- name: APP_SECRET\n  value: fake value",
		"    - 'value': 'fake value'\r\n      \"name\": \"db_password\" # test",
		"name: 'API_KEY'\nvalue: \"fake value\"",
		`before [{"name":"APP_TOKEN","value":"fake value"},{"name":"PORT","value":"80"}] after`,
		"{\n  \"value\" : \"fake value\",\n  \"name\": \"REDIS_URL\"\n}",
		`{"name":"PASSWORD","value":"fake \"quoted\" \\ value"}`,
	} {
		want := strings.NewReplacer(`fake \"quoted\" \\ value`, "[REDACTED CREDENTIAL]", "fake value", "[REDACTED CREDENTIAL]").Replace(input)
		check := func(input, want string) {
			t.Helper()
			if got := Text(input); got != want || Text(got) != got {
				t.Errorf("Text(%q) = %q, want %q", input, got, want)
			}
		}
		check(input, want)
		if strings.Contains(input, "{") {
			embedded, _ := json.Marshal(input)
			expected, _ := json.Marshal(want)
			check(string(embedded), string(expected))
		}
	}
}

func TestEnvPairsLeaveOrdinaryConfig(t *testing.T) {
	for _, input := range []string{
		"- name: TOKEN_COUNT\n  value: 2",
		"- name: APP_SECRET\n  valueFrom:\n    secretKeyRef:\n      name: ref",
		"- name: PASSWORD\n- value: separate",
		"othername: SECRET\nvalue: ordinary",
		`{"name":"TOKEN_PATH","value":"ordinary"}`,
		`{"name":"PASSWORD"},{"value":"separate"}`,
		`{"value":"ordinary","name":"PORT"}`,
	} {
		if got := Text(input); got != input {
			t.Errorf("Text(%q) = %q", input, got)
		}
	}
}

func TestInputMapEnvPairs(t *testing.T) {
	entry := map[string]any{"name": "APP_SECRET", "value": "fake"}
	ordinary := map[string]string{"name": "PORT", "value": "80"}
	out := InputMap(map[string]any{"env": []any{entry, ordinary}})["env"].([]any)
	if out[0].(map[string]any)["value"] != "[REDACTED CREDENTIAL]" || entry["value"] != "fake" || out[1].(map[string]string)["value"] != "80" {
		t.Fatalf("unexpected entries: %v", out)
	}
}
