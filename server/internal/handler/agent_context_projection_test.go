package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestApplyCommentContentBudget_WithinBudgetUnchanged(t *testing.T) {
	comments := []CommentResponse{
		{ID: "a", Content: "hello"},
		{ID: "b", Content: "world"},
	}
	if applyCommentContentBudget(comments, 2*agentCommentRowOverheadBytes+64) {
		t.Fatal("applyCommentContentBudget changed a response already within budget")
	}
	if comments[0].Content != "hello" || comments[1].Content != "world" {
		t.Fatalf("content changed: %+v", comments)
	}
	if comments[0].ContentTruncated != nil || comments[1].ContentTruncated != nil {
		t.Fatalf("content_truncated set without a clip: %+v", comments)
	}
}

func TestApplyCommentContentBudget_WaterFillsSmallCommentsWhole(t *testing.T) {
	small := "short"
	big := strings.Repeat("x", 400)
	comments := []CommentResponse{
		{ID: "small", Content: small},
		{ID: "big", Content: big},
	}
	const textBudget = 100
	budget := 2*agentCommentRowOverheadBytes + textBudget
	if !applyCommentContentBudget(comments, budget) {
		t.Fatal("over-budget response was not clipped")
	}
	if comments[0].Content != small {
		t.Fatalf("small comment clipped: %q", comments[0].Content)
	}
	if comments[0].ContentTruncated != nil {
		t.Fatal("small comment marked truncated")
	}
	if !strings.HasSuffix(comments[1].Content, "…") || len(comments[1].Content) > textBudget {
		t.Fatalf("big comment = %d bytes, want clipped within text budget with ellipsis", len(comments[1].Content))
	}
	if comments[1].ContentTruncated == nil || !*comments[1].ContentTruncated {
		t.Fatal("clipped comment missing content_truncated")
	}
}

func TestApplyCommentContentBudget_TotalWithinBudget(t *testing.T) {
	comments := []CommentResponse{
		{ID: "a", Content: strings.Repeat("a", 300)},
		{ID: "b", Content: strings.Repeat("b", 300)},
		{ID: "c", Content: strings.Repeat("c", 300)},
		{ID: "d", Content: "tiny"},
	}
	const textBudget = 200
	budget := 4*agentCommentRowOverheadBytes + textBudget
	if !applyCommentContentBudget(comments, budget) {
		t.Fatal("over-budget response was not clipped")
	}
	total := 0
	for i, c := range comments {
		total += len(c.Content)
		if i < 3 {
			if c.ContentTruncated == nil || !*c.ContentTruncated {
				t.Fatalf("comment %d not marked truncated", i)
			}
		}
	}
	if comments[3].Content != "tiny" || comments[3].ContentTruncated != nil {
		t.Fatalf("tiny comment was clipped: %+v", comments[3])
	}
	// Each clipped content gets a 3-byte ellipsis appended, so allow that
	// small margin on top of the text budget.
	if total > textBudget+3*len(comments) {
		t.Fatalf("total content bytes = %d, want within text budget %d (+ellipsis)", total, textBudget)
	}
}

