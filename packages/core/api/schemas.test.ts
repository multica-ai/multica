import { describe, expect, it } from "vitest";
import {
  AgentTaskSchema,
  AnswerCommentQuestionResponseSchema,
  EMPTY_ANSWER_COMMENT_QUESTION_RESPONSE,
  GitHubInstallationSchema,
  IssueSchema,
  IssueWaitingSummaryRowSchema,
  AppConfigSchema,
  WecomInstallationSchema,
  ListWecomInstallationsResponseSchema,
  RedeemWecomBindingTokenResponseSchema,
  EMPTY_WECOM_INSTALLATION,
  EMPTY_LIST_WECOM_INSTALLATIONS_RESPONSE,
  EMPTY_REDEEM_WECOM_BINDING_TOKEN_RESPONSE,
  TelegramInstallationSchema,
  ListTelegramInstallationsResponseSchema,
  RedeemTelegramBindingTokenResponseSchema,
  EMPTY_TELEGRAM_INSTALLATION,
  EMPTY_LIST_TELEGRAM_INSTALLATIONS_RESPONSE,
  EMPTY_REDEEM_TELEGRAM_BINDING_TOKEN_RESPONSE,
  AgentTaskListSchema,
  ReassignTaskResponseSchema,
  AgentActivityBucketListSchema,
  TaskMessageListSchema,
  TaskToolApprovalsSchema,
  AutopilotQuotaUsageSchema,
  AutopilotRunSchema,
  FALLBACK_AUTOPILOT_RUN,
  CommentTriggerPreviewSchema,
  DashboardAgentRunTimeListSchema,
  DashboardRunTimeDailyListSchema,
  DashboardFailureByAgentListSchema,
  DashboardFailureDailyListSchema,
  DashboardUsageByAgentListSchema,
  DashboardUsageDailyListSchema,
  ChatDraftRestoresResponseSchema,
  ChatMessageListSchema,
  ChatMessagesPageSchema,
  ChatMessageSchema,
  ChatPendingTaskSchema,
  ChatQueuedTaskSchema,
  ChatSessionListSchema,
  ChatSessionSchema,
  PrioritizeQueuedChatTaskResponseSchema,
  ReorderQueuedChatTasksResponseSchema,
  CreateFeedbackResponseSchema,
  DuplicateIssueErrorBodySchema,
  EMPTY_CHAT_DRAFT_RESTORES,
  EMPTY_CHAT_PENDING_TASK,
  EMPTY_CHAT_QUEUED_TASK,
  EMPTY_CHAT_SESSION,
  EMPTY_PRIORITIZE_QUEUED_CHAT_TASK_RESPONSE,
  EMPTY_REORDER_QUEUED_CHAT_TASKS_RESPONSE,
  EMPTY_CREATE_FEEDBACK_RESPONSE,
  EMPTY_INBOX_ITEMS,
  EMPTY_INBOX_UNREAD_SUMMARY,
  EMPTY_SNOOZED_INBOX,
  EMPTY_SEARCH_PROJECTS_RESPONSE,
  EMPTY_USER,
  InboxItemListSchema,
  InboxUnreadSummarySchema,
  SnoozedInboxListSchema,
  SnoozeInboxIssueSchema,
  UnsnoozeInboxItemSchema,
  UnsnoozeInboxIssueSchema,
  IssueTriggerPreviewSchema,
  ListIssuesResponseSchema,
  ListPropertiesResponseSchema,
  MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
  RuntimeModelListRequestSchema,
  SearchProjectsResponseSchema,
  RuntimeUsageByAgentListSchema,
  RuntimeUsageListSchema,
  SendChatMessageResponseSchema,
  SquadBriefsResponseSchema,
  SquadExportPreviewSchema,
  SquadListSchema,
  SquadSchema,
  SourceContextPreviewSchema,
  EMPTY_SQUAD_BRIEFS,
  EMPTY_SQUAD_EXPORT_PREVIEW,
  TimelineEntriesSchema,
  UserSchema,
  PluginInstallationSchema,
  PluginInstallationListResponseSchema,
  PluginMCPToolListSchema,
  PluginPreviewSchema,
  EMPTY_PLUGIN_INSTALLATION_LIST,
  EMPTY_PLUGIN_PREVIEW,
} from "./schemas";
import { IssueViewSchema, IssueViewListSchema, SidebarProjectPrefsDocSchema } from "./schemas";
import type { SidebarIssueAssignee } from "../issues/stores/sidebar-tree-store";
import {
  ListIssueStatusesResponseSchema,
  IssueStatusEntrySchema,
  EMPTY_LIST_ISSUE_STATUSES_RESPONSE,
  EMPTY_ISSUE_STATUS_ENTRY,
} from "./schemas";
import { IssueUnreadPageSchema, EMPTY_ISSUE_UNREAD_PAGE } from "./schemas";
import { parseWithFallback } from "./schema";

describe("IssueUnreadPageSchema", () => {
  const endpoint = "GET /api/issues/unread";

  it("defaults missing run fields and next_cursor to null", () => {
    const parsed = parseWithFallback(
      {
        items: [
          {
            issue_id: "i-1", outcome: "completed", agent_id: "a-1", task_id: "t-1", comment_id: "c-1",
            created_at: "2026-01-01T00:00:00Z",
          },
          { issue_id: "i-2", outcome: "manual", created_at: "2026-01-01T00:00:00Z", extra: true },
        ],
      },
      IssueUnreadPageSchema,
      EMPTY_ISSUE_UNREAD_PAGE,
      { endpoint },
    );
    expect(parsed.items.map((u) => [u.issue_id, u.agent_id, u.task_id, u.comment_id])).toEqual([
      ["i-1", "a-1", "t-1", "c-1"],
      ["i-2", null, null, null],
    ]);
    expect(parsed.next_cursor).toBeNull();
  });

  it("falls back to an empty last page for a malformed body", () => {
    expect(parseWithFallback({ items: "nope" }, IssueUnreadPageSchema, EMPTY_ISSUE_UNREAD_PAGE, { endpoint })).toEqual(
      EMPTY_ISSUE_UNREAD_PAGE,
    );
    expect(parseWithFallback(null, IssueUnreadPageSchema, EMPTY_ISSUE_UNREAD_PAGE, { endpoint })).toEqual(
      EMPTY_ISSUE_UNREAD_PAGE,
    );
  });
});

const baseIssue = {
  id: "11111111-1111-1111-1111-111111111111",
  workspace_id: "ws-1",
  number: 1,
  identifier: "MUL-1",
  title: "Test",
  description: null,
  status: "todo",
  priority: "medium",
  assignee_type: null,
  assignee_id: null,
  creator_type: "member",
  creator_id: "user-1",
  parent_issue_id: null,
  project_id: null,
  position: 0,
  stage: null,
  start_date: null,
  due_date: null,
  metadata: {},
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
};

describe("ChatSessionSchema", () => {
  const baseSession = {
    id: "chat-1",
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "user-1",
    title: "Channel chat",
    status: "active",
    has_unread: false,
    created_at: "2026-08-18T00:00:00Z",
    updated_at: "2026-08-18T00:00:00Z",
  };

  it("accepts channel route metadata and leaves it absent for first-party Chats", () => {
    expect(ChatSessionSchema.parse(baseSession).channel_source).toBeUndefined();

    const parsed = ChatSessionSchema.parse({
      ...baseSession,
      channel_source: {
        channel_type: "slack",
        installation_id: "installation-1",
        route_revision: 3,
      },
      is_current_channel_route: false,
    });
    expect(parsed.channel_source).toEqual({
      channel_type: "slack",
      installation_id: "installation-1",
      route_revision: 3,
    });
    expect(parsed.is_current_channel_route).toBe(false);
  });

  it("degrades malformed session metadata without dropping the Chat", () => {
    const parsed = ChatSessionSchema.parse({
      ...baseSession,
      channel_source: { channel_type: 42 },
      is_current_channel_route: "yes",
    });
    expect(parsed.channel_source).toBeUndefined();
    expect(parsed.is_current_channel_route).toBeUndefined();
    expect(parsed.id).toBe("chat-1");

    expect(parseWithFallback({ id: 42 }, ChatSessionSchema, EMPTY_CHAT_SESSION, {
      endpoint: "GET /api/chat/sessions/:id",
    })).toEqual(EMPTY_CHAT_SESSION);
  });

  it("drops one malformed list item without hiding the other Chats", () => {
    const parsed = ChatSessionListSchema.parse([
      baseSession,
      { ...baseSession, id: 42 },
      {
        ...baseSession,
        id: "onboarding-chat",
        last_message: {
          content: "Welcome",
          role: "assistant",
          created_at: "2026-08-18T00:00:00Z",
          message_kind: "onboarding_opening",
        },
      },
    ]);

    expect(parsed.map((session) => session.id)).toEqual(["chat-1", "onboarding-chat"]);
    expect(parsed[1]?.last_message?.message_kind).toBe("onboarding_opening");
  });
});
describe("IssueSchema (via ListIssuesResponseSchema)", () => {
  it("keeps older and malformed blocker projections from breaking an issue list", () => {
    for (const fields of [{}, { blocked_count: "one", blocked_by: "bad" }, { blocked_count: -1, blocked_by: [{}] }]) {
      const parsed = ListIssuesResponseSchema.parse({ issues: [{ ...baseIssue, ...fields }], total: 1 });
      expect(parsed.issues[0]?.id).toBe(baseIssue.id);
      expect(parsed.issues[0]?.blocked_count).toBeUndefined();
      expect(parsed.issues[0]?.blocked_by).toBeUndefined();
    }
  });
  it("reads blocking from a detail response and tolerates it missing or malformed", () => {
    const dependent = { id: "d", identifier: "MUL-3", title: "Dashboard", status: "todo", via: "manual", closed: false };
    const parsed = ListIssuesResponseSchema.parse({
      issues: [{ ...baseIssue, blocking: [dependent] }, { ...baseIssue, blocking: "bad" }, baseIssue],
      total: 3,
    });
    expect(parsed.issues.map((issue) => issue.blocking)).toEqual([[dependent], undefined, undefined]);
  });
  it("reads a list row that carries no description", () => {
    const { description: _omitted, ...withoutDescription } = baseIssue;
    const parsed = ListIssuesResponseSchema.parse({ issues: [baseIssue, withoutDescription], total: 2 });
    expect(parsed.issues.map((issue) => issue.description)).toEqual([null, null]);
  });
  it("carries manual and stage blockers independently of status", () => {
    const blocker = { id: "b", identifier: "MUL-2", title: "Contract", status: "done", via: "stage", closed: true };
    const parsed = ListIssuesResponseSchema.parse({ issues: [{ ...baseIssue, blocked_by: [blocker], blocked_count: 0 }], total: 1 });
    expect(parsed.issues[0]?.blocked_by).toEqual([blocker]);
    expect(parsed.issues[0]?.status).toBe(baseIssue.status);
  });

  // A custom status key can be derived rather than readable — "客户确认" becomes
  // `in_review_2` — so the display name travels with it. The field has to
  // survive a server that predates it, since an issue that fails validation
  // degrades to a stub rather than losing one field. (MUL-6749)
  it("carries a custom status's display name", () => {
    const parsed = ListIssuesResponseSchema.parse({
      issues: [{ ...baseIssue, status: "in_review_2", status_name: "客户确认" }],
      total: 1,
    });
    expect(parsed.issues[0]?.status_name).toBe("客户确认");
  });
  it("drops only a malformed status_name, keeping the issue and the list", () => {
    for (const bad of [42, { name: "x" }, ["x"], true]) {
      const parsed = ListIssuesResponseSchema.parse({
        issues: [{ ...baseIssue, status: "in_review_2", status_name: bad }],
        total: 1,
      });
      expect(parsed.issues).toHaveLength(1);
      expect(parsed.issues[0]?.id).toBe(baseIssue.id);
      expect(parsed.issues[0]?.status).toBe("in_review_2");
      expect(parsed.issues[0]?.status_name).toBeUndefined();
    }
  });
  it("still parses an issue from a server that does not send status_name", () => {
    const { status_name: _omitted, ...withoutName } = { ...baseIssue, status_name: "x" };
    const parsed = ListIssuesResponseSchema.parse({ issues: [withoutName], total: 1 });
    expect(parsed.issues[0]?.id).toBe(baseIssue.id);
    expect(parsed.issues[0]?.status_name).toBeUndefined();
  });
  it("drops a malformed sub-issue layout hint without losing the issue", () => {
    const layout = (value: unknown) =>
      ListIssuesResponseSchema.parse({ issues: [{ ...baseIssue, sub_issue_layout: value }], total: 1 }).issues[0];
    expect(layout({ total: 5, groups: 2 })).toMatchObject({ sub_issue_layout: { total: 5, groups: 2 } });
    for (const bad of [null, { total: -1, groups: 0 }, { total: "5" }]) {
      expect(layout(bad)?.id).toBe(baseIssue.id);
      expect(layout(bad)?.sub_issue_layout).toBeUndefined();
    }
  });

  it("keeps the issue while independently dropping a malformed source context", () => {
    const parsed = ListIssuesResponseSchema.parse({
      issues: [{ ...baseIssue, source_context: { snapshot: "bad" } }],
      total: 1,
    });
    expect(parsed.issues[0]?.id).toBe(baseIssue.id);
    expect(parsed.issues[0]?.source_context).toBeUndefined();
  });
  it("parses source-context change reasons without requiring them from older servers", () => {
    const sourceContext = {
      id: "context-1",
      version: 1,
      usage: "read_only_historical_background",
      captured_at: "2026-08-21T12:00:00Z",
      display_state: "changed",
      source_issue_state: "changed",
      comment_thread_state: "unchanged",
      anchor_comment_state: "available",
      can_open_current_source: true,
      change_reasons: ["issue_description_attachments"],
      change_details: {
        changed_comment_ids: ["comment-1"],
        added_comments: [{
          id: "comment-2", parent_id: "comment-1", type: "comment", content: "new reply",
          author: { type: "member", id: "user-2", name: "Bob" },
          created_at: "later", updated_at: "later", revision: 1, attachments: [],
        }],
        removed_comment_ids: ["comment-3"],
        description_attachment_changes: [{
          kind: "removed", attachment_id: "attachment-1", filename: "old.txt",
        }],
      },
      snapshot: {
        source_issue: {
          id: "issue-1", identifier: "MUL-1", number: 1, title: "Source",
          description: null, created_at: "now", updated_at: "now", revision: 1,
          attachments: [],
        },
        comment_thread: [{
          id: "comment-1", parent_id: null, type: "comment", content: "history",
          author: { type: "member", id: "user-1", name: "Alice" },
          created_at: "now", updated_at: "now", revision: 1, attachments: [],
        }],
        anchor_comment_id: "comment-1",
      },
    };
    const parsed = ListIssuesResponseSchema.parse({
      issues: [{ ...baseIssue, source_context: sourceContext }],
      total: 1,
    });
    expect(parsed.issues[0]?.source_context?.change_reasons).toEqual(["issue_description_attachments"]);
    expect(parsed.issues[0]?.source_context?.change_details).toEqual(sourceContext.change_details);

    const { change_reasons: _reasonsOmitted, change_details: _detailsOmitted, ...legacyContext } = sourceContext;
    const legacy = ListIssuesResponseSchema.parse({
      issues: [{ ...baseIssue, source_context: legacyContext }],
      total: 1,
    });
    expect(legacy.issues[0]?.source_context?.change_reasons).toBeUndefined();
    expect(legacy.issues[0]?.source_context?.change_details).toBeUndefined();

    const malformed = ListIssuesResponseSchema.parse({
      issues: [{
        ...baseIssue,
        source_context: {
          ...sourceContext,
          change_details: { ...sourceContext.change_details, added_comments: [{ id: 42 }] },
        },
      }],
      total: 1,
    });
    expect(malformed.issues[0]?.source_context).toBeUndefined();
  });

  it("parses detail-only autopilot_origin and drops malformed payloads safely", () => {
    const valid = ListIssuesResponseSchema.parse({
      issues: [{
        ...baseIssue,
        autopilot_origin: {
          autopilot_id: "ap-1",
          autopilot_title: "PR risk patrol",
          trigger_source: "webhook",
          triggered_at: "2026-12-09T09:00:00Z",
          webhook_event: "pull_request.opened",
        },
      }],
      total: 1,
    });
    expect(valid.issues[0]?.autopilot_origin).toEqual({
      autopilot_id: "ap-1",
      autopilot_title: "PR risk patrol",
      trigger_source: "webhook",
      triggered_at: "2026-12-09T09:00:00Z",
      webhook_event: "pull_request.opened",
    });

    const absent = ListIssuesResponseSchema.parse({
      issues: [baseIssue],
      total: 1,
    });
    expect("autopilot_origin" in (absent.issues[0] ?? {})).toBe(false);

    const malformed = ListIssuesResponseSchema.parse({
      issues: [{ ...baseIssue, autopilot_origin: { autopilot_id: 123 } }],
      total: 1,
    });
    expect(malformed.issues[0]?.autopilot_origin).toBeUndefined();
  });
  it("accepts null activity during backfill and rejects malformed activity", () => {
    const parsed = ListIssuesResponseSchema.parse({
      issues: [{ ...baseIssue, last_activity_at: null }],
      total: 1,
    });
    expect(parsed.issues[0]?.last_activity_at).toBeNull();
    expect(() =>
      ListIssuesResponseSchema.parse({
        issues: [{ ...baseIssue, last_activity_at: 42 }],
        total: 1,
      }),
    ).toThrow();
  });

  it("accepts a primitive metadata KV map", () => {
    const payload = {
      issues: [
        {
          ...baseIssue,
          metadata: { pipeline_status: "waiting", pr_number: 3, is_blocked: true },
        },
      ],
      total: 1,
    };
    const parsed = ListIssuesResponseSchema.parse(payload);
    expect(parsed.issues[0]?.metadata).toEqual({
      pipeline_status: "waiting",
      pr_number: 3,
      is_blocked: true,
    });
  });

  it("defaults metadata to {} when the server omits it (older backend)", () => {
    const { metadata: _omit, ...issueWithoutMetadata } = baseIssue;
    const payload = { issues: [issueWithoutMetadata], total: 1 };
    const parsed = ListIssuesResponseSchema.parse(payload);
    expect(parsed.issues[0]?.metadata).toEqual({});
  });

  it("rejects metadata with non-primitive values (nested object)", () => {
    const payload = {
      issues: [{ ...baseIssue, metadata: { nested: { x: 1 } } }],
      total: 1,
    };
    expect(ListIssuesResponseSchema.safeParse(payload).success).toBe(false);
  });

  it("accepts a numeric stage", () => {
    const payload = { issues: [{ ...baseIssue, stage: 2 }], total: 1 };
    const parsed = ListIssuesResponseSchema.parse(payload);
    expect(parsed.issues[0]?.stage).toBe(2);
  });

  it("defaults stage to null when the server omits it (older backend)", () => {
    const { stage: _omit, ...issueWithoutStage } = baseIssue;
    const payload = { issues: [issueWithoutStage], total: 1 };
    const parsed = ListIssuesResponseSchema.parse(payload);
    expect(parsed.issues[0]?.stage).toBeNull();
  });

  it("accepts custom property values including multi_select arrays", () => {
    const payload = {
      issues: [
        {
          ...baseIssue,
          properties: { "def-1": "opt-a", "def-2": ["opt-x", "opt-y"], "def-3": 3.5, "def-4": true },
        },
      ],
      total: 1,
    };
    const parsed = ListIssuesResponseSchema.parse(payload);
    expect(parsed.issues[0]?.properties).toEqual({
      "def-1": "opt-a",
      "def-2": ["opt-x", "opt-y"],
      "def-3": 3.5,
      "def-4": true,
    });
  });

  it("defaults properties to {} when the server omits it (older backend)", () => {
    const parsed = ListIssuesResponseSchema.parse({ issues: [baseIssue], total: 1 });
    expect(parsed.issues[0]?.properties).toEqual({});
  });

  it("drops unknown-shaped property values instead of failing the issue parse", () => {
    // Forward compat: a future server type (actor/relation) may ship object
    // values. That one entry must disappear; the issue and its other
    // properties must survive — a full parse failure would blank the whole
    // list through parseWithFallback on installed desktop builds.
    const payload = {
      issues: [
        {
          ...baseIssue,
          properties: { "def-1": { nested: 1 }, "def-2": "opt-a" },
        },
      ],
      total: 1,
    };
    const parsed = ListIssuesResponseSchema.parse(payload);
    expect(parsed.issues[0]?.properties).toEqual({ "def-2": "opt-a" });
  });
});

