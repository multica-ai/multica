package lark

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type issueTopicTestStore struct {
	IssueTopicQueries
	topic   db.FeishuIssueTopic
	claimed bool
}

func (q *issueTopicTestStore) GetFeishuIssueTopic(context.Context, pgtype.UUID) (db.FeishuIssueTopic, error) {
	if !q.claimed {
		return db.FeishuIssueTopic{}, pgx.ErrNoRows
	}
	return q.topic, nil
}

func (q *issueTopicTestStore) ReserveFeishuIssueTopic(_ context.Context, arg db.ReserveFeishuIssueTopicParams) (db.FeishuIssueTopic, error) {
	q.claimed = true
	q.topic = db.FeishuIssueTopic{IssueID: arg.IssueID, InstallationID: arg.InstallationID, ChatID: arg.ChatID}
	return q.topic, nil
}

func (q *issueTopicTestStore) SetFeishuIssueTopicRoot(_ context.Context, arg db.SetFeishuIssueTopicRootParams) error {
	q.topic.RootMessageID = arg.RootMessageID
	return nil
}

func (q *issueTopicTestStore) ConfirmFeishuIssueTopicRoot(context.Context, pgtype.UUID) error {
	q.topic.RootConfirmed = true
	return nil
}

type issueTopicTestClient struct {
	APIClient
	sends []SendTextParams
	err   error
}

func (f *issueTopicTestClient) SendTextMessage(_ context.Context, p SendTextParams) (string, error) {
	f.sends = append(f.sends, p)
	return "om_root", f.err
}

func TestIssueTopicReusesRootForDuplicate(t *testing.T) {
	ctx := context.Background()
	store := &issueTopicTestStore{}
	client := &issueTopicTestClient{}
	r := LarkOutcomeReplier{issueTopics: store, client: client}
	inst := Installation{ID: topicUUID("8f301f23-d4f9-4b38-a0ca-8f8043a4df76")}
	msg := InboundMessage{ChatType: ChatTypeGroup, ChatID: "oc_group"}
	res := DispatchResult{IssueID: topicUUID("8f301f23-d4f9-4b38-a0ca-8f8043a4df77"), IssueIdentifier: "TEST-1", IssueTitle: "Test"}
	for range 2 {
		handled, err := r.replyInIssueTopic(ctx, inst, InstallationCredentials{}, msg, res, "confirmation")
		if !handled || err != nil {
			t.Fatalf("handled=%v err=%v", handled, err)
		}
	}
	res.IssueDuplicate = true
	if handled, err := r.replyInIssueTopic(ctx, inst, InstallationCredentials{}, msg, res, "existing issue"); !handled || err != nil {
		t.Fatalf("duplicate handled=%v err=%v", handled, err)
	}
	msg.ChatID = "oc_other"
	if handled, err := r.replyInIssueTopic(ctx, inst, InstallationCredentials{}, msg, res, "existing issue"); handled || err != nil {
		t.Fatalf("cross-chat duplicate handled=%v err=%v", handled, err)
	}
	if len(client.sends) != 3 || client.sends[0].ReplyTarget.IsSet() || !store.topic.RootConfirmed {
		t.Fatalf("wanted a single root followed by two replies, got %+v", client.sends)
	}
	for _, send := range client.sends[1:] {
		if send.ReplyTarget != (ReplyTarget{MessageID: "om_root", InThread: true}) {
			t.Fatalf("wrong topic target: %+v", send.ReplyTarget)
		}
	}
}

func TestIssueTopicDoesNotReopenAfterAmbiguousSend(t *testing.T) {
	ctx := context.Background()
	store := &issueTopicTestStore{}
	client := &issueTopicTestClient{err: errors.New("connection lost")}
	r := LarkOutcomeReplier{issueTopics: store, client: client}
	msg := InboundMessage{ChatType: ChatTypeGroup, ChatID: "oc_group"}
	res := DispatchResult{IssueID: topicUUID("8f301f23-d4f9-4b38-a0ca-8f8043a4df77")}
	if handled, err := r.replyInIssueTopic(ctx, Installation{}, InstallationCredentials{}, msg, res, "confirmation"); !handled || err == nil {
		t.Fatalf("ambiguous send handled=%v err=%v", handled, err)
	}
	if handled, err := r.replyInIssueTopic(ctx, Installation{}, InstallationCredentials{}, msg, res, "confirmation"); !handled || err != nil {
		t.Fatalf("replay handled=%v err=%v", handled, err)
	}
	if len(client.sends) != 1 {
		t.Fatalf("ambiguous send was repeated: %+v", client.sends)
	}
}
