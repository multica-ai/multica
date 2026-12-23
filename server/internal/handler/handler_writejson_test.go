package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestWriteFeatureDisabledIsNonRetryable(t *testing.T) {
	rec := httptest.NewRecorder()
	writeFeatureDisabled(rec, "feature_disabled", "feature is disabled")

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if retryAfter := rec.Header().Get("Retry-After"); retryAfter != "" {
		t.Fatalf("Retry-After = %q, want empty", retryAfter)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["code"] != "feature_disabled" {
		t.Fatalf("code = %q, want feature_disabled", body["code"])
	}
}

// TestWriteMeasuredJSONByteIdenticalToWriteJSON locks the load-bearing assumption
// behind the F2 claim-observability patch: swapping writeJSON for writeMeasuredJSON
// at the /tasks/claim response sites must not change a single byte on the wire.
//
// writeJSON encodes via json.NewEncoder(w).Encode (which appends a trailing
// newline); writeMeasuredJSON marshals via json.Marshal and appends the newline
// by hand. Both HTML-escape by default, so the emitted bytes must match for every
// input. This table-driven test fails closed if that invariant ever drifts, so the
// "no wire-behavior change" claim is provable rather than reasoned.
func TestWriteMeasuredJSONByteIdenticalToWriteJSON(t *testing.T) {
	type skill struct {
		Name        string            `json:"name"`
		Description string            `json:"description"`
		Files       map[string]string `json:"files"`
	}
	type claimResp struct {
		ID     string   `json:"id"`
		Name   string   `json:"name"`
		Skills []skill  `json:"skills"`
		Args   []string `json:"args"`
	}

	cases := []struct {
		name string
		v    any
	}{
		{"nil", nil},
		{"no_task", map[string]any{"task": nil}},
		{"empty_map", map[string]any{}},
		{"empty_slice", []string{}},
		{"scalar_string", "plain string"},
		{"scalar_bool", true},
		{"numbers", map[string]any{"i": 42, "f": 3.5, "neg": -17, "big": 1234567890123}},
		{"html_escapable", map[string]any{"s": `a<b> & "c" 'd' <script>`}},
		{"ampersand_lt_gt", map[string]any{"raw": "1 < 2 && 3 > 2"}},
		{"unicode_and_separators", map[string]any{"s": "héllo 世界 🚀   "}},
		{"nested", map[string]any{"a": []any{1, "two", true, nil}, "b": map[string]any{"c": []int{1, 2, 3}}}},
		{"large_claim_with_skills", map[string]any{"task": claimResp{
			ID:   "11111111-2222-3333-4444-555555555555",
			Name: "agent <CC> & friends",
			Skills: []skill{
				{Name: "multica-platform", Description: "do work <safely> & well", Files: map[string]string{"SKILL.md": "# Title\n<b>x</b> & y"}},
				{Name: "team-conventions", Description: "ping people", Files: map[string]string{"SKILL.md": "line1\nline2"}},
			},
			Args: []string{"--flag", "a<b", "c&d"},
		}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recEnc := httptest.NewRecorder()
			writeJSON(recEnc, http.StatusOK, tc.v)

			recMeasured := httptest.NewRecorder()
			n, err := writeMeasuredJSON(recMeasured, http.StatusOK, tc.v)
			if err != nil {
				t.Fatalf("writeMeasuredJSON returned error: %v", err)
			}

			encBody := recEnc.Body.Bytes()
			measuredBody := recMeasured.Body.Bytes()

			if !bytes.Equal(encBody, measuredBody) {
				t.Fatalf("wire bytes differ:\n writeJSON         = %q\n writeMeasuredJSON = %q", encBody, measuredBody)
			}
			if n != len(measuredBody) {
				t.Fatalf("reported payload bytes %d != actual body length %d", n, len(measuredBody))
			}
			if n != len(encBody) {
				t.Fatalf("reported payload bytes %d != writeJSON body length %d", n, len(encBody))
			}
			if recEnc.Code != recMeasured.Code {
				t.Fatalf("status code differs: writeJSON=%d writeMeasuredJSON=%d", recEnc.Code, recMeasured.Code)
			}
			if got, want := recMeasured.Header().Get("Content-Type"), recEnc.Header().Get("Content-Type"); got != want {
				t.Fatalf("Content-Type differs: writeMeasuredJSON=%q writeJSON=%q", got, want)
			}
		})
	}

	// Sanity guard: both encoders HTML-escape by default, so a literal '<' rune must
	// not survive into the body (it is emitted as the escaped form). This documents
	// the escaping behaviour that makes the byte-identity comparison meaningful,
	// without depending on the escaped literal appearing in source.
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]string{"x": "<&>"})
	if bytes.ContainsRune(rec.Body.Bytes(), '<') {
		t.Fatalf("expected '<' to be HTML-escaped out of the body, got %q", rec.Body.String())
	}
}

