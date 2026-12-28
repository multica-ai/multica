package connectedapps

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func resultText(t *testing.T, res map[string]any) string {
	t.Helper()
	return res["content"].([]map[string]any)[0]["text"].(string)
}

func TestJsonResultKeepsSmallResultsUnchanged(t *testing.T) {
	v := map[string]any{"ok": true, "n": 3}
	want, _ := json.MarshalIndent(v, "", "  ")
	if got := resultText(t, jsonResult(v)); got != string(want) {
		t.Fatalf("small result changed: %q", got)
	}
}

func TestJsonResultOversizedStaysValidJSON(t *testing.T) {
	cases := map[string]any{
		"multibyte": map[string]any{"items": strings.Repeat("结果数据", 6000)},
		"ascii":     map[string]any{"items": strings.Repeat("abcdefgh", 10000)},
		"escaped":   map[string]any{"items": strings.Repeat("\"\\\n\t", 20000)},
		"emoji":     map[string]any{"items": strings.Repeat("😀", 20000)},
		// Every quote doubles when escaped into the preview; the envelope
		// must still keep about half the budget of real content.
		"quotes": map[string]any{"items": strings.Repeat("\"", 30000)},
	}
	for name, v := range cases {
		t.Run(name, func(t *testing.T) {
			res := jsonResult(v)
			if res["isError"] != false {
				t.Fatalf("successful result reported as error")
			}
			text := resultText(t, res)
			if len(text) > maxResultBytes {
				t.Fatalf("result is %d bytes, over the %d budget", len(text), maxResultBytes)
			}
			if !utf8.ValidString(text) {
				t.Fatalf("result is not valid UTF-8")
			}
			var env struct {
				Truncated bool   `json:"truncated"`
				Preview   string `json:"preview"`
			}
			if err := json.Unmarshal([]byte(text), &env); err != nil {
				t.Fatalf("oversized result is not valid JSON: %v", err)
			}
			if !env.Truncated {
				t.Fatalf("expected truncated envelope")
			}
			// Escaping at most doubles a byte for these inputs, so a preview
			// that fills the budget keeps well over a third of it.
			if len(env.Preview) < maxResultBytes/3 {
				t.Fatalf("preview kept only %d bytes of a %d-byte budget", len(env.Preview), maxResultBytes)
			}
			raw, _ := json.MarshalIndent(v, "", "  ")
			if !strings.HasPrefix(string(raw), env.Preview) {
				t.Fatalf("preview is not a prefix of the original result")
			}
		})
	}
}
