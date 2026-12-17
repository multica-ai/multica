package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// ClientCapabilityAgentContextV1 is the X-Client-Capabilities token an agent
// CLI advertises inside a daemon task (MULTICA_TASK_ID / MULTICA_AGENT_ID are
// set). A request carrying it opts into the agent context projection:
//
//   - issue detail drops UI-only keys and ephemeral attachment URLs and
//     summarizes pinned comments, unless the caller asks for those fields
//     explicitly (an explicit ?fields is authoritative and is never narrowed
//     by the default projection);
//   - issue detail omits the inline source_context snapshot unless
//     ?include=source_context is passed;
//   - issue lists omit description (and only description — position and the
//     other fields CLI commands read stay present) unless requested;
//   - comment lists bound their text payload bytes and, for roots_only, default
//     to at most agentCommentRootsDefaultLimit roots.
//
// The projection is opt-in and capability-negotiated, the same way
// ClientCapabilityStableAttachmentURLs works: every client that does not
// advertise it receives the byte-identical response it always has.
const ClientCapabilityAgentContextV1 = "agent-context-v1"

const (
	// agentPinnedCommentContentRunes bounds each pinned comment's content in
	// the issue detail response under the agent projection. Pinned comments
	// carry conclusions and decisions, so they get more room than a summary
	// scan's 200 runes — but never an unbounded body.
	agentPinnedCommentContentRunes = 2000

	// agentCommentListContentBudgetBytes bounds a comment-list response under
	// the agent projection: comment text (content + resolution_content) plus
	// a fixed per-row structural allowance must fit inside it. Text is shared
	// by weighted water-filling: protected rows (pinned, thread root, newest
	// reply) get a larger share, short replies stay whole and only oversized
	// bodies are clipped. Every clipped field sets its *_truncated flag and
	// the response carries X-Comments-Budget-Truncated.
	agentCommentListContentBudgetBytes = 64 << 10

	// agentCommentRowOverheadBytes is the structural allowance charged per
	// comment row (ids, author, timestamps, empty arrays) before text gets the
	// rest of the budget, so a response with many rows cannot hide behind an
	// empty content budget.
	agentCommentRowOverheadBytes = 256

	// agentCommentPriorityWeight multiplies the share of a protected row
	// (pinned comment, thread root, newest reply) in the budget water-fill.
	agentCommentPriorityWeight = 2

	// sourceContextAddedCommentsMaxBytes bounds the total content bytes of
	// change_details.added_comments. A source thread can grow past its capture
	// limits while the issue is live; without a cap the detail response can
	// echo an unbounded amount of comment text on every read.
	sourceContextAddedCommentsMaxBytes = 32 << 10
)

// agentCommentRootsDefaultLimit bounds roots_only scans for agent callers that
// did not pass limit. A variable so tests can exercise the window with a
// small fixture.
var agentCommentRootsDefaultLimit = 50

// agentContextRequested reports whether this request opted into the agent
// context projection.
func agentContextRequested(r *http.Request) bool {
	return r != nil && requestHasClientCapability(r, ClientCapabilityAgentContextV1)
}

// parseIncludeParam splits ?include=a,b into a set. Empty parts are ignored.
func parseIncludeParam(raw string) map[string]bool {
	set := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(part); v != "" {
			set[v] = true
		}
	}
	return set
}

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