// TestWriteJSONSetsContentLength verifies that the JSON response writers advertise
// an accurate Content-Length header. Encoding straight into the ResponseWriter after
// WriteHeader forces net/http into chunked transfer encoding (no Content-Length), so
// both writeJSON and writeMeasuredJSON buffer the body first and set the header
// explicitly. The value must equal the exact number of bytes written on the wire.
func TestWriteJSONSetsContentLength(t *testing.T) {
	cases := []struct {
		name string
		v    any
	}{
		{"empty_map", map[string]any{}},
		{"simple", map[string]string{"hello": "world"}},
		{"html_escapable", map[string]any{"s": `a<b> & "c" <script>`}},
		{"unicode", map[string]any{"s": "héllo 世界 🚀"}},
		{"nested", map[string]any{"a": []any{1, "two", true, nil}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeJSON(rec, http.StatusOK, tc.v)

			got := rec.Header().Get("Content-Length")
			if got == "" {
				t.Fatalf("writeJSON did not set Content-Length header")
			}
			cl, err := strconv.Atoi(got)
			if err != nil {
				t.Fatalf("Content-Length %q is not an integer: %v", got, err)
			}
			if cl != rec.Body.Len() {
				t.Fatalf("Content-Length = %d, want %d (actual body length)", cl, rec.Body.Len())
			}

			// writeMeasuredJSON must set the same, accurate Content-Length.
			recMeasured := httptest.NewRecorder()
			n, err := writeMeasuredJSON(recMeasured, http.StatusOK, tc.v)
			if err != nil {
				t.Fatalf("writeMeasuredJSON returned error: %v", err)
			}
			gotMeasured := recMeasured.Header().Get("Content-Length")
			clMeasured, err := strconv.Atoi(gotMeasured)
			if err != nil {
				t.Fatalf("writeMeasuredJSON Content-Length %q is not an integer: %v", gotMeasured, err)
			}
			if clMeasured != recMeasured.Body.Len() || clMeasured != n {
				t.Fatalf("writeMeasuredJSON Content-Length = %d, body = %d, reported = %d; all must match", clMeasured, recMeasured.Body.Len(), n)
			}
			if got != gotMeasured {
				t.Fatalf("Content-Length differs: writeJSON=%q writeMeasuredJSON=%q", got, gotMeasured)
			}
		})
	}
}

// TestWriteJSONWithETagAnswersRevalidation covers the contract clients rely on:
// a first response that can be kept and revalidated, a bodiless 304 when the
// request names the current tag in any form a client or proxy may send it, and
// the full body again for any other tag.
func TestWriteJSONWithETagAnswersRevalidation(t *testing.T) {
	payload := []map[string]any{{"id": "a1", "name": "héllo <b>"}}

	first := httptest.NewRecorder()
	writeJSONWithETag(first, httptest.NewRequest(http.MethodGet, "/x", nil), payload)
	if first.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", first.Code)
	}
	plain := httptest.NewRecorder()
	writeJSON(plain, http.StatusOK, payload)
	if !bytes.Equal(first.Body.Bytes(), plain.Body.Bytes()) {
		t.Fatalf("body differs from writeJSON:\n got %q\nwant %q", first.Body.Bytes(), plain.Body.Bytes())
	}
	if got := first.Header().Get("Content-Length"); got != strconv.Itoa(first.Body.Len()) {
		t.Fatalf("Content-Length = %q, want %d", got, first.Body.Len())
	}
	if got := first.Header().Get("Cache-Control"); got != "private, no-cache" {
		t.Fatalf("Cache-Control = %q, want %q", got, "private, no-cache")
	}
	etag := first.Header().Get("ETag")
	if len(etag) < 5 || etag[:3] != `W/"` || etag[len(etag)-1] != '"' {
		t.Fatalf("ETag = %q, want a weak quoted tag", etag)
	}
	strong := etag[2:]

	notModified := []struct {
		name   string
		values []string
	}{
		{"same tag", []string{etag}},
		{"strong form of the tag", []string{strong}},
		{"tag in a list", []string{`"other", ` + etag}},
		{"tag on a second header line", []string{`"other"`, etag}},
		{"any", []string{"*"}},
	}
	for _, tc := range notModified {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			for _, v := range tc.values {
				req.Header.Add("If-None-Match", v)
			}
			rec := httptest.NewRecorder()
			writeJSONWithETag(rec, req, payload)
			if rec.Code != http.StatusNotModified {
				t.Fatalf("status = %d, want 304", rec.Code)
			}
			if rec.Body.Len() != 0 {
				t.Fatalf("304 carried a body: %q", rec.Body.String())
			}
			if got := rec.Header().Get("ETag"); got != etag {
				t.Fatalf("304 ETag = %q, want %q", got, etag)
			}
			if got := rec.Header().Get("Cache-Control"); got != "private, no-cache" {
				t.Fatalf("304 Cache-Control = %q, want %q", got, "private, no-cache")
			}
		})
	}

	modified := []struct {
		name  string
		value string
		v     any
	}{
		{"another tag", `W/"0000"`, payload},
		{"tag of an earlier body", etag, []map[string]any{{"id": "a1", "name": "renamed"}}},
	}
	for _, tc := range modified {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			req.Header.Set("If-None-Match", tc.value)
			rec := httptest.NewRecorder()
			writeJSONWithETag(rec, req, tc.v)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if rec.Body.Len() == 0 {
				t.Fatal("200 carried no body")
			}
		})
	}
}
