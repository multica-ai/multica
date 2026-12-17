package publicmcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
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
	headerNextBefore        = "X-Multica-Next-Before"
	headerNextBeforeID      = "X-Multica-Next-Before-Id"
	headerCommentsTruncated = "X-Comments-Truncated"
)

const contentOfDescription = "description"

// issueCursor is get_issue's next_cursor. A page is cut from one backend
// window: the whole list of thread summaries, or in thread mode the replies
// older than the backend cursor Before/BeforeID (the newest replies when
// unset). After is the oldest comment of that window already returned, so the
// next page continues right below it. Positions are comment IDs, not
// timestamps, because the API reports created_at to the second only.
type issueCursor struct {
	Thread   string `json:"thread,omitempty"`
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
	if c.Thread != threadID {
		return nil, fmt.Errorf("cursor was returned for a different thread_id; pass the same thread_id as the call that returned it")
	}
	return &c, nil
}

func (s *Service) handleGetIssue(ctx context.Context, cc *callContext, ws workspaceSummary, args map[string]any) (any, error) {
	issueRef := strings.TrimSpace(stringArg(args, "issue"))
	if issueRef == "" {
		return nil, fmt.Errorf("issue is required")
	}
	if contentOf := strings.TrimSpace(stringArg(args, "content_of")); contentOf != "" {
		return s.readIssueContent(ctx, cc, ws, issueRef, contentOf, intArg(args, "offset", 0))
	}
	includeComments := boolArg(args, "include_comments", true)
	threadID := strings.TrimSpace(stringArg(args, "thread_id"))
	commentLimit := clampInt(intArg(args, "comment_limit", 20), 1, 50)
	cursor, err := decodeIssueCursor(stringArg(args, "cursor"), threadID)
	if err != nil {
		return nil, err
	}
	if cursor != nil && !includeComments {
		return nil, fmt.Errorf("cursor pages through comments; it cannot be combined with include_comments=false")
	}

	// The first page carries the issue and its pins; later pages only the
	// comments, so every page makes progress through the discussion.
	firstPage := cursor == nil
	issue, pinned, err := s.fetchIssue(ctx, cc, ws, issueRef, includeComments && firstPage)
	if err != nil {
		return nil, err
	}
	if !firstPage {
		issue = pickFields(issue, "id", "identifier", "title", "url")
	}
	page := &issuePage{
		out: map[string]any{
			"workspace": ws.Slug,
			"issue":     issue,
		},
	}
	page.preview(issue, "description", issueDescriptionPreviewBytes)
	if !includeComments {
		return page.fit()
	}

	issueID := stringVal(issue["id"])
	if issueID == "" {
		issueID = issueRef
	}
	if firstPage {
		page.out["pinned_comments"] = nonNilSlice(pinned)
		cursor = &issueCursor{Thread: threadID}
	}
	page.continued = !firstPage
	page.after = cursor.After
	if threadID != "" {
		root, replies, next, err := s.fetchThreadWindow(ctx, cc, ws, issueID, threadID, commentLimit, cursor.Before, cursor.BeforeID)
		if err != nil {
			return nil, err
		}
		page.out["thread_id"] = threadID
		page.listKey = "comments"
		if firstPage && root != nil {
			page.lead = root
			page.preview(root, "content", threadRootPreviewBytes)
		}
		if page.items, err = commentsBefore(replies, cursor.After); err != nil {
			return nil, err
		}
		if next != nil {
			next.Thread = threadID
			page.tailCursor = next.encode()
		}
		window := *cursor
		page.cursorAt = func(after string) string {
			window.After = after
			return window.encode()
		}
	} else {
		threads, truncated, err := s.fetchCommentThreads(ctx, cc, ws, issueID)
		if err != nil {
			return nil, err
		}
		page.listKey = "comment_threads"
		if page.items, err = commentsBefore(threads, cursor.After); err != nil {
			return nil, err
		}
		page.historyTruncated = truncated
		page.cursorAt = func(after string) string {
			return issueCursor{After: after}.encode()
		}
	}
	for _, c := range pinned {
		page.preview(c, "content", pinnedCommentPreviewBytes)
	}
	return page.fit()
}

