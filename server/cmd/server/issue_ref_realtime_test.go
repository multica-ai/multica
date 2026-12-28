package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/replyaction"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const ppDeletedIssue = "00000000-0000-0000-0000-00000000dead"

// framesByMember returns each member's frame payload, failing on a workspace
// broadcast or a member reached twice.
func framesByMember(t *testing.T, fb *fakeBroadcaster) map[string]map[string]json.RawMessage {
	t.Helper()
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if len(fb.workspaceCalls) != 0 {
		t.Fatalf("broadcast to the whole workspace: %s", fb.workspaceCalls[0].msg)
	}
	out := map[string]map[string]json.RawMessage{}
	for _, c := range fb.scopeCalls {
		if c.scopeType != realtime.ScopeWorkspaceMember {
			continue
		}
		userID := strings.TrimPrefix(c.scopeID, ppWorkspace+":")
		if _, dup := out[userID]; dup {
			t.Fatalf("%s reached twice", userID)
		}
		var frame struct {
			Payload map[string]json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(c.msg, &frame); err != nil {
			t.Fatalf("decode frame: %v", err)
		}
		out[userID] = frame.Payload
	}
	return out
}

func TestRegisterListeners_DuplicateMarkReachesEachMemberAsTheyMayReadIt(t *testing.T) {
	// A public issue moves its duplicate mark from an issue in the second
	// private project to one in the first.
	fb := publishPrivateAudience(events.Event{Type: protocol.EventIssueUpdated, Payload: map[string]any{
		"issue": map[string]any{"id": ppPublicIssue, "project_id": ppPublic, "title": "public",
			"duplicate_of": map[string]any{"id": ppSecretIssue, "identifier": "SECRET-1", "title": "secret title"}},
		"duplicate_of_issue_id":        ppSecretIssue,
		"prev_duplicate_of_issue_id":   ppSecretIssue2,
		"prev_duplicate_of_identifier": "SECRET2-1",
	}})
	frames := framesByMember(t, fb)
	if len(frames) != 4 {
		t.Fatalf("delivered to %d members, want the 4 non-guest members", len(frames))
	}
	for userID, want := range map[string]struct{ next, prev bool }{
		ppMember: {next: true},
		ppOther:  {prev: true},
		ppShared: {next: true, prev: true},
		ppPlain:  {},
	} {
		p := frames[userID]
		if _, leaked := p["prev_duplicate_of_identifier"]; leaked {
			t.Errorf("%s: prev_duplicate_of_identifier reached the wire", userID)
		}
		if got := jsonString(p["duplicate_of_issue_id"]) == ppSecretIssue; got != want.next {
			t.Errorf("%s: duplicate_of_issue_id = %s, want visible=%v", userID, p["duplicate_of_issue_id"], want.next)
		}
		if got := jsonString(p["prev_duplicate_of_issue_id"]) == ppSecretIssue2; got != want.prev {
			t.Errorf("%s: prev_duplicate_of_issue_id = %s, want visible=%v", userID, p["prev_duplicate_of_issue_id"], want.prev)
		}
		issue := jsonObject(p["issue"])
		if got := jsonString(jsonObject(issue["duplicate_of"])["identifier"]) == "SECRET-1"; got != want.next {
			t.Errorf("%s: issue.duplicate_of = %s, want visible=%v", userID, issue["duplicate_of"], want.next)
		}
		if jsonString(issue["title"]) != "public" {
			t.Errorf("%s: issue = %s, want the rest kept", userID, p["issue"])
		}
	}
}

func TestRegisterListeners_DuplicateActivityReachesEachMemberAsTheyMayReadIt(t *testing.T) {
	// Through the producer the activity log uses, which leaves the details
	// whole for the fanout to project.
	activity := func(issueID, action string, details map[string]string) *fakeBroadcaster {
		body, _ := json.Marshal(details)
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
		publishActivityEvent(bus, events.Event{WorkspaceID: ppWorkspace}, db.ActivityLog{IssueID: ppUUID(issueID), Action: action, Details: body})
		return fb
	}
	details := func(p map[string]json.RawMessage) map[string]string {
		var d map[string]string
		_ = json.Unmarshal(jsonObject(p["entry"])["details"], &d)
		return d
	}

	t.Run("original in a private project", func(t *testing.T) {
		frames := framesByMember(t, activity(ppPublicIssue, "duplicate_marked",
			map[string]string{"original_id": ppSecretIssue, "original_identifier": "SECRET-1", "to": "cancelled"}))
		for userID, visible := range map[string]bool{ppMember: true, ppShared: true, ppOther: false, ppPlain: false} {
			d := details(frames[userID])
			if (d["original_identifier"] == "SECRET-1" && d["original_id"] == ppSecretIssue) != visible {
				t.Errorf("%s: details = %v, want visible=%v", userID, d, visible)
			}
			if d["to"] != "cancelled" {
				t.Errorf("%s: details = %v, want the rest kept", userID, d)
			}
		}
	})

	// Both issues in one private project: its whole audience keeps the
	// reference, so a client appending the entry shows it.
	t.Run("same private project", func(t *testing.T) {
		frames := framesByMember(t, activity(ppSecretIssue, "duplicate_added",
			map[string]string{"duplicate_id": ppSecretSibling, "duplicate_identifier": "SECRET-2"}))
		if len(frames) != 2 {
			t.Fatalf("delivered to %v, want the project's two members", frames)
		}
		for userID, p := range frames {
			if d := details(p); d["duplicate_identifier"] != "SECRET-2" {
				t.Errorf("%s: details = %v, want the reference kept", userID, d)
			}
		}
	})

	// Who could see a deleted original went with its project: nobody keeps
	// it, not even a member of every private project there is now. Everyone
	// gets the same frame, so it goes to the workspace once.
	t.Run("deleted original", func(t *testing.T) {
		p := workspaceFrame(t, activity(ppPublicIssue, "duplicate_unmarked",
			map[string]string{"original_id": ppDeletedIssue, "original_identifier": "GONE-1", "reason": "original_deleted"}))
		if d := details(p); d["original_id"] != "" || d["original_identifier"] != "" || d["reason"] != "original_deleted" {
			t.Errorf("details = %v, want the reference stripped and the reason kept", d)
		}
	})

	// On a private issue the same frame goes only to its project's members.
	t.Run("deleted original of a private issue", func(t *testing.T) {
		frames := framesByMember(t, activity(ppSecretIssue, "duplicate_unmarked",
			map[string]string{"original_id": ppDeletedIssue, "original_identifier": "GONE-1", "reason": "original_deleted"}))
		if len(frames) != 2 || frames[ppMember] == nil || frames[ppShared] == nil {
			t.Fatalf("delivered to %v, want the project's two members", frames)
		}
		for userID, p := range frames {
			if d := details(p); d["original_id"] != "" || d["original_identifier"] != "" {
				t.Errorf("%s: details = %v, want the reference stripped", userID, d)
			}
		}
	})

	t.Run("project_changed redacts private project per reader", func(t *testing.T) {
		frames := framesByMember(t, activity(ppPublicIssue, "project_changed",
			map[string]string{"from_id": ppPrivate, "from_name": "Secret Proj", "to_id": ppPublic, "to_name": "Public"}))
		for userID, visible := range map[string]bool{ppMember: true, ppShared: true, ppOther: false, ppPlain: false} {
			d := details(frames[userID])
			if (d["from_id"] == ppPrivate && d["from_name"] == "Secret Proj") != visible {
				t.Errorf("%s: from details = %v, want visible=%v", userID, d, visible)
			}
			if d["to_id"] != ppPublic || d["to_name"] != "Public" {
				t.Errorf("%s: public destination lost: %v", userID, d)
			}
		}
	})

	t.Run("parent_changed redacts private parent per reader", func(t *testing.T) {
		frames := framesByMember(t, activity(ppPublicIssue, "parent_changed",
			map[string]string{"from_id": ppSecretIssue, "from_identifier": "SECRET-1", "to_id": ppPublicIssue, "to_identifier": "PUB-1"}))
		for userID, visible := range map[string]bool{ppMember: true, ppShared: true, ppOther: false, ppPlain: false} {
			d := details(frames[userID])
			if (d["from_id"] == ppSecretIssue && d["from_identifier"] == "SECRET-1") != visible {
				t.Errorf("%s: from parent = %v, want visible=%v", userID, d, visible)
			}
			if d["to_id"] != ppPublicIssue || d["to_identifier"] != "PUB-1" {
				t.Errorf("%s: public parent lost: %v", userID, d)
			}
		}
	})

	t.Run("blocker_added redacts private blocker per reader", func(t *testing.T) {
		frames := framesByMember(t, activity(ppPublicIssue, "blocker_added",
			map[string]string{"blocker_id": ppSecretIssue, "blocker_identifier": "SECRET-1"}))
		for userID, visible := range map[string]bool{ppMember: true, ppShared: true, ppOther: false, ppPlain: false} {
			d := details(frames[userID])
			if (d["blocker_id"] == ppSecretIssue && d["blocker_identifier"] == "SECRET-1") != visible {
				t.Errorf("%s: blocker details = %v, want visible=%v", userID, d, visible)
			}
		}
	})
}

// An edit that leaves the mark alone still names the original. Every client
// already has it, or not, from its own reads, so one frame without it goes to
// the whole workspace: the original is left out of the issue, which clients
// merge as unchanged, and the unchanged ends are nulled.
func TestRegisterListeners_UnmovedDuplicateMarkKeepsOneFrame(t *testing.T) {
	fb := publishPrivateAudience(events.Event{Type: protocol.EventIssueUpdated, Payload: map[string]any{
		"issue": map[string]any{"id": ppPublicIssue, "project_id": ppPublic, "title": "renamed",
			"duplicate_of": map[string]any{"id": ppSecretIssue, "identifier": "SECRET-1", "title": "secret title"}},
		"title_changed":              true,
		"duplicate_of_issue_id":      ppSecretIssue,
		"prev_duplicate_of_issue_id": ppSecretIssue,
	}})
	if len(fb.workspaceCalls) != 1 || len(privateAudienceScopes(fb)) != 0 {
		t.Fatalf("workspace=%d scoped=%v, want one workspace broadcast", len(fb.workspaceCalls), privateAudienceScopes(fb))
	}
	msg := fb.workspaceCalls[0].msg
	if strings.Contains(string(msg), ppSecretIssue) || strings.Contains(string(msg), "SECRET-1") {
		t.Fatalf("frame names the private original: %s", msg)
	}
	var frame struct {
		Payload map[string]json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(msg, &frame); err != nil {
		t.Fatal(err)
	}
	issue := jsonObject(frame.Payload["issue"])
	if _, present := issue["duplicate_of"]; present || jsonString(issue["title"]) != "renamed" {
		t.Errorf("issue = %s, want duplicate_of left out and the rest kept", frame.Payload["issue"])
	}
	for _, key := range duplicateMarkKeys {
		if string(frame.Payload[key]) != "null" {
			t.Errorf("%s = %s, want null", key, frame.Payload[key])
		}
	}
}

// workspaceFrame returns the payload of the one workspace broadcast fb got,
// failing on anything else.
func workspaceFrame(t *testing.T, fb *fakeBroadcaster) map[string]json.RawMessage {
	t.Helper()
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if len(fb.workspaceCalls) != 1 || len(fb.scopeCalls) != 0 {
		t.Fatalf("workspace=%d scoped=%d, want one workspace broadcast", len(fb.workspaceCalls), len(fb.scopeCalls))
	}
	var frame struct {
		Payload map[string]json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(fb.workspaceCalls[0].msg, &frame); err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	return frame.Payload
}

// With no private project left, who could see a deleted original is still
// unknown: it may have sat in a private project deleted since. Its reference
// is stripped for everyone, in one frame, as the HTTP reads do.
func TestRegisterListeners_DeletedDuplicateRefIsStrippedWithoutPrivateProjects(t *testing.T) {
	publish := func(e events.Event) *fakeBroadcaster {
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{noPrivateProjects: true}))
		e.WorkspaceID = ppWorkspace
		bus.Publish(e)
		return fb
	}
	activity := func(action string, details map[string]string) *fakeBroadcaster {
		body, _ := json.Marshal(details)
		bus := events.New()
		fb := &fakeBroadcaster{}
		registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{noPrivateProjects: true}))
		publishActivityEvent(bus, events.Event{WorkspaceID: ppWorkspace}, db.ActivityLog{IssueID: ppUUID(ppPublicIssue), Action: action, Details: body})
		return fb
	}
	details := func(p map[string]json.RawMessage) map[string]string {
		var d map[string]string
		_ = json.Unmarshal(jsonObject(p["entry"])["details"], &d)
		return d
	}

	t.Run("original_deleted activity", func(t *testing.T) {
		fb := activity("duplicate_unmarked",
			map[string]string{"original_id": ppDeletedIssue, "original_identifier": "GONE-1", "reason": "original_deleted"})
		if d := details(workspaceFrame(t, fb)); d["original_id"] != "" || d["original_identifier"] != "" || d["reason"] != "original_deleted" {
			t.Errorf("details = %v, want the reference stripped and the reason kept", d)
		}
	})

	t.Run("issue:updated from the original's delete", func(t *testing.T) {
		fb := publish(events.Event{Type: protocol.EventIssueUpdated, Payload: map[string]any{
			"issue":                        map[string]any{"id": ppPublicIssue, "project_id": nil, "duplicate_of": nil},
			"duplicate_of_issue_id":        nil,
			"prev_duplicate_of_issue_id":   ppDeletedIssue,
			"prev_duplicate_of_identifier": "GONE-1",
		}})
		p := workspaceFrame(t, fb)
		if string(p["prev_duplicate_of_issue_id"]) != "null" {
			t.Errorf("prev_duplicate_of_issue_id = %s, want null", p["prev_duplicate_of_issue_id"])
		}
		if _, leaked := p["prev_duplicate_of_identifier"]; leaked {
			t.Errorf("prev_duplicate_of_identifier reached the wire")
		}
	})

	t.Run("existing original is kept", func(t *testing.T) {
		fb := activity("duplicate_marked",
			map[string]string{"original_id": ppPublicIssue, "original_identifier": "PUB-1"})
		if d := details(workspaceFrame(t, fb)); d["original_id"] != ppPublicIssue || d["original_identifier"] != "PUB-1" {
			t.Errorf("details = %v, want the reference kept", d)
		}
	})
}

