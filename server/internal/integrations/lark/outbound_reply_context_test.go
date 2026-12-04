package lark

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type provenanceRecordingPatcherQueries struct {
	*fakePatcherQueries
	recordedOutbound []db.RecordChannelOutboundMessageParams
	recordedProv     []db.SetChatMessageChannelOutboundProvenanceByTaskParams
	recordErr        error
	provErr          error
}

func (q *provenanceRecordingPatcherQueries) RecordChannelOutboundMessage(_ context.Context, arg db.RecordChannelOutboundMessageParams) error {
	q.recordedOutbound = append(q.recordedOutbound, arg)
	return q.recordErr
}

func (q *provenanceRecordingPatcherQueries) SetChatMessageChannelOutboundProvenanceByTask(_ context.Context, arg db.SetChatMessageChannelOutboundProvenanceByTaskParams) (int64, error) {
	q.recordedProv = append(q.recordedProv, arg)
	if q.provErr != nil {
		return 0, q.provErr
	}
	return 1, nil
}

func TestPatcherRecordsOutboundReplyProvenance(t *testing.T) {
	instID := uuidFromString(t, "11111111-1111-4111-8111-111111111111")
	wsID := uuidFromString(t, "22222222-2222-4222-8222-222222222222")
	bindingID := uuidFromString(t, "33333333-3333-4333-8333-333333333333")
	sessionID := uuidFromString(t, "44444444-4444-4444-8444-444444444444")
	taskID := uuidFromString(t, "55555555-5555-4555-8555-555555555555")

	cases := []struct {
		name           string
		content        string
		channelChatID  string
		config         []byte
		wantChatID     string
		wantSentMsgID  string
		recordErr      error
		provErr        error
		wantCardMethod bool
	}{
		{
			name:           "markdown_card_in_group",
			content:        "## 原型方案\n- 方案 A",
			channelChatID:  "oc_group",
			config:         []byte(`{}`),
			wantChatID:     "oc_group",
			wantSentMsgID:  "om_card_1",
			wantCardMethod: true,
		},
		{
			name:          "plain_text_in_topic_resolves_real_chat_id",
			content:       "已处理完成",
			channelChatID: "oc_group:omt_topic_1",
			config:        []byte(`{"chat_id":"oc_group"}`),
			wantChatID:    "oc_group",
			wantSentMsgID: "om_text_1",
		},
		{
			name:           "provenance_write_error_does_not_fail_reply",
			content:        "**bold reply**",
			channelChatID:  "oc_group",
			config:         []byte(`{}`),
			wantChatID:     "oc_group",
			wantSentMsgID:  "om_card_err",
			recordErr:      errors.New("db hiccup"),
			provErr:        errors.New("db hiccup"),
			wantCardMethod: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := &fakePatcherQueries{
				taskChannelIngested: true,
				installation: Installation{
					ID:          instID,
					WorkspaceID: wsID,
					AppID:       "cli_test",
					Status:      string(InstallationActive),
				},
				delivery: db.ChannelTaskDelivery{
					BindingID:        bindingID,
					InstallationID:   instID,
					ChannelType:      channelTypeFeishu,
					ChannelChatID:    tc.channelChatID,
					ChatType:         string(ChatTypeGroup),
					RouteRevision:    7,
					ChannelMessageID: pgtype.Text{String: "om_trigger", Valid: true},
					Config:           tc.config,
				},
			}
			q := &provenanceRecordingPatcherQueries{
				fakePatcherQueries: base,
				recordErr:          tc.recordErr,
				provErr:            tc.provErr,
			}
			sender := &fakeAPIClient{
				mdCardReturn:   tc.wantSentMsgID,
				textSendReturn: tc.wantSentMsgID,
			}
			p := NewPatcher(q, fakeCreds{secret: "secret"}, sender, PatcherConfig{Logger: newDiscardLogger()})

			err := p.processEvent(t.Context(), events.Event{
				Type:          protocol.EventChatDone,
				TaskID:        uuidString(taskID),
				ChatSessionID: uuidString(sessionID),
				Payload: protocol.ChatDonePayload{
					TaskID:        uuidString(taskID),
					ChatSessionID: uuidString(sessionID),
					Content:       tc.content,
				},
			})
			if err != nil {
				t.Fatalf("processEvent() error = %v", err)
			}
			if tc.wantCardMethod && len(sender.mdCardSent) != 1 {
				t.Fatalf("expected 1 markdown card send, got %d", len(sender.mdCardSent))
			}
			if !tc.wantCardMethod && len(sender.textSent) != 1 {
				t.Fatalf("expected 1 text send, got %d", len(sender.textSent))
			}
			if len(q.recordedOutbound) != 1 {
				t.Fatalf("recordedOutbound = %+v, want 1 row", q.recordedOutbound)
			}
			rec := q.recordedOutbound[0]
			if rec.OutboundInstallationID != instID || rec.OutboundChannelType != channelTypeFeishu ||
				rec.OutboundMessageID != tc.wantSentMsgID || rec.OutboundBindingID != bindingID ||
				rec.OutboundRouteRevision != 7 || rec.OutboundTaskID != taskID || rec.OutboundKind != "task_reply" {
				t.Fatalf("unexpected outbound record: %+v", rec)
			}
			if len(q.recordedProv) != 1 {
				t.Fatalf("recordedProv = %+v, want 1 update", q.recordedProv)
			}
			prov := q.recordedProv[0]
			if prov.ChannelType.String != channelTypeFeishu || prov.InstallationID != instID ||
				prov.ChannelChatID.String != tc.wantChatID || prov.TaskID != taskID ||
				len(prov.MessageIds) != 1 || prov.MessageIds[0] != tc.wantSentMsgID {
				t.Fatalf("unexpected provenance update: %+v", prov)
			}
		})
	}
}

