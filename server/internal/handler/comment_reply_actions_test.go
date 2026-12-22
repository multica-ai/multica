package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/replyaction"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCommentReplyActionsCreateAndTimeline(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	// Create another issue in the same workspace to reference as duplicate target.
	dupTargetID := createTestIssue(t, "Original issue", "todo", "none")

	comment := postAgentComment(t, f.issueID, f.agentID, f.taskID, map[string]any{
		"content":   "Merged PR #412; ready to close or mark duplicate.",
		"parent_id": f.triggerID,
		"reply_actions": []map[string]any{
			{"type": replyaction.TypeSetStatus, "status": "done"},
			{"type": replyaction.TypeMarkDuplicate, "duplicate_of_issue_id": dupTargetID},
			{"type": replyaction.TypeResolveThread},
		},
	})
	if len(comment.ReplyActions) == 0 {
		t.Fatalf("expected reply_actions in CreateComment response")
	}

	var stored []replyaction.Action
	if err := json.Unmarshal(comment.ReplyActions, &stored); err != nil {
		t.Fatalf("decode reply_actions: %v", err)
	}
	if len(stored) != 3 {
		t.Fatalf("got %d actions, want 3", len(stored))
	}
	if stored[0].Type != replyaction.TypeSetStatus || stored[0].Status != "done" {
		t.Fatalf("action[0] = %+v", stored[0])
	}
	if stored[1].Type != replyaction.TypeMarkDuplicate || stored[1].DuplicateOfIssueID != dupTargetID || !strings.Contains(stored[1].DuplicateOfIdentifier, "-") {
		t.Fatalf("expected hydrated duplicate_of_identifier, got %+v", stored[1])
	}
	if stored[2].Type != replyaction.TypeResolveThread {
		t.Fatalf("action[2] = %+v", stored[2])
	}

	// Timeline endpoint must include the same reply_actions payload.
	req := newRequest(http.MethodGet, "/api/issues/"+f.issueID+"/timeline", nil)
	var entries []TimelineEntry
	testutil.Call(t, testHandler.ListTimeline, withURLParam(req, "id", f.issueID)).Want(http.StatusOK).JSON(&entries)

	found := false
	for _, entry := range entries {
		if entry.ID == comment.ID {
			found = true
			if len(entry.ReplyActions) == 0 {
				t.Fatalf("timeline entry missing reply_actions")
			}
		}
	}
	if !found {
		t.Fatalf("comment %s not found in timeline", comment.ID)
	}
}

func TestCommentReplyActionsForbiddenForMembers(t *testing.T) {
	issueID := createTestIssue(t, "Member forgery test", "in_progress", "none")
	req := newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content": "Trying to forge an action bar",
		"reply_actions": []map[string]any{
			{"type": replyaction.TypeSetStatus, "status": "done"},
		},
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", issueID)).Want(http.StatusForbidden)
}

func TestCommentReplyActionsRejectInvalidTargets(t *testing.T) {
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, f.issueID)

	postRaw := func(actions []map[string]any) *testutil.Response {
		req := newRequest(http.MethodPost, "/api/issues/"+f.issueID+"/comments", map[string]any{
			"content":       "Body",
			"parent_id":     f.triggerID,
			"reply_actions": actions,
		})
		req.Header.Set("X-Agent-ID", f.agentID)
		req.Header.Set("X-Task-ID", f.taskID)
		return testutil.Call(t, testHandler.CreateComment, withURLParam(req, "id", f.issueID))
	}

	// Self-duplicate rejected.
	postRaw([]map[string]any{
		{"type": replyaction.TypeMarkDuplicate, "duplicate_of_issue_id": f.issueID},
	}).Want(http.StatusBadRequest)

	// Unknown status rejected.
	postRaw([]map[string]any{
		{"type": replyaction.TypeSetStatus, "status": "nonexistent_status_key"},
	}).Want(http.StatusBadRequest)

	// Valid assign & priority accepted, with readable fallback summary in content
	// and original prose preserved in reply_actions_text.
	var created CommentResponse
	postRaw([]map[string]any{
		{"type": replyaction.TypeAssign, "assignee_type": "member", "assignee_id": testUserID},
		{"type": replyaction.TypeSetPriority, "priority": "high"},
	}).Want(http.StatusCreated).JSON(&created)
	if created.ReplyActionsText == nil || *created.ReplyActionsText != "Body" {
		t.Fatalf("expected reply_actions_text = %q, got %v", "Body", created.ReplyActionsText)
	}
	if !strings.Contains(created.Content, "Body") || !strings.Contains(created.Content, "Set priority to High") {
		t.Fatalf("expected readable fallback summary in content, got %q", created.Content)
	}
}

