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

// Agents rarely see a manifest as a bare file: the listing carries line
// numbers, grep locations or diff signs, and some providers report the whole
// result as a JSON string, or as text blocks holding one.
func TestEnvPairsInToolOutput(t *testing.T) {
	for name, input := range map[string]string{
		"list":            "env:\n- name: APP_SECRET\n  value: fake-a\n- name: PORT\n  value: 80\n- name: DB_PASSWORD\n  value: fake-b # note\n- name: API_KEY\n  value: 'fake-c'\n",
		"value first":     "- value: fake-a\n  name: APP_SECRET\n- value: \"fake-b\"\n  name: \"API_KEY\"\n- value: 2\n  name: TOKEN_COUNT\n",
		"quoted":          "- name: \"APP_SECRET\"\r\n  value: \"fake-\\\"a\\\\\"\r\n",
		"arrow numbers":   "    41→        - name: APP_SECRET\n    42→          value: fake-a\n",
		"tab numbers":     "41\t- name: APP_SECRET\n42\t  value: fake-a\n",
		"grep -n":         "deploy.yaml:41:  - name: APP_SECRET\ndeploy.yaml:42:    value: fake-a\n",
		"grep -nA1":       "k8s/my-app.yaml:41:  - name: APP_SECRET\nk8s/my-app.yaml-42-    value: fake-a\n",
		"grep -nA1 file":  "41:- name: APP_SECRET\n42-  value: fake-a\n",
		"grep -A1":        "k8s/my-app.yaml:  - name: APP_SECRET\nk8s/my-app.yaml-    value: fake-a\n",
		"diff added":      "+        - name: APP_SECRET\n+          value: fake-a\n",
		"diff removed":    "-- name: APP_SECRET\n-  value: fake-a\n",
		"diff changed":    "         - name: APP_SECRET\n-          value: fake-a\n+          value: fake-b\n",
		"json numbers":    "    41→  \"name\": \"APP_SECRET\",\n    42→  \"value\": \"fake-a\"\n",
		"json diff":       "   \"name\": \"APP_SECRET\",\n-  \"value\": \"fake-a\"\n+  \"value\": \"fake-b\"\n",
		"json cut":        `{"name":"APP_SECRET","value":"fake-a`,
		"json mixed":      `[{"name": "PORT", "value": 80}, {"name": "APP_SECRET", "value": "fake-a"}]`,
		"annotation json": `{"last-applied":"{\"env\":[{\"name\":\"APP_SECRET\",\"value\":\"fake-a\"}]}"}`,
	} {
		str, _ := json.Marshal(input)
		blocks, _ := json.Marshal([]map[string]string{{"type": "text", "text": input}})
		for form, in := range map[string]string{"plain": input, "string": string(str), "blocks": string(blocks)} {
			got := Text(in)
			if strings.Contains(got, "fake") || !strings.Contains(got, "[REDACTED CREDENTIAL]") {
				t.Errorf("%s/%s: Text(%q) = %q", name, form, in, got)
			}
			if Text(got) != got {
				t.Errorf("%s/%s: not idempotent: %q", name, form, got)
			}
			if form != "plain" && !json.Valid([]byte(got)) {
				t.Errorf("%s/%s: broke the JSON: %q", name, form, got)
			}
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
		"first-name: SECRET\nvalue: ordinary",
		"- value: 5\n  name: Token bucket",
		"-   name: PORT\n    value: 80\n-   name: APP_SECRET\n    valueFrom: ref",
		"+- name: PASSWORD\n+- value: separate",
		"41:- name: PASSWORD\n42:- value: separate",
		"41:- name: PASSWORD\n42-- value: separate",
		"    41→- name: PASSWORD\n    42→- value: separate",
		// A block scalar's header is not its value.
		"- name: APP_SECRET\n  value: |-\n    ordinary",
	} {
		encoded, _ := json.Marshal(input)
		for _, in := range []string{input, string(encoded)} {
			if got := Text(in); got != in {
				t.Errorf("Text(%q) = %q", in, got)
			}
		}
	}
}

func TestEnvPairsKeepSpecificLabels(t *testing.T) {
	in := "- name: GITHUB_TOKEN\n  value: ghp_" + strings.Repeat("a", 36)
	if got, want := Text(in), "- name: GITHUB_TOKEN\n  value: [REDACTED GITHUB TOKEN]"; got != want {
		t.Errorf("Text(%q) = %q, want %q", in, got, want)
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