type fakeOutboundReplyQueries struct {
	installations  map[string]db.ChannelInstallation
	outboundRows   []db.ChannelOutboundMessage
	messagesByTask map[string]db.ChatMessage
	sessionsByID   map[string]db.ChatSession
	attsByMsgID    map[string][]db.Attachment
}

func (f *fakeOutboundReplyQueries) GetChannelInstallationByAppID(_ context.Context, arg db.GetChannelInstallationByAppIDParams) (db.ChannelInstallation, error) {
	if inst, ok := f.installations[arg.AppID]; ok {
		return inst, nil
	}
	return db.ChannelInstallation{}, pgx.ErrNoRows
}

func (f *fakeOutboundReplyQueries) ListChannelOutboundMessagesByIDs(_ context.Context, arg db.ListChannelOutboundMessagesByIDsParams) ([]db.ChannelOutboundMessage, error) {
	want := make(map[string]bool, len(arg.ChannelMessageIds))
	for _, id := range arg.ChannelMessageIds {
		want[id] = true
	}
	var out []db.ChannelOutboundMessage
	for _, row := range f.outboundRows {
		if row.InstallationID == arg.InstallationID && want[row.ChannelMessageID] {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeOutboundReplyQueries) GetChatMessageByTaskAssistant(_ context.Context, taskID pgtype.UUID) (db.ChatMessage, error) {
	if msg, ok := f.messagesByTask[uuidString(taskID)]; ok {
		return msg, nil
	}
	return db.ChatMessage{}, pgx.ErrNoRows
}

func (f *fakeOutboundReplyQueries) GetChatSession(_ context.Context, id pgtype.UUID) (db.ChatSession, error) {
	if sess, ok := f.sessionsByID[uuidString(id)]; ok {
		return sess, nil
	}
	return db.ChatSession{}, pgx.ErrNoRows
}

func (f *fakeOutboundReplyQueries) ListAttachmentsByChatMessage(_ context.Context, arg db.ListAttachmentsByChatMessageParams) ([]db.Attachment, error) {
	var out []db.Attachment
	for _, att := range f.attsByMsgID[uuidString(arg.ChatMessageID)] {
		if att.WorkspaceID == arg.WorkspaceID {
			out = append(out, att)
		}
	}
	return out, nil
}

func TestDBOutboundReplyResolverScoping(t *testing.T) {
	t.Parallel()
	instID := uuidFromString(t, "11111111-1111-4111-8111-111111111111")
	wsID := uuidFromString(t, "22222222-2222-4222-8222-222222222222")
	otherWSID := uuidFromString(t, "99999999-9999-4999-8999-999999999999")
	sessionID := uuidFromString(t, "33333333-3333-4333-8333-333333333333")
	archivedSessionID := uuidFromString(t, "33333333-3333-4333-8333-333333333334")
	taskGood := uuidFromString(t, "44444444-4444-4444-8444-444444444444")
	taskOtherChat := uuidFromString(t, "44444444-4444-4444-8444-444444444445")
	taskArchived := uuidFromString(t, "44444444-4444-4444-8444-444444444446")
	msgGoodID := uuidFromString(t, "55555555-5555-4555-8555-555555555555")
	attGoodID := uuidFromString(t, "66666666-6666-4666-8666-666666666666")

	q := &fakeOutboundReplyQueries{
		installations: map[string]db.ChannelInstallation{
			"cli_active":  {ID: instID, WorkspaceID: wsID, Status: string(InstallationActive)},
			"cli_revoked": {ID: instID, WorkspaceID: wsID, Status: string(InstallationRevoked)},
		},
		outboundRows: []db.ChannelOutboundMessage{
			{InstallationID: instID, ChannelType: channelTypeFeishu, ChannelMessageID: "om_good", TaskID: taskGood, OutboundKind: "task_reply"},
			{InstallationID: instID, ChannelType: channelTypeFeishu, ChannelMessageID: "om_other_chat", TaskID: taskOtherChat, OutboundKind: "task_reply"},
			{InstallationID: instID, ChannelType: channelTypeFeishu, ChannelMessageID: "om_archived", TaskID: taskArchived, OutboundKind: "task_reply"},
			{InstallationID: instID, ChannelType: channelTypeFeishu, ChannelMessageID: "om_notice", TaskID: taskGood, OutboundKind: "notice"},
		},
		messagesByTask: map[string]db.ChatMessage{
			uuidString(taskGood): {
				ID: msgGoodID, ChatSessionID: sessionID, Role: "assistant", Content: "## 原型草图\n已生成三张方案图",
				ChannelOutboundType:           pgtype.Text{String: channelTypeFeishu, Valid: true},
				ChannelOutboundInstallationID: instID,
				ChannelOutboundChatID:         pgtype.Text{String: "oc_group", Valid: true},
			},
			uuidString(taskOtherChat): {
				ID: uuidFromString(t, "55555555-5555-4555-8555-555555555556"), ChatSessionID: sessionID, Role: "assistant", Content: "secret from other chat",
				ChannelOutboundType:           pgtype.Text{String: channelTypeFeishu, Valid: true},
				ChannelOutboundInstallationID: instID,
				ChannelOutboundChatID:         pgtype.Text{String: "oc_secret", Valid: true},
			},
			uuidString(taskArchived): {
				ID: uuidFromString(t, "55555555-5555-4555-8555-555555555557"), ChatSessionID: archivedSessionID, Role: "assistant", Content: "archived",
				ChannelOutboundType:           pgtype.Text{String: channelTypeFeishu, Valid: true},
				ChannelOutboundInstallationID: instID,
				ChannelOutboundChatID:         pgtype.Text{String: "oc_group", Valid: true},
			},
		},
		sessionsByID: map[string]db.ChatSession{
			uuidString(sessionID):         {ID: sessionID, WorkspaceID: wsID, Status: "active"},
			uuidString(archivedSessionID): {ID: archivedSessionID, WorkspaceID: wsID, Status: "archived"},
		},
		attsByMsgID: map[string][]db.Attachment{
			uuidString(msgGoodID): {
				{ID: attGoodID, WorkspaceID: wsID, Filename: "prototype.png", ContentType: "image/png", SizeBytes: 123},
				{ID: uuidFromString(t, "66666666-6666-4666-8666-666666666667"), WorkspaceID: otherWSID, Filename: "leak.png", ContentType: "image/png", SizeBytes: 45},
			},
		},
	}

	resolver := NewDBOutboundReplyResolver(q, newDiscardLogger())
	got := resolver.ResolveOutboundReplies(t.Context(), "cli_active", "oc_group", []string{"om_good", "om_other_chat", "om_archived", "om_notice", "om_good"})
	if len(got) != 1 {
		t.Fatalf("resolved = %+v, want only om_good", got)
	}
	reply := got["om_good"]
	if reply.ChatMessageID != uuidString(msgGoodID) || reply.Content != "## 原型草图\n已生成三张方案图" {
		t.Fatalf("unexpected reply: %+v", reply)
	}
	if len(reply.Attachments) != 1 || reply.Attachments[0].ID != uuidString(attGoodID) || reply.Attachments[0].Filename != "prototype.png" {
		t.Fatalf("unexpected attachments: %+v", reply.Attachments)
	}

	if revoked := resolver.ResolveOutboundReplies(t.Context(), "cli_revoked", "oc_group", []string{"om_good"}); len(revoked) != 0 {
		t.Fatalf("revoked installation resolved replies: %+v", revoked)
	}
	if crossChat := resolver.ResolveOutboundReplies(t.Context(), "cli_active", "oc_other", []string{"om_good"}); len(crossChat) != 0 {
		t.Fatalf("cross-chat resolved replies: %+v", crossChat)
	}
}

type fakeOutboundReplyResolver map[string]OutboundReply

func (f fakeOutboundReplyResolver) ResolveOutboundReplies(_ context.Context, _ string, _ ChatID, ids []string) map[string]OutboundReply {
	out := make(map[string]OutboundReply)
	for _, id := range ids {
		if r, ok := f[id]; ok {
			out[id] = r
		}
	}
	return out
}

type readableFakeMediaStorage struct {
	fakeMediaStorage
	objects map[string][]byte
}

func (s *readableFakeMediaStorage) KeyFromURL(rawURL string) string {
	return strings.TrimPrefix(rawURL, "https://storage.example/")
}

func (s *readableFakeMediaStorage) GetReader(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := s.objects[key]
	if !ok {
		return nil, errors.New("object not found")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func TestEnrichQuotedBotInteractiveCardRecoversTextAndAttachments(t *testing.T) {
	t.Parallel()
	wsID := uuidFromString(t, "11111111-1111-4111-8111-111111111111")
	sourceChatMsgID := uuidFromString(t, "77777777-7777-4777-8777-777777777777")
	attID := uuidFromString(t, "88888888-8888-4888-8888-888888888888")

	fake := newEnricherFake()
	botCard := LarkMessage{
		MessageID:   "om_bot_card",
		MessageType: "interactive",
		SenderType:  "app",
		SenderID:    "cli_bot",
		CreateTime:  "1000",
		ThreadID:    "omt_new_topic",
		Content:     `{"title":""}`,
	}
	fake.byID["om_bot_card"] = []LarkMessage{botCard}
	fake.byChat["oc_group"] = []LarkMessage{botCard}

	outbound := fakeOutboundReplyResolver{
		"om_bot_card": {
			ChatMessageID: uuidString(sourceChatMsgID),
			Content:       "这是上一版移动端原型，包含 3 个推荐问题模块。",
			Attachments: []OutboundReplyAttachment{
				{ID: uuidString(attID), Filename: "prototype.png", ContentType: "image/png", SizeBytes: 12},
			},
		},
	}

	in := InboundMessage{
		AppID:          "cli_test",
		MessageID:      "om_reply_in_topic",
		MessageType:    "text",
		Body:           "把红框里的推荐问题删掉",
		CommandBody:    "把红框里的推荐问题删掉",
		ChatID:         "oc_group",
		ChatType:       ChatTypeGroup,
		ThreadID:       "omt_new_topic",
		ParentID:       "om_bot_card",
		RootID:         "om_bot_card",
		SenderOpenID:   "ou_chen",
		AddressedToBot: true,
		CreateTime:     "2000",
	}
	fake.userNames = map[string]string{"ou_chen": "陈晨"}

	out := enrich(t, fake, in, InboundEnricherConfig{
		RecentContextSize: 10,
		OutboundReplies:   outbound,
	})

	if strings.Contains(out.Body, "[interactive card]") {
		t.Fatalf("quoted bot card degraded to placeholder: %s", out.Body)
	}
	if !strings.Contains(out.Body, `sender="Bot" type="interactive"`) ||
		!strings.Contains(out.Body, "这是上一版移动端原型，包含 3 个推荐问题模块。") {
		t.Fatalf("quoted bot card text lost: %s", out.Body)
	}
	if len(out.ContextMedia) != 1 {
		t.Fatalf("ContextMedia = %+v, want 1 stored attachment", out.ContextMedia)
	}
	cm := out.ContextMedia[0]
	if cm.MessageID != uuidString(sourceChatMsgID) || cm.ResourceKey != uuidString(attID) ||
		cm.FetchType != storedMediaFetchType || cm.Type != channel.MsgTypeImage || cm.Filename != "prototype.png" {
		t.Fatalf("unexpected ContextMedia: %+v", cm)
	}
	if !strings.Contains(out.Body, cm.Placeholder+" (prototype.png)") {
		t.Fatalf("attachment marker missing from quoted body: %s", out.Body)
	}

	// Verify FeishuMediaResolver re-binds the stored attachment from Multica's
	// object store without calling Lark's download endpoint.
	api := &fakeSender{}
	storage := &readableFakeMediaStorage{
		objects: map[string][]byte{
			"workspaces/ws/orig/prototype.png": []byte("png-raw-data"),
		},
	}
	ledger := &fakeMediaLedger{}
	resolver := NewFeishuMediaResolver(api, fakeCreds{secret: "plain"}, storage, ledger, newDiscardLogger())
	resolver.SetStoredAttachments(&fakeOutboundReplyQueries{
		attsByMsgID: map[string][]db.Attachment{
			uuidString(sourceChatMsgID): {
				{
					ID:          attID,
					WorkspaceID: wsID,
					Filename:    "prototype.png",
					ContentType: "image/png",
					SizeBytes:   12,
					Url:         "https://storage.example/workspaces/ws/orig/prototype.png",
				},
			},
		},
	})
	msg := channelMessageFromLark(out)
	if !resolver.HasMedia(msg) {
		t.Fatal("stored attachment on quoted bot card did not trigger media pipeline")
	}
	inst := testMediaInstallation(t)
	inst.WorkspaceID = wsID
	resolved := resolver.ResolveMedia(t.Context(), inst, engine.ResolvedIdentity{},
		uuidFromString(t, "22222222-2222-4222-8222-222222222222"),
		uuidFromString(t, "33333333-3333-4333-8333-333333333333"),
		msg)

	if len(api.downloadCalls) != 0 {
		t.Fatalf("stored attachment should not call Lark download API: %+v", api.downloadCalls)
	}
	if len(storage.uploads) != 1 || string(storage.uploads[0].data) != "png-raw-data" {
		t.Fatalf("unexpected uploads: %+v", storage.uploads)
	}
	if len(resolved.MediaRefs) != 1 {
		t.Fatalf("MediaRefs = %+v, want 1", resolved.MediaRefs)
	}
	ref := resolved.MediaRefs[0]
	if ref.Type != channel.MsgTypeImage || ref.Filename != "prototype.png" ||
		ref.MimeType != "image/png" || ref.SizeBytes != 12 ||
		ref.InlinePlaceholder != cm.Placeholder || !ref.InlineIDOnly || ref.InlineCount != 1 {
		t.Fatalf("unexpected MediaRef: %+v", ref)
	}

	// Cross-workspace stored attachment must be rejected cleanly.
	otherInst := inst
	otherInst.WorkspaceID = uuidFromString(t, "99999999-9999-4999-8999-999999999999")
	otherStorage := &readableFakeMediaStorage{objects: storage.objects}
	otherResolver := NewFeishuMediaResolver(api, fakeCreds{secret: "plain"}, otherStorage, &fakeMediaLedger{}, newDiscardLogger())
	otherResolver.SetStoredAttachments(resolver.attachments)
	crossWS := otherResolver.ResolveMedia(t.Context(), otherInst, engine.ResolvedIdentity{},
		uuidFromString(t, "22222222-2222-4222-8222-222222222222"),
		uuidFromString(t, "33333333-3333-4333-8333-333333333334"),
		msg)
	if len(crossWS.MediaRefs) != 0 || len(otherStorage.uploads) != 0 {
		t.Fatalf("cross-workspace stored attachment was resolved: refs=%+v uploads=%+v", crossWS.MediaRefs, otherStorage.uploads)
	}
}

func TestEnrichDeletedBotCardIsNotResurrectedFromDB(t *testing.T) {
	t.Parallel()
	fake := newEnricherFake()
	fake.byID["om_deleted_card"] = []LarkMessage{
		{MessageID: "om_deleted_card", MessageType: "interactive", SenderType: "app", Deleted: true},
	}
	out := enrich(t, fake, InboundMessage{
		AppID: "cli_test", MessageID: "om_trigger", MessageType: "text", Body: "继续",
		ChatID: "oc_group", ChatType: ChatTypeGroup, ParentID: "om_deleted_card", AddressedToBot: true,
	}, InboundEnricherConfig{
		OutboundReplies: fakeOutboundReplyResolver{
			"om_deleted_card": {ChatMessageID: "77777777-7777-4777-8777-777777777777", Content: "must not appear"},
		},
	})
	if strings.Contains(out.Body, "must not appear") || !strings.Contains(out.Body, "unable to fetch") {
		t.Fatalf("deleted bot card leaked from DB: %s", out.Body)
	}
}

func TestEnrichForwardedBotCardKeepsChatMessageOwner(t *testing.T) {
	t.Parallel()
	sourceChatMsgID := "77777777-7777-4777-8777-777777777777"
	attID := "88888888-8888-4888-8888-888888888888"
	fake := newEnricherFake()
	fake.byID["om_fwd"] = []LarkMessage{
		{MessageID: "om_fwd", MessageType: larkMsgTypeMergeForward, SenderType: "user", SenderID: "ou_a"},
		{MessageID: "om_bot_card", MessageType: "interactive", SenderType: "app", CreateTime: "1000"},
	}
	out := enrich(t, fake, InboundMessage{
		AppID: "cli_test", MessageID: "om_trigger", MessageType: "text", Body: "看看转发的方案",
		ChatID: "oc_group", ChatType: ChatTypeGroup, ParentID: "om_fwd", AddressedToBot: true,
	}, InboundEnricherConfig{
		OutboundReplies: fakeOutboundReplyResolver{
			"om_bot_card": {
				ChatMessageID: sourceChatMsgID,
				Content:       "转发的卡片正文",
				Attachments:   []OutboundReplyAttachment{{ID: attID, Filename: "spec.pdf", ContentType: "application/pdf", SizeBytes: 42}},
			},
		},
	})
	if !strings.Contains(out.Body, "转发的卡片正文") || len(out.ContextMedia) != 1 ||
		out.ContextMedia[0].MessageID != sourceChatMsgID || out.ContextMedia[0].FetchType != storedMediaFetchType ||
		out.ContextMedia[0].Type != channel.MsgTypeFile {
		t.Fatalf("forwarded bot card not preserved: body=%s media=%+v", out.Body, out.ContextMedia)
	}
}

func TestEnrichRecentContextResolvesBotCardTextWithoutDownloadingMedia(t *testing.T) {
	t.Parallel()
	fake := newEnricherFake()
	fake.byChat["oc_g"] = []LarkMessage{
		textMsg("om_trigger", "ou_user", "按上面的继续改", "4000"),
		cardMsg("om_unresolved_card", "3000"),
		cardMsg("om_resolved_card", "2000"),
		textMsg("om_user_1", "ou_alice", "先出个首页草图", "1000"),
	}
	out := enrich(t, fake, InboundMessage{
		AppID: "cli_test", MessageID: "om_trigger", MessageType: "text", Body: "按上面的继续改",
		ChatID: "oc_g", ChatType: ChatTypeGroup, AddressedToBot: true, CreateTime: "4000",
	}, InboundEnricherConfig{
		RecentContextSize: 10,
		OutboundReplies: fakeOutboundReplyResolver{
			"om_resolved_card": {
				ChatMessageID: "77777777-7777-4777-8777-777777777777",
				Content:       "这是首页草图说明",
				Attachments: []OutboundReplyAttachment{
					{ID: "88888888-8888-4888-8888-888888888888", Filename: "home.png", ContentType: "image/png", SizeBytes: 99},
				},
			},
		},
	})

	want := `<recent_context count="2">
[User 1]: 先出个首页草图
[Bot]: 这是首页草图说明
</recent_context>

按上面的继续改`
	if out.Body != want {
		t.Fatalf("body\n got = %q\nwant = %q", out.Body, want)
	}
	if len(out.ContextMedia) != 0 {
		t.Fatalf("automatic recent context must not collect historical media: %+v", out.ContextMedia)
	}
	if strings.Contains(out.Body, "[interactive card]") {
		t.Fatalf("unresolved bot card placeholder leaked into recent_context: %q", out.Body)
	}
}

func TestEnrichRecentContextAllUnresolvedCardsOmitsEmptyBlock(t *testing.T) {
	t.Parallel()
	fake := newEnricherFake()
	fake.byChat["oc_g"] = []LarkMessage{
		textMsg("om_trigger", "ou_user", "你好", "2000"),
		cardMsg("om_unresolved_card", "1000"),
	}
	out := enrich(t, fake, InboundMessage{
		AppID: "cli_test", MessageID: "om_trigger", MessageType: "text", Body: "你好",
		ChatID: "oc_g", ChatType: ChatTypeGroup, AddressedToBot: true, CreateTime: "2000",
	}, InboundEnricherConfig{
		RecentContextSize: 10,
		OutboundReplies:   fakeOutboundReplyResolver{},
	})
	if out.Body != "你好" {
		t.Fatalf("body = %q, want bare trigger message without empty recent_context", out.Body)
	}
}