func TestCommentReplyActionsPrivateDuplicateFilteringAndRevocation(t *testing.T) {
	pp := newPrivateProjectFixture(t)

	// Attach a running agent task on the public issue owned by testUserID
	// (who is a member of the private project, so creating the action succeeds).
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, pp.publicIssue)
	// Point the running task's issue_id at pp.publicIssue and create a trigger comment there.
	triggerID := dbfx.Comment(t, pp.publicIssue, "trigger comment")
	dbfx.Exec(t, `UPDATE agent_task_queue SET issue_id = $1, trigger_comment_id = $2 WHERE id = $3`, pp.publicIssue, triggerID, f.taskID)

	mixed := postAgentComment(t, pp.publicIssue, f.agentID, f.taskID, map[string]any{
		"content":   "Ready.",
		"parent_id": triggerID,
		"reply_actions": []map[string]any{
			{"type": replyaction.TypeMarkDuplicate, "duplicate_of_issue_id": pp.secretIssue},
			{"type": replyaction.TypeSetPriority, "priority": "high"},
		},
	})
	dupOnly := postAgentComment(t, pp.publicIssue, f.agentID, f.taskID, map[string]any{
		"content":   "Dup only.",
		"parent_id": triggerID,
		"reply_actions": []map[string]any{
			{"type": replyaction.TypeMarkDuplicate, "duplicate_of_issue_id": pp.secretIssue},
		},
	})

	var mixedActions []replyaction.Action
	if err := json.Unmarshal(mixed.ReplyActions, &mixedActions); err != nil || len(mixedActions) != 2 {
		t.Fatalf("expected 2 actions on mixed response, got %s (%v)", mixed.ReplyActions, err)
	}
	secretIdentifier := mixedActions[0].DuplicateOfIdentifier
	if secretIdentifier == "" {
		t.Fatalf("expected hydrated secret identifier on mixed action")
	}

	assertReaderView := func(label, userID string, canSeeSecret bool) {
		t.Helper()

		// 1. ListComments
		var comments []CommentResponse
		listReq := withURLParam(asUser(newRequest(http.MethodGet, "/api/issues/"+pp.publicIssue+"/comments", nil), userID), "id", pp.publicIssue)
		testutil.Call(t, testHandler.ListComments, listReq).Want(http.StatusOK).JSON(&comments)
		byID := map[string]CommentResponse{}
		for _, c := range comments {
			byID[c.ID] = c
		}

		// 2. ListTimeline
		var timeline []TimelineEntry
		tlReq := withURLParam(asUser(newRequest(http.MethodGet, "/api/issues/"+pp.publicIssue+"/timeline", nil), userID), "id", pp.publicIssue)
		testutil.Call(t, testHandler.ListTimeline, tlReq).Want(http.StatusOK).JSON(&timeline)
		tlByID := map[string]TimelineEntry{}
		for _, e := range timeline {
			tlByID[e.ID] = e
		}

		// 3. GetIssueComment (mixed + dupOnly)
		var gotMixed, gotDupOnly CommentResponse
		getMixedReq := withURLParams(asUser(newRequest(http.MethodGet, "/api/issues/"+pp.publicIssue+"/comments/"+mixed.ID, nil), userID), "id", pp.publicIssue, "commentId", mixed.ID)
		testutil.Call(t, testHandler.GetIssueComment, getMixedReq).Want(http.StatusOK).JSON(&gotMixed)
		getDupReq := withURLParams(asUser(newRequest(http.MethodGet, "/api/issues/"+pp.publicIssue+"/comments/"+dupOnly.ID, nil), userID), "id", pp.publicIssue, "commentId", dupOnly.ID)
		testutil.Call(t, testHandler.GetIssueComment, getDupReq).Want(http.StatusOK).JSON(&gotDupOnly)

		checkComment := func(surface string, c CommentResponse, wantDupOnly bool) {
			raw, _ := json.Marshal(c)
			hasSecret := strings.Contains(string(raw), pp.secretIssue) || strings.Contains(string(raw), secretIdentifier)
			if hasSecret != canSeeSecret {
				t.Errorf("%s [%s]: secret visibility=%v, want %v; payload=%s", label, surface, hasSecret, canSeeSecret, raw)
			}
			if wantDupOnly {
				if !canSeeSecret {
					if len(c.ReplyActions) != 0 || c.ReplyActionsText != nil || c.Content != "Dup only." {
						t.Errorf("%s [%s]: expected stripped dup-only comment, got actions=%s text=%v content=%q", label, surface, c.ReplyActions, c.ReplyActionsText, c.Content)
					}
				} else if c.ReplyActionsText == nil || *c.ReplyActionsText != "Dup only." || !strings.Contains(c.Content, secretIdentifier) {
					t.Errorf("%s [%s]: expected fallback with identifier for authorized reader, got text=%v content=%q", label, surface, c.ReplyActionsText, c.Content)
				}
				return
			}
			if !strings.Contains(c.Content, "Set priority to High") {
				t.Errorf("%s [%s]: mixed comment missing priority fallback: %q", label, surface, c.Content)
			}
			if c.ReplyActionsText == nil || *c.ReplyActionsText != "Ready." {
				t.Errorf("%s [%s]: mixed comment missing reply_actions_text: %v", label, surface, c.ReplyActionsText)
			}
		}

		checkComment("ListComments/mixed", byID[mixed.ID], false)
		checkComment("ListComments/dupOnly", byID[dupOnly.ID], true)
		checkComment("GetIssueComment/mixed", gotMixed, false)
		checkComment("GetIssueComment/dupOnly", gotDupOnly, true)

		for name, entry := range map[string]TimelineEntry{"mixed": tlByID[mixed.ID], "dupOnly": tlByID[dupOnly.ID]} {
			raw, _ := json.Marshal(entry)
			hasSecret := strings.Contains(string(raw), pp.secretIssue) || strings.Contains(string(raw), secretIdentifier)
			if hasSecret != canSeeSecret {
				t.Errorf("%s [ListTimeline/%s]: secret visibility=%v, want %v; payload=%s", label, name, hasSecret, canSeeSecret, raw)
			}
			if name == "dupOnly" && !canSeeSecret && (len(entry.ReplyActions) != 0 || entry.ReplyActionsText != nil || entry.Content == nil || *entry.Content != "Dup only.") {
				t.Errorf("%s [ListTimeline/dupOnly]: expected stripped comment, got %s", label, raw)
			}
			if name == "mixed" && (entry.ReplyActionsText == nil || *entry.ReplyActionsText != "Ready." || entry.Content == nil || !strings.Contains(*entry.Content, "Set priority to High")) {
				t.Errorf("%s [ListTimeline/mixed]: unexpected fallback/text: %s", label, raw)
			}
		}
	}

	// Authorized insider sees the duplicate target everywhere.
	assertReaderView("insider-before-revoke", pp.insider, true)
	// Unauthorized outsider and outside admin never see the private target.
	assertReaderView("outsider", pp.outsider, false)
	assertReaderView("outsideAdmin", pp.outsideAdmin, false)

	// Revoke insider's private-project membership: private target must disappear.
	dbfx.Exec(t, `DELETE FROM project_member WHERE project_id = $1 AND user_id = $2`, pp.projectID, pp.insider)
	assertReaderView("insider-after-revoke", pp.insider, false)
}