func TestRegisterListeners_ReadableDuplicateMarkKeepsWorkspaceFanout(t *testing.T) {
	fb := publishPrivateAudience(events.Event{Type: protocol.EventIssueUpdated, Payload: map[string]any{
		"issue":                 map[string]any{"id": ppPublicIssue, "project_id": nil, "duplicate_of": map[string]any{"id": ppPublicIssue}},
		"duplicate_of_issue_id": ppPublicIssue,
	}})
	if len(fb.workspaceCalls) != 1 || len(privateAudienceScopes(fb)) != 0 {
		t.Fatalf("workspace=%d scoped=%v, want one workspace broadcast", len(fb.workspaceCalls), privateAudienceScopes(fb))
	}
}

// duplicateMarkMoved must not depend on another reader having decoded the
// frame first.
func TestDuplicateMarkMovedDecodesUnparsedFrame(t *testing.T) {
	for _, tc := range []struct {
		name string
		prev string
		want bool
	}{
		{"moved", ppSecretIssue2, true},
		{"unchanged", ppSecretIssue, false},
	} {
		out := testOutbound(t, events.Event{Type: protocol.EventIssueUpdated, Payload: map[string]any{
			"duplicate_of_issue_id": ppSecretIssue, "prev_duplicate_of_issue_id": tc.prev,
		}})
		if got := duplicateMarkMoved(out); got != tc.want {
			t.Errorf("%s: moved = %v, want %v", tc.name, got, tc.want)
		}
	}
	broken := &outboundEvent{Event: events.Event{Type: protocol.EventIssueUpdated}, frame: []byte(`{"payload":`)}
	if duplicateMarkMoved(broken) {
		t.Error("an unreadable frame must not report a move")
	}
}