describe("SourceContextPreviewSchema", () => {
  it("parses a thread-history preview and rejects a missing token", () => {
    const preview = {
      source_issue: {
        id: "issue-1", identifier: "MUL-1", number: 1, title: "Source",
        description: null, created_at: "now", updated_at: "now", revision: 1,
        attachments: [],
      },
      comment_thread: [{
        id: "comment-1", parent_id: null, type: "comment", content: "history",
        author: { type: "member", id: "user-1", name: "Alice" },
        created_at: "now", updated_at: "now", revision: 1, attachments: [],
      }],
      anchor_comment_id: "comment-1",
      capture_token: "sha256:token",
      limits: { comment_count: 1, text_bytes: 7, attachment_count: 0, attachment_bytes: 0 },
    };
    expect(SourceContextPreviewSchema.parse(preview).comment_thread).toHaveLength(1);
    expect(() => SourceContextPreviewSchema.parse({ ...preview, capture_token: "" })).toThrow();
  });

  it("normalizes null attachment lists from early source-context servers", () => {
    const preview = {
      source_issue: {
        id: "issue-1", identifier: "MUL-1", number: 1, title: "Source",
        description: null, created_at: "now", updated_at: "now", revision: 1,
        attachments: null,
      },
      comment_thread: [{
        id: "comment-1", parent_id: null, type: "comment", content: "history",
        author: { type: "member", id: "user-1", name: "Alice" },
        created_at: "now", updated_at: "now", revision: 1, attachments: null,
      }],
      anchor_comment_id: "comment-1",
      capture_token: "sha256:token",
      limits: { comment_count: 1, text_bytes: 7, attachment_count: 0, attachment_bytes: 0 },
    };

    const parsed = SourceContextPreviewSchema.parse(preview);
    expect(parsed.source_issue.attachments).toEqual([]);
    expect(parsed.comment_thread[0]?.attachments).toEqual([]);
  });
});

describe("IssuePropertySchema (via ListPropertiesResponseSchema)", () => {
  const baseProperty = {
    id: "22222222-2222-2222-2222-222222222222",
    workspace_id: "ws-1",
    name: "Severity",
    type: "select",
    description: "",
    icon: "flag",
    config: { options: [{ id: "opt-1", name: "Critical", color: "#ef4444" }] },
    position: 1,
    archived: false,
    archived_at: null,
    usage_count: 2,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };

  it("parses a full definition", () => {
    const parsed = ListPropertiesResponseSchema.parse({ properties: [baseProperty], total: 1 });
    expect(parsed.properties[0]?.config.options?.[0]?.name).toBe("Critical");
    expect(parsed.properties[0]?.icon).toBe("flag");
  });

  it("survives a malformed response by defaulting the list", () => {
    const parsed = ListPropertiesResponseSchema.parse({});
    expect(parsed.properties).toEqual([]);
    expect(parsed.total).toBe(0);
  });

  it("keeps unknown property types as strings (forward compat)", () => {
    const parsed = ListPropertiesResponseSchema.parse({
      properties: [{ ...baseProperty, type: "relation", config: {} }],
      total: 1,
    });
    expect(parsed.properties[0]?.type).toBe("relation");
  });

  it("defaults config when the server sends none", () => {
    const { config: _omit, ...withoutConfig } = baseProperty;
    const parsed = ListPropertiesResponseSchema.parse({ properties: [withoutConfig], total: 1 });
    expect(parsed.properties[0]?.config).toEqual({});
  });

  it("defaults icon for an older server response", () => {
    const { icon: _omit, ...withoutIcon } = baseProperty;
    const parsed = ListPropertiesResponseSchema.parse({ properties: [withoutIcon], total: 1 });
    expect(parsed.properties[0]?.icon).toBe("");
  });
});

// POST /api/issues/preview-trigger feeds this schema through parseWithFallback
// in client.previewIssueTrigger with fallback { triggers: [], total_count: 0 }
// (MUL-3375). The four entry points read it to decide "will this start a run",
// so malformed / missing / null drift must degrade to "nothing will start"
// rather than throw into the picker/modal.
const PREVIEW_FALLBACK = { triggers: [], total_count: 0 };
const PREVIEW_ENDPOINT = { endpoint: "POST /api/issues/preview-trigger" };

describe("IssueTriggerPreviewSchema", () => {
  it("parses a well-formed response", () => {
    const parsed = IssueTriggerPreviewSchema.parse({
      triggers: [
        { issue_id: "i1", agent_id: "a1", source: "assign" },
        { issue_id: "i2", agent_id: "a2", source: "status" },
      ],
      total_count: 2,
    });
    expect(parsed.total_count).toBe(2);
    expect(parsed.triggers).toHaveLength(2);
    expect(parsed.triggers[0]).toMatchObject({ issue_id: "i1", agent_id: "a1", source: "assign" });
  });

  it("defaults missing top-level fields (empty / older backend)", () => {
    const parsed = IssueTriggerPreviewSchema.parse({});
    expect(parsed.triggers).toEqual([]);
    expect(parsed.total_count).toBe(0);
  });

  it("defaults missing optional item fields, keeping required issue_id", () => {
    const parsed = IssueTriggerPreviewSchema.parse({ triggers: [{ issue_id: "i1" }], total_count: 1 });
    expect(parsed.triggers[0]).toEqual({
      issue_id: "i1",
      agent_id: "",
      source: "",
    });
  });

  it("parseWithFallback returns the fallback for a malformed shape (triggers not an array)", () => {
    const parsed = parseWithFallback(
      { triggers: "nope", total_count: 1 },
      IssueTriggerPreviewSchema,
      PREVIEW_FALLBACK,
      PREVIEW_ENDPOINT,
    );
    expect(parsed).toEqual(PREVIEW_FALLBACK);
  });

  it("parseWithFallback returns the fallback when an item drops the required issue_id", () => {
    const parsed = parseWithFallback(
      { triggers: [{ agent_id: "a1", source: "assign" }], total_count: 1 },
      IssueTriggerPreviewSchema,
      PREVIEW_FALLBACK,
      PREVIEW_ENDPOINT,
    );
    expect(parsed).toEqual(PREVIEW_FALLBACK);
  });

  it("parseWithFallback returns the fallback for a wrong-typed total_count", () => {
    const parsed = parseWithFallback(
      { triggers: [], total_count: "5" },
      IssueTriggerPreviewSchema,
      PREVIEW_FALLBACK,
      PREVIEW_ENDPOINT,
    );
    expect(parsed).toEqual(PREVIEW_FALLBACK);
  });

  it("parseWithFallback returns the fallback for null / non-object bodies", () => {
    expect(parseWithFallback(null, IssueTriggerPreviewSchema, PREVIEW_FALLBACK, PREVIEW_ENDPOINT)).toEqual(PREVIEW_FALLBACK);
    expect(parseWithFallback("oops", IssueTriggerPreviewSchema, PREVIEW_FALLBACK, PREVIEW_ENDPOINT)).toEqual(PREVIEW_FALLBACK);
  });
});

describe("TimelineEntriesSchema", () => {
  const base = {
    type: "comment",
    actor_type: "agent",
    actor_id: "agent-1",
    created_at: "2026-01-01T00:00:00Z",
    content: "markdown copy",
  };

  it("reads an agent question and fills its defaults (MUL-7067)", () => {
    const parsed = TimelineEntriesSchema.parse([{
      ...base,
      id: "q-1",
      question: { text: "why", questions: [{ id: "scope", title: "Which?", options: [{ id: "a", label: "A" }, { id: "b", label: "B" }] }] },
      question_answered_at: "2026-01-01T00:01:00Z",
    }]);
    expect(parsed[0]?.question?.questions[0]).toMatchObject({ type: "single", allow_other: true });
    expect(parsed[0]?.question_answered_at).toBe("2026-01-01T00:01:00Z");
  });

  it("drops an unreadable question instead of the timeline", () => {
    const parsed = TimelineEntriesSchema.parse([
      { ...base, id: "q-1", question: { questions: [{ id: "scope", title: "Which?", options: "not-a-list" }] } },
      { ...base, id: "q-2", question: { questions: [] } },
      { ...base, id: "c-1" },
    ]);
    expect(parsed.map((e) => e.id)).toEqual(["q-1", "q-2", "c-1"]);
    expect(parsed[0]?.question).toBeUndefined();
    expect(parsed[1]?.question).toBeUndefined();
  });

  it("keeps an answer's annotations and drops only a malformed list (MUL-12053)", () => {
    const answers = [{ question_id: "scope", option_ids: ["filtered"] }];
    const annotations = [{ quote: "send an email", note: "Use the inbox" }];
    const parsed = TimelineEntriesSchema.parse([
      { ...base, id: "a-1", question_answer: { question_comment_id: "q-1", answers, annotations } },
      { ...base, id: "a-2", question_answer: { question_comment_id: "q-1", answers, annotations: "nope" } },
    ]);
    expect(parsed[0]?.question_answer).toEqual({ question_comment_id: "q-1", answers, annotations });
    expect(parsed[1]?.question_answer).toEqual({ question_comment_id: "q-1", answers });
  });

  it("preserves question_answer.note when valid and drops only malformed note without losing answers (MUL-11998)", () => {
    const answers = [
      { question_id: "scope", option_ids: ["filtered"] },
      { question_id: "fields", option_ids: ["items"], other: "province" },
    ];
    const parsed = TimelineEntriesSchema.parse([
      {
        ...base,
        id: "a-valid",
        question_answer: {
          question_comment_id: "q-1",
          answers,
          note: "Keep legacy projects untouched.",
        },
      },
      {
        ...base,
        id: "a-missing",
        question_answer: {
          question_comment_id: "q-1",
          answers,
        },
      },
      {
        ...base,
        id: "a-malformed-number",
        question_answer: {
          question_comment_id: "q-1",
          answers,
          note: 42,
        },
      },
      {
        ...base,
        id: "a-malformed-object",
        question_answer: {
          question_comment_id: "q-1",
          answers,
          note: { text: "bad" },
        },
      },
    ]);

    expect(parsed.map((e) => e.id)).toEqual(["a-valid", "a-missing", "a-malformed-number", "a-malformed-object"]);
    expect(parsed[0]?.question_answer).toEqual({
      question_comment_id: "q-1",
      answers,
      note: "Keep legacy projects untouched.",
    });
    for (const entry of parsed.slice(1)) {
      expect(entry.question_answer).toEqual({
        question_comment_id: "q-1",
        answers,
        note: undefined,
      });
    }
  });

  it("parses AnswerCommentQuestionResponseSchema with valid, missing, or wrong-type note without dropping comment ids or answers (MUL-11998)", () => {
    const baseComment = {
      id: "q-1",
      issue_id: "issue-1",
      author_type: "agent",
      author_id: "agent-1",
      content: "question",
      type: "comment",
      parent_id: null,
      reactions: [],
      attachments: [],
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
      resolved_at: null,
      resolved_by_type: null,
      resolved_by_id: null,
    };
    const answers = [{ question_id: "scope", option_ids: ["filtered"] }];
    const cases: Array<{ inputNote: unknown; expectedNote: string | undefined }> = [
      { inputNote: "Skip mobile for now.", expectedNote: "Skip mobile for now." },
      { inputNote: undefined, expectedNote: undefined },
      { inputNote: 123, expectedNote: undefined },
      { inputNote: null, expectedNote: undefined },
      { inputNote: ["unexpected"], expectedNote: undefined },
    ];

    for (const { inputNote, expectedNote } of cases) {
      const questionAnswer: Record<string, unknown> = {
        question_comment_id: "q-1",
        answers,
      };
      if (inputNote !== undefined) questionAnswer.note = inputNote;

      const parsed = parseWithFallback(
        {
          question: {
            ...baseComment,
            question_answered_at: "2026-01-01T00:01:00Z",
            question_answer_comment_id: "a-1",
          },
          answer: {
            ...baseComment,
            id: "a-1",
            author_type: "member",
            author_id: "user-1",
            parent_id: "q-1",
            question_answer: questionAnswer,
          },
          agent_started: true,
        },
        AnswerCommentQuestionResponseSchema,
        EMPTY_ANSWER_COMMENT_QUESTION_RESPONSE,
        { endpoint: "POST /api/comments/:id/question-answer" },
      );

      expect(parsed.question.id).toBe("q-1");
      expect(parsed.question.question_answer_comment_id).toBe("a-1");
      expect(parsed.answer.id).toBe("a-1");
      expect(parsed.agent_started).toBe(true);
      expect(parsed.answer.question_answer).toEqual({
        question_comment_id: "q-1",
        answers,
        note: expectedNote,
      });
    }
  });

  it("reads built-in reply_actions and drops unknown future action types gracefully (MUL-11939)", () => {
    const parsed = TimelineEntriesSchema.parse([
      {
        ...base,
        id: "ra-1",
        reply_actions: [
          { type: "set_status", status: "done" },
          { type: "mark_duplicate", duplicate_of_issue_id: "issue-orig", duplicate_of_identifier: "MUL-842" },
          { type: "future_action_v2", payload: { x: 1 } },
        ],
        reply_actions_text: "Ready.",
      },
      { ...base, id: "ra-bad", reply_actions: "not-an-array" },
    ]);
    expect(parsed[0]?.reply_actions).toEqual([
      { type: "set_status", status: "done" },
      { type: "mark_duplicate", duplicate_of_issue_id: "issue-orig", duplicate_of_identifier: "MUL-842" },
    ]);
    expect(parsed[0]?.reply_actions_text).toBe("Ready.");
    expect(parsed[1]?.reply_actions).toBeUndefined();
  });

  it("preserves run-bound supplement delivery receipts", () => {
    const parsed = TimelineEntriesSchema.parse([{
      type: "comment",
      id: "supplement-1",
      actor_type: "member",
      actor_id: "user-1",
      created_at: "2026-01-01T00:00:00Z",
      content: "also cover rollback",
      supplement_task_id: "task-1",
      supplement_status: "delivered",
      supplement_delivered_at: "2026-01-01T00:00:01Z",
    }]);
    expect(parsed[0]).toMatchObject({
      supplement_task_id: "task-1",
      supplement_status: "delivered",
      supplement_delivered_at: "2026-01-01T00:00:01Z",
    });
  });

  it("preserves source_task_id for agent failure comments", () => {
    const parsed = TimelineEntriesSchema.parse([
      {
        type: "comment",
        id: "comment-1",
        actor_type: "agent",
        actor_id: "agent-1",
        created_at: "2026-01-01T00:00:00Z",
        content: "API Error: 500 Internal server error",
        comment_type: "system",
        source_task_id: "task-1",
      },
    ]);

    expect(parsed[0]?.source_task_id).toBe("task-1");
  });

  it("preserves server-hydrated historical actor identity", () => {
    const parsed = TimelineEntriesSchema.parse([
      {
        type: "comment",
        id: "comment-1",
        actor_type: "member",
        actor_id: "former-user-1",
        actor_name: "Former Member",
        actor_avatar_url: "https://profiles.example.com/former.png",
        created_at: "2026-01-01T00:00:00Z",
        content: "Authored before leaving",
      },
    ]);

    expect(parsed[0]?.actor_name).toBe("Former Member");
    expect(parsed[0]?.actor_avatar_url).toBe(
      "https://profiles.example.com/former.png",
    );
  });

  it("preserves the deleted-comment tombstone marker", () => {
    const parsed = TimelineEntriesSchema.parse([
      {
        type: "comment",
        id: "comment-1",
        actor_type: "member",
        actor_id: "user-1",
        created_at: "2026-01-01T00:00:00Z",
        content: "",
        deleted_at: "2026-01-02T00:00:00Z",
      },
    ]);

    expect(parsed[0]?.deleted_at).toBe("2026-01-02T00:00:00Z");
  });

  it("reads a malformed tombstone marker as a live comment instead of failing the timeline", () => {
    const parsed = TimelineEntriesSchema.parse([
      {
        type: "comment",
        id: "comment-1",
        actor_type: "member",
        actor_id: "user-1",
        created_at: "2026-01-01T00:00:00Z",
        content: "still here",
        deleted_at: 42,
      },
    ]);

    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.deleted_at).toBeUndefined();
  });
});

