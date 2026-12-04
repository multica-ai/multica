//go:build personal

package pgxpool

import (
	"encoding/json"
	"testing"
)

func TestParameterDistinguishesSQLNullAndJSONNull(t *testing.T) {
	cases := []struct {
		name  string
		value any
		kind  string
		want  any
	}{
		{"nil JSON bytes", []byte(nil), "json", nil},
		{"nil JSON message", json.RawMessage(nil), "json", nil},
		{"nil array", []string(nil), "", nil},
		{"empty array", []string{}, "", "[]"},
		{"JSON null", json.RawMessage("null"), "json", "null"},
		{"empty JSON object", []byte("{}"), "json", "{}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value, err := parameter(tc.value, tc.kind)
			if err != nil || value != tc.want {
				t.Fatalf("parameter = %#v, %v; want %#v", value, err, tc.want)
			}
		})
	}
}
