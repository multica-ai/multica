package publicmcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// When a get_issue result is larger than maxToolResultBytes, long texts are
// cut to these previews first so the newest comments still get room. Room
// left over after the comments goes back to the texts, description first.
// The rest of any cut text is read with content_of + offset.
const (
	issueDescriptionPreviewBytes = 8_000
	threadRootPreviewBytes       = 4_000
	pinnedCommentPreviewBytes    = 1_000
)

// Paging headers of the backend comment list.
const (
	headerNextBefore   = "X-Multica-Next-Before"
	headerNextBeforeID = "X-Multica-Next-Before-Id"
)

const contentOfDescription = "description"

// A typical 60 KB result holds fewer than 100 thread summaries. Read a
// little ahead without materializing the entire 2,000-root API window.
const issueRootWindow = 128

// issueCursor is get_issue's next_cursor or pinned_next_cursor. A comment
// page is cut from one backend window: a bounded list of thread
// summaries, or in thread mode Limit replies, older than the backend cursor
// Before/BeforeID (the newest when unset). After is the oldest comment of that
// window already returned, so the next page continues right below it.
// A root page can seek directly by its exact (time, ID) key. Older cursors
// and reply pages use After within the window. Pinned cursors use After
// within the full list of pinned comments.
type issueCursor struct {
	Pinned   bool   `json:"pinned,omitempty"`
	Thread   string `json:"thread,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Before   string `json:"before,omitempty"`
	BeforeID string `json:"before_id,omitempty"`
	After    string `json:"after,omitempty"`
}

func (c issueCursor) encode() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeIssueCursor(s, threadID string) (*issueCursor, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	var c issueCursor
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		return nil, fmt.Errorf("cursor is not a next_cursor returned by get_issue")
	}
	if !c.Pinned && c.Thread != threadID {
		return nil, fmt.Errorf("cursor was returned for a different thread_id; pass the same thread_id as the call that returned it")
	}
	return &c, nil
}

// The issue detail endpoint validates field names. Check the array here so
// an empty or malformed selection never becomes an unrestricted read.
func issueFieldsArg(args map[string]any) ([]string, error) {
	for _, key := range []string{"include_description", "include_pinned"} {
		if v, ok := args[key]; ok {
			if _, valid := v.(bool); !valid {
				return nil, fmt.Errorf("%s must be a boolean", key)
			}
		}
	}
	raw, present := args["fields"]
	if !present {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil, fmt.Errorf("fields must be a non-empty array of issue field names")
	}
	includeDescription := boolArg(args, "include_description", true)
	fields := make([]string, 0, len(items))
	for _, item := range items {
		key := strings.TrimSpace(stringVal(item))
		if key == "" || strings.Contains(key, ",") {
			return nil, fmt.Errorf("each entry in fields must be a single issue field name")
		}
		if key == "pinned_comments" {
			return nil, fmt.Errorf("use include_pinned to request pinned comments")
		}
		if key != "description" || includeDescription {
			fields = append(fields, key)
		}
	}
	return fields, nil
}

func (s *Service) handleGetIssue(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	issueRef := strings.TrimSpace(stringArg(args, "issue"))
	if issueRef == "" {
		return nil, fmt.Errorf("issue is required")
	}
	if contentOf := strings.TrimSpace(stringArg(args, "content_of")); contentOf != "" {
		return s.readIssueContent(ctx, cc, ws, issueRef, contentOf, intArg(args, "offset", 0), strings.TrimSpace(stringArg(args, "digest")))
	}
	fields, err := issueFieldsArg(args)
	if err != nil {
		return nil, err
	}
	threadID := strings.TrimSpace(stringArg(args, "thread_id"))
	commentLimit := clampInt(intArg(args, "comment_limit", 20), 1, 50)
	cursor, err := decodeIssueCursor(stringArg(args, "cursor"), threadID)
	if err != nil {
		return nil, err
	}
	firstPage := cursor == nil
	pinnedPage := cursor != nil && cursor.Pinned
	includeComments := boolArg(args, "include_comments", fields == nil || threadID != "" || !firstPage)
	includePinned := boolArg(args, "include_pinned", includeComments && (fields == nil || pinnedPage))
	if pinnedPage && !includePinned {
		return nil, fmt.Errorf("set include_pinned=true to continue a pinned comment cursor")
	}
	if !firstPage && !pinnedPage && !includeComments {
		return nil, fmt.Errorf("cursor pages through comments; it cannot be combined with include_comments=false")
	}

	// A cursor page carries only the list it continues, so every page makes progress.
	issue, pinned, err := s.fetchIssue(ctx, cc, ws, issueRef, includePinned && (firstPage || pinnedPage), fields...)
	if err != nil {
		return nil, err
	}
	issueID := stringVal(issue["id"])
	if issueID == "" {
		issueID = issueRef
	}
	if !firstPage {
		issue = pickFields(issue, "id", "identifier", "title", "url")
	}
	if fields != nil {
		cc.issueForLog = issue
		selected := make(map[string]any)
		for _, key := range fields {
			if value, ok := issue[key]; ok {
				selected[key] = value
			}
		}
		issue = selected
	} else if !boolArg(args, "include_description", true) {
		delete(issue, "description")
	}
	page := &issuePage{
		out: map[string]any{
			"workspace": ws.Slug,
			"issue":     issue,
		},
		issue:     issue,
		continued: !firstPage,
	}
	page.preview(issue, "description", issueDescriptionPreviewBytes)
	if pinnedPage {
		pins, err := commentsBefore(pinned, cursor.After)
		if err != nil {
			return nil, err
		}
		page.lists = []*pagedList{newPinnedList(pins, cursor.After)}
		return page.fit()
	}
	if firstPage && includePinned {
		pins := newPinnedList(pinned, "")
		pins.caps = pinnedListCaps
		page.lists = append(page.lists, pins)
		for _, c := range pinned {
			page.preview(c, "content", pinnedCommentPreviewBytes)
		}
	}
	if !includeComments {
		return page.fit()
	}
	if firstPage {
		cursor = &issueCursor{Thread: threadID}
	}
	window := *cursor
	var rootTimes map[string]string
	comments := &pagedList{
		nextKey: "next_cursor",
		after:   cursor.After,
		cursorAt: func(after string) string {
			if at := rootTimes[after]; at != "" {
				return issueCursor{Before: at, BeforeID: after}.encode()
			}
			window.After = after
			return window.encode()
		},
	}
	var replies []map[string]any
	var next *issueCursor
	if threadID != "" {
		// Later pages keep the window size of the first, whatever they pass.
		if cursor.Limit > 0 {
			commentLimit = cursor.Limit
		}
		window.Limit = commentLimit
		var root map[string]any
		root, replies, next, err = s.fetchThreadWindow(ctx, cc, ws, issueID, threadID, commentLimit, cursor.Before, cursor.BeforeID)
		if err != nil {
			return nil, err
		}
		page.out["thread_id"] = threadID
		comments.key = "comments"
		if firstPage && root != nil {
			comments.lead = root
			page.preview(root, "content", threadRootPreviewBytes)
		}
	} else {
		// Old cursors name an item inside a full backend window. Replay that
		// window so a previous cursor beyond the new limit still resolves.
		limit := issueRootWindow
		if cursor.After != "" {
			limit = 0
		}
		replies, next, err = s.fetchCommentThreads(ctx, cc, ws, issueID, cursor.Before, cursor.BeforeID, limit)
		if err != nil {
			return nil, err
		}
		// The public created_at loses subsecond precision. Keep the exact
		// key for seeking without exposing it on each summary.
		rootTimes = make(map[string]string, len(replies))
		for _, row := range replies {
			rootTimes[stringVal(row["id"])] = stringVal(row["root_cursor_at"])
			delete(row, "root_cursor_at")
		}
		comments.key = "comment_threads"
	}
	if comments.items, err = commentsBefore(replies, cursor.After); err != nil {
		return nil, err
	}
	if next != nil {
		next.Thread, next.Limit = window.Thread, window.Limit
		comments.tailCursor = next.encode()
	}
	page.lists = append(page.lists, comments)
	return page.fit()
}

// fetchIssue reads an issue and, when withPins is set, its pinned comments,
// which are reported beside the issue. A nil selection reads the full
// issue. An empty selection can result from excluding the only field.
func (s *Service) fetchIssue(ctx context.Context, cc *callContext, ws workspaceSummary, issueRef string, withPins bool, fields ...string) (map[string]any, []map[string]any, error) {
	issuePath := "/api/issues/" + url.PathEscape(issueRef)
	if fields != nil {
		// Keep both IDs for the audit log, comment reads and the MCP URL.
		keys := []string{"id", "identifier"}
		for _, field := range fields {
			if field != "id" && field != "identifier" && field != "url" {
				keys = append(keys, field)
			}
		}
		if withPins {
			keys = append(keys, "pinned_comments")
		}
		issuePath += "?fields=" + url.QueryEscape(strings.Join(keys, ","))
	} else if withPins {
		// One issue read brings the pins along instead of a second
		// authorized lookup of the same issue (MUL-11318).
		issuePath += "?include=pinned_comments"
	}
	var issue map[string]any
	if err := s.invokeJSON(ctx, cc, http.MethodGet, issuePath, ws.ID, nil, nil, &issue); err != nil {
		return nil, nil, err
	}
	var pinned []map[string]any
	if raw, ok := issue["pinned_comments"].([]any); ok {
		for _, c := range raw {
			if m, ok := c.(map[string]any); ok {
				pinned = append(pinned, m)
			}
		}
	}
	delete(issue, "pinned_comments")
	if u := s.issueURL(ws.Slug, stringVal(issue["identifier"])); u != "" {
		issue["url"] = u
	}
	return issue, pinned, nil
}

// fetchCommentThreads reads the summaries of the newest thread roots older
// than the backend cursor before/beforeID (the newest overall when unset), up
// to limit roots, oldest first. Zero uses the backend cap. next points to
// the remaining roots, or is nil on the last page.
func (s *Service) fetchCommentThreads(ctx context.Context, cc *callContext, ws workspaceSummary, issueID, before, beforeID string, limit int) ([]map[string]any, *issueCursor, error) {
	params := url.Values{}
	params.Set("compact", "true")
	params.Set("roots_only", "true")
	if limit > 0 {
		params.Set("root_limit", strconv.Itoa(limit))
	}
	params.Set("summary", "true")
	if before != "" {
		params.Set("before", before)
		params.Set("before_id", beforeID)
	}
	var threads []map[string]any
	header, err := s.invokeJSONHeader(ctx, cc, http.MethodGet, "/api/issues/"+url.PathEscape(issueID)+"/comments?"+params.Encode(), ws.ID, nil, nil, &threads)
	if err != nil {
		return nil, nil, err
	}
	return threads, backendCursor(header), nil
}

// fetchThreadWindow reads a thread's root and its newest limit replies older
// than the backend cursor before/beforeID (the newest overall when unset),
// oldest first. next is the backend cursor of the window below, nil when no
// older reply is left.
func (s *Service) fetchThreadWindow(ctx context.Context, cc *callContext, ws workspaceSummary, issueID, threadID string, limit int, before, beforeID string) (map[string]any, []map[string]any, *issueCursor, error) {
	params := url.Values{}
	params.Set("compact", "true")
	params.Set("thread", threadID)
	params.Set("tail", strconv.Itoa(limit))
	if before != "" {
		params.Set("before", before)
		params.Set("before_id", beforeID)
	}
	var comments []map[string]any
	header, err := s.invokeJSONHeader(ctx, cc, http.MethodGet, "/api/issues/"+url.PathEscape(issueID)+"/comments?"+params.Encode(), ws.ID, nil, nil, &comments)
	if err != nil {
		return nil, nil, nil, err
	}
	var root map[string]any
	replies := make([]map[string]any, 0, len(comments))
	for _, c := range comments {
		if root == nil && c["parent_id"] == nil {
			root = c
			continue
		}
		replies = append(replies, c)
	}
	return root, replies, backendCursor(header), nil
}

func backendCursor(header http.Header) *issueCursor {
	at, id := header.Get(headerNextBefore), header.Get(headerNextBeforeID)
	if at == "" || id == "" {
		return nil
	}
	return &issueCursor{Before: at, BeforeID: id}
}

// commentsBefore returns the comments older than the one with ID after; all
// of them when after is empty.
func commentsBefore(comments []map[string]any, after string) ([]map[string]any, error) {
	if after == "" {
		return comments, nil
	}
	for i, c := range comments {
		if stringVal(c["id"]) == after {
			return comments[:i], nil
		}
	}
	return nil, fmt.Errorf("the comment this cursor continues from no longer exists; read again without cursor")
}

// readIssueContent returns the issue description, another issue field left
// out of a result (as JSON), or one of the issue's comments from a byte
// offset, as much as fits one result, with next_offset when more is left.
// revision lets the reader notice an edit between parts. An issue field can
// change while the issue revision does not (source_context reflects its
// source), so a field read also returns the digest of the whole field, and a
// later part must pass it back: a changed field fails instead of joining two
// versions.
func (s *Service) readIssueContent(ctx context.Context, cc *callContext, ws workspaceSummary, issueRef, contentOf string, offset int, digest string) (any, error) {
	issue, _, err := s.fetchIssue(ctx, cc, ws, issueRef, false)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"workspace":  ws.Slug,
		"issue":      pickFields(issue, "id", "identifier", "title", "url"),
		"content_of": contentOf,
	}
	var content string
	if contentOf == contentOfDescription {
		content = stringVal(issue["description"])
		out["revision"] = issue["description_revision"]
	} else if field, ok := issue[contentOf]; ok {
		raw, err := marshalToolJSON(field)
		if err != nil {
			return nil, err
		}
		content = string(raw)
		out["revision"] = issue["revision"]
		sum := sha256.Sum256(raw)
		out["digest"] = hex.EncodeToString(sum[:8])
		if offset > 0 && digest != out["digest"] {
			if digest == "" {
				return nil, fmt.Errorf("reading %s from an offset needs the digest returned with its first part", contentOf)
			}
			return nil, fmt.Errorf("%s changed since the part with digest %s; read it again from offset 0", contentOf, digest)
		}
	} else {
		issueID := stringVal(issue["id"])
		if issueID == "" {
			issueID = issueRef
		}
		var comment map[string]any
		if err := s.invokeJSON(ctx, cc, http.MethodGet, "/api/issues/"+url.PathEscape(issueID)+"/comments/"+url.PathEscape(contentOf), ws.ID, nil, nil, &comment); err != nil {
			return nil, err
		}
		content = stringVal(comment["content"])
		out["revision"] = comment["revision"]
	}
	if offset < 0 || offset > len(content) {
		return nil, fmt.Errorf("offset %d is outside the content (%d bytes)", offset, len(content))
	}
	if err := fillContentPart(out, out, "content", content, offset); err != nil {
		return nil, err
	}
	return out, nil
}

// fitLevels are the steps fit takes, in order, when a result is too large:
// long texts are cut to their previews, then to nothing; issue fields larger
// than fieldBytes are left out, to be read with content_of.
var fitLevels = []struct {
	preview    bool
	fieldBytes int
}{
	{preview: true, fieldBytes: 4_000},
	{preview: false, fieldBytes: 500},
}

// pinnedListCaps bound the room the pinned comments take on the first page at
// each fit level, so the latest discussion still shows beside them.
var pinnedListCaps = []int{maxToolResultBytes / 3, maxToolResultBytes / 6}

// Issue fields that are never left out.
var keptIssueFields = map[string]bool{
	"id": true, "identifier": true, "title": true, "url": true, "description": true,
}

// issuePage fits one get_issue result into maxToolResultBytes.
type issuePage struct {
	out       map[string]any
	issue     map[string]any
	lists     []*pagedList // filled in order: pinned comments, then comments
	continued bool         // a cursor page, after the first
	cuts      []textCut    // texts to shorten when the result is too large
}

// pagedList is one list in the result that pages newest first.
type pagedList struct {
	key, nextKey string
	lead         map[string]any   // thread root, listed before the replies
	items        []map[string]any // to page through, oldest first
	after        string           // cursor position the items start below
	cursorAt     func(after string) string
	tailCursor   string // next cursor once every item is returned
	caps         []int  // room cap per fit level on the first page
}

func newPinnedList(pins []map[string]any, after string) *pagedList {
	return &pagedList{
		key:     "pinned_comments",
		nextKey: "pinned_next_cursor",
		items:   pins,
		after:   after,
		cursorAt: func(after string) string {
			return issueCursor{Pinned: true, After: after}.encode()
		},
	}
}

// textCut is a text field that may be cut, with its full value.
type textCut struct {
	holder  map[string]any
	key     string
	full    string
	preview int
}

func (p *issuePage) preview(holder map[string]any, key string, maxBytes int) {
	if full := stringVal(holder[key]); full != "" {
		p.cuts = append(p.cuts, textCut{holder: holder, key: key, full: full, preview: maxBytes})
	}
}

// fit returns the whole result when it fits, as before. Otherwise it takes
// the fitLevels in turn: long texts are cut, large issue fields left out, and
// each list keeps its newest items that fit in their original order, with a
// cursor to read the older ones.
func (p *issuePage) fit() (map[string]any, error) {
	for _, l := range p.lists {
		l.set(p.out, len(l.items), "")
	}
	if size, err := encodedSize(p.out); err != nil || size <= maxToolResultBytes {
		return p.out, err
	}

	for level, lv := range fitLevels {
		for _, c := range p.cuts {
			size := 0
			if lv.preview {
				size = c.preview
			}
			if err := c.cut(size); err != nil {
				return nil, err
			}
		}
		if err := p.omitIssueFields(lv.fieldBytes); err != nil {
			return nil, err
		}
		ok, err := p.fillLists(level)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if err := p.growCuts(); err != nil {
			return nil, err
		}
		size, err := encodedSize(p.out)
		if err != nil {
			return nil, err
		}
		if size > maxToolResultBytes {
			return nil, fmt.Errorf("get_issue result is %d bytes after paging, over the %d-byte limit", size, maxToolResultBytes)
		}
		return p.out, nil
	}
	return nil, fmt.Errorf("this issue's fields do not fit one result (%d bytes) even with long fields left out", maxToolResultBytes)
}

// omitIssueFields leaves out the issue fields whose JSON is larger than
// maxBytes and lists them in omitted_issue_fields; content_of reads them.
func (p *issuePage) omitIssueFields(maxBytes int) error {
	omitted, _ := p.out["omitted_issue_fields"].([]string)
	for key, value := range p.issue {
		if keptIssueFields[key] {
			continue
		}
		size, err := encodedSize(value)
		if err != nil {
			return err
		}
		if size > maxBytes {
			delete(p.issue, key)
			omitted = append(omitted, key)
		}
	}
	if len(omitted) > 0 {
		sort.Strings(omitted)
		p.out["omitted_issue_fields"] = omitted
	}
	return nil
}

// fillLists fills each list with its newest items in the room left by the
// rest of the result. It reports false when not even the lists' envelope
// fits.
func (p *issuePage) fillLists(level int) (bool, error) {
	for _, l := range p.lists {
		// Size the envelope with the longest cursor each list can carry so
		// that only list items give way.
		l.set(p.out, 0, l.longestCursor())
	}
	base, err := encodedSize(p.out)
	if err != nil || base > maxToolResultBytes {
		return false, err
	}
	room := maxToolResultBytes - base
	for _, l := range p.lists {
		budget := room
		if !p.continued && level < len(l.caps) && l.caps[level] < budget {
			budget = l.caps[level]
		}
		used, err := l.fillNewest(p.out, budget, p.continued)
		if err != nil {
			return false, err
		}
		room -= used
	}
	return true, nil
}

// set puts the lead and the newest n items into out, with cursor as the next
// cursor; an empty cursor means the one for what is left below the items.
func (l *pagedList) set(out map[string]any, n int, cursor string) {
	kept := l.items[len(l.items)-n:]
	list := make([]map[string]any, 0, len(kept)+1)
	if l.lead != nil {
		list = append(list, l.lead)
	}
	out[l.key] = append(list, kept...)
	if cursor == "" {
		switch {
		case n == len(l.items):
			cursor = l.tailCursor
		case n > 0:
			cursor = l.cursorAt(stringVal(kept[0]["id"]))
		default:
			cursor = l.cursorAt(l.after)
		}
	}
	if cursor == "" {
		delete(out, l.nextKey)
	} else {
		out[l.nextKey] = cursor
	}
}

// fillNewest keeps the newest items that fit budget bytes and returns the
// bytes they take. The newest item alone may be cut to fit, so a list
// returns at least one item when budget leaves room for its fields. A page
// that must make progress fails rather than return nothing.
func (l *pagedList) fillNewest(out map[string]any, budget int, mustProgress bool) (int, error) {
	used, n := 0, 0
	for i := len(l.items) - 1; i >= 0; i-- {
		sep := 0
		if l.lead != nil || n > 0 {
			sep = 1 // JSON array comma
		}
		size, err := encodedSize(l.items[i])
		if err != nil {
			return 0, err
		}
		if used+sep+size <= budget {
			used += sep + size
			n++
			continue
		}
		if n == 0 {
			c := textCut{holder: l.items[i], key: "content", full: stringVal(l.items[i]["content"])}
			ok, err := c.cutToSize(budget - sep)
			if err != nil {
				return 0, err
			}
			if ok {
				size, err := encodedSize(l.items[i])
				if err != nil {
					return 0, err
				}
				used, n = sep+size, 1
			}
		}
		break
	}
	if n == 0 && len(l.items) > 0 && mustProgress {
		// A cursor page has the most room any page gets; returning nothing
		// would hand back the same cursor forever.
		return 0, fmt.Errorf("comment %s does not fit one result even with its content cut", stringVal(l.items[len(l.items)-1]["id"]))
	}
	l.set(out, n, "")
	return used, nil
}

func (l *pagedList) longestCursor() string {
	longest := l.tailCursor
	consider := func(after string) {
		if c := l.cursorAt(after); len(c) > len(longest) {
			longest = c
		}
	}
	consider(l.after)
	for _, it := range l.items {
		consider(stringVal(it["id"]))
	}
	return longest
}

// growCuts gives the room left in the result back to the cut texts, in the
// order they were registered.
func (p *issuePage) growCuts() error {
	for _, c := range p.cuts {
		if _, cut := c.holder[c.key+"_next_offset"]; !cut {
			continue
		}
		size, err := encodedSize(p.out)
		if err != nil {
			return err
		}
		own, err := encodedSize(c.holder)
		if err != nil {
			return err
		}
		if _, err := c.cutToSize(own + maxToolResultBytes - size); err != nil {
			return err
		}
	}
	return nil
}

// cut shortens the text to at most maxBytes of JSON-encoded content and sets
// <key>_next_offset to where it stops; a text that already fits is left whole.
func (c textCut) cut(maxBytes int) error {
	c.restore()
	end, err := fittingContentEnd(c.full, 0, maxBytes)
	if err != nil || end == len(c.full) {
		return err
	}
	c.holder[c.key] = c.full[:end]
	c.holder[c.key+"_next_offset"] = end
	return nil
}

// cutToSize cuts the text so that its holder, JSON-encoded, takes at most
// size bytes. It reports false, leaving the text whole, when not even an
// empty start fits.
func (c textCut) cutToSize(size int) (bool, error) {
	c.restore()
	if whole, err := encodedSize(c.holder); err != nil || whole <= size {
		return err == nil, err
	}
	// Reserve the largest offset so the digits cannot push the holder over.
	c.holder[c.key] = ""
	c.holder[c.key+"_next_offset"] = len(c.full)
	base, err := encodedSize(c.holder)
	if err != nil || base > size {
		c.restore()
		return false, err
	}
	end, err := fittingContentEnd(c.full, 0, size-base)
	if err != nil {
		return false, err
	}
	c.holder[c.key] = c.full[:end]
	c.holder[c.key+"_next_offset"] = end
	return true, nil
}

func (c textCut) restore() {
	c.holder[c.key] = c.full
	delete(c.holder, c.key+"_next_offset")
}

func encodedSize(v any) (int, error) {
	b, err := marshalToolJSON(v)
	return len(b), err
}