describe("AgentTaskListSchema", () => {
  it("preserves negotiated supplement capability, ordered coverage and permission", () => {
    const parsed = AgentTaskListSchema.parse([{
      id: "run",
      supplement_capability: "task-supplement-v1",
      supplement_comment_ids: ["comment-1", "comment-2"],
      can_supplement: true,
    }]);
    expect(parsed[0]).toMatchObject({
      supplement_capability: "task-supplement-v1",
      supplement_comment_ids: ["comment-1", "comment-2"],
      can_supplement: true,
    });
  });

  it.each([true, false, undefined, null, "true", 1])("safely parses comment cancellation metadata: %s", (value) => {
    const parsed = AgentTaskListSchema.parse([{ id: "run", cancelled_by_comment_change: value }]);
    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.cancelled_by_comment_change).toBe(typeof value === "boolean" ? value : undefined);
  });

  it("parses task reassignment metadata and response envelopes safely", () => {
    const valid = ReassignTaskResponseSchema.parse({
      cancelled_task: {
        id: "old-task",
        status: "cancelled",
        reassigned_to_task_id: "new-task",
        reassigned_to_agent_id: "agent-2",
      },
      task: { id: "new-task", agent_id: "agent-2", status: "queued" },
      coalesced: true,
      assignee_updated: false,
    });
    expect(valid.cancelled_task.reassigned_to_task_id).toBe("new-task");
    expect(valid.cancelled_task.reassigned_to_agent_id).toBe("agent-2");
    expect(valid.coalesced).toBe(true);
    expect(valid.assignee_updated).toBe(false);

    const degraded = AgentTaskListSchema.parse([
      { id: "bad", reassigned_to_task_id: 123, reassigned_to_agent_id: null },
    ]);
    expect(degraded[0]?.reassigned_to_task_id).toBeUndefined();
    expect(degraded[0]?.reassigned_to_agent_id).toBeUndefined();

    expect(ReassignTaskResponseSchema.safeParse({ task: { id: "only-one" } }).success).toBe(false);
  });

  it("parses cancellation actor metadata without making it required", () => {
    const parsed = AgentTaskListSchema.parse([
      { id: "new", cancelled_by: { type: "member", id: "user-1", name: "Jiayuan" } },
      { id: "legacy" },
      { id: "malformed", cancelled_by: "member" },
    ]);

    expect(parsed[0]?.cancelled_by).toEqual({ type: "member", id: "user-1", name: "Jiayuan" });
    expect(parsed[1]?.cancelled_by).toBeUndefined();
    expect(parsed[2]?.cancelled_by).toBeUndefined();
  });

  const task = {
    id: "task-1",
    agent_id: "agent-1",
    runtime_id: "runtime-1",
    issue_id: "issue-1",
    status: "queued",
    priority: 0,
    dispatched_at: null,
    started_at: null,
    completed_at: null,
    result: null,
    error: null,
    created_at: "2026-07-10T00:00:00Z",
    trigger_comment_id: "comment-3",
  };

  it("preserves planned and delivered comment IDs for a task run", () => {
    const parsed = AgentTaskListSchema.parse([
      {
        ...task,
        coalesced_comment_ids: ["comment-1", "comment-2"],
        delivered_comment_ids: ["comment-1", "comment-2", "comment-3"],
      },
    ]);

    expect(parsed[0]?.trigger_comment_id).toBe("comment-3");
    expect(parsed[0]?.coalesced_comment_ids).toEqual([
      "comment-1",
      "comment-2",
    ]);
    expect(parsed[0]?.delivered_comment_ids).toEqual([
      "comment-1",
      "comment-2",
      "comment-3",
    ]);
  });

  it("accepts task payloads from older backends without comment coverage", () => {
    const parsed = AgentTaskListSchema.parse([task]);
    expect(parsed[0]?.coalesced_comment_ids).toBeUndefined();
    expect(parsed[0]?.delivered_comment_ids).toBeUndefined();
  });

  it("degrades malformed optional coverage without dropping task rows", () => {
    const parsed = AgentTaskListSchema.parse([
      {
        ...task,
        coalesced_comment_ids: ["comment-1", 2],
        delivered_comment_ids: "not-an-array",
      },
      {
        ...task,
        id: "task-2",
        delivered_comment_ids: ["comment-2", "comment-3"],
      },
    ]);

    expect(parsed).toHaveLength(2);
    expect(parsed[0]?.coalesced_comment_ids).toBeUndefined();
    expect(parsed[0]?.delivered_comment_ids).toBeUndefined();
    expect(parsed[1]?.delivered_comment_ids).toEqual([
      "comment-2",
      "comment-3",
    ]);
  });

  it("accepts durable workdir metadata from newer backends", () => {
    const parsed = AgentTaskListSchema.parse([
      {
        ...task,
        status: "completed",
        work_dir: "/managed/task/worktree",
        durable_work_dir: "/Users/dev/project",
        relative_durable_work_dir: "project",
        branch_name: "agent/j/abc12345",
      },
    ]);

    expect(parsed[0]).toMatchObject({
      durable_work_dir: "/Users/dev/project",
      relative_durable_work_dir: "project",
      branch_name: "agent/j/abc12345",
    });
  });

  it("degrades malformed optional path metadata without dropping task rows", () => {
    const parsed = AgentTaskListSchema.parse([
      {
        ...task,
        work_dir: 1,
        durable_work_dir: { path: "/project" },
        relative_durable_work_dir: false,
        branch_name: ["agent/j/abc12345"],
      },
    ]);

    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.work_dir).toBeUndefined();
    expect(parsed[0]?.durable_work_dir).toBeUndefined();
    expect(parsed[0]?.relative_durable_work_dir).toBeUndefined();
    expect(parsed[0]?.branch_name).toBeUndefined();
  });
});

describe("ChatDraftRestoresResponseSchema", () => {
  it("parses a well-formed response with attachments", () => {
    const parsed = parseWithFallback(
      {
        restores: [
          {
            id: "msg-1",
            chat_session_id: "s-1",
            task_id: "t-1",
            content: "run the thing",
            attachments: [{ id: "att-1", filename: "notes.txt" }],
            created_at: "2026-07-01T00:00:00Z",
          },
        ],
      },
      ChatDraftRestoresResponseSchema,
      EMPTY_CHAT_DRAFT_RESTORES,
      { endpoint: "test" },
    );
    expect(parsed.restores).toHaveLength(1);
    expect(parsed.restores[0]?.content).toBe("run the thing");
    expect(parsed.restores[0]?.attachments?.[0]?.id).toBe("att-1");
  });

  it("defaults a missing restores array instead of crashing the composer", () => {
    const parsed = parseWithFallback(
      {},
      ChatDraftRestoresResponseSchema,
      EMPTY_CHAT_DRAFT_RESTORES,
      { endpoint: "test" },
    );
    expect(parsed.restores).toEqual([]);
  });

  it("falls back to the empty response on a malformed row", () => {
    // A row without the consume key (id) is unusable — the whole response
    // falls back and the durable rows simply stay pending server-side.
    const parsed = parseWithFallback(
      { restores: [{ chat_session_id: "s-1", content: 42 }] },
      ChatDraftRestoresResponseSchema,
      EMPTY_CHAT_DRAFT_RESTORES,
      { endpoint: "test" },
    );
    expect(parsed).toEqual(EMPTY_CHAT_DRAFT_RESTORES);
  });
});

describe("quoted chat messages", () => {
  const message = { id: "m2", chat_session_id: "s1", role: "user", content: "change this" };

  it("reads the quote wherever a message can carry one", () => {
    const quoted_message = { id: "m1", role: "assistant", content: "Plan A" };
    expect(ChatMessageSchema.parse({ ...message, quoted_message, steer_status: "submitted" }))
      .toMatchObject({ quoted_message, steer_status: "submitted" });
    expect(ChatQueuedTaskSchema.parse({ task_id: "t1", quoted_message }).quoted_message).toEqual(quoted_message);
    expect(ChatDraftRestoresResponseSchema.parse({ restores: [{ ...message, quoted_message }] })
      .restores[0]?.quoted_message).toEqual(quoted_message);
  });

  it("drops a malformed quote, not the message", () => {
    for (const quoted_message of [null, "m1", {}, { id: 7 }]) {
      const parsed = ChatMessageSchema.parse({ ...message, quoted_message });
      expect(parsed.quoted_message).toBeUndefined();
      expect(parsed.content).toBe("change this");
    }
    expect(ChatMessageSchema.parse({ ...message, quoted_message: { id: "m1", role: "robot" } }).quoted_message)
      .toEqual({ id: "m1" });
  });
});

describe("ChatPendingTaskSchema", () => {
  const ENDPOINT = { endpoint: "GET /api/chat/sessions/:id/pending-task" };

  it("fails closed on malformed native turn IDs without losing the head", () => {
    expect(ChatPendingTaskSchema.parse({ task_id: "head", steer_turn_id: 3 })).toEqual({
      task_id: "head", steer_turn_id: "",
    });
    expect(ChatPendingTaskSchema.parse({}).steer_turn_id).toBeUndefined();
  });

  it("keeps legacy responses compatible when queued_tasks is absent", () => {
    const parsed = parseWithFallback(
      {
        task_id: "task-active",
        status: "running",
        created_at: "2026-07-01T00:00:00Z",
      },
      ChatPendingTaskSchema,
      EMPTY_CHAT_PENDING_TASK,
      ENDPOINT,
    );

    expect(parsed).toMatchObject({
      task_id: "task-active",
      status: "running",
    });
    expect(parsed.queued_tasks).toBeUndefined();
    expect(parsed.can_supplement).toBeUndefined();
  });

  it("accepts explicit steering capability and ignores malformed values", () => {
    expect(ChatPendingTaskSchema.parse({ can_supplement: true }).can_supplement).toBe(true);
    expect(ChatPendingTaskSchema.parse({ can_supplement: false }).can_supplement).toBe(false);
    expect(ChatPendingTaskSchema.parse({ can_supplement: "yes" }).can_supplement).toBeUndefined();
  });

  it("parses queued task summaries", () => {
    const parsed = ChatPendingTaskSchema.parse({
      task_id: "task-active",
      status: "running",
      queued_tasks: [
        {
          task_id: "task-queued",
          queue_after_task_id: "task-active",
          status: "queued",
          content: "Follow up after the current task",
          created_at: "2026-07-01T00:01:00Z",
        },
      ],
    });

    expect(parsed.queued_tasks).toEqual([
      expect.objectContaining({
        task_id: "task-queued",
        queue_after_task_id: "task-active",
        content: "Follow up after the current task",
      }),
    ]);
  });

  it("keeps a valid head and ignores only malformed queued rows", () => {
    const parsed = parseWithFallback(
      {
        task_id: "task-active",
        queued_tasks: [{ task_id: 42, status: "queued" }],
      },
      ChatPendingTaskSchema,
      EMPTY_CHAT_PENDING_TASK,
      ENDPOINT,
    );

    expect(parsed).toEqual({
      task_id: "task-active",
      queued_tasks: [],
    });
  });
});

describe("SendChatMessageResponseSchema", () => {
  const base = {
    message_id: "message-1",
    task_id: "task-1",
    created_at: "2026-08-05T00:00:00Z",
  };

  it("parses the server-authoritative queue position", () => {
    expect(SendChatMessageResponseSchema.parse({ ...base, queued: false }).queued).toBe(false);
  });

  it("keeps the ordering head only when valid", () => {
    const parse = (id: unknown) => SendChatMessageResponseSchema.parse({
      ...base, queued: true, queue_after_task_id: id,
    });
    expect(parse("active").queue_after_task_id).toBe("active");
    expect(parse(42)).toMatchObject({ ...base, queued: true, queue_after_task_id: undefined });
  });

  it("ignores a malformed additive queue position without losing the accepted send", () => {
    expect(SendChatMessageResponseSchema.parse({ ...base, queued: "no" }).queued).toBeUndefined();
  });

  it("preserves steering acceptance and tolerates older or malformed metadata", () => {
    expect(SendChatMessageResponseSchema.parse({ ...base, steered: true }).steered).toBe(true);
    expect(SendChatMessageResponseSchema.parse({ ...base, steered: true, message_task_id: "root-task" }).message_task_id).toBe("root-task");
    expect(SendChatMessageResponseSchema.parse(base).steered).toBeUndefined();
    expect(SendChatMessageResponseSchema.parse({ ...base, steered: "yes", message_created_at: 42, message_task_id: 42 }))
      .toMatchObject({ ...base, steered: undefined, message_created_at: undefined, message_task_id: undefined });
  });
});

