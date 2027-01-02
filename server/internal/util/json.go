package util

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// maxExactIntegerLen is the length of the longest 64-bit integers, signed or
// not. json.Marshal also writes floats of this size in full, so keeping an
// integer never makes the JSON longer.
const maxExactIntegerLen = 20

// DecodeJSONKeepIntegers decodes a single JSON value and keeps its integers as
// they were written (json.Number). As a float64, an integer above 2^53 such as
// a 64-bit ID changes its last digits.
//
// Every other number becomes a float64, as with json.Unmarshal: Postgres
// rejects 1e-200000, and JSONB returns 1e300 as an integer of 301 digits.
func DecodeJSONKeepIntegers(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON value")
	}
	return floatNonIntegers(v)
}

// floatNonIntegers converts the numbers in v to float64, except integers of at
// most maxExactIntegerLen characters.
func floatNonIntegers(v any) (any, error) {
	var err error
	switch v := v.(type) {
	case json.Number:
		if len(v) <= maxExactIntegerLen && !strings.ContainsAny(string(v), ".eE") {
			return v, nil
		}
		return v.Float64()
	case map[string]any:
		for key, item := range v {
			if v[key], err = floatNonIntegers(item); err != nil {
				return nil, err
			}
		}
	case []any:
		for i, item := range v {
			if v[i], err = floatNonIntegers(item); err != nil {
				return nil, err
			}
		}
	}
	return v, nil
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
