package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeOpencodeRuntimeConfig(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, raw, want string
		invalid         bool
	}{
		{name: "unset"},
		{name: "null config", raw: "null"},
		{name: "no mode", raw: `{}`},
		{name: "empty mode", raw: `{"mode":""}`},
		{name: "cleared mode", raw: `{"mode":null}`},
		{name: "plan", raw: `{"mode":"plan"}`, want: "plan"},
		{name: "custom mode", raw: `{"mode":" reviewer "}`, want: "reviewer"},
		{name: "unrelated config", raw: `{"mode":"plan","other":{"value":true}}`, want: "plan"},
		{name: "boolean mode", raw: `{"mode":true}`, invalid: true},
		{name: "numeric mode", raw: `{"mode":42}`, invalid: true},
		{name: "object mode", raw: `{"mode":{"id":"plan"}}`, invalid: true},
		{name: "invalid JSON", raw: `{"mode":`, invalid: true},
		{name: "array config", raw: `[]`, invalid: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, err := decodeOpencodeRuntimeConfig(json.RawMessage(tc.raw))
			if tc.invalid {
				if err == nil || !strings.Contains(err.Error(), "runtime_config.mode") {
					t.Fatalf("invalid mode was not reported: %q, %v", mode, err)
				}
				return
			}
			if err != nil || mode != tc.want {
				t.Fatalf("mode=%q, error=%v; want %q", mode, err, tc.want)
			}
		})
	}
}