describe("PrioritizeQueuedChatTaskResponseSchema", () => {
  const ENDPOINT = {
    endpoint: "POST /api/chat/sessions/:id/queued-tasks/:taskId/prioritize",
  };

  it("parses the prioritized task id", () => {
    expect(
      PrioritizeQueuedChatTaskResponseSchema.parse({
        task_id: "task-queued",
        active_task_id: "task-active",
      }),
    ).toEqual({
      task_id: "task-queued",
      active_task_id: "task-active",
    });
  });

  it.each([
    ["submitted", "submitted"], ["accepted", "accepted"], ["applied", "applied"], ["rejected", "rejected"], ["unknown", "unknown"],
    ["future-status", "unknown"], [null, "unknown"], [undefined, undefined],
  ])("decodes %s consistently in prioritize and both message histories", (raw, expected) => {
    const receipt = raw === undefined ? {} : { steer_status: raw };
    const result = PrioritizeQueuedChatTaskResponseSchema.parse({
      task_id: "queued", active_task_id: "active", ...receipt,
    });
    expect(result.steer_status).toBe(expected);
    const original = { id: "message", chat_session_id: "session", role: "user", content: "Keep this text" };
    const messages = [{ ...original, ...receipt }];
    for (const [message] of [
      ChatMessageListSchema.parse(messages),
      ChatMessagesPageSchema.parse({ messages }).messages,
    ]) {
      expect(message).toMatchObject(original);
      expect(message?.steer_status).toBe(expected);
    }
  });

  it("falls back when task_id is malformed", () => {
    expect(
      parseWithFallback(
        { task_id: 42 },
        PrioritizeQueuedChatTaskResponseSchema,
        EMPTY_PRIORITIZE_QUEUED_CHAT_TASK_RESPONSE,
        ENDPOINT,
      ),
    ).toBe(EMPTY_PRIORITIZE_QUEUED_CHAT_TASK_RESPONSE);
  });
});

describe("ReorderQueuedChatTasksResponseSchema & ChatQueuedTaskSchema", () => {
  it("parses reordered queued tasks and falls back on malformed payload", () => {
    expect(
      ReorderQueuedChatTasksResponseSchema.parse({
        queued_tasks: [
          { task_id: "q2", status: "queued", content: "Second", created_at: "2026-07-01T00:00:01Z" },
          { task_id: "q1", status: "queued", content: "First", created_at: "2026-07-01T00:00:02Z" },
        ],
      }),
    ).toEqual({
      queued_tasks: [
        { task_id: "q2", status: "queued", content: "Second", created_at: "2026-07-01T00:00:01Z" },
        { task_id: "q1", status: "queued", content: "First", created_at: "2026-07-01T00:00:02Z" },
      ],
    });
    expect(
      parseWithFallback(
        { queued_tasks: "bad" },
        ReorderQueuedChatTasksResponseSchema,
        EMPTY_REORDER_QUEUED_CHAT_TASKS_RESPONSE,
        { endpoint: "POST /api/chat/sessions/:id/queued-tasks/reorder" },
      ),
    ).toBe(EMPTY_REORDER_QUEUED_CHAT_TASKS_RESPONSE);
  });

  it("parses an updated queued task and falls back on malformed payload", () => {
    expect(
      ChatQueuedTaskSchema.parse({
        task_id: "q1",
        status: "queued",
        message_id: "m1",
        message_kind: "message",
        content: "Revised",
        created_at: "2026-07-01T00:00:01Z",
      }),
    ).toEqual({
      task_id: "q1",
      status: "queued",
      message_id: "m1",
      message_kind: "message",
      content: "Revised",
      created_at: "2026-07-01T00:00:01Z",
    });
    expect(
      parseWithFallback(
        { task_id: 99 },
        ChatQueuedTaskSchema,
        EMPTY_CHAT_QUEUED_TASK,
        { endpoint: "PATCH /api/chat/sessions/:id/queued-tasks/:taskId" },
      ),
    ).toBe(EMPTY_CHAT_QUEUED_TASK);
  });
});

describe("CreateFeedbackResponseSchema", () => {
  const ENDPOINT = { endpoint: "POST /api/feedback" };

  it("parses a well-formed response and preserves extra fields", () => {
    const parsed = parseWithFallback(
      { id: "feedback-1", created_at: "2026-06-26T00:00:00Z", future_field: true },
      CreateFeedbackResponseSchema,
      EMPTY_CREATE_FEEDBACK_RESPONSE,
      ENDPOINT,
    );
    expect(parsed).toMatchObject({
      id: "feedback-1",
      created_at: "2026-06-26T00:00:00Z",
      future_field: true,
    });
  });

  it("returns the empty fallback for malformed feedback responses", () => {
    expect(
      parseWithFallback(
        { id: 123, created_at: "2026-06-26T00:00:00Z" },
        CreateFeedbackResponseSchema,
        EMPTY_CREATE_FEEDBACK_RESPONSE,
        ENDPOINT,
      ),
    ).toBe(EMPTY_CREATE_FEEDBACK_RESPONSE);
    expect(
      parseWithFallback(null, CreateFeedbackResponseSchema, EMPTY_CREATE_FEEDBACK_RESPONSE, ENDPOINT),
    ).toBe(EMPTY_CREATE_FEEDBACK_RESPONSE);
  });
});

// The duplicate-issue branch in create-issue.tsx feeds ApiError.body
// (typed as `unknown`) through this schema. Any future server drift that
// loses the contract MUST fail the parse so the UI falls back to a normal
// error toast instead of rendering an empty / partial duplicate card.
describe("DuplicateIssueErrorBodySchema", () => {
  const valid = {
    code: "active_duplicate_issue",
    error: "An active issue with this title already exists: MUL-12 – Login bug",
    issue: {
      id: "11111111-1111-1111-1111-111111111111",
      identifier: "MUL-12",
      title: "Login bug",
    },
  };

  it("accepts a well-formed body", () => {
    expect(DuplicateIssueErrorBodySchema.safeParse(valid).success).toBe(true);
  });

  it("accepts unknown extra fields via .loose()", () => {
    const forwardCompat = {
      ...valid,
      hint: "Try a different title",
      issue: { ...valid.issue, workspace_id: "ws-1", status: "todo" },
    };
    expect(DuplicateIssueErrorBodySchema.safeParse(forwardCompat).success).toBe(true);
  });

  it("rejects a renamed code (so renames degrade to the generic toast)", () => {
    const renamed = { ...valid, code: "duplicate_issue" };
    expect(DuplicateIssueErrorBodySchema.safeParse(renamed).success).toBe(false);
  });

  it("rejects a missing issue object", () => {
    const { issue: _omit, ...without } = valid;
    expect(DuplicateIssueErrorBodySchema.safeParse(without).success).toBe(false);
  });

  it("rejects a non-string issue.id", () => {
    const broken = { ...valid, issue: { ...valid.issue, id: 42 } };
    expect(DuplicateIssueErrorBodySchema.safeParse(broken).success).toBe(false);
  });

  it("accepts a missing error field (it is optional)", () => {
    const { error: _omit, ...without } = valid;
    expect(DuplicateIssueErrorBodySchema.safeParse(without).success).toBe(true);
  });

  it.each([
    ["present", { assignee_type: "member", assignee_id: "u-1" }, { assignee_type: "member", assignee_id: "u-1" }],
    ["missing", {}, { assignee_type: null, assignee_id: null }],
    ["malformed", { assignee_type: 7, assignee_id: {} }, { assignee_type: null, assignee_id: null }],
  ])("reads a %s assignee without failing the body", (_case, assignee, expected) => {
    const body = { ...valid, issue: { ...valid.issue, ...assignee } };
    expect(DuplicateIssueErrorBodySchema.parse(body).issue).toMatchObject(expected);
  });
});

// `user.timezone` (Viewing tz) was added in the timezone-architecture RFC.
// A desktop build older than the server — or a server predating the
// `user.timezone` migration — will return a `/api/me` body with no
// `timezone` key. The schema must not fail closed on that: the field
// defaults to `null`, which the frontend resolves to the browser-detected
// tz at render time.
describe("UserSchema timezone drift", () => {
  const base = {
    id: "11111111-1111-1111-1111-111111111111",
    name: "Ada",
    email: "ada@example.com",
  };

  it("defaults timezone to null when the field is absent", () => {
    const parsed = UserSchema.parse(base);
    expect(parsed.timezone).toBe(null);
  });

  it("preserves an explicit IANA timezone", () => {
    const parsed = UserSchema.parse({ ...base, timezone: "Asia/Tokyo" });
    expect(parsed.timezone).toBe("Asia/Tokyo");
  });

  it("accepts an explicit null timezone", () => {
    const parsed = UserSchema.parse({ ...base, timezone: null });
    expect(parsed.timezone).toBe(null);
  });

  // Wrong-type drift: a future server bug sending `timezone` as a number
  // must not throw into the UI. parseWithFallback degrades the whole user
  // object to the explicit fallback (EMPTY_USER) so /api/me callers keep a
  // valid shape instead of white-screening.
  it("falls back to EMPTY_USER when timezone is the wrong type", () => {
    const parsed = parseWithFallback(
      { ...base, timezone: 42 },
      UserSchema,
      EMPTY_USER,
      { endpoint: "GET /api/me" },
    );
    expect(parsed).toBe(EMPTY_USER);
  });
});

describe("UserSchema whats_new_seen_version drift", () => {
  const base = {
    id: "11111111-1111-1111-1111-111111111111",
    name: "Ada",
    email: "ada@example.com",
  };

  it("leaves the field undefined when an older server omits it", () => {
    const parsed = UserSchema.parse(base);
    expect(parsed.whats_new_seen_version).toBeUndefined();
  });

  it("keeps null and string values distinct from absence", () => {
    expect(UserSchema.parse({ ...base, whats_new_seen_version: null }).whats_new_seen_version).toBe(null);
    expect(UserSchema.parse({ ...base, whats_new_seen_version: "0.7.2" }).whats_new_seen_version).toBe("0.7.2");
  });

  it("degrades a wrong-type value to undefined without discarding the user", () => {
    const parsed = parseWithFallback(
      { ...base, whats_new_seen_version: 7 },
      UserSchema,
      EMPTY_USER,
      { endpoint: "GET /api/me" },
    );
    expect(parsed.email).toBe("ada@example.com");
    expect(parsed.whats_new_seen_version).toBeUndefined();
  });
});

describe("UserSchema star prompt drift", () => {
  const base = {
    id: "11111111-1111-1111-1111-111111111111",
    name: "Ada",
    email: "ada@example.com",
  };

  it("leaves the showing count undefined when an older server omits it", () => {
    expect(UserSchema.parse(base).star_prompt_shown_count).toBeUndefined();
  });

  it("degrades wrong-type values to undefined without discarding the user", () => {
    const parsed = parseWithFallback(
      { ...base, star_prompt_shown_count: "2", star_prompt_starred_at: 1 },
      UserSchema,
      EMPTY_USER,
      { endpoint: "GET /api/me" },
    );
    expect(parsed.email).toBe("ada@example.com");
    expect(parsed.star_prompt_shown_count).toBeUndefined();
    expect(parsed.star_prompt_starred_at).toBeUndefined();
  });
});

describe("SquadListSchema member preview drift", () => {
  const baseSquad = {
    id: "squad-1",
    workspace_id: "ws-1",
    name: "Frontend Squad",
    description: "",
    instructions: "",
    avatar_url: null,
    leader_id: "agent-1",
    creator_id: "user-1",
    created_at: "2026-05-01T00:00:00Z",
    updated_at: "2026-05-01T00:00:00Z",
    archived_at: null,
    archived_by: null,
  };

  it("defaults preview fields when an older backend omits them", () => {
    const parsed = SquadListSchema.parse([baseSquad]);
    expect(parsed[0]?.member_count).toBe(0);
    expect(parsed[0]?.member_preview).toEqual([]);
  });

  it("defaults preview fields on a single squad response", () => {
    const parsed = SquadSchema.parse(baseSquad);
    expect(parsed.member_count).toBe(0);
    expect(parsed.member_preview).toEqual([]);
  });

  it("preserves lightweight member preview rows", () => {
    const parsed = SquadListSchema.parse([
      {
        ...baseSquad,
        member_count: 2,
        member_preview: [
          { member_type: "agent", member_id: "agent-1", role: "leader" },
          { member_type: "member", member_id: "user-2", role: "member" },
        ],
      },
    ]);
    expect(parsed[0]?.member_count).toBe(2);
    expect(parsed[0]?.member_preview).toHaveLength(2);
    expect(parsed[0]?.member_preview?.[0]?.role).toBe("leader");
  });

  it("treats a squad from an older backend as leader handoff", () => {
    expect(SquadSchema.parse(baseSquad).handoff_mode).toBe("leader");
  });

  it("falls back to leader handoff for an unknown mode", () => {
    expect(SquadSchema.parse({ ...baseSquad, handoff_mode: "round_robin" }).handoff_mode).toBe("leader");
    expect(SquadSchema.parse({ ...baseSquad, handoff_mode: "direct" }).handoff_mode).toBe("direct");
  });
});

describe("SquadBriefsResponseSchema drift", () => {
  it("defaults missing fields instead of dropping the briefs", () => {
    const parsed = SquadBriefsResponseSchema.parse({
      briefs: [{ member_type: "agent", member_id: "agent-2" }],
    });
    expect(parsed.handoff_mode).toBe("leader");
    expect(parsed.briefs).toEqual([{ member_type: "agent", member_id: "agent-2", is_leader: false, brief: "" }]);
  });

  it("returns the empty fallback for a malformed body", () => {
    expect(
      parseWithFallback({ briefs: "nope" }, SquadBriefsResponseSchema, EMPTY_SQUAD_BRIEFS, {
        endpoint: "GET /api/squads/:id/briefs",
      }),
    ).toEqual(EMPTY_SQUAD_BRIEFS);
    expect(SquadBriefsResponseSchema.parse({}).briefs).toEqual([]);
  });
});

