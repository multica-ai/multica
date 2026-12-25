package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type outputStoreFake struct {
	objects map[string]string
	fail    string
}

func (s *outputStoreFake) Upload(_ context.Context, key string, data []byte, _, _ string) (string, error) {
	if s.fail == "upload" {
		return "", errors.New("injected upload failure")
	}
	if s.objects == nil {
		s.objects = map[string]string{}
	}
	s.objects[key] = string(data)
	return "https://files.example.test/" + key, nil
}

func (s *outputStoreFake) KeyFromURL(link string) string {
	return strings.TrimPrefix(link, "https://files.example.test/")
}

func (s *outputStoreFake) GetReader(_ context.Context, key string) (io.ReadCloser, error) {
	if s.fail == "read" {
		return nil, errors.New("injected read failure")
	}
	if s.fail == "corrupt" {
		return io.NopCloser(strings.NewReader("corrupted result")), nil
	}
	return io.NopCloser(strings.NewReader(s.objects[key])), nil
}

func TestTaskOutputDeliverySizeAndRuntimeMatrix(t *testing.T) {
	for _, provider := range []string{"openclaw", "codex", "opencode", "antigravity", "hermes"} {
		for _, size := range []int{1, 1800, 1801, 65536, 200000} {
			t.Run(fmt.Sprintf("%s/%d", provider, size), func(t *testing.T) {
				d := newDeliveryFixture(t)
				store := &outputStoreFake{}
				d.s.OutputStorage = store
				d.f.Cleanup(t, "DELETE FROM attachment WHERE issue_id=$1", d.source)
				trigger := d.f.Comment(t, util.UUIDToString(d.source), "Return the result here")
				task := d.runningTask(t, testutil.Cols{"trigger_comment_id": trigger})
				d.f.Exec(t, "UPDATE agent_runtime SET provider=$1 WHERE id=(SELECT runtime_id FROM agent_task_queue WHERE id=$2)", provider, task)
				body := strings.Repeat("界", size)
				if !d.complete(t, task, body) {
					t.Fatal("completion did not transition")
				}
				var content, author, parent, source string
				if err := d.f.Pool.QueryRow(context.Background(), "SELECT content,author_id::text,parent_id::text,source_task_id::text FROM comment WHERE source_task_id=$1", task).Scan(&content, &author, &parent, &source); err != nil {
					t.Fatal(err)
				}
				if author != d.agentID || parent != trigger || source != util.UUIDToString(task) {
					t.Fatal("output lost its authoritative agent, thread or task identity")
				}
				attachments, err := d.f.q.ListAttachmentsByIssue(context.Background(), db.ListAttachmentsByIssueParams{IssueID: d.source, WorkspaceID: parseTestUUID(t, d.f.WorkspaceID)})
				if err != nil {
					t.Fatal(err)
				}
				if size <= taskOutputInlineRunes {
					if content != body || len(attachments) != 0 {
						t.Fatal("inline output changed or unexpectedly created an attachment")
					}
				} else {
					if len(attachments) != 1 || utf8.RuneCountInString(content) > 2000 {
						t.Fatal("large output did not become a concise comment and attachment")
					}
					a := attachments[0]
					if store.objects[store.KeyFromURL(a.Url)] != body || a.TaskID != task || a.UploaderID != parseTestUUID(t, d.agentID) || a.SizeBytes != int64(len(body)) {
						t.Fatal("attachment lost bytes or producer identity")
					}
					if !strings.Contains(content, util.AttachmentDownloadPath(util.UUIDToString(a.ID))) {
						t.Fatal("summary does not link its attachment")
					}
				}
				t.Logf("provider=%s output_runes=%d output_bytes=%d inline_runes=%d attachments=%d verified=true", provider, size, len(body), utf8.RuneCountInString(content), len(attachments))
			})
		}
	}
}

