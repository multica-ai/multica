package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
)

// parseFieldsParam splits ?fields=a,b into an ordered, de-duplicated whitelist
// of top-level JSON keys.
func parseFieldsParam(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		v := strings.TrimSpace(part)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

var (
	issueResponseFieldsOnce sync.Once
	issueResponseFields     map[string]bool
)

// knownIssueResponseFields returns the top-level JSON keys IssueResponse can
// emit, derived from its struct tags so the set cannot drift.
func knownIssueResponseFields() map[string]bool {
	issueResponseFieldsOnce.Do(func() {
		issueResponseFields = map[string]bool{}
		t := reflect.TypeOf(IssueResponse{})
		for i := 0; i < t.NumField(); i++ {
			tag := t.Field(i).Tag.Get("json")
			if tag == "" || tag == "-" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if name != "" {
				issueResponseFields[name] = true
			}
		}
	})
	return issueResponseFields
}

// issueListUnsupportedFields are IssueResponse keys that GET /api/issues never
// fills: the description, detail-only sections and the update-only run
// outcome. Accepting them would return a `{}` row for every issue instead of
// an error.
var issueListUnsupportedFields = map[string]bool{
	"description":          true,
	"description_revision": true,
	"blocking":             true,
	"reactions":            true,
	"attachments":          true,
	"source_context":       true,
	"autopilot_origin":     true,
	"pinned_comments":      true,
	"run_outcome":          true,
}

// issueDetailUnsupportedFields are IssueResponse keys that GET
// /api/issues/{id} never fills: only the update response emits run_outcome.
var issueDetailUnsupportedFields = map[string]bool{
	"run_outcome": true,
}

// validateIssueFields rejects ?fields names the endpoint cannot return with a
// 400 — unknown keys, and keys IssueResponse has but this endpoint never fills
// (unsupported) — so an API or CLI caller gets an error instead of a silently
// empty response object.
func validateIssueFields(w http.ResponseWriter, fields []string, unsupported map[string]bool) bool {
	if len(fields) == 0 {
		return true
	}
	known := knownIssueResponseFields()
	for _, f := range fields {
		if !known[f] {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid fields parameter: unknown field %q", f))
			return false
		}
		if unsupported[f] {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid fields parameter: field %q is not returned by this endpoint", f))
			return false
		}
	}
	return true
}

func parseBoolQuery(r *http.Request, name string) bool {
	if r == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(name))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

var jsonMarshalerType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()

// toJSONValue converts a Go value into the generic JSON value tree using
// encoding/json's tag and omitempty rules without a marshal/unmarshal
// round-trip. Strings, maps and slices are shared, never copied. Types with
// their own MarshalJSON are returned as-is for the final encoder to handle.
func toJSONValue(v any) any {
	if v == nil {
		return nil
	}
	return toJSONReflect(reflect.ValueOf(v))
}

func toJSONReflect(rv reflect.Value) any {
	if !rv.IsValid() {
		return nil
	}
	switch rv.Kind() {
	case reflect.Interface:
		if rv.IsNil() {
			return nil
		}
		return toJSONReflect(rv.Elem())
	case reflect.Pointer:
		if rv.IsNil() {
			return nil
		}
		if rv.Type().Implements(jsonMarshalerType) {
			return rv.Interface()
		}
		return toJSONReflect(rv.Elem())
	}
	if rv.CanInterface() && rv.Type().Implements(jsonMarshalerType) {
		return rv.Interface()
	}
	switch rv.Kind() {
	case reflect.Struct:
		out := make(map[string]any)
		rt := rv.Type()
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if f.PkgPath != "" {
				continue // unexported
			}
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			omitEmpty := slices.Contains(strings.Split(opts, ","), "omitempty")
			fv := rv.Field(i)
			if f.Anonymous && name == "" {
				if embedded, ok := toJSONReflect(fv).(map[string]any); ok {
					for k, v := range embedded {
						out[k] = v
					}
				}
				continue
			}
			if omitEmpty && isEmptyJSONValue(fv) {
				continue
			}
			if name == "" {
				name = f.Name
			}
			out[name] = toJSONReflect(fv)
		}
		return out
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return nil
		}
		out := make([]any, rv.Len())
		for i := range out {
			out[i] = toJSONReflect(rv.Index(i))
		}
		return out
	case reflect.Map:
		if rv.IsNil() {
			return nil
		}
		if rv.Type().Key().Kind() != reflect.String {
			if rv.CanInterface() {
				return rv.Interface()
			}
			return nil
		}
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			out[iter.Key().String()] = toJSONReflect(iter.Value())
		}
		return out
	default:
		if rv.CanInterface() {
			return rv.Interface()
		}
		return nil
	}
}

// isEmptyJSONValue mirrors encoding/json's omitempty check.
func isEmptyJSONValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Bool:
		return !v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0
	case reflect.Interface, reflect.Pointer:
		return v.IsNil()
	}
	return false
}

// issueResponseMap renders an IssueResponse directly into the generic JSON
// value tree (map[string]any), without encoding and re-decoding the whole
// payload.
func issueResponseMap(resp IssueResponse) map[string]any {
	m, _ := toJSONValue(resp).(map[string]any)
	return m
}

// keepOnlyJSONFields narrows a JSON object to the requested top-level keys.
// A nil/empty whitelist keeps the object unchanged.
func keepOnlyJSONFields(m map[string]any, fields []string) map[string]any {
	if len(fields) == 0 {
		return m
	}
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		if v, ok := m[f]; ok {
			out[f] = v
		}
	}
	return out
}

// compactJSONValue drops values that carry no information for a reader: null,
// empty arrays and empty objects, recursively. Mirrors the CLI's --compact
// comment projection.
func compactJSONValue(v any) any {
	switch vv := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(vv))
		for k, val := range vv {
			if val == nil {
				continue
			}
			if arr, ok := val.([]any); ok && len(arr) == 0 {
				continue
			}
			compact := compactJSONValue(val)
			if obj, ok := compact.(map[string]any); ok && len(obj) == 0 {
				continue
			}
			out[k] = compact
		}
		return out
	case []any:
		out := make([]any, len(vv))
		for i := range vv {
			out[i] = compactJSONValue(vv[i])
		}
		return out
	}
	return v
}

// projectIssueDetailPayload renders the issue detail response as a JSON object
// with the explicit fields whitelist and optional compact projection applied.
// It is only called when the caller asked for fields/compact; callers that do
// not keep the default IssueResponse encoding untouched.
func projectIssueDetailPayload(resp IssueResponse, fields []string, compact bool) map[string]any {
	m := keepOnlyJSONFields(issueResponseMap(resp), fields)
	if compact {
		m = compactJSONValue(m).(map[string]any)
	}
	return m
}

// projectIssueListPayloads renders a page of issue list responses narrowed to
// the requested top-level fields, with optional compact projection applied.
func projectIssueListPayloads(resp []IssueResponse, fields []string, compact bool) []map[string]any {
	out := make([]map[string]any, len(resp))
	for i := range resp {
		out[i] = keepOnlyJSONFields(issueResponseMap(resp[i]), fields)
		if compact {
			out[i] = compactJSONValue(out[i]).(map[string]any)
		}
	}
	return out
}