func TestIssueRefReaders_ProjectedIssueResponse(t *testing.T) {
	ctx := context.Background()
	a := newPrivateProjectAudience(fakeAudienceQuerier{})

	readers, err := a.IssueRefReaders(ctx, testOutbound(t, events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: ppWorkspace,
		Payload: map[string]any{
			"issue":            handler.IssueResponse{ID: ppPublicIssue},
			"prev_description": func() {},
		},
	}))
	if err != nil || readers != nil {
		t.Fatalf("no-duplicate = (%v, %v), want (nil, nil)", readers, err)
	}

	// Duplicate mark referencing a private issue is still detected.
	readers, err = a.IssueRefReaders(ctx, testOutbound(t, events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: ppWorkspace,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          ppPublicIssue,
				DuplicateOf: &handler.IssueRefResponse{ID: ppSecretIssue},
			},
			"duplicate_of_issue_id": ppSecretIssue,
			"prev_description":      func() {},
		},
	}))
	if err != nil {
		t.Fatalf("duplicate err = %v", err)
	}
	if !readers[ppSecretIssue][ppMember] || !readers[ppSecretIssue][ppShared] || readers[ppSecretIssue][ppPlain] {
		t.Fatalf("duplicate readers = %v, want only ppMember and ppShared", readers)
	}
}