// The workspace dashboard and runtime-detail pages were re-pointed at the
// unified `task_usage_hourly` rollup. Every numeric field drives chart /
// KPI math, and string keys (date / agent_id / model) bucket the series.
// The contract these schemas must hold: a row missing a field degrades
// that field to a sane default rather than dropping the WHOLE array to
// the `[]` fallback — one drifted row must not blank the entire chart.
describe("dashboard + runtime usage schema drift", () => {
  it("coerces a missing numeric field to 0 instead of dropping the array", () => {
    const parsed = DashboardUsageDailyListSchema.parse([
      { date: "2026-05-19", model: "claude-opus-4-7", input_tokens: 100 },
    ]);
    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.output_tokens).toBe(0);
    expect(parsed[0]?.cache_read_tokens).toBe(0);
    expect(parsed[0]?.cache_write_tokens).toBe(0);
  });

  it("coerces a missing date key to \"\" so the rest of the series survives", () => {
    const parsed = DashboardUsageDailyListSchema.parse([
      { model: "claude-opus-4-7", input_tokens: 5 },
    ]);
    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.date).toBe("");
  });

  it("coerces a missing agent_id key to \"\" for the agent-runtime panel", () => {
    const parsed = DashboardAgentRunTimeListSchema.parse([
      { total_seconds: 42, task_count: 3, failed_count: 0 },
    ]);
    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.agent_id).toBe("");
  });

  it("defaults a missing cancelled_count to 0 so a pre-cancelled-count server still renders", () => {
    // cancelled_count was added when the run-time rollups started counting
    // runs the user stopped mid-flight. A backend predating it omits the
    // field; the row must survive with a 0 segment rather than drop the
    // whole series (installed desktop clients hit older backends).
    expect(
      DashboardAgentRunTimeListSchema.parse([
        { agent_id: "a", total_seconds: 42, task_count: 3, failed_count: 0 },
      ])[0]?.cancelled_count,
    ).toBe(0);
    expect(
      DashboardRunTimeDailyListSchema.parse([
        { date: "2026-05-19", total_seconds: 42, task_count: 3, failed_count: 0 },
      ])[0]?.cancelled_count,
    ).toBe(0);
  });

  it("preserves optional usage coverage without rejecting older or malformed rows", () => {
    const parsed = DashboardAgentRunTimeListSchema.parse([
      {
        agent_id: "new-server",
        total_seconds: 42,
        task_count: 3,
        metered_task_count: 2,
        failed_count: 0,
      },
      {
        agent_id: "old-server",
        total_seconds: 42,
        task_count: 3,
        failed_count: 0,
      },
      {
        agent_id: "drifted-server",
        total_seconds: 42,
        task_count: 3,
        metered_task_count: "not-a-number",
        failed_count: 0,
      },
    ]);
    expect(parsed[0]?.metered_task_count).toBe(2);
    expect(parsed[1]?.metered_task_count).toBeUndefined();
    expect(parsed[2]?.metered_task_count).toBeUndefined();
  });

  it("coerces a missing agent_id key to \"\" for the usage-by-agent panel", () => {
    const parsed = DashboardUsageByAgentListSchema.parse([
      { model: "claude-opus-4-7", input_tokens: 7 },
    ]);
    expect(parsed[0]?.agent_id).toBe("");
  });

  it("coerces missing fields on every runtime usage schema", () => {
    expect(RuntimeUsageListSchema.parse([{ date: "2026-05-19" }])[0]?.input_tokens).toBe(0);
    expect(RuntimeUsageByAgentListSchema.parse([{ model: "x" }])[0]?.agent_id).toBe("");
  });

  it("defaults a missing provider to \"\" so an older server's rows still price by bare model", () => {
    // provider was added for cross-provider model disambiguation; a server
    // predating it omits the field. The schema must fill "" (→ bare-model
    // pricing lookup) rather than drop the row.
    expect(
      DashboardUsageDailyListSchema.parse([{ date: "2026-05-19", model: "claude-opus-4-7" }])[0]
        ?.provider,
    ).toBe("");
    expect(
      DashboardUsageByAgentListSchema.parse([{ model: "claude-opus-4-7" }])[0]?.provider,
    ).toBe("");
    expect(RuntimeUsageByAgentListSchema.parse([{ model: "x" }])[0]?.provider).toBe("");
  });

  it("rejects a non-array body so parseWithFallback can return its fallback", () => {
    expect(DashboardUsageDailyListSchema.safeParse(null).success).toBe(false);
    expect(DashboardFailureDailyListSchema.safeParse(null).success).toBe(false);
    expect(DashboardFailureByAgentListSchema.safeParse({ rows: [] }).success).toBe(
      false,
    );
    expect(RuntimeUsageListSchema.safeParse({ rows: [] }).success).toBe(false);
  });

  it("keeps a failure_reason the client build has never heard of", () => {
    // failure_reason is an open string, not an enum: the backend taxonomy
    // grows, and an installed desktop client must still count a reason its
    // build predates rather than dropping the row (and with it the day's
    // error total).
    const parsed = DashboardFailureDailyListSchema.parse([
      { date: "2026-05-19", failure_reason: "agent_error.brand_new", task_count: 3 },
    ]);
    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.failure_reason).toBe("agent_error.brand_new");
    expect(parsed[0]?.task_count).toBe(3);
  });

  it("coerces a missing failure row field without dropping the array", () => {
    const daily = DashboardFailureDailyListSchema.parse([{ date: "2026-05-19" }]);
    expect(daily).toHaveLength(1);
    // "" is the succeeded bucket, so a reason-less row lands in the
    // denominator instead of inventing a failure that never happened.
    //
    // Defaulting to a failure bucket instead was considered and rejected: the
    // realistic drift here is someone adding `omitempty` to the Go struct
    // tag, which would strip the field from exactly the SUCCESS rows and turn
    // every window into a 100% error rate. Deflating a rate under drift is
    // the milder failure. TestDashboardFailureWireContractKeepsEmptyReason
    // (server/internal/handler/dashboard_test.go) guards the other side by
    // pinning that the server always emits the field.
    expect(daily[0]?.failure_reason).toBe("");
    expect(daily[0]?.task_count).toBe(0);

    const byAgent = DashboardFailureByAgentListSchema.parse([
      { failure_reason: "timeout", task_count: 2 },
    ]);
    expect(byAgent[0]?.agent_id).toBe("");
  });

  it("keeps unknown server-side fields via .loose()", () => {
    const parsed = RuntimeUsageListSchema.parse([
      { date: "2026-05-19", region: "us-east" },
    ]);
    expect((parsed[0] as Record<string, unknown>).region).toBe("us-east");
  });
});

// A server that never heard of worktree mode also never sends this flag, and
// it does not reject the mode either — it drops execution_mode and answers 201,
// leaving the task to run in the user's working copy (#7113). So the absent
// case has to parse as false, not as "unknown, probably fine".
// An older server deletes a comment's replies with it and omits this field,
// so absent or malformed must parse as false: the client then promises nothing
// about replies and keeps the legacy delete route (#8296).
describe("AppConfigSchema comment_delete_keep_replies_supported drift", () => {
  it.each([
    [undefined, false],
    ["yes", false],
    [true, true],
  ])("%j parses as %s", (value, expected) => {
    const parsed = AppConfigSchema.parse({
      cdn_domain: "cdn.example.com",
      comment_delete_keep_replies_supported: value,
    });
    expect(parsed.comment_delete_keep_replies_supported).toBe(expected);
  });
});

describe("AppConfigSchema local_worktree_supported drift", () => {
  it("defaults to false when the server predates the signal", () => {
    const parsed = AppConfigSchema.parse({ cdn_domain: "cdn.example.com" });
    expect(parsed.local_worktree_supported).toBe(false);
  });

  it("coerces a malformed value to false rather than trusting it", () => {
    const parsed = AppConfigSchema.parse({
      cdn_domain: "cdn.example.com",
      local_worktree_supported: "yes",
    });
    expect(parsed.local_worktree_supported).toBe(false);
  });

  it("carries a genuine true through", () => {
    const parsed = AppConfigSchema.parse({
      cdn_domain: "cdn.example.com",
      local_worktree_supported: true,
    });
    expect(parsed.local_worktree_supported).toBe(true);
  });
});

describe("AppConfigSchema agent_conversation_starters_supported drift", () => {
  it("defaults to false when the server predates the persistence contract", () => {
    expect(AppConfigSchema.parse({}).agent_conversation_starters_supported).toBe(false);
  });

  it("coerces a malformed declaration to false", () => {
    expect(
      AppConfigSchema.parse({ agent_conversation_starters_supported: "yes" })
        .agent_conversation_starters_supported,
    ).toBe(false);
  });

  it("carries a genuine declaration through", () => {
    expect(
      AppConfigSchema.parse({ agent_conversation_starters_supported: true })
        .agent_conversation_starters_supported,
    ).toBe(true);
  });
});

describe("AppConfigSchema issue_create_properties_supported drift", () => {
  it("defaults to false when the server predates atomic create properties", () => {
    expect(AppConfigSchema.parse({}).issue_create_properties_supported).toBe(false);
  });

  it("coerces a malformed declaration to false", () => {
    expect(
      AppConfigSchema.parse({ issue_create_properties_supported: "yes" })
        .issue_create_properties_supported,
    ).toBe(false);
  });

  it("carries a genuine declaration through", () => {
    expect(
      AppConfigSchema.parse({ issue_create_properties_supported: true })
        .issue_create_properties_supported,
    ).toBe(true);
  });
});

describe("AppConfigSchema issue_auto_title flags drift", () => {
  it("defaults both flags to false when omitted", () => {
    const parsed = AppConfigSchema.parse({});
    expect(parsed.issue_auto_title_supported).toBe(false);
    expect(parsed.issue_auto_title_llm_enabled).toBe(false);
  });

  it("coerces malformed values to false and preserves booleans", () => {
    const bad = AppConfigSchema.parse({
      issue_auto_title_supported: "yes",
      issue_auto_title_llm_enabled: 1,
    });
    expect(bad.issue_auto_title_supported).toBe(false);
    expect(bad.issue_auto_title_llm_enabled).toBe(false);

    const good = AppConfigSchema.parse({
      issue_auto_title_supported: true,
      issue_auto_title_llm_enabled: true,
    });
    expect(good.issue_auto_title_supported).toBe(true);
    expect(good.issue_auto_title_llm_enabled).toBe(true);
  });
});

describe("AppConfigSchema cdn_signed drift", () => {
  it("defaults cdn_signed to false when the server omits it (pre-MUL-3254 servers)", () => {
    const parsed = AppConfigSchema.parse({ cdn_domain: "cdn.example.com" });
    expect(parsed.cdn_signed).toBe(false);
  });

  it("coerces a malformed cdn_signed to false instead of failing the whole config", () => {
    const parsed = AppConfigSchema.parse({
      cdn_domain: "cdn.example.com",
      cdn_signed: "yes",
    });
    expect(parsed.cdn_signed).toBe(false);
    expect(parsed.cdn_domain).toBe("cdn.example.com");
  });

  it("keeps cdn_signed=true from a signing-enabled server", () => {
    const parsed = AppConfigSchema.parse({ cdn_signed: true });
    expect(parsed.cdn_signed).toBe(true);
  });

  it("parses frontend feature flag decisions", () => {
    const parsed = AppConfigSchema.parse({
      feature_flags: {
        composio_mcp_apps: true,
        malformed_future_flag: "yes",
      },
    });
    expect(parsed.feature_flags).toEqual({
      composio_mcp_apps: true,
      malformed_future_flag: false,
    });
  });

  it("defaults malformed feature_flags to an empty object", () => {
    const parsed = AppConfigSchema.parse({ feature_flags: ["not", "an", "object"] });
    expect(parsed.feature_flags).toEqual({});
  });

  it("parses server_version and leaves it undefined when the server omits it", () => {
    expect(AppConfigSchema.parse({ server_version: "1.2.3" }).server_version).toBe("1.2.3");
    expect(AppConfigSchema.parse({}).server_version).toBeUndefined();
  });
});

describe("InboxUnreadSummarySchema", () => {
  const ENDPOINT = { endpoint: "GET /api/inbox/unread-summary" };

  it("parses a well-formed summary and tolerates extra fields", () => {
    const parsed = parseWithFallback(
      [
        { workspace_id: "ws-1", count: 2 },
        { workspace_id: "ws-2", count: 0, future_field: "ignored" },
      ],
      InboxUnreadSummarySchema,
      EMPTY_INBOX_UNREAD_SUMMARY,
      ENDPOINT,
    );
    expect(parsed).toEqual([
      { workspace_id: "ws-1", count: 2 },
      { workspace_id: "ws-2", count: 0, future_field: "ignored" },
    ]);
  });

  it("returns the empty fallback (dot hidden) for a non-array body", () => {
    expect(
      parseWithFallback({ rows: [] }, InboxUnreadSummarySchema, EMPTY_INBOX_UNREAD_SUMMARY, ENDPOINT),
    ).toBe(EMPTY_INBOX_UNREAD_SUMMARY);
    expect(
      parseWithFallback(null, InboxUnreadSummarySchema, EMPTY_INBOX_UNREAD_SUMMARY, ENDPOINT),
    ).toBe(EMPTY_INBOX_UNREAD_SUMMARY);
  });

  it("returns the empty fallback when an entry has a wrong-typed count", () => {
    expect(
      parseWithFallback(
        [{ workspace_id: "ws-1", count: "lots" }],
        InboxUnreadSummarySchema,
        EMPTY_INBOX_UNREAD_SUMMARY,
        ENDPOINT,
      ),
    ).toBe(EMPTY_INBOX_UNREAD_SUMMARY);
  });
});

describe("SnoozedInboxListSchema", () => {
  const ENDPOINT = { endpoint: "GET /api/inbox/snoozed" };
  const row = (overrides: Record<string, unknown> = {}) => ({
    issue_id: "issue-1",
    item_id: "inbox-1",
    snoozed_until: "2026-06-16T08:00:00Z",
    snoozed_at: "2026-06-15T08:00:00Z",
    updates: 0,
    ...overrides,
  });

  it("keeps a row whose issue identifier is missing or unusable", () => {
    const parsed = parseWithFallback(
      [row(), row({ issue_id: "issue-2", issue_identifier: 7 }), row({ issue_id: "issue-3", issue_identifier: "MUL-3" })],
      SnoozedInboxListSchema,
      EMPTY_SNOOZED_INBOX,
      ENDPOINT,
    );
    expect(parsed.map((item) => item.issue_identifier)).toEqual([undefined, null, "MUL-3"]);
  });

  it("keeps a row whose issue title or status is missing or unusable", () => {
    const parsed = parseWithFallback(
      [
        row(),
        row({ issue_id: "issue-2", issue_title: 7, issue_status: "" }),
        row({ issue_id: "issue-3", issue_title: "Fix login", issue_status: "in_review" }),
      ],
      SnoozedInboxListSchema,
      EMPTY_SNOOZED_INBOX,
      ENDPOINT,
    );
    expect(parsed.map((item) => [item.issue_title, item.issue_status])).toEqual([
      [undefined, undefined],
      [null, null],
      ["Fix login", "in_review"],
    ]);
  });
});

describe("SnoozeInboxIssueSchema", () => {
  const ENDPOINT = { endpoint: "POST /api/inbox/issues/{issueId}/snooze" };
  const fallback = {
    issue_id: "issue-1",
    item_id: "",
    snoozed_until: "2026-06-16T08:00:00Z",
    count: 0,
    created: false,
  };

  it("parses a valid standalone snooze response and tolerates extra fields", () => {
    const parsed = parseWithFallback(
      {
        issue_id: "issue-1",
        item_id: "inbox-9",
        snoozed_until: "2026-06-16T08:00:00Z",
        count: 1,
        created: true,
        extra_field: "ignored",
      },
      SnoozeInboxIssueSchema,
      fallback,
      ENDPOINT,
    );
    expect(parsed).toMatchObject({
      issue_id: "issue-1",
      item_id: "inbox-9",
      count: 1,
      created: true,
    });
  });

  it("falls back to created=false when created is missing or non-boolean so Undo never discards by mistake", () => {
    const missingCreated = parseWithFallback(
      {
        issue_id: "issue-1",
        item_id: "inbox-9",
        snoozed_until: "2026-06-16T08:00:00Z",
        count: 1,
      },
      SnoozeInboxIssueSchema,
      fallback,
      ENDPOINT,
    );
    expect(missingCreated).toBe(fallback);
    expect(missingCreated.created).toBe(false);

    const wrongCreatedType = parseWithFallback(
      {
        issue_id: "issue-1",
        item_id: "inbox-9",
        snoozed_until: "2026-06-16T08:00:00Z",
        count: 1,
        created: "true",
      },
      SnoozeInboxIssueSchema,
      fallback,
      ENDPOINT,
    );
    expect(wrongCreatedType).toBe(fallback);
    expect(wrongCreatedType.created).toBe(false);
  });
});

describe("UnsnoozeInboxItemSchema", () => {
  const ENDPOINT = { endpoint: "POST /api/inbox/{id}/unsnooze" };
  const fallback = { issue_id: "", count: 0, discarded: 0 };

  it("parses valid item unsnooze counts and tolerates older servers that omit counts", () => {
    expect(
      parseWithFallback(
        { issue_id: "issue-1", count: 1, discarded: 0 },
        UnsnoozeInboxItemSchema,
        fallback,
        ENDPOINT,
      ),
    ).toEqual({ issue_id: "issue-1", count: 1, discarded: 0 });

    expect(
      parseWithFallback(
        { issue_id: "issue-1" },
        UnsnoozeInboxItemSchema,
        fallback,
        ENDPOINT,
      ),
    ).toEqual({ issue_id: "issue-1" });
  });

  it("falls back to zero counts when count or discarded is non-numeric or issue_id is missing", () => {
    expect(
      parseWithFallback(
        { count: "0", discarded: 0 },
        UnsnoozeInboxItemSchema,
        fallback,
        ENDPOINT,
      ),
    ).toBe(fallback);

    expect(
      parseWithFallback(
        { issue_id: "issue-1", count: "0", discarded: 0 },
        UnsnoozeInboxItemSchema,
        fallback,
        ENDPOINT,
      ),
    ).toBe(fallback);
  });
});

describe("UnsnoozeInboxIssueSchema", () => {
  const ENDPOINT = { endpoint: "POST /api/inbox/issues/{issueId}/unsnooze" };
  const fallback = { issue_id: "issue-1", count: 0, discarded: 0 };

  it("parses valid counts and falls back to zero counts on malformed payloads", () => {
    expect(
      parseWithFallback(
        { issue_id: "issue-1", count: 0, discarded: 1 },
        UnsnoozeInboxIssueSchema,
        fallback,
        ENDPOINT,
      ),
    ).toEqual({ issue_id: "issue-1", count: 0, discarded: 1 });

    expect(
      parseWithFallback(
        { issue_id: "issue-1", count: "bad", discarded: 1 },
        UnsnoozeInboxIssueSchema,
        fallback,
        ENDPOINT,
      ),
    ).toBe(fallback);
  });
});