// withIncludedFields merges explicitly included sections into an explicit
// fields whitelist, so `--fields id,title --include source_context` keeps the
// included section instead of silently discarding it. An empty fields list is
// returned unchanged: there include already drives the default projection.
func withIncludedFields(fields []string, include map[string]bool) []string {
	if len(fields) == 0 || len(include) == 0 {
		return fields
	}
	merged := append([]string(nil), fields...)
	extra := make([]string, 0, len(include))
	for name := range include {
		if !slices.Contains(merged, name) {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	return append(merged, extra...)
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

// validateIssueFields rejects unknown ?fields names with a 400, so an API or
// MCP caller gets an error instead of a silently empty response object.
func validateIssueFields(w http.ResponseWriter, fields []string) bool {
	if len(fields) == 0 {
		return true
	}
	known := knownIssueResponseFields()
	for _, f := range fields {
		if !known[f] {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid fields parameter: unknown field %q", f))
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

// agentIssueOmittedFields are the top-level IssueResponse keys the agent
// detail projection drops *by default*. Only keys no agent CLI command reads
// belong here: `position` in particular is read by `multica issue reorder`.
// An explicit ?fields whitelist bypasses this list entirely.
var agentIssueOmittedFields = []string{"workspace_id", "reactions"}

// projectAttachmentForAgent keeps only the attachment fields an agent reads:
// identity, type, size and the durable markdown URL. URLs that are minted per
// response or per click, uploader/comment bookkeeping and timestamps are
// dropped; `multica attachment download <id>` is the documented fetch path.
func projectAttachmentForAgent(m map[string]any) {
	for k := range m {
		switch k {
		case "id", "filename", "content_type", "size_bytes", "markdown_url":
		default:
			delete(m, k)
		}
	}
}

// projectIssueMapForAgent mutates one JSON-object issue response in place.
func projectIssueMapForAgent(m map[string]any) {
	for _, key := range agentIssueOmittedFields {
		delete(m, key)
	}
	projectAttachmentsInMap(m)
}

func projectAttachmentsInMap(m map[string]any) {
	attachments, ok := m["attachments"].([]any)
	if !ok {
		return
	}
	for _, raw := range attachments {
		if a, isMap := raw.(map[string]any); isMap {
			projectAttachmentForAgent(a)
		}
	}
}

// projectPinnedCommentsForAgent clips each pinned comment's content and drops
// reactions and ephemeral attachment fields. A clipped comment sets
// content_truncated so the reader knows there is more.
func projectPinnedCommentsForAgent(raw any) {
	comments, ok := raw.([]any)
	if !ok {
		return
	}
	for _, rawComment := range comments {
		cm, isMap := rawComment.(map[string]any)
		if !isMap {
			continue
		}
		delete(cm, "reactions")
		projectAttachmentsInMap(cm)
		if content, ok := cm["content"].(string); ok {
			if clipped, truncated := summarizeContentN(content, agentPinnedCommentContentRunes); truncated {
				cm["content"] = clipped
				cm["content_truncated"] = true
			}
		}
	}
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

// projectIssueDetailPayload renders the issue detail response as a JSON
// object with the requested projection applied. Keep this in the handler (not
// the CLI) so omitted fields are never sent over the wire.
//
// Explicit fields are authoritative: when they are present the default agent
// omission list does not run, so a caller that names `position`/`workspace_id`/
// `reactions` gets exactly what it asked for.
func projectIssueDetailPayload(resp IssueResponse, agentProfile bool, fields []string, compact bool) map[string]any {
	m := issueResponseMap(resp)
	if agentProfile {
		if len(fields) == 0 {
			projectIssueMapForAgent(m)
		} else {
			// Explicit selection still gets the compact attachment shape.
			projectAttachmentsInMap(m)
		}
		if pinned, ok := m["pinned_comments"]; ok {
			projectPinnedCommentsForAgent(pinned)
		}
	}
	m = keepOnlyJSONFields(m, fields)
	if compact {
		m = compactJSONValue(m).(map[string]any)
	}
	return m
}

// projectIssueListPayloads renders a page of issue list responses with the
// requested projection applied. Under the agent projection the response omits
// description (unless requested via fields or include=description) and nothing
// else: list rows still carry `position` for `multica issue reorder` and the
// other fields CLI commands read.
func projectIssueListPayloads(resp []IssueResponse, agentProfile bool, fields []string, include map[string]bool) []map[string]any {
	keepsDescription := slices.Contains(fields, "description") ||
		(len(fields) == 0 && (!agentProfile || include["description"]))
	out := make([]map[string]any, len(resp))
	for i := range resp {
		m := issueResponseMap(resp[i])
		if agentProfile && !keepsDescription {
			delete(m, "description")
		}
		out[i] = keepOnlyJSONFields(m, fields)
	}
	return out
}

// truncateUTF8ToBytes returns at most maxBytes of s, cut on a rune boundary.
func truncateUTF8ToBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

// applyCommentContentBudget caps the text payload of a comment-list response
// (comment content plus resolution_content) so a long thread cannot blow the
// model's context window in a single read. It returns true when any field was
// clipped.
//
// The budget first reserves a fixed per-row structural allowance and then
// shares the remainder by weighted water-filling: protected rows (pinned,
// thread root, newest reply) receive agentCommentPriorityWeight shares, small
// comments stay whole, and oversized bodies are clipped. Each clipped field
// carries its *_truncated flag.
func applyCommentContentBudget(comments []CommentResponse, budgetBytes int) bool {
	if budgetBytes <= 0 || len(comments) == 0 {
		return false
	}
	sizes := make([]int, len(comments))
	weights := make([]int, len(comments))
	total := 0
	for i := range comments {
		n := len(comments[i].Content)
		if comments[i].ResolutionContent != nil {
			n += len(*comments[i].ResolutionContent)
		}
		sizes[i] = n
		total += n
		if comments[i].PinnedAt != nil || comments[i].ParentID == nil {
			weights[i] = agentCommentPriorityWeight
		} else {
			weights[i] = 1
		}
	}
	// The newest row (the last in chronological order) is the latest reply a
	// thread reader came for; protect it alongside root and pinned rows.
	if n := len(comments); n > 0 && weights[n-1] < agentCommentPriorityWeight {
		weights[n-1] = agentCommentPriorityWeight
	}
	textBudget := budgetBytes - len(comments)*agentCommentRowOverheadBytes
	if total <= textBudget {
		return false
	}
	caps := waterFillByteCapsWeighted(sizes, weights, textBudget)
	changed := false
	for i := range comments {
		if caps[i] >= sizes[i] {
			continue
		}
		if clipCommentText(&comments[i], caps[i]) {
			changed = true
		}
	}
	return changed
}

// clipCommentText clips Content and ResolutionContent together to capBytes,
// sharing the cap between the two fields. It returns true when anything was
// clipped.
func clipCommentText(comment *CommentResponse, capBytes int) bool {
	contentLen := len(comment.Content)
	resLen := 0
	if comment.ResolutionContent != nil {
		resLen = len(*comment.ResolutionContent)
	}
	if contentLen+resLen <= capBytes {
		return false
	}
	fieldCaps := waterFillByteCapsWeighted([]int{contentLen, resLen}, []int{1, 1}, capBytes)
	changed := false
	if fieldCaps[0] < contentLen {
		if fieldCaps[0] <= 0 {
			comment.Content = ""
		} else {
			comment.Content = truncateUTF8ToBytes(comment.Content, fieldCaps[0]) + "…"
		}
		truncated := true
		comment.ContentTruncated = &truncated
		changed = true
	}
	if resLen > 0 && fieldCaps[1] < resLen {
		if fieldCaps[1] <= 0 {
			empty := ""
			comment.ResolutionContent = &empty
		} else {
			clipped := truncateUTF8ToBytes(*comment.ResolutionContent, fieldCaps[1]) + "…"
			comment.ResolutionContent = &clipped
		}
		truncated := true
		comment.ResolutionContentTruncated = &truncated
		changed = true
	}
	return changed
}

// waterFillByteCaps distributes budgetBytes across sizes so entries smaller
// than an even share stay whole and larger entries are clipped to the largest
// equal share that fits. The result is deterministic and its total never
// exceeds budgetBytes.
func waterFillByteCaps(sizes []int, budgetBytes int) []int {
	return waterFillByteCapsWeighted(sizes, nil, budgetBytes)
}

// waterFillByteCapsWeighted is waterFillByteCaps with a per-entry weight: an
// entry with weight 2 may keep up to twice the share of a weight-1 entry.
// Missing/zero weights default to 1. Deterministic and never exceeds
// budgetBytes.
func waterFillByteCapsWeighted(sizes, weights []int, budgetBytes int) []int {
	caps := make([]int, len(sizes))
	wt := make([]int, len(sizes))
	open := make([]int, 0, len(sizes))
	totalWeight := 0
	for i, n := range sizes {
		w := 1
		if i < len(weights) && weights[i] > 0 {
			w = weights[i]
		}
		wt[i] = w
		if n > 0 {
			open = append(open, i)
			totalWeight += w
		}
	}
	remaining := budgetBytes
	for len(open) > 0 && remaining > 0 && totalWeight > 0 {
		share := remaining / totalWeight
		if share == 0 {
			// Fewer bytes left than weight units: hand them out in order.
			for _, i := range open {
				if remaining <= 0 {
					break
				}
				take := sizes[i]
				if take > remaining {
					take = remaining
				}
				caps[i] = take
				remaining -= take
			}
			break
		}
		next := make([]int, 0, len(open))
		consumed := 0
		for _, i := range open {
			entitlement := wt[i] * share
			if sizes[i] <= entitlement {
				caps[i] = sizes[i]
				consumed += sizes[i]
			} else {
				next = append(next, i)
			}
		}
		if len(next) == len(open) {
			for _, i := range open {
				cap := wt[i] * share
				if cap > sizes[i] {
					cap = sizes[i]
				}
				caps[i] = cap
			}
			break
		}
		remaining -= consumed
		totalWeight = 0
		for _, i := range next {
			totalWeight += wt[i]
		}
		open = next
	}
	return caps
}
