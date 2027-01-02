package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestTriggeredTaskRepliesOnlyUnderItsTrigger: a comment-triggered run may not
// post a top-level comment, nor reply in a thread it was not given. The
// refusal has to tell the agent which parent to use, and a wrong parent must
// not read as a top-level attempt: that wording sent agents looking for a
// new-thread option (GH #5266, #6264).
func TestTriggeredTaskRepliesOnlyUnderItsTrigger(t *testing.T) {
	fx := newRunningSquadLeaderTaskFixture(t)
	// A real comment of this issue; an unknown id is refused earlier.
	foreignID := dbfx.Comment(t, fx.IssueID, "an earlier thread")
	for _, tc := range []struct {
		name, parent string
		status       int
		want, deny   []string
	}{
		{"top level", "", http.StatusConflict, []string{"top-level", fx.TriggerCommentID, "--parent"}, nil},
		{"foreign thread", foreignID, http.StatusConflict, []string{foreignID, fx.TriggerCommentID, "--parent"}, []string{"top-level"}},
		{"its trigger", fx.TriggerCommentID, http.StatusCreated, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{"content": "update"}
			if tc.parent != "" {
				body["parent_id"] = tc.parent
			}
			r := newRequest(http.MethodPost, "/api/issues/"+fx.IssueID+"/comments", body)
			r.Header.Set("X-Agent-ID", fx.LeaderID)
			r.Header.Set("X-Task-ID", fx.TaskID)
			resp := testutil.Call(t, testHandler.CreateComment, withURLParam(r, "id", fx.IssueID)).Want(tc.status)
			stored := countAgentCommentsForIssue(t, fx.IssueID, fx.LeaderID)
			if tc.status == http.StatusCreated {
				if stored != 1 {
					t.Fatalf("stored replies = %d, want 1", stored)
				}
				return
			}
			if stored != 0 {
				t.Fatalf("refused comment was stored")
			}
			message, _ := resp.Map()["error"].(string)
			for _, want := range tc.want {
				if !strings.Contains(message, want) {
					t.Errorf("error lacks %q: %s", want, message)
				}
			}
			for _, deny := range tc.deny {
				if strings.Contains(message, deny) {
					t.Errorf("error must not mention %q: %s", deny, message)
				}
			}
		})
	}
}