func TestApplyCommentContentBudget_CutsOnRuneBoundary(t *testing.T) {
	// 10 CJK characters = 30 bytes. Clip at 8 bytes: must land on a rune
	// boundary (2 characters = 6 bytes), never split a rune.
	content := strings.Repeat("中", 10)
	comments := []CommentResponse{{ID: "cjk", Content: content}}
	if !applyCommentContentBudget(comments, agentCommentRowOverheadBytes+8) {
		t.Fatal("content was not clipped")
	}
	got := comments[0].Content
	if !utf8.ValidString(got) {
		t.Fatalf("clipped content is not valid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("clipped content missing ellipsis: %q", got)
	}
	if strings.TrimSuffix(got, "…") == content {
		t.Fatalf("content not shortened: %q", got)
	}
}

func TestWaterFillByteCaps(t *testing.T) {
	caps := waterFillByteCaps([]int{5, 100, 100}, 105)
	want := []int{5, 50, 50}
	for i := range want {
		if caps[i] != want[i] {
			t.Fatalf("caps = %v, want %v", caps, want)
		}
	}
	if caps[0]+caps[1]+caps[2] > 105 {
		t.Fatalf("caps exceed budget: %v", caps)
	}
	// Deterministic for identical input.
	again := waterFillByteCaps([]int{5, 100, 100}, 105)
	for i := range caps {
		if caps[i] != again[i] {
			t.Fatalf("waterFillByteCaps not deterministic: %v vs %v", caps, again)
		}
	}
}

func TestTruncateUTF8ToBytes(t *testing.T) {
	if got := truncateUTF8ToBytes("abc", 10); got != "abc" {
		t.Fatalf("short string = %q", got)
	}
	if got := truncateUTF8ToBytes("abc", 0); got != "" {
		t.Fatalf("zero budget = %q", got)
	}
	if got := truncateUTF8ToBytes("中中中", 4); got != "中" {
		t.Fatalf("mid-rune cut = %q (bytes %v), want 中", got, []byte(got))
	}
}

func TestSummarizeContentN(t *testing.T) {
	if got, truncated := summarizeContentN("abcdef", 3); got != "abc…" || !truncated {
		t.Fatalf("summarizeContentN = %q, %v; want abc…, true", got, truncated)
	}
	if got, truncated := summarizeContentN("abc", 3); got != "abc" || truncated {
		t.Fatalf("exact budget = %q, %v; want abc, false", got, truncated)
	}
	if got, truncated := summarizeContent("abcdef"); got != "abcdef" || truncated {
		t.Fatalf("default budget = %q, %v; want unchanged", got, truncated)
	}
}

func TestParseIncludeAndFieldsParams(t *testing.T) {
	include := parseIncludeParam(" pinned_comments , source_context,,pinned_comments ")
	if !include["pinned_comments"] || !include["source_context"] || len(include) != 2 {
		t.Fatalf("include = %v", include)
	}
	fields := parseFieldsParam(" id, title ,id,")
	if len(fields) != 2 || fields[0] != "id" || fields[1] != "title" {
		t.Fatalf("fields = %v, want ordered unique [id title]", fields)
	}
	if got := parseFieldsParam("  ,  "); len(got) != 0 {
		t.Fatalf("empty fields = %v", got)
	}
}

func TestProjectIssueDetailPayload_AgentProfile(t *testing.T) {
	pinnedLong := strings.Repeat("p", agentPinnedCommentContentRunes+50)
	pinned := []CommentResponse{
		{
			ID:        "c1",
			Content:   pinnedLong,
			Reactions: []ReactionResponse{{ID: "r1", Emoji: "👍"}},
			Attachments: []AttachmentResponse{
				{ID: "a2", Filename: "f.txt", ContentType: "text/plain", SizeBytes: 5, URL: "https://signed.example/x", DownloadURL: "https://signed.example/dl", MarkdownURL: "https://multica.example/attachments/a2"},
			},
		},
	}
	description := "the actual task"
	resp := IssueResponse{
		ID:             "i1",
		WorkspaceID:    "ws1",
		Identifier:     "MUL-1",
		Title:          "Fix the thing",
		Description:    &description,
		Status:         "todo",
		Position:       7,
		Revision:       3,
		Reactions:      []IssueReactionResponse{{ID: "ir1", IssueID: "i1", Emoji: "🎉"}},
		Attachments:    []AttachmentResponse{{ID: "a1", Filename: "shot.png", ContentType: "image/png", SizeBytes: 42, URL: "https://signed.example/1", DownloadURL: "https://signed.example/1/dl", MarkdownURL: "https://multica.example/attachments/a1"}},
		PinnedComments: &pinned,
	}

	payload := projectIssueDetailPayload(resp, true, nil, false)
	for _, dropped := range []string{"workspace_id", "reactions"} {
		if _, present := payload[dropped]; present {
			t.Errorf("agent projection kept UI-only field %q", dropped)
		}
	}
	if payload["description"] != description || payload["id"] != "i1" {
		t.Fatalf("agent projection dropped a field an agent needs: %#v", payload)
	}
	// position is read by `multica issue reorder`; it must survive the default
	// agent projection.
	if payload["position"] != float64(7) {
		t.Fatalf("agent projection dropped position: %#v", payload["position"])
	}

	// Explicit fields are authoritative: asking for an omitted key restores it.
	explicit := projectIssueDetailPayload(resp, true, []string{"position", "workspace_id", "reactions"}, false)
	for _, key := range []string{"position", "workspace_id", "reactions"} {
		if _, present := explicit[key]; !present {
			t.Errorf("explicit --fields did not restore %q", key)
		}
	}

	attachments, ok := payload["attachments"].([]any)
	if !ok || len(attachments) != 1 {
		t.Fatalf("attachments = %#v", payload["attachments"])
	}
	att := attachments[0].(map[string]any)
	for _, gone := range []string{"url", "download_url"} {
		if _, present := att[gone]; present {
			t.Errorf("agent attachment kept %q", gone)
		}
	}
	if att["id"] != "a1" || att["filename"] != "shot.png" || att["markdown_url"] == nil {
		t.Fatalf("agent attachment = %#v", att)
	}

	pinnedOut, ok := payload["pinned_comments"].([]any)
	if !ok || len(pinnedOut) != 1 {
		t.Fatalf("pinned_comments = %#v", payload["pinned_comments"])
	}
	pc := pinnedOut[0].(map[string]any)
	if _, present := pc["reactions"]; present {
		t.Error("agent pinned comment kept reactions")
	}
	content := pc["content"].(string)
	if len([]rune(content)) > agentPinnedCommentContentRunes+1 || !strings.HasSuffix(content, "…") {
		t.Fatalf("pinned content not clipped to budget: %d runes", len([]rune(content)))
	}
	if pc["content_truncated"] != true {
		t.Fatalf("clipped pinned content missing content_truncated: %#v", pc["content_truncated"])
	}
}

func TestProjectIssueDetailPayload_FieldsAndCompact(t *testing.T) {
	description := "desc"
	resp := IssueResponse{
		ID:          "i1",
		Identifier:  "MUL-1",
		Title:       "t",
		Description: &description,
		Status:      "todo",
		Metadata:    map[string]any{},
		Properties:  map[string]any{},
	}
	payload := projectIssueDetailPayload(resp, false, []string{"id", "title"}, false)
	if len(payload) != 2 || payload["id"] != "i1" || payload["title"] != "t" {
		t.Fatalf("fields whitelist payload = %#v", payload)
	}

	payload = projectIssueDetailPayload(resp, false, nil, true)
	for _, gone := range []string{"metadata", "properties", "blocked_by"} {
		if _, present := payload[gone]; present {
			t.Errorf("compact kept empty field %q", gone)
		}
	}
}

func TestProjectIssueListPayloads_AgentOmitsDescription(t *testing.T) {
	description := strings.Repeat("long ", 100)
	resp := []IssueResponse{
		{ID: "i1", WorkspaceID: "ws1", Identifier: "MUL-1", Title: "a", Description: &description, Status: "todo", Position: 5},
		{ID: "i2", WorkspaceID: "ws1", Identifier: "MUL-2", Title: "b", Description: &description, Status: "todo", Position: 6},
	}

	agent := projectIssueListPayloads(resp, true, nil, nil)
	for i, m := range agent {
		if _, present := m["description"]; present {
			t.Errorf("row %d kept description under agent projection", i)
		}
		if _, present := m["position"]; !present {
			t.Errorf("row %d lost position under agent projection", i)
		}
		if _, present := m["workspace_id"]; !present {
			t.Errorf("row %d lost workspace_id under agent projection", i)
		}
		if m["identifier"] == "" || m["title"] == "" {
			t.Errorf("row %d lost identity fields: %#v", i, m)
		}
	}
	if agent[0]["position"] != float64(5) {
		t.Fatalf("agent position = %#v, want 5", agent[0]["position"])
	}

	withDescription := projectIssueListPayloads(resp, true, nil, map[string]bool{"description": true})
	if withDescription[0]["description"] != description {
		t.Error("include=description did not restore description")
	}

	byFields := projectIssueListPayloads(resp, true, []string{"id", "description"}, nil)
	if len(byFields[0]) != 2 || byFields[0]["description"] != description {
		t.Fatalf("fields that include description = %#v", byFields[0])
	}

	nonAgent := projectIssueListPayloads(resp, false, nil, nil)
	if nonAgent[0]["description"] != description {
		t.Fatal("non-agent projection dropped description")
	}
}

func TestApplyCommentContentBudget_CountsResolutionContent(t *testing.T) {
	resolution := strings.Repeat("r", 500)
	comments := []CommentResponse{{
		ID:                "root",
		Content:           "short",
		ResolutionContent: &resolution,
	}}
	const textBudget = 100
	budget := agentCommentRowOverheadBytes + textBudget
	if !applyCommentContentBudget(comments, budget) {
		t.Fatal("over-budget resolution_content was not clipped")
	}
	if comments[0].Content != "short" || comments[0].ContentTruncated != nil {
		t.Fatalf("small root content changed: %q truncated=%v", comments[0].Content, comments[0].ContentTruncated)
	}
	if comments[0].ResolutionContent == nil || len(*comments[0].ResolutionContent) > textBudget {
		t.Fatalf("resolution_content not clipped: %d bytes", len(*comments[0].ResolutionContent))
	}
	if comments[0].ResolutionContentTruncated == nil || !*comments[0].ResolutionContentTruncated {
		t.Fatal("clipped resolution_content missing resolution_content_truncated")
	}
}

func TestApplyCommentContentBudget_ProtectsRootAndNewestReply(t *testing.T) {
	root := "root-id"
	comments := []CommentResponse{
		{ID: "root", Content: strings.Repeat("r", 1000)},
		{ID: "old-reply", ParentID: &root, Content: strings.Repeat("o", 1000)},
		{ID: "new-reply", ParentID: &root, Content: strings.Repeat("n", 1000)},
	}
	const textBudget = 1200
	budget := 3*agentCommentRowOverheadBytes + textBudget
	if !applyCommentContentBudget(comments, budget) {
		t.Fatal("over-budget thread was not clipped")
	}
	rootLen, oldLen, newLen := len(comments[0].Content), len(comments[1].Content), len(comments[2].Content)
	if rootLen <= oldLen || newLen <= oldLen {
		t.Fatalf("priority allocation root=%d old=%d new=%d, want root and newest reply larger than an old reply", rootLen, oldLen, newLen)
	}
}

func TestWithIncludedFields(t *testing.T) {
	fields := withIncludedFields(nil, map[string]bool{"description": true})
	if len(fields) != 0 {
		t.Fatalf("empty fields changed to %v", fields)
	}
	fields = withIncludedFields([]string{"id", "title"}, map[string]bool{"source_context": true, "pinned_comments": true})
	want := []string{"id", "title", "pinned_comments", "source_context"}
	if len(fields) != len(want) {
		t.Fatalf("merged fields = %v, want %v", fields, want)
	}
	for i := range want {
		if fields[i] != want[i] {
			t.Fatalf("merged fields = %v, want %v", fields, want)
		}
	}
}

func TestValidateIssueFields(t *testing.T) {
	for _, known := range []string{"id", "description", "position", "source_context", "pinned_comments"} {
		if !knownIssueResponseFields()[known] {
			t.Errorf("knownIssueResponseFields missing %q", known)
		}
	}
	rec := httptest.NewRecorder()
	if !validateIssueFields(rec, []string{"id", "title"}) {
		t.Fatalf("valid fields rejected: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	if validateIssueFields(rec, []string{"bogus_field"}) {
		t.Fatal("unknown field accepted")
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// TestProjection_NonAgentKeepsFullResponse pins that a caller without the
// agent capability and without fields/include/compact gets exactly the default
// JSON encoding of IssueResponse (no field dropped, no shape change).
func TestProjection_NonAgentKeepsFullResponse(t *testing.T) {
	description := "full description"
	reactions := []IssueReactionResponse{{ID: "r1", IssueID: "i1", Emoji: "x"}}
	blocking := []IssueBlockerResponse{{
		IssueRefResponse: IssueRefResponse{ID: "b1", Identifier: "MUL-0", Title: "blocker", Status: "done"},
		Via:              "manual",
		Closed:           true,
	}}
	labels := []LabelResponse{{ID: "l1", Name: "bug"}}
	dup := &IssueRefResponse{ID: "o1", Identifier: "MUL-2", Title: "original", Status: "cancelled"}
	resp := IssueResponse{
		ID:           "i1",
		WorkspaceID:  "ws1",
		Identifier:   "MUL-1",
		Title:        "t",
		Description:  &description,
		Status:       "todo",
		Position:     3,
		Reactions:    reactions,
		Blocking:     &blocking,
		BlockedBy:    blocking,
		BlockedCount: 1,
		Labels:       &labels,
		DuplicateOf:  dup,
		Metadata:     map[string]any{"k": "v"},
		Properties:   map[string]any{},
	}

	// Compare normalized JSON values so map key ordering and numeric Go types
	// do not hide a real shape difference against encoding/json.
	normalizeJSON := func(v any) any {
		t.Helper()
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		var out any
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		return out
	}
	wantDetail := normalizeJSON(resp)
	gotDetail := normalizeJSON(projectIssueDetailPayload(resp, false, nil, false))
	if !reflect.DeepEqual(gotDetail, wantDetail) {
		t.Fatalf("non-agent detail projection changed the response\n got: %#v\nwant: %#v", gotDetail, wantDetail)
	}

	gotList := projectIssueListPayloads([]IssueResponse{resp}, false, nil, nil)
	if len(gotList) != 1 || !reflect.DeepEqual(normalizeJSON(gotList[0]), wantDetail) {
		t.Fatalf("non-agent list projection changed the response\n got: %#v\nwant: %#v", normalizeJSON(gotList), wantDetail)
	}
}

func TestCapSourceContextAddedComments(t *testing.T) {
	makeDetails := func(count, contentLen int) *sourceContextChangeDetails {
		comments := make([]service.SourceContextCommentSnapshot, 0, count)
		for i := 0; i < count; i++ {
			comments = append(comments, service.SourceContextCommentSnapshot{ID: string(rune('a' + i)), Content: strings.Repeat("x", contentLen)})
		}
		return &sourceContextChangeDetails{AddedComments: comments}
	}

	under := makeDetails(2, 10)
	capSourceContextAddedComments(under, 100)
	if under.AddedCommentsTruncated || len(under.AddedComments) != 2 {
		t.Fatalf("under-budget added comments changed: %+v", under)
	}

	over := makeDetails(5, 10)
	capSourceContextAddedComments(over, 25)
	if !over.AddedCommentsTruncated {
		t.Fatal("over-budget added comments not marked truncated")
	}
	used := 0
	for _, c := range over.AddedComments {
		used += len(c.Content)
	}
	if used > 25+3 {
		t.Fatalf("added comment content = %d bytes, want within budget", used)
	}
	if len(over.AddedComments) == 0 || len(over.AddedComments) > 3 {
		t.Fatalf("kept %d added comments, want a clipped prefix", len(over.AddedComments))
	}
}