describe("InboxItemListSchema", () => {
  const ENDPOINT = { endpoint: "GET /api/inbox/archived" };

  const row = (overrides: Record<string, unknown> = {}) => ({
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "member-1",
    type: "new_comment",
    severity: "info",
    issue_id: "issue-1",
    title: "Issue title",
    body: null,
    read: false,
    archived: true,
    created_at: "2026-06-15T08:00:00Z",
    ...overrides,
  });

  it("reads a malformed or missing borrowed-comment mark as not borrowed", () => {
    const parsed = parseWithFallback(
      [row(), row({ comment_id_borrowed: true }), row({ comment_id_borrowed: "yes" }), row({ comment_id_borrowed: null })],
      InboxItemListSchema,
      EMPTY_INBOX_ITEMS,
      ENDPOINT,
    );
    expect(parsed.map((item) => item.comment_id_borrowed)).toEqual([undefined, true, undefined, undefined]);
  });

  it.each(["settled_at", "result_at"] as const)("reads an unusable %s as none, without losing the list", (field) => {
    const time = "2026-06-15T10:00:00.123456Z";
    const parsed = parseWithFallback(
      [row(), row({ [field]: time }), row({ [field]: 7 }), row({ [field]: null })],
      InboxItemListSchema,
      EMPTY_INBOX_ITEMS,
      ENDPOINT,
    );
    expect(parsed.map((item) => item[field])).toEqual([undefined, time, null, null]);
  });

  it("parses a well-formed archived list and tolerates extra fields", () => {
    const parsed = parseWithFallback(
      [row({
        issue_status: "in_progress",
        issue_priority: "high",
        details: { comment_id: "c-1" },
        future_field: 1,
      })],
      InboxItemListSchema,
      EMPTY_INBOX_ITEMS,
      ENDPOINT,
    );
    expect(parsed).toHaveLength(1);
    expect(parsed[0]).toMatchObject({
      id: "inbox-1",
      archived: true,
      issue_status: "in_progress",
      issue_priority: "high",
    });
  });

  it("keeps a notification type this client doesn't know yet", () => {
    // Enums stay lenient on purpose: a backend that ships a new inbox type
    // must not blank the whole archived list on older clients.
    const parsed = parseWithFallback(
      [row({ type: "some_future_type", severity: "future_severity" })],
      InboxItemListSchema,
      EMPTY_INBOX_ITEMS,
      ENDPOINT,
    );
    expect(parsed).toHaveLength(1);
  });

  it("accepts rows that omit the nullable optional fields", () => {
    const { body, issue_id, ...withoutOptionals } = row();
    void body;
    void issue_id;
    expect(
      parseWithFallback([withoutOptionals], InboxItemListSchema, EMPTY_INBOX_ITEMS, ENDPOINT),
    ).toHaveLength(1);
  });

  it("keeps the row when the issue identifier is unusable", () => {
    const parsed = parseWithFallback(
      [row({ issue_identifier: 7 }), row({ id: "inbox-2", issue_identifier: "MUL-7" })],
      InboxItemListSchema,
      EMPTY_INBOX_ITEMS,
      ENDPOINT,
    );
    expect(parsed.map((item) => item.issue_identifier)).toEqual([null, "MUL-7"]);
  });

  it("returns the empty fallback when an issue projection is wrong-typed", () => {
    expect(
      parseWithFallback(
        [row({ issue_priority: 3 })],
        InboxItemListSchema,
        EMPTY_INBOX_ITEMS,
        ENDPOINT,
      ),
    ).toBe(EMPTY_INBOX_ITEMS);
  });

  it("returns the empty fallback for a non-array body", () => {
    expect(
      parseWithFallback({ items: [] }, InboxItemListSchema, EMPTY_INBOX_ITEMS, ENDPOINT),
    ).toBe(EMPTY_INBOX_ITEMS);
    expect(
      parseWithFallback(null, InboxItemListSchema, EMPTY_INBOX_ITEMS, ENDPOINT),
    ).toBe(EMPTY_INBOX_ITEMS);
  });

  it("returns the empty fallback when a row is missing a required field", () => {
    const { id, ...withoutId } = row();
    void id;
    expect(
      parseWithFallback([withoutId], InboxItemListSchema, EMPTY_INBOX_ITEMS, ENDPOINT),
    ).toBe(EMPTY_INBOX_ITEMS);
  });

  it("returns the empty fallback when `archived` is wrong-typed", () => {
    expect(
      parseWithFallback(
        [row({ archived: "yes" })],
        InboxItemListSchema,
        EMPTY_INBOX_ITEMS,
        ENDPOINT,
      ),
    ).toBe(EMPTY_INBOX_ITEMS);
  });
});

describe("SearchProjectsResponseSchema date drift", () => {
  const ENDPOINT = { endpoint: "GET /api/projects/search" };

  const baseProject = {
    id: "p-1",
    workspace_id: "ws-1",
    title: "Launch",
    description: null,
    icon: null,
    status: "in_progress",
    priority: "high",
    lead_type: null,
    lead_id: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    issue_count: 0,
    done_count: 0,
    resource_count: 0,
    match_source: "title",
  };

  it("parses start_date / due_date when the backend returns them", () => {
    const parsed = parseWithFallback(
      { projects: [{ ...baseProject, start_date: "2026-03-01", due_date: "2026-03-31" }], total: 1 },
      SearchProjectsResponseSchema,
      EMPTY_SEARCH_PROJECTS_RESPONSE,
      ENDPOINT,
    );
    expect(parsed.projects[0]?.start_date).toBe("2026-03-01");
    expect(parsed.projects[0]?.due_date).toBe("2026-03-31");
  });

  // Frontend deploys before backend: an older backend omits the new keys. The
  // .default(null) must keep the whole batch parseable (→ null), not degrade
  // it to the empty fallback and blank the search results.
  it("defaults missing start_date / due_date to null without dropping results", () => {
    const parsed = parseWithFallback(
      { projects: [baseProject], total: 1 },
      SearchProjectsResponseSchema,
      EMPTY_SEARCH_PROJECTS_RESPONSE,
      ENDPOINT,
    );
    expect(parsed).not.toBe(EMPTY_SEARCH_PROJECTS_RESPONSE);
    expect(parsed.projects).toHaveLength(1);
    expect(parsed.projects[0]?.start_date).toBeNull();
    expect(parsed.projects[0]?.due_date).toBeNull();
  });
});

// The "run now" flow branches on run.status/reason_code to avoid a false-success
// toast (MUL-4525), so the trigger response must survive backend drift.
describe("AutopilotRunSchema", () => {
  const ENDPOINT = { endpoint: "POST /api/autopilots/:id/trigger" };
  const baseRun = {
    id: "run-1",
    autopilot_id: "ap-1",
    trigger_id: null,
    source: "manual",
    status: "issue_created",
    issue_id: "issue-1",
    task_id: null,
    triggered_at: "2026-07-14T00:00:00Z",
    completed_at: null,
    failure_reason: null,
    trigger_payload: null,
    result: null,
    created_at: "2026-07-14T00:00:00Z",
  };

  it("preserves a blocked run's status and reason_code", () => {
    const parsed = parseWithFallback(
      { ...baseRun, status: "skipped", failure_reason: "you are not allowed to trigger this autopilot's assignee agent", reason_code: "invocation_not_allowed" },
      AutopilotRunSchema,
      FALLBACK_AUTOPILOT_RUN,
      ENDPOINT,
    );
    expect(parsed.status).toBe("skipped");
    expect(parsed.reason_code).toBe("invocation_not_allowed");
  });

  it("tolerates an older server omitting reason_code", () => {
    const parsed = parseWithFallback(baseRun, AutopilotRunSchema, FALLBACK_AUTOPILOT_RUN, ENDPOINT);
    expect(parsed.status).toBe("issue_created");
    expect(parsed.reason_code).toBeUndefined();
  });

  it("degrades a malformed response to a non-success fallback (never a false success)", () => {
    const parsed = parseWithFallback("not-an-object", AutopilotRunSchema, FALLBACK_AUTOPILOT_RUN, ENDPOINT);
    expect(parsed).toBe(FALLBACK_AUTOPILOT_RUN);
    expect(parsed.status).toBe("failed");
  });
});

describe("AutopilotQuotaUsageSchema", () => {
  const baseUsage = {
    action: "enforce",
    used: 12,
    reserved: 2,
    limit: 100,
    period_start: "2026-08-01T00:00:00Z",
    period_end: "2026-09-01T00:00:00Z",
    reset_at: "2026-09-01T00:00:00Z",
  };

  it("preserves durable blocked counts by execution source", () => {
    const parsed = AutopilotQuotaUsageSchema.parse({
      ...baseUsage,
      blocked_counts: { schedule: 3, webhook: 7 },
    });
    expect(parsed.blocked_counts).toEqual({ schedule: 3, webhook: 7 });
  });

  it("defaults blocked_counts to null for an older server", () => {
    expect(AutopilotQuotaUsageSchema.parse(baseUsage).blocked_counts).toBeNull();
  });

  it("isolates a malformed blocked_counts field", () => {
    const parsed = AutopilotQuotaUsageSchema.parse({
      ...baseUsage,
      blocked_counts: { webhook: "many" },
    });
    expect(parsed.used).toBe(12);
    expect(parsed.blocked_counts).toBeNull();
  });
});

// The comment composer branches on preview.blocked to warn before sending
// (MUL-4525 §2), so the additive field must parse and degrade gracefully.
describe("CommentTriggerPreviewSchema.blocked", () => {
  it("parses blocked mention outcomes alongside agents", () => {
    const parsed = CommentTriggerPreviewSchema.parse({
      agents: [{ id: "a1", source: "mention_agent", reason: "" }],
      blocked: [
        { target_type: "squad", target_id: "s1", status: "blocked", reason_code: "invocation_not_allowed" },
      ],
    });
    expect(parsed.agents).toHaveLength(1);
    expect(parsed.blocked).toEqual([
      { target_type: "squad", target_id: "s1", status: "blocked", reason_code: "invocation_not_allowed" },
    ]);
  });

  it("defaults blocked to [] when an older server omits it", () => {
    const parsed = CommentTriggerPreviewSchema.parse({ agents: [] });
    expect(parsed.blocked).toEqual([]);
  });

  it("degrades a malformed blocked field to [] without dropping agents", () => {
    const parsed = CommentTriggerPreviewSchema.parse({
      agents: [{ id: "a1", source: "mention_agent", reason: "" }],
      blocked: "nope",
    });
    expect(parsed.agents).toHaveLength(1);
    expect(parsed.blocked).toEqual([]);
  });

  it("drops a single malformed blocked entry without discarding the valid ones", () => {
    const parsed = CommentTriggerPreviewSchema.parse({
      agents: [],
      blocked: [
        { target_type: "squad", target_id: "s1", status: "blocked", reason_code: "invocation_not_allowed" },
        { status: "blocked" }, // missing target_id → dropped individually
        { target_type: "agent", target_id: "a1", status: "blocked", reason_code: "runtime_offline" },
      ],
    });
    expect(parsed.blocked.map((b) => b.target_id)).toEqual(["s1", "a1"]);
  });
});

describe("RuntimeModelListRequestSchema", () => {
  const completed = {
    id: "req-1",
    runtime_id: "rt-1",
    status: "completed",
    supported: true,
    created_at: "2026-07-29T00:00:00Z",
    updated_at: "2026-07-29T00:00:01Z",
    models: [
      {
        id: "gpt-5.6-sol",
        label: "GPT-5.6-Sol",
        provider: "openai",
        default: true,
        thinking: {
          supported_levels: [{ value: "high", label: "High" }],
          default_level: "low",
        },
        service_tiers: [{ id: "fast", name: "Fast" }],
        supports_explicit_standard_service_tier: true,
      },
    ],
  };

  it("parses a live completed discovery, keeping the fields the UI branches on", () => {
    const parsed = parseWithFallback(
      completed,
      RuntimeModelListRequestSchema,
      MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
      { endpoint: "test" },
    );
    expect(parsed.status).toBe("completed");
    expect(parsed.supported).toBe(true);
    expect(parsed.models?.[0]?.default).toBe(true);
    expect(parsed.models?.[0]?.thinking?.supported_levels).toEqual([
      { value: "high", label: "High" },
    ]);
    expect(parsed.models?.[0]?.service_tiers).toEqual([{ id: "fast", name: "Fast" }]);
    expect(
      parsed.models?.[0]?.supports_explicit_standard_service_tier,
    ).toBe(true);
    expect(parsed.cached).toBeUndefined();
  });

  it("keeps the additive cache markers when the server serves a snapshot", () => {
    const parsed = parseWithFallback(
      { ...completed, cached: true, cached_at: "2026-07-29T00:00:00Z" },
      RuntimeModelListRequestSchema,
      MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
      { endpoint: "test" },
    );
    expect(parsed.cached).toBe(true);
    expect(parsed.cached_at).toBe("2026-07-29T00:00:00Z");
  });

  // A backend that predates MUL-5444 sends neither marker; an even older one
  // may omit `supported`. Both must stay usable rather than reading as
  // "runtime manages the model itself" off an undefined.
  it("defaults supported to true on an older backend that omits it", () => {
    const { supported: _omitted, ...withoutSupported } = completed;
    const parsed = parseWithFallback(
      withoutSupported,
      RuntimeModelListRequestSchema,
      MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
      { endpoint: "test" },
    );
    expect(parsed.supported).toBe(true);
    expect(parsed.cached).toBeUndefined();
  });

  // MUL-6961: models the runtime cannot run arrive in their OWN list. The
  // separation is the compatibility contract — a client that never learned the
  // field reads `models` and therefore cannot offer one — so the schema must
  // keep them apart rather than folding them together.
  it("parses unavailable models without letting them into the selectable list", () => {
    const parsed = parseWithFallback(
      {
        ...completed,
        unavailable_models: [
          {
            id: "cc-update-required-1",
            label: "Fable 5.1 (disabled)",
            reason: "Update to 2.1.255+ to use Fable 5.1",
          },
        ],
      },
      RuntimeModelListRequestSchema,
      MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
      { endpoint: "test" },
    );
    expect(parsed.unavailable_models?.[0]?.id).toBe("cc-update-required-1");
    expect(parsed.unavailable_models?.[0]?.reason).toBe(
      "Update to 2.1.255+ to use Fable 5.1",
    );
    expect(parsed.models?.map((m) => m.id)).not.toContain(
      "cc-update-required-1",
    );
  });

  // An older daemon or server sends no such key. The picker then shows no
  // unavailable section, which is exactly the pre-MUL-6961 behaviour.
  it("tolerates a backend that omits unavailable models entirely", () => {
    const parsed = parseWithFallback(
      completed,
      RuntimeModelListRequestSchema,
      MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
      { endpoint: "test" },
    );
    expect(parsed.unavailable_models).toBeUndefined();
    expect(parsed.models?.length).toBe(1);
  });

  it("treats an older daemon that omits explicit-standard support as unsupported", () => {
    const model = completed.models[0]!;
    const {
      supports_explicit_standard_service_tier: _omitted,
      ...oldDaemonModel
    } = model;
    const parsed = parseWithFallback(
      { ...completed, models: [oldDaemonModel] },
      RuntimeModelListRequestSchema,
      MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
      { endpoint: "test" },
    );

    expect(
      parsed.models?.[0]?.supports_explicit_standard_service_tier,
    ).toBeUndefined();
  });

  it("passes an unknown status through instead of failing the whole response", () => {
    const parsed = parseWithFallback(
      { ...completed, status: "superseded" },
      RuntimeModelListRequestSchema,
      MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
      { endpoint: "test" },
    );
    expect(parsed.status).toBe("superseded");
  });

  // Malformed bodies must land on the "failed" fallback: `completed` would
  // fabricate an empty catalog and `pending` would spin the picker until the
  // client-side poll timeout.
  it("falls back to an explicit failure on a malformed body", () => {
    for (const malformed of [
      null,
      "nope",
      42,
      {},
      { status: 7 },
      { ...completed, status: undefined },
      { ...completed, supported: "yes" },
      { ...completed, models: "nope" },
      { ...completed, models: [{ label: "no id" }] },
      {
        ...completed,
        models: [
          {
            ...completed.models[0],
            supports_explicit_standard_service_tier: "yes",
          },
        ],
      },
    ]) {
      const parsed = parseWithFallback(
        malformed,
        RuntimeModelListRequestSchema,
        MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
        { endpoint: "test" },
      );
      expect(parsed.status).toBe("failed");
      expect(parsed.supported).toBe(true);
      expect(parsed.error).toBe("invalid model discovery response");
    }
  });

  it("keeps unknown server fields instead of stripping them", () => {
    const parsed = parseWithFallback(
      { ...completed, future_field: "keep me" },
      RuntimeModelListRequestSchema,
      MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
      { endpoint: "test" },
    );
    expect((parsed as unknown as { future_field?: string }).future_field).toBe(
      "keep me",
    );
  });
});

