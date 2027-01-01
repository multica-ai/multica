package agentsapiruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLeaderRecoveryDeliversOriginalDecision(t *testing.T) {
	for _, phase := range []string{"before comment", "comment receipt lost", "evaluation receipt lost", "legacy write", "revoked"} {
		t.Run(phase, func(t *testing.T) {
			ctx := context.Background()
			l := &squadLeader{IssueID: "issue", token: "mat_original"}
			switch phase {
			case "comment receipt lost":
				l.Keyed, l.CommentSubmitted = true, true
			case "evaluation receipt lost":
				l.Keyed, l.CommentSubmitted, l.Commented, l.EvaluationSubmitted = true, true, true, true
			case "legacy write":
				l.CommentSubmitted = true
			}
			r := &run{TaskID: "task", Phase: "final", Outcome: "completed", Output: "OUTCOME: action\nREASON: triage\nDelegate", Leader: l}
			raw, err := json.Marshal(journal{RuntimeID: "runtime", Runs: []*run{r}})
			if err != nil {
				t.Fatal(err)
			}
			state, err := decodeJournal(raw, "")
			if err != nil {
				t.Fatal(err)
			}
			comments, evals := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("Authorization") != "Bearer mat_recovered" {
					t.Error("unexpected credential")
				}
				switch req.URL.Path {
				case "/api/issues/issue/comments":
					comments++
					if req.Header.Get("Idempotency-Key") != "leader-comment-task" {
						t.Error("missing stable comment key")
					}
					fmt.Fprint(w, "{}")
				case "/api/issues/issue/squad-evaluated":
					evals++
					if req.Header.Get("Idempotency-Key") != "leader-evaluation-task" {
						t.Error("missing stable evaluation key")
					}
				default:
					t.Error(req.URL.Path)
				}
			}))
			defer srv.Close()
			api, err := newAPI(srv.URL, "daemon", "ws")
			if err != nil {
				t.Fatal(err)
			}
			b := &Bridge{state: state, multica: api, cfg: Config{SaveState: func(context.Context, []byte) error { return nil }, RecoverLeaderToken: func(_ context.Context, runtimeID, taskID, issueID string) (string, error) {
				if runtimeID != "runtime" || taskID != "task" || issueID != "issue" {
					t.Fatal("wrong recovery scope")
				}
				if phase == "revoked" {
					return "", nil
				}
				return "mat_recovered", nil
			}}}
			r = state.Runs[0]
			if err = b.deliverLeader(ctx, r); err != nil {
				t.Fatal(err)
			}
			if phase == "legacy write" || phase == "revoked" {
				if !r.Leader.DeliveryFailed || comments+evals != 0 {
					t.Fatal("unsafe write")
				}
				return
			}
			wantComments := 1
			if phase == "evaluation receipt lost" {
				wantComments = 0
			}
			if !r.Leader.Recorded || r.Outcome != "completed" || comments != wantComments || evals != 1 {
				t.Fatalf("comments %d evaluations %d outcome %q", comments, evals, r.Outcome)
			}
		})
	}
}
