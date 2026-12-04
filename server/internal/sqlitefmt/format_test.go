//go:build personal

package sqlitefmt

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestPlanFormattingPreservesSQLAndArgumentPositions(t *testing.T) {
	original := map[string]any{
		"steps": []any{map[string]any{"sql": "SELECT %[2]s WHERE id=?%[1]d AND note LIKE '%%text%%'"}},
		"sql":   "SELECT %[2]s",
		"args":  map[string]string{"%[1]d": "json"},
	}
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	value := Sprintf(fmt.Sprintf, "-- native-sqlite:"+base64.StdEncoding.EncodeToString(data), 3, "'\u4e2d\u6587 \\ \"quoted\"'")
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "-- native-sqlite:"))
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Steps []struct {
			SQL string `json:"sql"`
		} `json:"steps"`
		SQL  string         `json:"sql"`
		Args map[int]string `json:"args"`
	}
	if err := json.Unmarshal(decoded, &result); err != nil {
		t.Fatal(err)
	}
	if result.SQL != "SELECT '\u4e2d\u6587 \\ \"quoted\"'" || result.Args[3] != "json" || result.Steps[0].SQL != result.SQL+" WHERE id=?3 AND note LIKE '%text%'" {
		t.Fatalf("formatted plan: %s", decoded)
	}
	if got := Sprintf(fmt.Sprintf, "ordinary %s %d", "value", 7); got != "ordinary value 7" {
		t.Fatal(got)
	}
}