// A Gateway envelope carries the answer in result.payloads and many kilobytes
// of transport metadata beside it. Only the answer may be delivered.
func TestTaskOutputGatewayEnvelopeIsUnwrappedNotMetadata(t *testing.T) {
	d := newDeliveryFixture(t)
	store := &outputStoreFake{}
	d.s.OutputStorage = store
	body := strings.Repeat("answer line\n", 1000)
	envelope, _ := json.Marshal(map[string]any{
		"runId": "real-run", "status": "ok", "summary": "completed",
		"result": map[string]any{
			"payloads": []any{map[string]any{"text": body}},
			"meta": map[string]any{
				"durationMs": 60954,
				"agentMeta": map[string]any{
					"sessionId":          "gateway-session",
					"systemPromptReport": strings.Repeat("transport metadata", 10000),
					"finalAssistantText": "transport metadata must not be delivered",
				},
			},
		},
	})
	task := d.runningTask(t, nil)
	d.complete(t, task, string(envelope))
	var content, url string
	if err := d.f.Pool.QueryRow(context.Background(), "SELECT content FROM comment WHERE source_task_id=$1", task).Scan(&content); err != nil {
		t.Fatal(err)
	}
	attachments, err := d.f.q.ListAttachmentsByIssue(context.Background(), db.ListAttachmentsByIssueParams{IssueID: d.source, WorkspaceID: parseTestUUID(t, d.f.WorkspaceID)})
	if err != nil || len(attachments) != 1 {
		t.Fatalf("attachments = %d, err = %v", len(attachments), err)
	}
	url = attachments[0].Url
	if got := store.objects[store.KeyFromURL(url)]; got != body {
		t.Fatal("attachment did not contain exactly the Gateway payload text")
	}
	if strings.Contains(content, "transport metadata") || strings.Contains(content, "systemPromptReport") || strings.Contains(content, "gateway-session") {
		t.Fatal("transport metadata leaked into the issue comment")
	}
	if !strings.Contains(content, util.AttachmentDownloadPath(util.UUIDToString(attachments[0].ID))) {
		t.Fatal("summary did not link the stored answer")
	}
}

// A gateway run with no task-scoped Multica identity cannot post its own
// comment. The platform must deliver the result under the run's recorded
// producer, never the completion caller or a placeholder.
func TestTaskOutputMissingSelfIdentityUsesProducerIdentity(t *testing.T) {
	for _, provider := range []string{"openclaw", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			d := newDeliveryFixture(t)
			store := &outputStoreFake{}
			d.s.OutputStorage = store
			trigger := d.f.Comment(t, util.UUIDToString(d.source), "Return the result here")
			task := d.runningTask(t, testutil.Cols{"trigger_comment_id": trigger})
			d.f.Exec(t, "UPDATE agent_runtime SET provider=$1 WHERE id=(SELECT runtime_id FROM agent_task_queue WHERE id=$2)", provider, task)
			body := strings.Repeat("界", 2000)
			d.complete(t, task, body)
			var authorType, authorID, parent, source string
			if err := d.f.Pool.QueryRow(context.Background(), "SELECT author_type,author_id::text,parent_id::text,source_task_id::text FROM comment WHERE source_task_id=$1", task).Scan(&authorType, &authorID, &parent, &source); err != nil {
				t.Fatal(err)
			}
			if authorType != "agent" || authorID != d.agentID || parent != trigger || source != util.UUIDToString(task) {
				t.Fatalf("delivered comment lost producer identity: type=%s author=%s parent=%s source=%s", authorType, authorID, parent, source)
			}
			var uploaderID string
			if err := d.f.Pool.QueryRow(context.Background(), "SELECT uploader_id::text FROM attachment WHERE task_id=$1", task).Scan(&uploaderID); err != nil {
				t.Fatal(err)
			}
			if uploaderID != d.agentID {
				t.Fatalf("attachment uploader = %s, want producer %s", uploaderID, d.agentID)
			}
		})
	}
}