// fetchIssue reads an issue and, when withPins is set, its pinned comments,
// which are reported beside the issue rather than inside it.
func (s *Service) fetchIssue(ctx context.Context, cc *callContext, ws workspaceSummary, issueRef string, withPins bool) (map[string]any, []map[string]any, error) {
	issuePath := "/api/issues/" + url.PathEscape(issueRef)
	if withPins {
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

// fetchCommentThreads reads the summary of every thread root, oldest first.
// truncated reports that the backend left out threads older than its cap.
func (s *Service) fetchCommentThreads(ctx context.Context, cc *callContext, ws workspaceSummary, issueID string) ([]map[string]any, bool, error) {
	params := url.Values{}
	params.Set("compact", "true")
	params.Set("roots_only", "true")
	params.Set("summary", "true")
	var threads []map[string]any
	header, err := s.invokeJSONHeader(ctx, cc, http.MethodGet, "/api/issues/"+url.PathEscape(issueID)+"/comments?"+params.Encode(), ws.ID, nil, nil, &threads)
	if err != nil {
		return nil, false, err
	}
	return threads, header.Get(headerCommentsTruncated) == "true", nil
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
	var next *issueCursor
	if at, id := header.Get(headerNextBefore), header.Get(headerNextBeforeID); at != "" && id != "" {
		next = &issueCursor{Before: at, BeforeID: id}
	}
	return root, replies, next, nil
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

// readIssueContent returns the issue description or one of its comments from
// a byte offset, as much as fits one result, with next_offset when more is
// left. revision lets the reader notice an edit between parts.
func (s *Service) readIssueContent(ctx context.Context, cc *callContext, ws workspaceSummary, issueRef, contentOf string, offset int) (any, error) {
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

// issuePage fits one get_issue result into maxToolResultBytes.
type issuePage struct {
	out     map[string]any
	listKey string           // comment list key in out; empty without comments
	lead    map[string]any   // thread root, listed before the replies
	items   []map[string]any // comments to page through, oldest first

	continued        bool                      // a cursor page, after the first
	after            string                    // cursor position the items start below
	cursorAt         func(after string) string // next_cursor continuing below after
	tailCursor       string                    // next_cursor once every item is returned
	historyTruncated bool                      // the backend left out the oldest threads

	cuts []textCut // texts to shorten when the result is too large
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

// fit returns the whole result when it fits, as before. Otherwise long texts
// are cut to previews and the newest comments that fit are kept in their
// original order, with next_cursor to read the older ones.
func (p *issuePage) fit() (map[string]any, error) {
	p.setList(p.items)
	p.setEnd()
	if size, err := encodedSize(p.out); err != nil || size <= maxToolResultBytes {
		return p.out, err
	}

	for _, previewBytes := range []func(textCut) int{
		func(c textCut) int { return c.preview },
		func(textCut) int { return 0 },
	} {
		for _, c := range p.cuts {
			if err := c.cut(previewBytes(c)); err != nil {
				return nil, err
			}
		}
		ok, err := p.fillNewest()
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
	return nil, fmt.Errorf("this issue's fields and pinned comments do not fit one result (%d bytes) even with texts cut; use include_comments=false", maxToolResultBytes)
}

func (p *issuePage) setList(items []map[string]any) {
	if p.listKey == "" {
		return
	}
	list := make([]map[string]any, 0, len(items)+1)
	if p.lead != nil {
		list = append(list, p.lead)
	}
	p.out[p.listKey] = append(list, items...)
}

// setEnd marks a page that returns every remaining item.
func (p *issuePage) setEnd() {
	delete(p.out, "next_cursor")
	delete(p.out, "history_truncated")
	if p.tailCursor != "" {
		p.out["next_cursor"] = p.tailCursor
	} else if p.historyTruncated {
		p.out["history_truncated"] = true
	}
}

// fillNewest keeps the newest items that fit after the envelope. The newest
// item alone may be cut to fit, so every page returns at least one comment
// when the envelope leaves room. It reports false when the envelope alone is
// too large.
func (p *issuePage) fillNewest() (bool, error) {
	p.setList(nil)
	if p.listKey != "" {
		// Size the envelope with the longest next_cursor this page can carry
		// so that only comments give way.
		p.out["next_cursor"] = p.longestCursor()
		if p.historyTruncated {
			p.out["history_truncated"] = true
		}
	}
	base, err := encodedSize(p.out)
	if err != nil || base > maxToolResultBytes {
		return false, err
	}
	room := maxToolResultBytes - base
	n := 0
	for i := len(p.items) - 1; i >= 0; i-- {
		sep := 0
		if p.lead != nil || n > 0 {
			sep = 1 // JSON array comma
		}
		size, err := encodedSize(p.items[i])
		if err != nil {
			return false, err
		}
		if sep+size <= room {
			room -= sep + size
			n++
			continue
		}
		if n == 0 {
			c := textCut{holder: p.items[i], key: "content", full: stringVal(p.items[i]["content"])}
			ok, err := c.cutToSize(room - sep)
			if err != nil {
				return false, err
			}
			if ok {
				n = 1
			}
		}
		break
	}
	kept := p.items[len(p.items)-n:]
	p.setList(kept)
	if n == len(p.items) {
		p.setEnd()
		return true, nil
	}
	if n == 0 && p.continued {
		// A cursor page has the most room any page gets; returning nothing
		// would hand back the same cursor forever.
		return false, fmt.Errorf("comment %s does not fit one result even with its content cut", stringVal(p.items[len(p.items)-1]["id"]))
	}
	delete(p.out, "history_truncated")
	oldest := p.after
	if n > 0 {
		oldest = stringVal(kept[0]["id"])
	}
	p.out["next_cursor"] = p.cursorAt(oldest)
	return true, nil
}

func (p *issuePage) longestCursor() string {
	longest := p.tailCursor
	consider := func(after string) {
		if c := p.cursorAt(after); len(c) > len(longest) {
			longest = c
		}
	}
	consider(p.after)
	for _, it := range p.items {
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