type countedIssue struct {
	calls int
}

func (issue *countedIssue) MarshalJSON() ([]byte, error) {
	issue.calls++
	return json.Marshal(map[string]any{"id": ppPublicIssue, "project_id": nil, "duplicate_of": map[string]string{"id": ppSecretIssue}})
}

func TestRegisterListeners_ShareOutboundIssueAcrossReaders(t *testing.T) {
	issue := &countedIssue{}
	fb := publishPrivateAudience(events.Event{Type: protocol.EventIssueUpdated, Payload: map[string]any{
		"issue": issue, "duplicate_of_issue_id": ppSecretIssue, "prev_duplicate_of_issue_id": ppSecretIssue2,
		"prev_description": func() {},
	}})
	frames := framesByMember(t, fb)
	if issue.calls != 1 || len(frames) != 4 {
		t.Fatalf("issue encoded %d times for %d members, want once for four", issue.calls, len(frames))
	}
	for _, user := range []string{ppMember, ppOther, ppShared, ppPlain} {
		p := frames[user]
		got := jsonString(jsonObject(jsonObject(p["issue"])["duplicate_of"])["id"])
		if (got == ppSecretIssue) != (user == ppMember || user == ppShared) {
			t.Errorf("unexpected original for %s: %s", user, got)
		}
	}
}