describe("IssueViewSchema", () => {
  const valid = {
    id: "v1",
    workspace_id: "ws1",
    owner_id: "u1",
    name: "Needs review",
    scope_type: "workspace",
    scope_id: null,
    scope_variant: null,
    visibility: "workspace",
    definition_version: 1,
    query: { statusFilters: ["in_review"] },
    display: { viewMode: "board" },
    revision: 3,
    created_at: "2026-08-06T00:00:00Z",
    updated_at: "2026-08-06T00:00:00Z",
  };

  it("parses a well-formed view and keeps unknown future fields", () => {
    const parsed = IssueViewSchema.parse({ ...valid, future_field: "keep me" });
    expect(parsed.name).toBe("Needs review");
    expect(parsed.query).toEqual({ statusFilters: ["in_review"] });
    expect((parsed as unknown as { future_field?: string }).future_field).toBe("keep me");
  });

  it("defaults missing definition blobs instead of failing", () => {
    const parsed = IssueViewSchema.parse({ id: "v2" });
    expect(parsed.query).toEqual({});
    expect(parsed.display).toEqual({});
    expect(parsed.revision).toBe(1);
  });

  it("degrades a malformed list response to [] via parseWithFallback", () => {
    expect(
      parseWithFallback({ nonsense: true }, IssueViewListSchema, [], {
        endpoint: "GET /api/issue-views",
      }),
    ).toEqual([]);
    expect(
      parseWithFallback(null, IssueViewListSchema, [], {
        endpoint: "GET /api/issue-views",
      }),
    ).toEqual([]);
  });

  it("degrades a malformed detail response to null — NOT an error", () => {
    // The sidebar's pinned view rows hinge on this distinction: a parse
    // fallback (null, no error) hides the row, while only a REAL 404
    // error may ever unpin. A malformed body must never destroy a pin.
    expect(
      parseWithFallback({ nonsense: true }, IssueViewSchema.nullable(), null, {
        endpoint: "GET /api/issue-views/{id}",
      }),
    ).toBeNull();
  });
});

describe("SidebarProjectPrefsDocSchema", () => {
  it("keeps every setting this client knows", () => {
    const doc = {
      projects: { ordering: "name", statuses: ["planned"], onlyMine: true, showCount: false },
      issues: { sortBy: "priority", sortDirection: "asc", hiddenStatuses: ["done"], assignee: "me", showSubIssues: false },
      order: ["p2", "p1"],
    };
    expect(SidebarProjectPrefsDocSchema.parse(doc)).toEqual(doc);
  });

  it.each(["anyone", "me", "my_agents", "me_and_my_agents"] satisfies SidebarIssueAssignee[])(
    "keeps the %s assignee setting",
    (assignee) => {
      expect(SidebarProjectPrefsDocSchema.parse({ issues: { assignee } }).issues.assignee).toBe(assignee);
    },
  );

  it("drops settings saved by another client version instead of failing the document", () => {
    const parsed = SidebarProjectPrefsDocSchema.parse({
      projects: { ordering: "future-order", statuses: "planned", onlyMine: "no", showCount: true },
      issues: { sortBy: "magic", sortDirection: "up", hiddenStatuses: null, assignee: 1, showSubIssues: "yes" },
      order: ["p1", 2, null],
    });
    expect(parsed.projects).toEqual({ ordering: undefined, statuses: undefined, onlyMine: undefined, showCount: true });
    expect(parsed.issues).toEqual({
      sortBy: undefined,
      sortDirection: undefined,
      hiddenStatuses: null,
      assignee: undefined,
      showSubIssues: undefined,
    });
    expect(parsed.order).toEqual(["p1"]);
  });

  it.each([{}, { projects: null, issues: "x", order: {} }])("parses an empty or malformed document %j", (doc) => {
    const parsed = SidebarProjectPrefsDocSchema.parse(doc);
    expect(parsed.order).toEqual([]);
    expect(Object.values(parsed.projects).every((v) => v === undefined)).toBe(true);
    expect(Object.values(parsed.issues).every((v) => v === undefined)).toBe(true);
  });
});

// WeCom smart-bot installation schemas. These gate UI affordances (the Connect
// dialog, the "ask your operator" state, the revoked-vs-active badge), so a
// malformed response must degrade to the safe state rather than a broken one.
describe("WeCom installation schemas", () => {
  it("accepts the bot display name while remaining compatible with older servers", () => {
    expect(WecomInstallationSchema.parse({ id: "i1", bot_name: "Support Bot" }).bot_name).toBe("Support Bot");
    expect(WecomInstallationSchema.parse({ id: "i1" }).bot_name).toBeUndefined();
    expect(WecomInstallationSchema.safeParse({ id: "i1", bot_name: 42 }).success).toBe(false);
  });
  it("parses a well-formed installation", () => {
    const parsed = WecomInstallationSchema.parse({
      id: "i1",
      workspace_id: "w1",
      agent_id: "a1",
      bot_id: "aibot_xyz",
      installer_user_id: "u1",
      status: "active",
    });
    expect(parsed.bot_id).toBe("aibot_xyz");
    expect(parsed.status).toBe("active");
  });

  it("defaults a missing status to 'revoked', never 'active'", () => {
    // A broken read must not render a bot as connected when it may not be.
    const parsed = WecomInstallationSchema.parse({ id: "i1" });
    expect(parsed.status).toBe("revoked");
    expect(parsed.bot_id).toBe("");
  });

  it("keeps unknown forward-compat fields (loose) instead of failing the parse", () => {
    const parsed = WecomInstallationSchema.parse({ id: "i1", future_field: "keep" });
    expect((parsed as unknown as { future_field?: string }).future_field).toBe("keep");
  });

  it("defaults 'configured' to false so a malformed list renders the operator state", () => {
    const parsed = ListWecomInstallationsResponseSchema.parse({});
    expect(parsed.configured).toBe(false);
    expect(parsed.installations).toEqual([]);
  });

  it("falls back to the empty list when the response is not an object", () => {
    const parsed = parseWithFallback(
      "not json",
      ListWecomInstallationsResponseSchema,
      EMPTY_LIST_WECOM_INSTALLATIONS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/wecom/installations" },
    );
    expect(parsed).toEqual(EMPTY_LIST_WECOM_INSTALLATIONS_RESPONSE);
    expect(parsed.configured).toBe(false);
  });

  it("falls back on a malformed installation and redeem response", () => {
    const inst = parseWithFallback(42, WecomInstallationSchema, EMPTY_WECOM_INSTALLATION, {
      endpoint: "POST /api/workspaces/:id/wecom/install/byo",
    });
    expect(inst).toEqual(EMPTY_WECOM_INSTALLATION);

    const redeem = parseWithFallback(
      null,
      RedeemWecomBindingTokenResponseSchema,
      EMPTY_REDEEM_WECOM_BINDING_TOKEN_RESPONSE,
      { endpoint: "POST /api/wecom/binding/redeem" },
    );
    expect(redeem).toEqual(EMPTY_REDEEM_WECOM_BINDING_TOKEN_RESPONSE);
  });
});

// Telegram drives the same connect/disabled/revoked UI decisions as WeCom.
// Keep its wire-contract fallbacks explicit so malformed or older responses
// cannot render a bot as connected or report a binding success.
describe("Telegram installation schemas", () => {
  it("parses a well-formed installation", () => {
    const parsed = TelegramInstallationSchema.parse({
      id: "i1",
      workspace_id: "w1",
      agent_id: "a1",
      bot_id: "12345",
      bot_username: "multica_test_bot",
      installer_user_id: "u1",
      status: "active",
    });
    expect(parsed.bot_username).toBe("multica_test_bot");
    expect(parsed.status).toBe("active");
  });

  it("defaults incomplete data to the disconnected state", () => {
    const parsed = TelegramInstallationSchema.parse({ id: "i1" });
    expect(parsed.status).toBe("revoked");
    expect(parsed.bot_id).toBe("");
    expect(parsed.bot_username).toBe("");

    const list = ListTelegramInstallationsResponseSchema.parse({});
    expect(list).toEqual({ installations: [], configured: false });
  });

  it("keeps unknown forward-compatible installation fields", () => {
    const parsed = TelegramInstallationSchema.parse({ id: "i1", future_field: "keep" });
    expect((parsed as unknown as { future_field?: string }).future_field).toBe("keep");
  });

  it("falls back safely for malformed list, install, and redeem responses", () => {
    expect(
      parseWithFallback(
        "not json",
        ListTelegramInstallationsResponseSchema,
        EMPTY_LIST_TELEGRAM_INSTALLATIONS_RESPONSE,
        { endpoint: "GET /api/workspaces/:id/telegram/installations" },
      ),
    ).toEqual(EMPTY_LIST_TELEGRAM_INSTALLATIONS_RESPONSE);

    expect(
      parseWithFallback(42, TelegramInstallationSchema, EMPTY_TELEGRAM_INSTALLATION, {
        endpoint: "POST /api/workspaces/:id/telegram/install",
      }),
    ).toEqual(EMPTY_TELEGRAM_INSTALLATION);

    expect(
      parseWithFallback(
        null,
        RedeemTelegramBindingTokenResponseSchema,
        EMPTY_REDEEM_TELEGRAM_BINDING_TOKEN_RESPONSE,
        { endpoint: "POST /api/telegram/binding/redeem" },
      ),
    ).toEqual(EMPTY_REDEEM_TELEGRAM_BINDING_TOKEN_RESPONSE);
  });
});

describe("Plugin schemas", () => {
  it("defaults every missing installation field to an inert, disabled shape", () => {
    const parsed = PluginInstallationSchema.parse({ id: "installation-1" });
    expect(parsed.enabled).toBe(false);
    expect(parsed.granted_scopes).toEqual([]);
    expect(parsed.config_schema).toEqual([]);
    expect(parsed.configured_secrets).toEqual([]);
    expect(parsed.surfaces).toEqual([]);
    expect(parsed.hooks).toEqual([]);
    expect(parsed.resources).toEqual([]);
  });

  it("does not model a secret value even when the server sends one", () => {
    // The API contract is that a secret is write-only. If a future response
    // ever regressed and echoed one, the client must not carry it into typed
    // state where a component could render it.
    const parsed = PluginInstallationSchema.parse({
      id: "installation-1",
      config: { repo: "multica-ai/multica" },
      configured_secrets: ["token"],
    });
    expect(parsed.config).toEqual({ repo: "multica-ai/multica" });
    expect(parsed.configured_secrets).toEqual(["token"]);
    expect(Object.keys(parsed)).not.toContain("secrets");
  });

  it("keeps config field declaration order so the generated form is stable", () => {
    const parsed = PluginInstallationSchema.parse({
      id: "installation-1",
      config_schema: [
        { key: "repo", type: "string", label: "Repo", required: true },
        { key: "token", type: "secret", label: "Token" },
      ],
    });
    expect(parsed.config_schema.map((field) => field.key)).toEqual(["repo", "token"]);
    expect(parsed.config_schema[1]?.required).toBe(false);
  });

  it("degrades a malformed installation list to empty rather than a partial list", () => {
    const parsed = parseWithFallback("not-json", PluginInstallationListResponseSchema, EMPTY_PLUGIN_INSTALLATION_LIST, {
      endpoint: "GET /api/workspaces/{id}/plugins",
    });
    expect(parsed).toEqual(EMPTY_PLUGIN_INSTALLATION_LIST);
  });

  it("degrades a malformed preview so the consent screen cannot show a blank scope list as approval", () => {
    const parsed = parseWithFallback({ scopes: "issues:read" }, PluginPreviewSchema, EMPTY_PLUGIN_PREVIEW, {
      endpoint: "POST /api/workspaces/{id}/plugins/preview",
    });
    expect(parsed).toEqual(EMPTY_PLUGIN_PREVIEW);
    expect(parsed.scopes).toEqual([]);
  });

  it("degrades a malformed MCP tool list to empty rather than showing tools as approved", () => {
    const parsed = parseWithFallback({ tools: "search" }, PluginMCPToolListSchema, { tools: [] }, {
      endpoint: "GET /api/workspaces/{id}/plugins/{installationId}/mcp/{hookKey}/tools",
    });
    expect(parsed.tools).toEqual([]);
  });

  // The dangerous direction is one-sided: a response missing `approved` must
  // read as NOT approved. The opposite default would render an unpinned tool
  // with a checked box, and the administrator's next save would pin it.
  it("treats a tool with no approval field as unapproved", () => {
    const parsed = PluginMCPToolListSchema.parse({ tools: [{ name: "search" }] });
    expect(parsed.tools[0]?.approved).toBe(false);
    expect(parsed.tools[0]?.drifted).toBe(false);
  });

  it("parses a preview that reports an upgrade adding new scopes", () => {
    const parsed = PluginPreviewSchema.parse({
      manifest: { key: "com.example.hello", name: "Hello", version: "2.0.0", author: { name: "example" } },
      scopes: ["issues:read", "comments:write"],
      installed: true,
      installed_version: "1.0.0",
      added_scopes: ["comments:write"],
    });
    expect(parsed.installed).toBe(true);
    expect(parsed.installed_version).toBe("1.0.0");
    expect(parsed.added_scopes).toEqual(["comments:write"]);
  });

  it("preserves automatic schedules on both consent and installed Plugin payloads", () => {
    const schedule = { cron: "*/5 * * * *", timezone: "Asia/Shanghai" };
    const preview = PluginPreviewSchema.parse({
      manifest: {
        key: "com.example.digest",
        name: "Digest",
        version: "1.0.0",
        author: { name: "example" },
        contributes: {
          hooks: [{ key: "digest", name: "Digest", triggers: ["schedule"], schedule }],
        },
      },
    });
    expect(preview.manifest.contributes?.hooks?.[0]?.schedule).toEqual(schedule);

    const installation = PluginInstallationSchema.parse({
      id: "installation-1",
      hooks: [{
        key: "digest",
        name: "Digest",
        triggers: ["schedule"],
        schedule: { ...schedule, next_run_at: "2026-08-23T10:15:00Z" },
      }],
    });
    expect(installation.hooks[0]?.schedule?.next_run_at).toBe("2026-08-23T10:15:00Z");
  });
});

