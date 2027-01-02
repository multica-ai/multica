package util

import (
	"bytes"
	"encoding/json"
)

// UnmarshalJSONKeepNumbers is json.Unmarshal for a single JSON value, with
// numbers decoded into an `any` kept as they were written (json.Number). As a
// float64, an integer above 2^53 such as a 64-bit ID changes its last digits.
func UnmarshalJSONKeepNumbers(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(v)
}

// JSONObjectOrEmpty decodes a JSONB column whose API contract promises an
// object is always present (issue metadata, issue custom properties) into a
// Go map. Empty, null, or unparseable blobs degrade to an empty map rather
// than nil: nil marshals to `null`, and "always present" is precisely what
// lets clients index the field without a nil guard.
func JSONObjectOrEmpty(raw []byte) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}