func TestRegisterListeners_CommentReplyActionsPrivateDuplicatePerReader(t *testing.T) {
	rawText := "Ready."
	mixedActions := []replyaction.Action{
		{Type: replyaction.TypeMarkDuplicate, DuplicateOfIssueID: ppSecretIssue, DuplicateOfIdentifier: "SECRET-1"},
		{Type: replyaction.TypeSetPriority, Priority: "high"},
	}
	mixedJSON, _ := json.Marshal(mixedActions)
	mixedComment := handler.CommentResponse{
		ID:               "00000000-0000-0000-0000-00000000c101",
		IssueID:          ppPublicIssue,
		AuthorType:       "agent",
		AuthorID:         "00000000-0000-0000-0000-00000000a999",
		Content:          replyaction.RenderFallback(rawText, mixedActions),
		Type:             "comment",
		ReplyActions:     mixedJSON,
		ReplyActionsText: &rawText,
	}

	for _, eventType := range []string{protocol.EventCommentCreated, protocol.EventCommentUpdated, protocol.EventCommentResolved} {
		t.Run("mixed_"+eventType, func(t *testing.T) {
			fb := publishPrivateAudience(events.Event{
				Type: eventType,
				Payload: map[string]any{
					"comment": mixedComment,
				},
			})
			frames := framesByMember(t, fb)
			if len(frames) != 4 {
				t.Fatalf("delivered to %d members, want 4", len(frames))
			}
			for _, userID := range []string{ppMember, ppShared} {
				comment := jsonObject(frames[userID]["comment"])
				if !strings.Contains(string(comment["reply_actions"]), ppSecretIssue) || !strings.Contains(jsonString(comment["content"]), "SECRET-1") {
					t.Errorf("%s (authorized) missing private duplicate ref: %s", userID, frames[userID]["comment"])
				}
			}
			for _, userID := range []string{ppOther, ppPlain} {
				comment := jsonObject(frames[userID]["comment"])
				raw := string(frames[userID]["comment"])
				if strings.Contains(raw, ppSecretIssue) || strings.Contains(raw, "SECRET-1") {
					t.Errorf("%s (unauthorized) leaked private duplicate ref: %s", userID, raw)
				}
				if !strings.Contains(string(comment["reply_actions"]), `"set_priority"`) {
					t.Errorf("%s should keep non-private set_priority action: %s", userID, raw)
				}
				if !strings.Contains(jsonString(comment["content"]), "Set priority to High") {
					t.Errorf("%s content should keep non-private fallback line: %s", userID, jsonString(comment["content"]))
				}
			}
		})
	}

	// Duplicate-only comment strips reply_actions, reply_actions_text, and
	// restores pure prose in content for unauthorized readers.
	onlyText := "Dup only."
	onlyActions := []replyaction.Action{
		{Type: replyaction.TypeMarkDuplicate, DuplicateOfIssueID: ppSecretIssue, DuplicateOfIdentifier: "SECRET-1"},
	}
	onlyJSON, _ := json.Marshal(onlyActions)
	fb := publishPrivateAudience(events.Event{
		Type: protocol.EventCommentCreated,
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:               "00000000-0000-0000-0000-00000000c102",
				IssueID:          ppPublicIssue,
				AuthorType:       "agent",
				AuthorID:         "00000000-0000-0000-0000-00000000a999",
				Content:          replyaction.RenderFallback(onlyText, onlyActions),
				Type:             "comment",
				ReplyActions:     onlyJSON,
				ReplyActionsText: &onlyText,
			},
		},
	})
	frames := framesByMember(t, fb)
	for _, userID := range []string{ppOther, ppPlain} {
		comment := jsonObject(frames[userID]["comment"])
		if _, exists := comment["reply_actions"]; exists {
			t.Errorf("%s should not receive empty reply_actions: %s", userID, frames[userID]["comment"])
		}
		if _, exists := comment["reply_actions_text"]; exists {
			t.Errorf("%s should not receive reply_actions_text: %s", userID, frames[userID]["comment"])
		}
		if got := jsonString(comment["content"]); got != onlyText {
			t.Errorf("%s content = %q, want %q", userID, got, onlyText)
		}
	}
}

func BenchmarkRealtimeAudience(b *testing.B) {
	body := strings.Repeat("x", 64<<10)
	for _, e := range []events.Event{
		{Type: protocol.EventIssueUpdated, WorkspaceID: ppWorkspace, Payload: map[string]any{
			"issue": map[string]any{"id": ppPublicIssue, "project_id": nil, "description": body}, "prev_description": body}},
		{Type: protocol.EventTaskMessage, WorkspaceID: ppWorkspace, IssueProjectKnown: true, IssueProjectID: ppPrivate,
			Payload: map[string]any{"issue_id": ppSecretIssue, "task_id": ppSecretTask, "content": body}},
	} {
		b.Run(e.Type, func(b *testing.B) {
			bus := events.New()
			fb := &fakeBroadcaster{}
			registerListeners(bus, fb, newPrivateProjectAudience(fakeAudienceQuerier{}))
			b.ReportAllocs()
			for b.Loop() {
				bus.Publish(e)
				fb.workspaceCalls = fb.workspaceCalls[:0]
				fb.scopeCalls = fb.scopeCalls[:0]
			}
		})
	}
}