// Issue status catalog (MUL-6243). The catalog drives how every status renders,
// so a drifting or malformed response must degrade to the built-ins rather than
// leaving the UI with no statuses at all.
describe("issue status catalog schemas", () => {
  const baseStatus = {
    id: "status-1",
    workspace_id: "ws-1",
    key: "human_review",
    name: "Human Review",
    description: "Waiting on a person",
    category: "in_review",
    color: "#22c55e",
    is_system: false,
    position: 1,
    archived_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };

  it("parses a full catalog response", () => {
    const parsed = ListIssueStatusesResponseSchema.parse({
      statuses: [baseStatus],
      categories: ["backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled"],
      total: 1,
    });
    expect(parsed.statuses[0]?.key).toBe("human_review");
    expect(parsed.statuses[0]?.category).toBe("started");
    expect(parsed.categories).toHaveLength(4);
  });

  it("falls back to the built-in categories on a malformed response", () => {
    const parsed = parseWithFallback(
      { statuses: "not-an-array", categories: 7 },
      ListIssueStatusesResponseSchema,
      EMPTY_LIST_ISSUE_STATUSES_RESPONSE,
      { endpoint: "GET /api/issue-statuses" },
    );
    expect(parsed).toEqual(EMPTY_LIST_ISSUE_STATUSES_RESPONSE);
    // The fallback still names all 5 lifecycle categories, so a malformed
    // response cannot leave grouped issue surfaces without columns.
    expect(parsed.categories).toHaveLength(4);
    expect(parsed.statuses).toEqual([]);
  });

  it("defaults the optional presentation fields the server may omit", () => {
    const { color: _c, is_system: _s, position: _p, description: _d, archived_at: _a, ...minimal } = baseStatus;
    const parsed = IssueStatusEntrySchema.parse(minimal);
    expect(parsed.color).toBe("#6b7280");
    expect(parsed.is_system).toBe(false);
    expect(parsed.position).toBe(0);
    expect(parsed.archived_at).toBeNull();
  });

  it.each([undefined, null, "", "three_quarters", "future-icon"])("keeps catalog readable with icon %s", (icon) => {
    const parsed = IssueStatusEntrySchema.parse({ ...baseStatus, icon });
    expect(parsed.key).toBe(baseStatus.key);
    expect(parsed.icon).toBe(icon);
  });

  // PATCH /api/issue-statuses/reorder returns the same catalog shape as the
  // list endpoint, so a malformed reorder response degrades the same way rather
  // than leaving the settings page holding an unparsed blob. (MUL-6243)
  it("falls back on a malformed reorder response", () => {
    const parsed = parseWithFallback(
      { statuses: [{ id: 1 }], total: "many" },
      ListIssueStatusesResponseSchema,
      EMPTY_LIST_ISSUE_STATUSES_RESPONSE,
      { endpoint: "PATCH /api/issue-statuses/reorder" },
    );
    expect(parsed).toEqual(EMPTY_LIST_ISSUE_STATUSES_RESPONSE);
  });

  it("keeps an unknown category as a string instead of failing the whole catalog", () => {
    // A newer server could report a category this build does not know. Dropping
    // the entry (or throwing) would leave the board unable to render issues
    // already sitting on it, so the value is carried through verbatim.
    const parsed = ListIssueStatusesResponseSchema.parse({
      statuses: [{ ...baseStatus, category: "started" }],
      categories: ["started"],
      total: 1,
    });
    expect(parsed.statuses[0]?.category).toBe("started");
  });

  it("falls back to an empty entry on a malformed single status", () => {
    const parsed = parseWithFallback(
      { id: 12345 },
      IssueStatusEntrySchema,
      EMPTY_ISSUE_STATUS_ENTRY,
      { endpoint: "POST /api/issue-statuses" },
    );
    expect(parsed).toEqual(EMPTY_ISSUE_STATUS_ENTRY);
  });
});

describe("TaskToolApprovalsSchema", () => {
  it("requires a call list and disables decisions for malformed permissions", () => {
    expect(TaskToolApprovalsSchema.safeParse({ pending: [null], can_decide: true }).success).toBe(false);
    expect(TaskToolApprovalsSchema.parse({ pending: ["call"], can_decide: "true" })).toEqual({
      pending: ["call"], can_decide: false,
    });
  });
});

describe("TaskMessageListSchema", () => {
  it("reads legacy Agents API previews as thinking and text without changing tool results or errors", () => {
    const messages = [
      { seq: 1, type: "agent.thinking", content: "Considering the error output" },
      { seq: 2, type: "agent.message", content: "The command succeeded" },
      { seq: 3, type: "tool_result", call_id: "success", output: "0 errors" },
      { seq: 4, type: "tool_result", call_id: "failure", output: "Tool failed\npermission denied" },
      { seq: 5, type: "error", content: "Session unavailable" },
    ];
    expect(TaskMessageListSchema.parse(messages)).toMatchObject([
      { ...messages[0], type: "thinking" },
      { ...messages[1], type: "text" },
      ...messages.slice(2),
    ]);
  });

  it("preserves call IDs and tolerates old or malformed optional identity", () => {
    const base = { task_id: "task-1", seq: 1, type: "tool_result", output: "ok" };
    const parsed = parseWithFallback<{ call_id?: string; output?: string }[]>(
      [
        { ...base, call_id: "execution:A" },
        base,
        { ...base, call_id: null },
        { ...base, call_id: 42 },
        { ...base, call_id: {} },
      ],
      TaskMessageListSchema, [], { endpoint: "GET /api/tasks/:id/messages" },
    );
    expect(parsed).toHaveLength(5);
    expect(parsed.map((m) => m.call_id)).toEqual(["execution:A", undefined, undefined, undefined, undefined]);
    expect(parsed.every((m) => m.output === "ok")).toBe(true);
  });

  it("keeps a runtime notice and reads an unknown type as text", () => {
    const parsed = TaskMessageListSchema.parse([{ type: "notice" }, { type: "future_type" }]);
    expect(parsed.map((m) => m.type)).toEqual(["notice", "text"]);
  });

  const row = { task_id: "task-1", issue_id: "issue-1", seq: 1, type: "tool_result", output: "log line" };

  // The whole point of the field: a server that never sends it is saying
  // "nobody measured this", and only `undefined` can carry that. A default of
  // false would make every historical row assert it is complete.
  it("leaves a missing truncation flag undefined rather than false", () => {
    const parsed = TaskMessageListSchema.parse([row]);
    expect(parsed[0]).not.toHaveProperty("output_truncated", false);
    expect(parsed[0]?.output_truncated).toBeUndefined();
  });

  it("keeps both measured values", () => {
    const parsed = TaskMessageListSchema.parse([
      { ...row, seq: 1, output_truncated: true },
      { ...row, seq: 2, output_truncated: false },
    ]);
    expect(parsed.map((m) => m.output_truncated)).toEqual([true, false]);
  });

  // Drift defense. Without a field-level catch, one bad boolean fails its row,
  // the array fails with it, and parseWithFallback hands the viewer an empty
  // transcript — a malformed flag would delete the whole run from the screen.
  // Degrading the field to "unknown" is the correct loss.
  it("keeps the record and forgets the field when the flag is malformed", () => {
    const parsed = parseWithFallback<{ output?: string; output_truncated?: boolean }[]>(
      [{ ...row, output_truncated: "false" }],
      TaskMessageListSchema,
      [],
      { endpoint: "GET /api/tasks/:id/messages" },
    );
    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.output).toBe("log line");
    expect(parsed[0]?.output_truncated).toBeUndefined();
  });

  it("keeps the surrounding rows when one row's flag is malformed", () => {
    const parsed = TaskMessageListSchema.parse([
      { ...row, seq: 1, output_truncated: true },
      { ...row, seq: 2, output_truncated: 12345 },
      { ...row, seq: 3, output_truncated: false },
    ]);
    expect(parsed.map((m) => m.seq)).toEqual([1, 2, 3]);
    expect(parsed.map((m) => m.output_truncated)).toEqual([true, undefined, false]);
  });

  it("falls back to an empty transcript when the response is not a list", () => {
    const parsed = parseWithFallback(
      { messages: "nope" },
      TaskMessageListSchema,
      [],
      { endpoint: "GET /api/tasks/:id/messages" },
    );
    expect(parsed).toEqual([]);
  });

  it("downgrades an unknown message type instead of dropping the transcript", () => {
    const parsed = TaskMessageListSchema.parse([{ ...row, type: "video" }]);
    expect(parsed[0]?.type).toBe("text");
  });

  it("keeps the mark on a tool call whose details were withheld", () => {
    const parsed = TaskMessageListSchema.parse([
      { ...row, seq: 1, type: "tool_use", tool: "Bash", output: undefined, details_hidden: true },
      { ...row, seq: 2 },
    ]);
    expect(parsed.map((m) => m.details_hidden)).toEqual([true, undefined]);
  });

  it("keeps the row and forgets a malformed withheld mark", () => {
    const parsed = TaskMessageListSchema.parse([{ ...row, details_hidden: "yes" }]);
    expect(parsed).toHaveLength(1);
    expect(parsed[0]?.details_hidden).toBeUndefined();
  });
});


describe("AgentActivityBucketListSchema duration", () => {
  const bucket = { agent_id: "a", bucket_at: "2026-09-24T00:00:00Z", task_count: 201,
    completed_count: 201, failed_count: 0, cancelled_count: 0 };
  it("accepts optional aggregate duration from new and old servers", () => {
    expect(AgentActivityBucketListSchema.parse([bucket])[0]?.duration_ms).toBeUndefined();
    expect(AgentActivityBucketListSchema.parse([{ ...bucket, duration_ms: 12600000, duration_count: 201 }])[0]?.duration_count).toBe(201);
  });
  it("does not discard activity counts when duration is malformed", () => {
    const parsed = AgentActivityBucketListSchema.parse([{ ...bucket, duration_ms: "slow", duration_count: -1 }]);
    expect(parsed[0]?.task_count).toBe(201);
    expect(parsed[0]?.duration_ms).toBeUndefined();
    expect(parsed[0]?.duration_count).toBeUndefined();
  });
});

describe("Agents API stop state", () => {
  it("preserves stop progress and ignores absent or malformed values", () => {
    for (const state of ["stopping", "unconfirmed", "confirmed"]) {
      expect(AgentTaskSchema.parse({ id: "run", agents_api_stop: state }).agents_api_stop).toBe(state);
    }
    expect(AgentTaskSchema.parse({ id: "run" }).agents_api_stop).toBeUndefined();
    expect(AgentTaskSchema.parse({ id: "run", agents_api_stop: "unknown" }).agents_api_stop).toBeUndefined();
  });
});

describe("task usage credits", () => {
  const slice = {
    provider: "qoder_cloud",
    model: "",
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
  };

  it("keeps credits and treats a missing field as token-only usage", () => {
    const parsed = AgentTaskSchema.parse({
      id: "run",
      usage: [{ ...slice, credits_micros: 1_250_000 }, { ...slice, provider: "anthropic" }],
    });
    expect(parsed.usage?.[0]?.credits_micros).toBe(1_250_000);
    expect(parsed.usage?.[1]?.credits_micros).toBeUndefined();
  });

  it.each(["lots", -1, 0.5, Number.MAX_SAFE_INTEGER + 1])("drops invalid credits %s without losing the usage row", (credits_micros) => {
    const parsed = AgentTaskSchema.parse({
      id: "run",
      usage: [{ ...slice, credits_micros }],
    });
    expect(parsed.usage).toHaveLength(1);
    expect(parsed.usage?.[0]?.credits_micros).toBeUndefined();
  });
});


describe("Issue requester compatibility", () => {
  it("preserves known null versus unknown legacy or malformed values", () => {
    expect(IssueSchema.parse(baseIssue).requester_id).toBeUndefined();
    expect(IssueSchema.parse({ ...baseIssue, requester_id: null }).requester_id).toBeNull();
    expect(IssueSchema.parse({ ...baseIssue, requester_id: "member" }).requester_id).toBe("member");
    expect(IssueSchema.parse({ ...baseIssue, requester_id: 42 }).requester_id).toBeUndefined();
  });
});

it("preserves reported credit precision and treats an invalid reading as missing", () => {
  const rows = [1_234_567, 0, null, -1, "bad"].map((credits_micros) => ({ credits_micros }));
  for (const schema of [RuntimeUsageListSchema, DashboardUsageDailyListSchema]) {
    expect(schema.parse(rows).map((row) => row.credits_micros)).toEqual([1_234_567, 0, undefined, undefined, undefined]);
  }
});

describe("GitHubInstallationSchema permission health compatibility", () => {
  const baseInstall = {
    id: "inst-1",
    workspace_id: "ws-1",
    account_login: "multica-ai",
    account_type: "Organization",
    account_avatar_url: null,
    created_at: "2026-12-20T00:00:00Z",
  };

  it("keeps valid permission fields and drops malformed values without throwing", () => {
    const valid = GitHubInstallationSchema.parse({
      ...baseInstall,
      missing_permissions: ["workflows"],
      permissions_url: "https://github.com/organizations/multica-ai/settings/installations/1",
    });
    expect(valid.missing_permissions).toEqual(["workflows"]);
    expect(valid.permissions_url).toBe("https://github.com/organizations/multica-ai/settings/installations/1");

    const malformed = GitHubInstallationSchema.parse({
      ...baseInstall,
      missing_permissions: "workflows",
      permissions_url: 42,
    });
    expect(malformed.missing_permissions).toBeUndefined();
    expect(malformed.permissions_url).toBeUndefined();
  });
});

describe("SquadExportPreviewSchema", () => {
  const endpoint = "GET /api/squads/sq-1/export-preview";

  it("parses a full export preview payload and defaults omitted fields", () => {
    const parsed = parseWithFallback(
      {
        squad: { id: "sq-1", name: "JSquad", handoff_mode: "direct" },
        members: [
          {
            key: "agent:a-1",
            member_type: "agent",
            member_id: "a-1",
            name: "Lambda",
            is_leader: true,
            accessible: true,
          },
        ],
        skills: [
          {
            id: "sk-1",
            name: "pr-review",
            origin_type: "github",
            source_url: "https://github.com/org/skills",
            agent_ids: ["a-1"],
          },
        ],
      },
      SquadExportPreviewSchema,
      EMPTY_SQUAD_EXPORT_PREVIEW,
      { endpoint },
    );

    expect(parsed.squad.handoff_mode).toBe("direct");
    expect(parsed.squad.description).toBe("");
    expect(parsed.members).toHaveLength(1);
    expect(parsed.members[0]?.role).toBe("");
    expect(parsed.members[0]?.skill_ids).toEqual([]);
    expect(parsed.skills[0]?.description).toBe("");
  });

  it("falls back to EMPTY_SQUAD_EXPORT_PREVIEW on malformed payloads", () => {
    expect(
      parseWithFallback(null, SquadExportPreviewSchema, EMPTY_SQUAD_EXPORT_PREVIEW, { endpoint }),
    ).toEqual(EMPTY_SQUAD_EXPORT_PREVIEW);
    expect(
      parseWithFallback({ squad: "bad" }, SquadExportPreviewSchema, EMPTY_SQUAD_EXPORT_PREVIEW, {
        endpoint,
      }),
    ).toEqual(EMPTY_SQUAD_EXPORT_PREVIEW);
  });
});

describe("IssueWaitingSummaryRowSchema", () => {
  const baseRow = {
    id: "w-1",
    issue_id: "issue-1",
    waiting_source: "self",
    agent_id: "agent-1",
    agent_name: "Agent A",
    kind: "event",
    mode: "once",
    event_types: [],
    filter_task_id: null,
    filter_agent_name: null,
    interval_seconds: null,
    cron_expression: null,
    timezone: "UTC",
    next_fire_at: null,
    expires_at: null,
    condition: { type: "pull_request", event: "checks_finished" },
    created_by_agent: true,
    created_at: "2026-12-20T00:00:00Z",
  };

  it("accepts self, child_done, and blockers_done rows including null agent_id and system condition shapes", () => {
    const selfRow = IssueWaitingSummaryRowSchema.parse({
      ...baseRow,
      waiting_until: "2026-12-20T02:00:00Z",
      issue_title: "Wait for CI",
      issue_identifier: "MUL-42",
      issue_status: "in_review",
    });
    expect(selfRow.waiting_source).toBe("self");
    expect(selfRow.agent_id).toBe("agent-1");
    expect(selfRow.waiting_until).toBe("2026-12-20T02:00:00Z");
    expect(selfRow.issue_title).toBe("Wait for CI");
    expect(selfRow.issue_identifier).toBe("MUL-42");
    expect(selfRow.issue_status).toBe("in_review");

    const unboundedRow = IssueWaitingSummaryRowSchema.parse({
      ...baseRow,
      waiting_until: null,
    });
    expect(unboundedRow.waiting_until).toBeNull();

    const legacyRow = IssueWaitingSummaryRowSchema.parse(baseRow);
    expect(legacyRow.waiting_until).toBeUndefined();
    expect(legacyRow.issue_title).toBeUndefined();
    expect(legacyRow.issue_identifier).toBeUndefined();
    expect(legacyRow.issue_status).toBeUndefined();

    const childRow = IssueWaitingSummaryRowSchema.parse({
      ...baseRow,
      waiting_source: "child_done",
      agent_id: null,
      agent_name: "",
      mode: "continuous",
      condition: { type: "children_done" },
    });
    expect(childRow.waiting_source).toBe("child_done");
    expect(childRow.agent_id).toBe("");
    expect(childRow.condition).toEqual({ type: "children_done" });

    const blockerRow = IssueWaitingSummaryRowSchema.parse({
      ...baseRow,
      waiting_source: "blockers_done",
      agent_id: null,
      agent_name: "",
      mode: "continuous",
      condition: { type: "blockers_done" },
    });
    expect(blockerRow.waiting_source).toBe("blockers_done");
    expect(blockerRow.agent_id).toBe("");
    // Unknown/system-only condition shapes catch cleanly to null while waiting_source drives the badge label.
    expect(blockerRow.condition).toBeNull();
  });
});
