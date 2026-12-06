package lark

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type IssueTopicQueries interface {
	ReserveFeishuIssueTopic(context.Context, db.ReserveFeishuIssueTopicParams) (db.FeishuIssueTopic, error)
	GetFeishuIssueTopic(context.Context, pgtype.UUID) (db.FeishuIssueTopic, error)
	SetFeishuIssueTopicRoot(context.Context, db.SetFeishuIssueTopicRootParams) error
	ConfirmFeishuIssueTopicRoot(context.Context, pgtype.UUID) error
	GetFeishuIssueTopicForAgent(context.Context, db.GetFeishuIssueTopicForAgentParams) (db.FeishuIssueTopic, error)
}

// replyInIssueTopic shares the workspace's one topic for a Feishu-created
// issue. The first sender reserves the destination before calling Feishu.
func (r *LarkOutcomeReplier) replyInIssueTopic(ctx context.Context, inst Installation, creds InstallationCredentials, msg InboundMessage, res DispatchResult, text string) (bool, error) {
	if r.issueTopics == nil || (msg.ChatType != ChatTypeGroup && msg.ChatType != ChatTypeP2P) {
		return false, nil
	}
	topic, err := r.issueTopics.GetFeishuIssueTopic(ctx, res.IssueID)
	if errors.Is(err, pgx.ErrNoRows) && !res.IssueDuplicate {
		topic, err = r.issueTopics.ReserveFeishuIssueTopic(ctx, db.ReserveFeishuIssueTopicParams{
			IssueID: res.IssueID, InstallationID: inst.ID, ChatID: string(msg.ChatID),
		})
		switch {
		case err == nil:
			root, err := r.client.SendTextMessage(ctx, SendTextParams{
				InstallationID: creds, ChatID: msg.ChatID, Text: res.IssueIdentifier + " · " + res.IssueTitle,
			})
			if err != nil {
				// A timeout can occur after Feishu accepts the message.
				// Keep the reservation so a replay cannot post a second root.
				return true, err
			}
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			topic.RootMessageID = pgtype.Text{String: root, Valid: true}
			if err := r.issueTopics.SetFeishuIssueTopicRoot(saveCtx, db.SetFeishuIssueTopicRootParams{
				IssueID: res.IssueID, RootMessageID: topic.RootMessageID,
			}); err != nil {
				return true, err
			}
		case errors.Is(err, pgx.ErrNoRows):
			topic, err = r.issueTopics.GetFeishuIssueTopic(ctx, res.IssueID)
			if err != nil {
				return !errors.Is(err, pgx.ErrNoRows), ignoreMissingIssueTopic(err)
			}
		default:
			return true, err
		}
	} else if err != nil {
		return !errors.Is(err, pgx.ErrNoRows), ignoreMissingIssueTopic(err)
	}
	if topic.InstallationID != inst.ID || topic.BindingGeneration != inst.BindingGeneration || topic.ChatID != string(msg.ChatID) {
		return false, nil
	}
	if !topic.RootMessageID.Valid || (!res.IssueDuplicate && topic.RootConfirmed) {
		return true, nil
	}
	_, err = r.client.SendTextMessage(ctx, SendTextParams{
		InstallationID: creds, ChatID: msg.ChatID, Text: text,
		ReplyTarget: ReplyTarget{MessageID: topic.RootMessageID.String, InThread: true},
	})
	if err == nil && !topic.RootConfirmed {
		err = r.issueTopics.ConfirmFeishuIssueTopicRoot(ctx, res.IssueID)
	}
	return true, err
}

func ignoreMissingIssueTopic(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}

// RegisterIssueTopicReplies forwards regular replies from the connected
// agent. Human comments and orchestration/system comments remain in Multica.
func RegisterIssueTopicReplies(bus *events.Bus, store *ChannelStore, credentials CredentialsResolver, client APIClient) {
	bus.Subscribe(protocol.EventCommentCreated, func(event events.Event) {
		if event.ActorType != "agent" {
			return
		}
		payload, _ := event.Payload.(map[string]any)
		raw, err := json.Marshal(payload["comment"])
		if err != nil {
			return
		}
		var comment struct {
			IssueID    string `json:"issue_id"`
			AuthorType string `json:"author_type"`
			Type       string `json:"type"`
			Content    string `json:"content"`
		}
		if json.Unmarshal(raw, &comment) != nil || comment.AuthorType != "agent" ||
			comment.Type != "comment" || strings.TrimSpace(comment.Content) == "" {
			return
		}
		issueID := topicUUID(comment.IssueID)
		workspaceID := topicUUID(event.WorkspaceID)
		agentID := topicUUID(event.ActorID)
		if !issueID.Valid || !workspaceID.Valid || !agentID.Valid {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err = sendIssueTopicComment(ctx, store, credentials, client, db.GetFeishuIssueTopicForAgentParams{
			IssueID: issueID, WorkspaceID: workspaceID, AgentID: agentID,
		}, comment.Content)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("feishu issue topic: could not forward agent comment", "issue_id", uuidString(issueID), "error", err)
		}
	})
}

func topicUUID(s string) pgtype.UUID {
	id, _ := util.ParseUUID(s)
	return id
}

func sendIssueTopicComment(ctx context.Context, store *ChannelStore, credentials CredentialsResolver, client APIClient, params db.GetFeishuIssueTopicForAgentParams, content string) error {
	topic, err := store.GetFeishuIssueTopicForAgent(ctx, params)
	if err != nil {
		return err
	}
	installation, err := store.GetLarkInstallation(ctx, topic.InstallationID)
	if err != nil {
		return err
	}
	if InstallationStatus(installation.Status) != InstallationActive || installation.BindingGeneration != topic.BindingGeneration {
		return nil
	}
	secret, err := credentials.DecryptAppSecret(installation)
	if err != nil {
		return err
	}
	_, err = client.SendTextMessage(ctx, SendTextParams{
		InstallationID: InstallationCredentials{AppID: installation.AppID, AppSecret: secret, TenantKey: installation.TenantKey.String, Region: RegionOrDefault(installation.Region)},
		ChatID:         ChatID(topic.ChatID), Text: content,
		ReplyTarget: ReplyTarget{MessageID: topic.RootMessageID.String, InThread: true},
	})
	return err
}