func TestCommentReplyActionsThreadRecentRootsAndSummary(t *testing.T) {
	pp := newPrivateProjectFixture(t)
	f := newSupplementFixture(t, "claude", "running", false)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, pp.publicIssue)

	// Root comment with a long body (12,000 chars) + reply action, and a reply
	// under it with mixed private-duplicate + set_priority actions.
	longBody := strings.Repeat("a", 12000)
	dbfx.Exec(t, `UPDATE agent_task_queue SET issue_id = $1, trigger_comment_id = NULL WHERE id = $2`, pp.publicIssue, f.taskID)
	root := postAgentComment(t, pp.publicIssue, f.agentID, f.taskID, map[string]any{
		"content": longBody,
		"reply_actions": []map[string]any{
			{"type": replyaction.TypeSetPriority, "priority": "high"},
		},
	})
	dbfx.Exec(t, `UPDATE agent_task_queue SET trigger_comment_id = $1 WHERE id = $2`, root.ID, f.taskID)
	reply := postAgentComment(t, pp.publicIssue, f.agentID, f.taskID, map[string]any{
		"content":   "Ready.",
		"parent_id": root.ID,
		"reply_actions": []map[string]any{
			{"type": replyaction.TypeMarkDuplicate, "duplicate_of_issue_id": pp.secretIssue},
			{"type": replyaction.TypeSetPriority, "priority": "high"},
		},
	})

	var replyActions []replyaction.Action
	if err := json.Unmarshal(reply.ReplyActions, &replyActions); err != nil || len(replyActions) != 2 {
		t.Fatalf("expected 2 actions on reply, got %s (%v)", reply.ReplyActions, err)
	}
	secretIdentifier := replyActions[0].DuplicateOfIdentifier

	fetch := func(userID, query string) []CommentResponse {
		t.Helper()
		req := withURLParam(asUser(newRequest(http.MethodGet, "/api/issues/"+pp.publicIssue+"/comments"+query, nil), userID), "id", pp.publicIssue)
		var out []CommentResponse
		testutil.Call(t, testHandler.ListComments, req).Want(http.StatusOK).JSON(&out)
		return out
	}

	// 1. --thread, --thread --tail 30, and --recent 1 must preserve reply_actions,
	//    append the fallback summary, and still filter private duplicates per reader.
	for _, query := range []string{
		"?thread=" + reply.ID,
		"?thread=" + reply.ID + "&tail=30",
		"?recent=1",
	} {
		// Insider sees both actions and the fallback summary including secretIdentifier.
		insiderList := fetch(pp.insider, query)
		var gotReply *CommentResponse
		for i := range insiderList {
			if insiderList[i].ID == reply.ID {
				gotReply = &insiderList[i]
				break
			}
		}
		if gotReply == nil {
			t.Fatalf("insider %s: reply not returned", query)
		}
		if len(gotReply.ReplyActions) == 0 || gotReply.ReplyActionsText == nil || *gotReply.ReplyActionsText != "Ready." {
			t.Fatalf("insider %s: missing reply_actions or text: %+v", query, *gotReply)
		}
		if !strings.Contains(gotReply.Content, "Set priority to High") || !strings.Contains(gotReply.Content, secretIdentifier) {
			t.Fatalf("insider %s: content missing fallback lines: %q", query, gotReply.Content)
		}

		// Outsider sees set_priority + its fallback, but NO secret issue ID or identifier.
		outsiderList := fetch(pp.outsider, query)
		var outsiderReply *CommentResponse
		for i := range outsiderList {
			if outsiderList[i].ID == reply.ID {
				outsiderReply = &outsiderList[i]
				break
			}
		}
		if outsiderReply == nil {
			t.Fatalf("outsider %s: reply not returned", query)
		}
		raw, _ := json.Marshal(outsiderReply)
		if strings.Contains(string(raw), pp.secretIssue) || strings.Contains(string(raw), secretIdentifier) {
			t.Fatalf("outsider %s: leaked private duplicate target: %s", query, raw)
		}
		if !strings.Contains(outsiderReply.Content, "Set priority to High") || len(outsiderReply.ReplyActions) == 0 {
			t.Fatalf("outsider %s: should preserve non-private action and fallback: %s", query, raw)
		}
	}

	// 2. --roots-only preserves reply_actions on root comments.
	roots := fetch(pp.insider, "?roots_only=true")
	if len(roots) != 1 || roots[0].ID != root.ID || len(roots[0].ReplyActions) == 0 || !strings.Contains(roots[0].Content, "Set priority to High") {
		t.Fatalf("roots_only lost reply_actions on root: %+v", roots)
	}

	// 3. --summary bounds Content to 200 runes and omits ReplyActionsText so the
	//    12,000-char body never leaks past the summary budget.
	summarized := fetch(pp.insider, "?summary=true")
	var sumRoot *CommentResponse
	for i := range summarized {
		if summarized[i].ID == root.ID {
			sumRoot = &summarized[i]
			break
		}
	}
	if sumRoot == nil {
		t.Fatalf("summary: root not found")
	}
	if sumRoot.ReplyActionsText != nil {
		t.Fatalf("summary: expected reply_actions_text omitted, got %d bytes", len(*sumRoot.ReplyActionsText))
	}
	if sumRoot.ContentTruncated == nil || !*sumRoot.ContentTruncated {
		t.Fatalf("summary: expected content_truncated=true")
	}
	rawSum, _ := json.Marshal(sumRoot)
	if len(rawSum) > 2000 {
		t.Fatalf("summary response exceeded budget: %d bytes", len(rawSum))
	}
}