// Missing/failed runtime output must fail completion, not leave a completed
// run with nothing delivered that looks like success.
func TestTaskOutputUnsuccessfulGatewayCannotComplete(t *testing.T) {
	for name, output := range map[string]string{
		"gateway error":          `{"runId":"r","status":"error","result":{}}`,
		"gateway accepted":       `{"runId":"r","status":"accepted"}`,
		"gateway missing result": `{"runId":"r","status":"ok","result":{}}`,
		"gateway aborted":        `{"runId":"r","status":"ok","result":{"payloads":[{"text":"must not be delivered"}],"meta":{"aborted":true}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			d := newDeliveryFixture(t)
			d.s.OutputStorage = &outputStoreFake{}
			task := d.runningTask(t, nil)
			payload, _ := json.Marshal(protocol.TaskCompletedPayload{Output: output})
			_, _, err := d.s.CompleteTaskWithTransition(context.Background(), task, payload, "", "", "", false, "", "")
			if err == nil {
				t.Fatal("unsuccessful runtime output was accepted as a successful completion")
			}
			if n := d.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='running'", task); n != 1 {
				t.Fatal("failed completion did not leave the task retryable")
			}
			if n := d.f.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", task); n != 0 {
				t.Fatal("unsuccessful runtime output posted a comment")
			}
			if n := d.f.Count(t, "SELECT count(*) FROM issue_pending_report WHERE issue_id=$1", d.source); n != 0 {
				t.Fatal("unsuccessful runtime output reserved a final reply")
			}
		})
	}
}

// Delivery failures leave the task's completion durable and its reply
// reserved. A fresh service instance (a restarted server) retries the delivery
// without rerunning the agent, and repeated retries stay exactly once.
func TestTaskOutputDeliveryRetriesWithoutReexecution(t *testing.T) {
	for _, failure := range []string{"upload", "read", "corrupt", "database"} {
		t.Run(failure, func(t *testing.T) {
			d := newDeliveryFixture(t)
			d.f.Cleanup(t, "DELETE FROM attachment WHERE issue_id=$1", d.source)
			store := &outputStoreFake{fail: failure}
			d.s.OutputStorage = store
			task := d.runningTask(t, nil)
			body := strings.Repeat("result\n", 2000)
			if failure == "database" {
				name := "reject_output_" + strings.ReplaceAll(util.UUIDToString(task), "-", "")
				d.f.Exec(t, "CREATE FUNCTION "+name+"() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.issue_id='"+util.UUIDToString(d.source)+"' THEN RAISE EXCEPTION 'injected attachment failure'; END IF; RETURN NEW; END $$")
				d.f.Exec(t, "CREATE TRIGGER "+name+" BEFORE INSERT ON attachment FOR EACH ROW EXECUTE FUNCTION "+name+"()")
				defer func() {
					d.f.Exec(t, "DROP TRIGGER IF EXISTS "+name+" ON attachment")
					d.f.Exec(t, "DROP FUNCTION IF EXISTS "+name+"() CASCADE")
				}()
			}
			if !d.complete(t, task, body) {
				t.Fatal("completion did not transition")
			}
			if n := d.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='completed'", task); n != 1 {
				t.Fatal("delivery failure did not leave the run completed")
			}
			pending, err := d.f.q.ListPendingReports(context.Background(), d.source)
			if err != nil || len(pending) != 1 {
				t.Fatalf("pending replies = %d, err = %v; want one reserved reply", len(pending), err)
			}
			if d.f.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", task) != 0 || d.f.Count(t, "SELECT count(*) FROM attachment WHERE task_id=$1", task) != 0 {
				t.Fatal("failed delivery left partial database delivery")
			}
			if failure == "database" {
				name := "reject_output_" + strings.ReplaceAll(util.UUIDToString(task), "-", "")
				d.f.Exec(t, "DROP TRIGGER "+name+" ON attachment")
				d.f.Exec(t, "DROP FUNCTION "+name+"() CASCADE")
			}
			store.fail = ""
			// A fresh TaskService stands in for the server after a restart.
			d.s = NewTaskService(db.New(d.f.Pool), d.f.Pool, nil, events.New())
			d.s.OutputStorage = store
			if err := d.s.RetryFinalReply(context.Background(), pending[0]); err != nil {
				t.Fatalf("retry after restart: %v", err)
			}
			if d.f.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", task) != 1 || d.f.Count(t, "SELECT count(*) FROM attachment WHERE task_id=$1", task) != 1 {
				t.Fatal("retry did not deliver exactly one comment and one attachment")
			}
			// A stale replay of the reservation and a replay of completion both stay no-ops.
			if err := d.s.RetryFinalReply(context.Background(), pending[0]); err != nil {
				t.Fatalf("duplicate retry: %v", err)
			}
			if d.complete(t, task, body) {
				t.Fatal("a replayed completion transitioned the task again")
			}
			if d.f.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", task) != 1 || d.f.Count(t, "SELECT count(*) FROM attachment WHERE task_id=$1", task) != 1 {
				t.Fatal("duplicate retry or completion duplicated the result")
			}
		})
	}
}

func TestTaskOutputRecoveryAndLegacyGateway(t *testing.T) {
	d := newDeliveryFixture(t)
	d.f.Cleanup(t, "DELETE FROM attachment WHERE issue_id=$1", d.source)
	store := &outputStoreFake{}
	d.s.OutputStorage = store
	body := "Recovered result.\n\n" + strings.Repeat("Full report.\n", 10000)
	envelope, _ := json.Marshal(map[string]any{"runId": "legacy-run", "status": "ok", "result": map[string]any{
		"payloads": []any{map[string]string{"text": body}}, "meta": map[string]int{"durationMs": 42},
	}})
	payload, _ := json.Marshal(protocol.TaskCompletedPayload{Output: string(envelope)})
	task := d.runningTask(t, testutil.Cols{"status": "completed", "completed_at": testutil.Raw("now()"), "result": payload})
	placeholder := d.f.Comment(t, util.UUIDToString(d.source), legacyOversizedTaskOutputNotice, testutil.Cols{"author_type": "agent", "author_id": d.agentID, "source_task_id": task})
	plan, err := d.s.RecoverIssueTaskOutput(context.Background(), d.source, task, true)
	if err != nil || !plan.WouldCreate || plan.Created || d.f.Count(t, "SELECT count(*) FROM attachment WHERE task_id=$1", task) != 0 {
		t.Fatalf("dry run mutated delivery or lost the proposed recovery: %+v %v", plan, err)
	}
	first, err := d.s.RecoverIssueTaskOutput(context.Background(), d.source, task, false)
	if err != nil || !first.Created || first.CommentID != placeholder {
		t.Fatalf("recover: %+v %v", first, err)
	}
	if n := d.f.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", task); n != 1 {
		t.Fatalf("recovery left %d comments, want the original notice repaired in place", n)
	}
	second, err := d.s.RecoverIssueTaskOutput(context.Background(), d.source, task, false)
	if err != nil || second.Created || second.CommentID != first.CommentID {
		t.Fatalf("recovery replay duplicated output: %+v %v", second, err)
	}
	if d.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", d.source) != 1 {
		t.Fatal("recovery reexecuted the agent")
	}
	var content string
	if err := d.f.Pool.QueryRow(context.Background(), "SELECT content FROM comment WHERE id=$1", placeholder).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if content == legacyOversizedTaskOutputNotice || !strings.Contains(content, "\n\n[Download full result](") {
		t.Fatalf("recovered comment was not replaced with a summary and link: %q", content)
	}
	attachments, err := d.f.q.ListAttachmentsByIssue(context.Background(), db.ListAttachmentsByIssueParams{IssueID: d.source, WorkspaceID: parseTestUUID(t, d.f.WorkspaceID)})
	if err != nil || len(attachments) != 1 {
		t.Fatalf("recovered attachments = %d, err = %v", len(attachments), err)
	}
	if store.objects[store.KeyFromURL(attachments[0].Url)] != body {
		t.Fatal("recovered attachment is not the complete redacted result")
	}
}

func TestTaskOutputSummaryDoesNotExposeTransportOrExecutionLogs(t *testing.T) {
	for _, body := range []string{strings.Repeat("{metadata}", 1000), "I'll investigate\ntool call\n" + strings.Repeat("trace", 1000)} {
		got := taskOutputSummary(body, "/api/attachments/test/download")
		if strings.Contains(got, "metadata") || strings.Contains(got, "tool call") || strings.Contains(got, "I'll investigate") || !strings.Contains(got, "Download full result") {
			t.Fatal("summary leaked transport/log content or lost its deliverable link")
		}
	}
}

func TestTaskOutputDuplicateCompletionOpenClawAndOpenCode(t *testing.T) {
	for _, provider := range []string{"openclaw", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			d := newDeliveryFixture(t)
			d.s.OutputStorage = &outputStoreFake{}
			task := d.runningTask(t, nil)
			d.f.Exec(t, "UPDATE agent_runtime SET provider=$1 WHERE id=(SELECT runtime_id FROM agent_task_queue WHERE id=$2)", provider, task)
			body := strings.Repeat("界", 2000)
			if !d.complete(t, task, body) {
				t.Fatal("completion did not transition")
			}
			if d.complete(t, task, body) {
				t.Fatal("duplicate completion transitioned the task again")
			}
			if n := d.f.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", task); n != 1 {
				t.Fatalf("comments = %d, want 1", n)
			}
			if n := d.f.Count(t, "SELECT count(*) FROM attachment WHERE task_id=$1", task); n != 1 {
				t.Fatalf("attachments = %d, want 1", n)
			}
		})
	}
}

func TestTaskOutputMissingStoredResultIsNotAnError(t *testing.T) {
	for name, result := range map[string][]byte{
		"nil":       nil,
		"empty":     []byte(""),
		"json null": []byte("null"),
		"not json":  []byte("not json"),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := finalReplyFromOutput(db.AgentTaskQueue{Result: result})
			if err != nil || got != "" {
				t.Fatalf("finalReplyFromOutput = %q, %v; want empty with no error", got, err)
			}
		})
	}
}

// If explicit recovery delivers a result before the reserved final-reply attempt,
// a later retry must not duplicate the comment or attachment.
func TestTaskOutputRecoveryClosesPendingReply(t *testing.T) {
	d := newDeliveryFixture(t)
	store := &outputStoreFake{fail: "upload"}
	d.s.OutputStorage = store
	task := d.runningTask(t, nil)
	body := strings.Repeat("界", 2000)
	if !d.complete(t, task, body) {
		t.Fatal("completion did not transition")
	}
	pending, err := d.f.q.ListPendingReports(context.Background(), d.source)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending replies = %d, err = %v; want one", len(pending), err)
	}
	store.fail = ""
	recovered, err := d.s.RecoverIssueTaskOutput(context.Background(), d.source, task, false)
	if err != nil || !recovered.Created || recovered.CommentID != util.UUIDToString(FinalReplyID(task)) {
		t.Fatalf("recovery = %+v, err = %v", recovered, err)
	}
	if err := d.s.RetryFinalReply(context.Background(), pending[0]); err != nil {
		t.Fatalf("pending retry after recovery: %v", err)
	}
	if d.f.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", task) != 1 {
		t.Fatal("recovery plus pending retry left a duplicate comment")
	}
	if d.f.Count(t, "SELECT count(*) FROM attachment WHERE task_id=$1", task) != 1 {
		t.Fatal("recovery plus pending retry left a duplicate attachment")
	}
}
