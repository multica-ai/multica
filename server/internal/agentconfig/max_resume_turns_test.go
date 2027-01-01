package agentconfig

import "testing"

func TestParseMaxResumeTurns(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want int
	}{
		{name: "missing runtime config", raw: ``, want: 0},
		{name: "null runtime config", raw: `null`, want: 0},
		{name: "missing key", raw: `{"model":"x"}`, want: 0},
		{name: "explicit null", raw: `{"max_resume_turns":null}`, want: 0},
		{name: "valid", raw: `{"max_resume_turns":3}`, want: 3},
		{name: "minimum", raw: `{"max_resume_turns":1}`, want: 1},
		{name: "maximum", raw: `{"max_resume_turns":100}`, want: 100},
		{name: "zero disables", raw: `{"max_resume_turns":0}`, want: 0},
		{name: "negative disables", raw: `{"max_resume_turns":-1}`, want: 0},
		{name: "above maximum disables", raw: `{"max_resume_turns":101}`, want: 0},
		{name: "string is ignored", raw: `{"max_resume_turns":"3"}`, want: 0},
		{name: "fraction is ignored", raw: `{"max_resume_turns":3.5}`, want: 0},
		{name: "malformed json is ignored", raw: `{`, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseMaxResumeTurns([]byte(tt.raw)); got != tt.want {
				t.Fatalf("ParseMaxResumeTurns(%s) = %d, want %d", tt.raw, got, tt.want)
			}
		})
	}
}

func TestValidateRuntimeMaxResumeTurns(t *testing.T) {
	tests := []struct {
		name    string
		config  any
		wantErr bool
	}{
		{name: "nil config", config: nil},
		{name: "empty object", config: map[string]any{}},
		{name: "missing key", config: map[string]any{"model": "x"}},
		{name: "explicit null", config: map[string]any{"max_resume_turns": nil}},
		{name: "valid", config: map[string]any{"max_resume_turns": 3}},
		{name: "minimum", config: map[string]any{"max_resume_turns": 1}},
		{name: "maximum", config: map[string]any{"max_resume_turns": 100}},
		{name: "zero", config: map[string]any{"max_resume_turns": 0}, wantErr: true},
		{name: "negative", config: map[string]any{"max_resume_turns": -1}, wantErr: true},
		{name: "above maximum", config: map[string]any{"max_resume_turns": 101}, wantErr: true},
		{name: "string", config: map[string]any{"max_resume_turns": "3"}, wantErr: true},
		{name: "fraction", config: map[string]any{"max_resume_turns": 3.5}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRuntimeMaxResumeTurns(tt.config)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateRuntimeMaxResumeTurns(%#v) error = %v, wantErr %v", tt.config, err, tt.wantErr)
			}
		})
	}
}
