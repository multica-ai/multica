import { getSignupSourcePayload } from "../analytics/signup-source";
import type { ListWeixinInstallationsResponse, WeixinLogin } from "../types/weixin";
import type { AccountDeletionPreflight } from "../types/account-deletion";
import type {
  PasskeyCeremony,
  PasskeyCredentialJSON,
  PasskeyRegistration,
  PasskeySignInAnswer,
  TwoFactorPasskey,
  TwoFactorSetupAuthorization,
  TwoFactorStatus,
  TwoFactorTotpSetup,
  TwoFactorVerification,
} from "../types/two-factor";
import type { InstructionChange, RunVerification } from "../types/run-verification";
import { ListWeixinInstallationsSchema, WeixinLoginSchema, EMPTY_WEIXIN_INSTALLATIONS, INVALID_WEIXIN_LOGIN } from "../weixin/schema";
import {
  DocSchema,
  DocSummarySchema,
  DocFolderSchema,
  DocTreeSchema,
  DocVersionSchema,
  DocVersionListSchema,
  DocSearchResponseSchema,
  DocCommentSchema,
  DocCommentListSchema,
  DocCollabTicketSchema,
  DocTaskRunListSchema,
} from "../docs/schemas";
import type {
  Doc,
  DocSummary,
  DocFolder,
  SearchDocsResponse,
  DocComment,
  CreateDocCommentRequest,
  DocTree,
  DocVersion,
  DocCollabTicket,
  DocTaskRun,
  CreateDocRequest,
  UpdateDocRequest,
  CreateDocFolderRequest,
} from "../types/doc";
import { z, type ZodType } from "zod";
import { AgentRuntimeSchema, EMPTY_RUNTIME } from "../runtimes/schema";
import type { IssueWakeup, IssueWakeupInput, IssueWakeupSummaryRow, IssueWaitingSummaryRow, PausedWakeup, SystemWakeup, SystemWakeupInput, WakeupRun, WorkspaceSystemWakeup } from "../types/issue-wakeup";
import type { WorkspaceWakeupPage, WorkspaceWakeupFilters } from "../types/issue-wakeup";
import { WorkspaceWakeupPageSchema, IssueWakeupSchema, IssueWakeupSummaryRowSchema, IssueWaitingSummaryRowSchema, PausedWakeupSchema, SystemWakeupSchema, WakeupRunSchema, WorkspaceSystemWakeupSchema } from "./schemas";
import { archivedInboxQuery, type ArchivedInboxFilters } from "../inbox/filters";
import type { ArchivedInboxPage, ArchivedInboxFacets } from "../types/inbox";
import { parseQoderConnection, parseQoderCatalog, type QoderInput } from "../runtimes/qoder-schema";
import { configStore } from "../config";
import type {
  Issue,
  IssuePriority,
  CreateIssueRequest,
  MoveIssueRequest,
  UpdateIssueRequest,
  BatchIssueLabelOps,
  BatchIssuePropertyOps,
  BatchUpdateIssuesResponse,
  IssueDuplicates,
  IssueTreeResponse,
  ListIssuesResponse,
  SearchIssuesResponse,
  SearchProjectsResponse,
  SearchIndexManifest,
  SearchIndexSnapshotPage,
  SearchIndexChanges,
  UpdateMeRequest,
  CreateMemberRequest,
  UpdateMemberRequest,
  ListIssuesParams,
  IssueTableFacetsRequest,
  IssueTableFacetsResponse,
  IssueTableGroupsRequest,
  IssueTableGroupsResponse,
  IssueTableRowsRequest,
  IssueTableRowsResponse,
  Agent,
  AgentName,
  AgentDetail,
  MikaBootstrapResponse,
  CreateAgentRequest,
  AgentBuilderRuntimeSwitch,
  AgentBuilderSession,
  AgentBuilderSessionSummary,
  StoredAgentDraft,
  UpdateAgentRequest,
  AgentEnvResponse,
  UpdateAgentEnvRequest,
  BatchUpdateAgentEnvRequest,
  BatchUpdateAgentEnvResponse,
  AgentRuntimeConfigSummary,
  UpdateAgentRuntimeCurrentConfigRequest,
  UserRuntimePreference,
  UpdateUserRuntimePreferenceRequest,
  MigrateAgentsToRuntimeRequest,
  MigrateAgentsToRuntimeResponse,
  RecentAgentSelectionResponse,
  RuntimeConfigHint,
  AgentTask,
  ReassignTaskResponse,
  AgentActivityBucket,
  AgentRunCount,
  WorkspaceWorkingAgent,
  WorkspaceWorkingAgentMineRelation,
  WorkspaceWorkingAgentType,
  AgentRuntime,
  RuntimeProfile,
  CreateRuntimeProfileRequest,
  UpdateRuntimeProfileRequest,
  InboxItem,
  InboxWorkspaceUnread,
  InboxUnarchiveResult,
  SnoozedInboxIssue,
  IssueSubscriber,
  IssueUnread,
  AgentQuestionAnnotation,
  AgentQuestionAnswerItem,
  Comment,
  CommentTriggerPreview,
  IssueTriggerPreview,
  IssueTriggerPreviewParams,
  Reaction,
  IssueReaction,
  Workspace,
  WorkspaceRepo,
  WorkspaceMcpServer,
  MemberWithUser,
  User,
  Skill,
  SkillSummary,
  SkillVersion,
  SkillVersionSummary,
  CreateSkillRequest,
  UpdateSkillRequest,
  SetAgentSkillsRequest,
  SetAgentRuntimeSkillEnabledRequest,
  PersonalAccessToken,
  CreatePersonalAccessTokenRequest,
  CreatePersonalAccessTokenResponse,
  McpOAuthClientInfo,
  AuthorizeMcpOAuthRequest,
  AuthorizeMcpOAuthResponse,
  ListMcpCallLogsParams,
  ListMcpCallLogsResponse,
  McpOAuthGrant,
  RuntimeUsage,
  RuntimeUsageByAgent,
  DashboardUsageDaily,
  DashboardUsageByAgent,
  DashboardUsageBySquad,
  DashboardAgentRunTime,
  DashboardSquadRunTime,
  DashboardRunTimeDaily,
  DashboardFailureDaily,
  DashboardFailureByAgent,
  DashboardFailureBySquad,
  RuntimeUpdate,
  RuntimeModelListRequest,
  RuntimeLocalSkillListRequest,
  CreateRuntimeLocalSkillImportRequest,
  RuntimeLocalSkillImportRequest,
  TimelineEntry,
  TaskMessagePayload,
  TaskContextReceiptResponse,
  TaskUsage,
  TaskTranscriptPurge,
  RuntimeRateLimitsResponse,
  WorkspaceRuntimeRateLimitsResponse,
  Attachment,
  ChatSession,
  ChatPinnedAgent,
  ChatMessage,
  ChatMessagesPage,
  ChatDraftRestoresResponse,
  ChatWakeup,
  ChatWakeupTiming,
  ChatPendingTask,
  ChatQueuedTask,
  PrioritizeQueuedChatTaskResponse,
  ReorderQueuedChatTasksResponse,
  PendingChatTasksResponse,
  HasPendingChatTasksResponse,
  ChatSendOptions,
  SendChatMessageResponse,
  StartMikaOnboardingResponse,
  CancelTaskResponse,
  Project,
  ArchiveProjectResponse,
  ProjectCheckinStatus,
  CompactProjectChatResponse,
  ProjectActivityPage,
  CreateProjectRequest,
  UpdateProjectRequest,
  EditProjectDescriptionRequest,
  ListProjectsResponse,
  ListProjectMembersResponse,
  ListPrivateProjectsResponse,
  ProjectResource,
  CreateProjectResourceRequest,
  UpdateProjectResourceRequest,
  ListProjectResourcesResponse,
  Label,
  IssueProperty,
  IssuePropertyValue,
  CreatePropertyRequest,
  QuickAction,
  CreateQuickActionRequest,
  UpdateQuickActionRequest,
  ListQuickActionsResponse,
  UpdatePropertyRequest,
  ListPropertiesResponse,
  IssuePropertiesResponse,
  CreateLabelRequest,
  UpdateLabelRequest,
  ListLabelsResponse,
  ListIssueStatusesResponse,
  IssueStatusCategory,
  IssueStatusEntry,
  CreateIssueStatusRequest,
  UpdateIssueStatusRequest,
  IssueWorkflow,
  IssueWorkflowWriteRequest,
  IssueWorkflowDryRunResponse,
  ListIssueWorkflowsResponse,
  SetProjectWorkflowRequest,
  SetWorkflowHandoffRequest,
  WorkflowHandoffPreview,
  IssueLabelsResponse,
  LabelResourceType,
  ResourceLabelsResponse,
  PinnedItem,
  CreatePinRequest,
  PinnedItemType,
  ReorderPinsRequest,
  Invitation,
  ShareLink,
  ShareLinkInfo,
  Autopilot,
  AutopilotTrigger,
  AutopilotRun,
  AutopilotQuotaUsage,
  CreateAutopilotRequest,
  UpdateAutopilotRequest,
  CreateAutopilotTriggerRequest,
  UpdateAutopilotTriggerRequest,
  ListAutopilotsResponse,
  CronPreviewResponse,
  GetAutopilotResponse,
  AutopilotCollaboratorsResponse,
  ListAutopilotRunsResponse,
  ListWebhookDeliveriesResponse,
  WebhookDelivery,
  NotificationPreferenceResponse,
  NotificationPreferences,
  PluginHookResult,
  PluginInstallation,
  PluginInstallationListResponse,
  PluginPackage,
  PluginPackageListResponse,
  PluginSurfaceLaunch,
  PluginInvocation,
  PluginMCPTool,
  PluginPreview,
  PluginPreviewRequest,
  PluginInstallRequest,
  PluginConfigRequest,
  IssuePullRequestsResponse,
  IssueEnvironmentsResponse,
  IssueEnvironmentAction,
  IssueEnvironmentCommand,
  StartIssueEnvironmentRequest,
  IssuePullRequestSummariesResponse,
  ListGitHubInstallationsResponse,
  ListGitHubRepositoriesResponse,
  GitHubConnectResponse,
  GitHubInstallation,
  ListVCSConnectionsResponse,
  ListVCSRepositoriesResponse,
  ConnectVCSRequest,
  ConnectVCSResponse,
  ListLarkInstallationsResponse,
  BeginLarkInstallResponse,
  LarkInstallStatusResponse,
  RedeemLarkBindingTokenResponse,
  ComposioToolkit,
  ComposioConnectInitResponse,
  AppsOverview,
  LarkDomainsResponse,
  LarkRegisterBeginResponse,
  LarkRegisterPollResponse,
  LarkAuthBeginResponse,
  LarkAuthPollResponse,
  AppCatalogResponse,
  AppRule,
  AppToolCall,
  IssueAppCall,
  AppRequestList,
  TeamAppImpact,
  PersonalAppImpact,
  AppRequest,
  AgentApp,
  AppAccountScope,
  AppActionClass,
  AppActionPolicy,
  AppCatalogMode,
  UpdateAgentAppsRequest,
  SlackInstallation,
  ListSlackInstallationsResponse,
  RegisterSlackBYORequest,
  RedeemSlackBindingTokenResponse,
  DingTalkInstallation,
  ListDingTalkInstallationsResponse,
  ListDingTalkGroupsResponse,
  ListDingTalkGroupsParams,
  RegisterDingTalkBYORequest,
  RedeemDingTalkBindingTokenResponse,
  WecomInstallation,
  ListWecomInstallationsResponse,
  RegisterWecomBYORequest,
  BeginWecomInstallResponse,
  WecomInstallStatusResponse,
  RedeemWecomBindingTokenResponse,
  TelegramInstallation,
  ListTelegramInstallationsResponse,
  RegisterTelegramRequest,
  RedeemTelegramBindingTokenResponse,
  ChannelBindingPlatform,
  ChannelBindingPreview,
  ListMyChannelBindingsResponse,
  Squad,
  SquadExportPreview,
  ExportSquadRequest,
  ExportSquadResult,
  SquadMember,
  SquadMemberStatusListResponse,
  SquadBriefsResponse,
  SquadHandoffMode,
  BillingBalance,
  BillingTransactionsPage,
  BillingBatchesPage,
  BillingTopupsPage,
  BillingPriceTier,
  CreateBillingCheckoutSessionRequest,
  CreateBillingCheckoutSessionResponse,
  BillingCheckoutSessionStatus,
  CreateBillingPortalSessionResponse,
  WorkspaceSubscriptionSummary,
  WorkspaceSubscriptionPrices,
  CreateWorkspaceAutopilotAddonCheckoutRequest,
  CreateWorkspaceAutopilotAddonCheckoutResponse,
  WorkspaceAutopilotAddonCheckout,
  WorkspaceFeatures,
  MemberLimit,
  GuestLimit,
  StorageCleanupPreview,
  StorageCleanupResult,
  StorageUsage,
  AppCallUsage,
  CreateWorkspaceSubscriptionCheckoutRequest,
  CreateWorkspaceSubscriptionCheckoutResponse,
  WorkspaceSubscriptionSeatReconcileResult,
  PreviewWorkspaceSeatPurchaseRequest,
  WorkspaceSeatPurchasePreview,
  PurchaseWorkspaceSeatsRequest,
  PurchaseWorkspaceSeatsResponse,
  PreviewWorkspacePlanChangeRequest,
  WorkspacePlanChangePreview,
  ChangeWorkspacePlanRequest,
  ChangeWorkspacePlanResponse,
  CreateWorkspaceSubscriptionPortalResponse,
  SourceContextPreview,
  CreateCommentSubIssueManualRequest,
  CreateCommentSubIssueAgentRequest,
  CreateCommentSubIssueRequest,
} from "../types";
import type { OnboardingCompletionPath } from "../onboarding/types";
import type {
  CreateFeedbackResponse,
  FeedbackContext,
  FeedbackKind,
} from "../feedback/types";
import { type Logger, noopLogger } from "../logger";
import { createRequestId, createSafeId } from "../utils";
import { getCurrentSlug, getCurrentWsId } from "../platform/workspace-storage";
import { parseWithFallback } from "./schema";
import { getApiRequestObserver } from "./request-observer";
import { ApiError, errorCode } from "./errors";
import {
  RuntimeProfileSchema,
  RuntimeProfileListSchema,
  AgentTaskListSchema,
  AgentTaskPageSchema,
  AgentActivityBucketListSchema,
  WorkspaceWorkingAgentListSchema,
  AgentNameListSchema,
  AttachmentListSchema,
  AttachmentResponseSchema,
  CancelTaskResponseSchema,
  ChatDraftRestoresResponseSchema,
  ChatWakeupListSchema,
  ChatMessageListSchema,
  ChatMessagesPageSchema,
  ChatPendingTaskSchema,
  ChatQueuedTaskSchema,
  ChatSessionListSchema,
  PrioritizeQueuedChatTaskResponseSchema,
  ReorderQueuedChatTasksResponseSchema,
  SendChatMessageResponseSchema,
  StartMikaOnboardingResponseSchema,
  ChildIssuesResponseSchema,
  IssueTreeResponseSchema,
  IssueDuplicatesResponseSchema,
  ChildIssueProgressResponseSchema,
  CommentsListSchema,
  CommentTriggerPreviewSchema,
  IssueTriggerPreviewSchema,
  AgentBuilderRuntimeSwitchSchema,
  AgentBuilderSessionSchema,
  AgentBuilderSessionListSchema,
  AgentAvatarSuggestionSchema,
  EMPTY_AGENT_BUILDER_SESSION_LIST,
  agentBuilderRuntimeSwitchFallback,
  DashboardAgentRunTimeListSchema,
  DashboardSquadRunTimeListSchema,
  DashboardRunTimeDailyListSchema,
  DashboardFailureDailyListSchema,
  DashboardFailureByAgentListSchema,
  DashboardFailureBySquadListSchema,
  DashboardUsageByAgentListSchema,
  DashboardUsageBySquadListSchema,
  DashboardUsageDailyListSchema,
  EMPTY_APP_CONFIG,
  EMPTY_ATTACHMENT,
  EMPTY_CHAT_MESSAGE_LIST,
  EMPTY_CHAT_PENDING_TASK,
  EMPTY_CHAT_QUEUED_TASK,
  EMPTY_CHAT_SESSION_LIST,
  EMPTY_PRIORITIZE_QUEUED_CHAT_TASK_RESPONSE,
  EMPTY_REORDER_QUEUED_CHAT_TASKS_RESPONSE,
  EMPTY_AGENT_BUILDER_SESSION,
  EMPTY_ISSUE_TABLE_FACETS_RESPONSE,
  EMPTY_ISSUE_TABLE_GROUPS_RESPONSE,
  EMPTY_ISSUE_TABLE_ROWS_RESPONSE,
  EMPTY_LIST_ISSUES_RESPONSE,
  EMPTY_SEARCH_ISSUES_RESPONSE,
  EMPTY_SEARCH_PROJECTS_RESPONSE,
  EMPTY_SQUAD,
  EMPTY_SQUAD_LIST,
  EMPTY_SQUAD_MEMBER_STATUS_LIST,
  EMPTY_TIMELINE_ENTRIES,
  EMPTY_USER,
  AccountDeletionPreflightSchema,
  EMPTY_ACCOUNT_DELETION_PREFLIGHT,
  PasskeyCeremonySchema,
  PasskeyRegistrationSchema,
  TwoFactorLoginResponseSchema,
  TwoFactorNewRecoveryCodesSchema,
  TwoFactorPasskeySchema,
  TwoFactorRecoveryCodesSchema,
  TwoFactorStatusSchema,
  TwoFactorTotpSetupSchema,
  TWO_FACTOR_TURNED_OFF,
  isSecondFactorRequiredBody,
  RUN_VERIFICATION_UNAVAILABLE,
  InstructionChangeSchema,
  RunVerificationSchema,
  TWO_FACTOR_UNAVAILABLE,
  EMPTY_LIST_WEBHOOK_DELIVERIES_RESPONSE,
  EMPTY_WEBHOOK_DELIVERY,
  AppConfigSchema,
  type AppConfigResponse,
  StoreThemeListSchema,
  EMPTY_STORE_THEME_LIST,
  type StoreTheme,
  type StoreThemeMode,
  type RefreshSessionResponse,
  RefreshSessionResponseSchema,
  EMPTY_REFRESH_SESSION_RESPONSE,
  type CliLoginCodeResponse,
  CliLoginCodeResponseSchema,
  EMPTY_CLI_LOGIN_CODE_RESPONSE,
  IssueTableFacetsResponseSchema,
  IssueTableGroupsResponseSchema,
  IssueTableRowsResponseSchema,
  ListAutopilotsResponseSchema,
  EMPTY_LIST_AUTOPILOTS_RESPONSE,
  AutopilotRunSchema,
  AutopilotQuotaUsageSchema,
  FALLBACK_AUTOPILOT_RUN,
  CronPreviewResponseSchema,
  UNREADABLE_CRON_PREVIEW_RESPONSE,
  ListIssuesResponseSchema,
  CreateIssueResponseSchema,
  IssueSchema,
  AgentTaskSchema,
  ReassignTaskResponseSchema,
  SourceContextPreviewSchema,
  CommentSubIssueTaskResponseSchema,
  ListWebhookDeliveriesResponseSchema,
  RuntimeUsageByAgentListSchema,
  RuntimeUsageListSchema,
  RuntimeRateLimitsResponseSchema,
  WorkspaceRuntimeRateLimitsResponseSchema,
  RuntimeUpdateSchema,
  ActiveRuntimeUpdateResponseSchema,
  RuntimeRestartSchema,
  type RuntimeRestart,
  SearchIssuesResponseSchema,
  ProjectSchema,
  ArchiveProjectResponseSchema,
  ProjectCheckinStatusSchema,
  CompactProjectChatResponseSchema,
  ProjectActivityPageSchema,
  ProjectChatActivitySchema,
  type ProjectChatActivity,
  EMPTY_PROJECT_ACTIVITY_PAGE,
  ListProjectMembersResponseSchema,
  ListPrivateProjectsResponseSchema,
  ProjectSubscriptionSchema,
  ListProjectsResponseSchema,
  EMPTY_PROJECT,
  EMPTY_LIST_PROJECTS_RESPONSE,
  SearchProjectsResponseSchema,
  SearchIndexManifestSchema,
  SearchIndexSnapshotPageSchema,
  SearchIndexChangesSchema,
  SquadSchema,
  SquadListSchema,
  SquadMemberStatusListResponseSchema,
  SquadBriefsResponseSchema,
  EMPTY_SQUAD_BRIEFS,
  SquadExportPreviewSchema,
  EMPTY_SQUAD_EXPORT_PREVIEW,
  SubscribersListSchema,
  TaskMessageListSchema,
  TaskContextReceiptResponseSchema,
  TaskUsageResponseSchema,
  TaskTranscriptPurgeSchema,
  EMPTY_TASK_TRANSCRIPT_PURGE,
  TimelineEntriesSchema,
  UserSchema,
  WebhookDeliveryResponseSchema,
  BillingBalanceSchema,
  BillingTransactionsPageSchema,
  BillingBatchesPageSchema,
  BillingTopupsPageSchema,
  BillingPriceTierListSchema,
  CreateBillingCheckoutSessionResponseSchema,
  BillingCheckoutSessionStatusSchema,
  CreateBillingPortalSessionResponseSchema,
  WorkspaceSubscriptionSummarySchema,
  BatchUpdateIssuesResponseSchema,
  UNCONFIRMED_BATCH_UPDATE,
  BatchUpdateAgentEnvResponseSchema,
  UNCONFIRMED_BATCH_AGENT_ENV,
  WorkspaceSubscriptionPricesSchema,
  CreateWorkspaceAutopilotAddonCheckoutResponseSchema,
  WorkspaceAutopilotAddonCheckoutSchema,
  WorkspaceFeaturesSchema,
  MemberLimitSchema,
  GuestLimitSchema,
  StorageCleanupPreviewSchema,
  StorageCleanupResultSchema,
  StorageUsageSchema,
  AppCallUsageSchema,
  CreateWorkspaceSubscriptionCheckoutResponseSchema,
  WorkspaceSubscriptionSeatReconcileResultSchema,
  WorkspaceSeatPurchasePreviewSchema,
  PurchaseWorkspaceSeatsResponseSchema,
  WorkspacePlanChangePreviewSchema,
  ChangeWorkspacePlanResponseSchema,
  CreateWorkspaceSubscriptionPortalResponseSchema,
  DingTalkInstallationSchema,
  ListDingTalkInstallationsResponseSchema,
  ListDingTalkGroupsResponseSchema,
  RedeemDingTalkBindingTokenResponseSchema,
  EMPTY_DINGTALK_INSTALLATION,
  EMPTY_LIST_DINGTALK_INSTALLATIONS_RESPONSE,
  EMPTY_LIST_DINGTALK_GROUPS_RESPONSE,
  EMPTY_REDEEM_DINGTALK_BINDING_TOKEN_RESPONSE,
  WecomInstallationSchema,
  ListWecomInstallationsResponseSchema,
  RedeemWecomBindingTokenResponseSchema,
  BeginWecomInstallResponseSchema,
  MALFORMED_BEGIN_WECOM_INSTALL_RESPONSE,
  WecomInstallStatusResponseSchema,
  MALFORMED_WECOM_INSTALL_STATUS_RESPONSE,
  EMPTY_WECOM_INSTALLATION,
  EMPTY_LIST_WECOM_INSTALLATIONS_RESPONSE,
  ListLarkInstallationsResponseSchema,
  EMPTY_LIST_LARK_INSTALLATIONS_RESPONSE,
  EMPTY_REDEEM_WECOM_BINDING_TOKEN_RESPONSE,
  TelegramInstallationSchema,
  ListTelegramInstallationsResponseSchema,
  RedeemTelegramBindingTokenResponseSchema,
  EMPTY_TELEGRAM_INSTALLATION,
  EMPTY_LIST_TELEGRAM_INSTALLATIONS_RESPONSE,
  EMPTY_REDEEM_TELEGRAM_BINDING_TOKEN_RESPONSE,
  ChannelBindingPreviewSchema,
  ListMyChannelBindingsResponseSchema,
  EMPTY_CHANNEL_BINDING_PREVIEW,
  EMPTY_LIST_MY_CHANNEL_BINDINGS_RESPONSE,
  EMPTY_BILLING_BALANCE,
  EMPTY_BILLING_TRANSACTIONS_PAGE,
  EMPTY_BILLING_BATCHES_PAGE,
  EMPTY_BILLING_TOPUPS_PAGE,
  EMPTY_BILLING_PRICE_TIER_LIST,
  EMPTY_CREATE_BILLING_CHECKOUT_SESSION_RESPONSE,
  EMPTY_BILLING_CHECKOUT_SESSION_STATUS,
  EMPTY_CREATE_BILLING_PORTAL_SESSION_RESPONSE,
  EMPTY_CANCEL_TASK_RESPONSE,
  EMPTY_CHAT_DRAFT_RESTORES,
  EMPTY_CHAT_WAKEUP_LIST,
  CreateFeedbackResponseSchema,
  EMPTY_CREATE_FEEDBACK_RESPONSE,
  InboxUnreadSummarySchema,
  EMPTY_INBOX_UNREAD_SUMMARY,
  IssueUnreadPageSchema,
  AgentAppsResponseSchema,
  AppActivityResponseSchema,
  AppCatalogResponseSchema,
  AppConnectInitSchema,
  EMPTY_LARK_DOMAINS_RESPONSE,
  LarkAuthBeginResponseSchema,
  LarkAuthPollResponseSchema,
  LarkDomainsResponseSchema,
  LarkManualAppResponseSchema,
  LarkRegisterBeginResponseSchema,
  LarkRegisterPollResponseSchema,
  AppRequestListSchema,
  AppRequestSchema,
  AppRulesResponseSchema,
  AppSettingsResponseSchema,
  AppsOverviewSchema,
  EMPTY_APP_CATALOG,
  EMPTY_APPS_OVERVIEW,
  EMPTY_TEAM_APP_IMPACT,
  IssueAppCallsResponseSchema,
  PersonalAppImpactSchema,
  TeamAppImpactSchema,
  EMPTY_ISSUE_UNREAD_PAGE,
  SubscribedIssueIdsSchema,
  InvolvedSquadIdsSchema,
  InboxReadSchema,
  InboxDeleteSchema,
  InboxUnarchiveSchema,
  InboxItemListSchema,
  SnoozedInboxListSchema,
  SnoozeInboxIssueSchema,
  UnsnoozeInboxItemSchema,
  UnsnoozeInboxIssueSchema,
  ArchivedInboxPageSchema,
  ArchivedInboxFacetsSchema,
  EMPTY_INBOX_ITEMS,
  EMPTY_SNOOZED_INBOX,
  NotificationPreferenceResponseSchema,
  EMPTY_NOTIFICATION_PREFERENCE_RESPONSE,
  LabelSchema,
  ListLabelsResponseSchema,
  ListIssueStatusesResponseSchema,
  IssueStatusEntrySchema,
  ListIssueWorkflowsResponseSchema,
  IssueWorkflowSchema,
  IssueWorkflowDryRunResponseSchema,
  EMPTY_LIST_ISSUE_WORKFLOWS_RESPONSE,
  EMPTY_ISSUE_WORKFLOW,
  EMPTY_ISSUE_WORKFLOW_DRY_RUN,
  WorkflowHandoffPreviewSchema,
  EMPTY_WORKFLOW_HANDOFF_PREVIEW,
  IssueWorkflowBriefPreviewSchema,
  IssuePropertySchema,
  ListPropertiesResponseSchema,
  IssuePropertiesResponseSchema,
  QuickActionSchema,
  ListQuickActionsResponseSchema,
  EMPTY_QUICK_ACTION,
  EMPTY_LIST_QUICK_ACTIONS_RESPONSE,
  AnswerCommentQuestionResponseSchema,
  CommentSchema,
  EMPTY_ANSWER_COMMENT_QUESTION_RESPONSE,
  EMPTY_COMMENT,
  EMPTY_ISSUE_PROPERTY,
  EMPTY_LIST_PROPERTIES_RESPONSE,
  EMPTY_ISSUE_PROPERTIES_RESPONSE,
  EMPTY_ISSUE_PULL_REQUESTS_RESPONSE,
  IssuePullRequestsResponseSchema,
  EMPTY_ISSUE_ENVIRONMENTS_RESPONSE,
  IssueEnvironmentsResponseSchema,
  IssueEnvironmentCommandSchema,
  EMPTY_ISSUE_PULL_REQUEST_SUMMARIES_RESPONSE,
  IssuePullRequestSummariesResponseSchema,
  ResourceLabelsResponseSchema,
  EMPTY_LABEL,
  EMPTY_LIST_LABELS_RESPONSE,
  EMPTY_LIST_ISSUE_STATUSES_RESPONSE,
  EMPTY_ISSUE_STATUS_ENTRY,
  EMPTY_RESOURCE_LABELS_RESPONSE,
  GitHubConnectResponseSchema,
  GitHubInstallationSchema,
  ListGitHubInstallationsResponseSchema,
  ListGitHubRepositoriesResponseSchema,
  EMPTY_GITHUB_CONNECT_RESPONSE,
  EMPTY_LIST_GITHUB_INSTALLATIONS_RESPONSE,
  EMPTY_LIST_GITHUB_REPOSITORIES_RESPONSE,
  ListVCSConnectionsResponseSchema,
  ListVCSRepositoriesResponseSchema,
  EMPTY_LIST_VCS_CONNECTIONS_RESPONSE,
  EMPTY_LIST_VCS_REPOSITORIES_RESPONSE,
  RuntimeModelListRequestSchema,
  MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
  SkillSchema,
  EMPTY_SKILL,
  SkillSummaryListSchema,
  EMPTY_SKILL_SUMMARY_LIST,
  SkillVersionSchema,
  EMPTY_SKILL_VERSION,
  SkillVersionSummaryListSchema,
  EMPTY_SKILL_VERSION_SUMMARY_LIST,
  SkillImportResultSchema,
  EMPTY_SKILL_IMPORT_RESULT,
  IssueViewSchema,
  IssueViewListSchema,
  IssueViewPreferenceSchema,
  EMPTY_ISSUE_VIEW_PREFERENCE,
  EMPTY_PLUGIN_INSTALLATION,
  EMPTY_WORKSPACE_MCP_SERVER,
  EMPTY_PLUGIN_INSTALLATION_LIST,
  EMPTY_PLUGIN_PREVIEW,
  EMPTY_PLUGIN_PACKAGE,
  EMPTY_PLUGIN_PACKAGE_LIST,
  EMPTY_PLUGIN_SURFACE_LAUNCH,
  PluginHookResultSchema,
  PluginInstallationListResponseSchema,
  PluginPackageListResponseSchema,
  PluginPackageSchema,
  PluginSurfaceLaunchSchema,
  PluginInvocationListSchema,
  PluginMCPToolListSchema,
  PluginInstallationSchema,
  PluginPreviewSchema,
  WorkspaceMcpServerListSchema,
  WorkspaceMcpServerSchema,
  ShareLinkSchema,
  ShareLinkListResponseSchema,
  ShareLinkInfoSchema,
  JoinShareLinkResponseSchema,
  EMPTY_SHARE_LINK,
  EMPTY_SHARE_LINK_INFO,
  EMPTY_JOIN_SHARE_LINK_RESPONSE,
  WorkspaceListItemSchema,
  WorkspacePinnedSchema,
  ListMcpCallLogsResponseSchema,
  McpOAuthGrantListSchema,
  GithubStarCheckResponseSchema,
  GithubStarActionResponseSchema,
  RecentDesktopClientsResponseSchema,
  RecentAgentSelectionResponseSchema,
  EMPTY_RECENT_AGENT_SELECTION_RESPONSE,
  AgentDetailSchema,
  AgentListSchema,
  AgentRuntimeConfigSummarySchema,
  RuntimeConfigHintSchema,
  MALFORMED_AGENT_RUNTIME_CONFIG_SUMMARY,
  UserRuntimePreferenceSchema,
  MALFORMED_USER_RUNTIME_PREFERENCE,
  MigrateAgentsToRuntimeResponseSchema,
  MALFORMED_MIGRATE_AGENTS_TO_RUNTIME_RESPONSE,
  type IssueView,
  type IssueViewPreference,
  type CreateIssueViewRequest,
} from "./schemas";

/** Identifies the calling client to the server.
 *  Sent on every HTTP request as X-Client-Platform / X-Client-Version /
 *  X-Client-OS so the backend can log, gate, or split metrics by client.
 *  See server/internal/middleware/client.go for the receiving end. */
export interface ApiClientIdentity {
  /** Logical client kind. Server expects: "web" | "desktop" | "cli" | "daemon". */
  platform?: string;
  /** Client/app version string (e.g. "0.1.0", git tag, commit). */
  version?: string;
  /** Coarse operating-system bucket (for example "macos", "windows", or "linux"). */
  os?: string;
}

/**
 * `code` the server sends with a 403 when the instance's access allowlist
 * excludes the signed-in account. The credential is valid but will be
 * refused on every request, so the session ends as it does on a 401.
 */
export const ACCESS_NOT_ALLOWED_CODE = "access_not_allowed";

// DELETE /api/workspaces/:id refuses with this code while the workspace has a
// subscription that will renew; the owner cancels it in Billing first.
export const WORKSPACE_SUBSCRIPTION_ACTIVE_CODE = "workspace_subscription_active";

/** Why the server ended a session, when it is more than a dead credential. */
export type SessionEndReason = typeof ACCESS_NOT_ALLOWED_CODE;

export interface ApiClientOptions {
  logger?: Logger;
  onUnauthorized?: (reason?: SessionEndReason) => void;
  /** Identifies the client to the server. Sent as X-Client-* headers. */
  identity?: ApiClientIdentity;
  /**
   * Reads the bearer token from shared storage at request time (token mode
   * only; omit in cookie mode).
   *
   * Without it the token is per-instance, and Desktop runs one ApiClient per
   * window over one shared localStorage: a session renewed in window A would
   * leave every other window still sending the token it happened to be
   * holding, until that one expired and took the whole session down with it
   * (MUL-7436). Reading through means there is one current credential, not one
   * per window.
   */
  getToken?: () => string | null;
}

export interface ClientRuntimeSnapshot {
  probe_result: "success" | "error";
  runtime_count?: number;
  provider_summary?: Record<string, number>;
  online_count?: number;
  offline_count?: number;
}

export interface ClientUsageRequest {
  install_id: string;
  runtime?: ClientRuntimeSnapshot;
}

export interface RecentDesktopClient {
  os: string;
  version: string;
  last_active_at: string;
}

export interface RecentDesktopClientsResponse {
  clients: RecentDesktopClient[];
}

export interface LoginResponse {
  token: string;
  user: User;
}

/** Response header carrying the plan's enforced dashboard history limit. */
export const DASHBOARD_HISTORY_LIMIT_HEADER = "X-Dashboard-History-Limit-Days";

/** A positive whole number of days, or null for absent or malformed. */
export function parseDashboardHistoryLimit(value: string | null): number | null {
  if (value === null || !/^\d+$/.test(value.trim())) return null;
  const days = Number(value.trim());
  return Number.isSafeInteger(days) && days > 0 ? days : null;
}

export interface DashboardRequestParams {
  days?: number;
  project_id?: string | null;
  squad_id?: string | null;
  /** Keep only runs triggered by this member; absent means every caller. */
  originator_user_id?: string | null;
  tz?: string;
  onHistoryLimit?: (limitDays: number | null) => void;
}

function parseSearchIndexResponse<T>(raw: unknown, schema: ZodType, endpoint: string): T {
  const parsed = parseWithFallback<T | null>(raw, schema, null, { endpoint });
  if (parsed === null) throw new Error(`Malformed response from ${endpoint}`);
  return parsed;
}

function parseRuntimeUpdate(raw: unknown, endpoint: string): RuntimeUpdate {
  const parsed = parseWithFallback<RuntimeUpdate | null>(raw, RuntimeUpdateSchema, null, { endpoint });
  if (parsed === null) throw new Error(`Malformed response from ${endpoint}`);
  return parsed;
}

export { ApiError, errorCode, SecondFactorCancelledError } from "./errors";

/** A `Retry-After` value in milliseconds, or undefined when absent or unreadable. */
export function parseRetryAfter(value: string | null, now = Date.now()): number | undefined {
  if (!value) return undefined;
  const trimmed = value.trim();
  if (/^\d+$/.test(trimmed)) return Number(trimmed) * 1000;
  // An HTTP date names its weekday and month; anything else is unreadable.
  if (!/[a-z]/i.test(trimmed)) return undefined;
  const at = Date.parse(trimmed);
  return Number.isNaN(at) ? undefined : Math.max(0, at - now);
}

function assertAgentConversationStartersWriteSupported(data: {
  conversation_starters?: unknown;
}): void {
  if (
    Object.prototype.hasOwnProperty.call(data, "conversation_starters") &&
    !configStore.getState().agentConversationStartersSupported
  ) {
    throw new Error(
      "This server version does not support agent conversation starters. Update the server before saving them.",
    );
  }
}

function assertWebhookPayloadConditionsWriteSupported(data: Pick<UpdateAutopilotTriggerRequest, "event_filters">): void {
  if (data.event_filters?.some((filter) => filter.conditions?.length) && !configStore.getState().webhookPayloadConditionsSupported) {
    throw new Error("This server version does not support webhook payload conditions. Update the server before saving them.");
  }
}

function requestedIssueCreateProperties(
  data: CreateIssueRequest,
): NonNullable<CreateIssueRequest["properties"]> | undefined {
  const properties = data.properties;
  return properties && Object.keys(properties).length > 0 ? properties : undefined;
}

function assertIssueCreatePropertiesSnapshot(
  requested: NonNullable<CreateIssueRequest["properties"]> | undefined,
  issue: Issue,
): void {
  if (!requested) return;
  for (const propertyId of Object.keys(requested)) {
    // The server may canonicalize a valid request (trim a URL, order and
    // de-duplicate a multi-select, normalize an actor UUID). Presence is the
    // integrity signal here; IssueSchema has already validated the value type.
    if (!Object.prototype.hasOwnProperty.call(issue.properties, propertyId)) {
      throw new Error(
        `Issue ${issue.identifier || issue.id} was created, but the server did not confirm its custom properties. Review the issue before retrying.`,
      );
    }
  }
}

/** The server predates batch label / property operations and ignored them. */
export class BatchOpsUnsupportedError extends Error {
  constructor() {
    super("batch label and property changes are not supported by this server");
    this.name = "BatchOpsUnsupportedError";
  }
}

function isAccessNotAllowedBody(body: unknown): boolean {
  return !!body && typeof body === "object" && (body as { code?: unknown }).code === ACCESS_NOT_ALLOWED_CODE;
}

/** The server refused this account under the instance's access allowlist. */
export function isAccessNotAllowedError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 403 && errorCode(err) === ACCESS_NOT_ALLOWED_CODE;
}


// dispatchReasonCode extracts the stable, machine-readable admission reason
// (MUL-4525) from a blocked-trigger error's structured body, when present. UI
// callers localize a blocked/partial trigger from this code instead of pattern
// matching the human-readable message. Returns undefined for non-ApiErrors or
// bodies without a reason_code (older servers), so callers fall back to their
// generic failure toast.
export function dispatchReasonCode(err: unknown): string | undefined {
  if (err instanceof ApiError && err.body && typeof err.body === "object") {
    const code = (err.body as { reason_code?: unknown }).reason_code;
    if (typeof code === "string" && code.length > 0) return code;
  }
  return undefined;
}

// clientErrorMessage returns the server's message only when it is a CLIENT
// error (4xx). Handlers write those for the user — "autopilot is not active",
// "Idempotency-Key is too long" — so they are worth rendering. A 5xx message is
// internal detail (Go error chains, pgx table/constraint names, internal ids)
// that must never reach a toast (MUL-6472), and a non-ApiError is a transport
// failure whose message ("Failed to fetch") says nothing a user can act on.
// Both return undefined so the caller falls back to its own localized sentence.
export function clientErrorMessage(err: unknown): string | undefined {
  if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
    return err.message || undefined;
  }
  return undefined;
}

// Thrown by getAttachmentTextContent when the server refuses to inline a
// file because it exceeds the server-configured preview limit. UI maps to a "too large, please
// download" affordance with the Download CTA still available.
export class PreviewTooLargeError extends Error {
  constructor() {
    super("attachment too large for inline preview");
    this.name = "PreviewTooLargeError";
  }
}

// Thrown by getAttachmentTextContent when the server's text whitelist
// rejects the content type. Normally the client's isPreviewable() guard
// catches this earlier, but the two whitelists can drift — surfacing the
// 415 as a typed error makes the drift visible.
export class PreviewUnsupportedError extends Error {
  constructor() {
    super("attachment type not supported for inline preview");
    this.name = "PreviewUnsupportedError";
  }
}

function remapSkillImportError(err: unknown): unknown {
  if (!(err instanceof ApiError) || !err.body || typeof err.body !== "object") {
    return err;
  }
  const body = err.body as { reason?: unknown; error?: unknown };
  const reason = typeof body.reason === "string" && body.reason ? body.reason : "";
  const error = typeof body.error === "string" && body.error ? body.error : "";
  const message = reason || error;
  if (!message || message === err.message) return err;
  return new ApiError(message, err.status, err.statusText, err.body);
}

function skillFromImportResult(raw: unknown, endpoint: string): Skill {
  const result = parseWithFallback(
    raw,
    SkillImportResultSchema,
    EMPTY_SKILL_IMPORT_RESULT,
    { endpoint },
  );
  if (
    (result.status === "created" || result.status === "updated") &&
    result.skill
  ) {
    const skill = parseWithFallback(result.skill, SkillSchema, EMPTY_SKILL, {
      endpoint,
    });
    if (skill.id) return skill;
  }
  throw new Error(result.reason || "Import failed");
}

/**
 * A single skill has no safe empty shape: an id-less skill would render as an
 * editable page whose Save targets no skill. Fail the call instead.
 */
function requireSkill(raw: unknown, endpoint: string): Skill {
  const skill = parseWithFallback<Skill | null>(raw, SkillSchema, null, { endpoint });
  if (!skill) throw new Error(`${endpoint} returned a malformed skill`);
  return skill;
}

/**
 * Advertised in X-Client-Capabilities so the server knows this client can
 * recover a cancelled prompt from the durable draft-restore row (#5219).
 * Must stay in sync with protocol.AppCapabilityChatDraftRestoreV1.
 */
export const CHAT_DRAFT_RESTORE_CAPABILITY = "chat-draft-restore-v1";

/**
 * Advertised in X-Client-Capabilities on member and invitation lists: without
 * it the server leaves guest rows out, because clients released before guests
 * crash on the unknown role. Must stay in sync with
 * protocol.AppCapabilityWorkspaceGuestsV1.
 */
export const WORKSPACE_GUESTS_CAPABILITY = "workspace-guests-v1";

/**
 * Advertised in X-Client-Capabilities on the agent list: this client reads an
 * agent's instructions and skill descriptions from `getAgent`, so the list may
 * leave them out. Without it the server keeps sending them to web and desktop,
 * because builds released before this render a list row as the agent's page.
 * Must stay in sync with protocol.AppCapabilityAgentListSummaryV1.
 */
export const AGENT_LIST_SUMMARY_CAPABILITY = "agent-list-summary-v1";

/**
 * Body shared by both unsubscribe endpoints: an omitted target means "the
 * caller", which the server resolves from the request actor.
 */
function subscriberTarget(
  userId?: string,
  userType?: string,
): Record<string, string> {
  const body: Record<string, string> = {};
  if (userId) body.user_id = userId;
  if (userType) body.user_type = userType;
  return body;
}

/**
 * Per-call override for the workspace a request targets.
 *
 * `authHeaders()` normally stamps `X-Workspace-Slug` from the global
 * current-workspace singleton, and the server resolves the workspace from that
 * header BEFORE any `workspace_id` query param. Anything that acts on a
 * workspace the user is not currently "in" — notably the create-workspace flow,
 * which provisions a workspace it has not navigated to yet — must say so
 * explicitly, or a concurrent writer of that singleton silently redirects the
 * write to the wrong workspace.
 */
type WorkspaceScope = string | { workspaceId: string };

/**
 * `readOnly` marks a POST that changes nothing on the server. `failUnanswered`
 * is for a save that others wait behind; see `answerOrTimeout`.
 */
type ApiRequestInit = RequestInit & { readOnly?: boolean; failUnanswered?: boolean };

function workspaceHeader(
  scope?: WorkspaceScope,
): Record<string, string> | undefined {
  if (typeof scope === "object") {
    // The server resolves slugs first, so suppress the ambient route slug.
    return { "X-Workspace-Slug": "", "X-Workspace-ID": scope.workspaceId };
  }
  return scope ? { "X-Workspace-Slug": scope } : undefined;
}

function dingTalkGroupSearch(params: ListDingTalkGroupsParams): string {
  const search = new URLSearchParams();
  if (params.activity) search.set("activity", params.activity);
  if (params.installationId) search.set("installation_id", params.installationId);
  if (params.offset !== undefined) search.set("offset", String(params.offset));
  if (params.limit !== undefined) search.set("limit", String(params.limit));
  const encoded = search.toString();
  return encoded ? `?${encoded}` : "";
}

// The server's exact wording for a rejected CSRF token
// (server/internal/middleware/auth.go). Matched rather than inferred from the
// status, because 403 also covers real authorization failures that must not
// be retried.
const CSRF_REJECTED_ERROR = "CSRF validation failed";

// One header, two possible values — see ApiClient.readCsrfValue.
const CSRF_HEADER = "X-CSRF-Token";
const CSRF_COOKIE = "multica_csrf";
const SESSION_CSRF_COOKIE = "multica_csrf_session";

// Carries a second step on a request that asks for one. Sent only after the
// server answered `second_factor_required`, so an older server never sees it.
const SECOND_FACTOR_HEADER = "X-Second-Factor";

function secondFactorHeader(proof: TwoFactorVerification): Record<string, string> {
  return { [SECOND_FACTOR_HEADER]: JSON.stringify(proof) };
}

/**
 * Asks the person for a second step and hands each answer to `attempt`, which
 * sends the refused request again with it. `attempt` rejects like the request
 * would, so a wrong code can be asked for again. Reject when they give up.
 */
export type SecondFactorPrompt = <T>(
  attempt: (proof: TwoFactorVerification) => Promise<T>,
) => Promise<T>;

// The body that authorizes adding a two-step verification method: the
// emailed code while it is off, a second step while it is on.
function twoFactorSetupBody(authorization: TwoFactorSetupAuthorization) {
  return "emailCode" in authorization ? { email_code: authorization.emailCode } : authorization;
}

/**
 * Whether a request body can be sent a second time. Strings and multipart
 * forms can; a stream cannot, and silently replaying a half-consumed one
 * would send a truncated request.
 */
function isReplayableBody(body: BodyInit | null | undefined): boolean {
  if (body === undefined || body === null) return true;
  if (typeof body === "string") return true;
  if (typeof FormData !== "undefined" && body instanceof FormData) return true;
  if (typeof URLSearchParams !== "undefined" && body instanceof URLSearchParams)
    return true;
  return false;
}

// The browser cancels requests still in flight when their page goes away. A
// save sent from a `pagehide` handler has to be `keepalive` to arrive.
let pageClosing = false;
if (typeof window !== "undefined") {
  // All that Safari fires when it closes one of several tabs. The page may also
  // stay, as it does for a link to a download, and only then does the timer run.
  window.addEventListener("beforeunload", () => {
    pageClosing = true;
    setTimeout(() => { pageClosing = false; }, 0);
  }, { capture: true });
  window.addEventListener("pagehide", () => { pageClosing = true; }, { capture: true });
  window.addEventListener("pageshow", () => { pageClosing = false; }, { capture: true });
}

// Browsers cap the bodies of all keepalive requests in flight at 64 KiB
// together, and fail the request that goes over. One that does not fit goes
// out as an ordinary request. Module-level because every client shares the cap.
const KEEPALIVE_BODY_LIMIT = 64 * 1024;
let keepaliveBytesInFlight = 0;

/** Bytes taken from the keepalive allowance; 0 means send it as usual. */
function takeKeepaliveBytes(body: BodyInit | null | undefined): number {
  if (!pageClosing || typeof body !== "string") return 0;
  const bytes = new TextEncoder().encode(body).length;
  if (keepaliveBytesInFlight + bytes > KEEPALIVE_BODY_LIMIT) return 0;
  keepaliveBytesInFlight += bytes;
  return bytes;
}

const KEEPALIVE_ANSWER_TIMEOUT_MS = 10_000;

/**
 * Safari delivers a save sent on `beforeunload`, but when the page then stays it
 * never tells it how that went. Fails it as a lost connection does, so that
 * whatever waits for this save can go on. The request itself is not cancelled.
 */
async function answerOrTimeout(request: Promise<Response>): Promise<Response> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new TypeError("No answer")), KEEPALIVE_ANSWER_TIMEOUT_MS);
  });
  try {
    return await Promise.race([request, timeout]);
  } finally {
    clearTimeout(timer);
  }
}

export class ApiClient {
  private parseDoc(raw: unknown, endpoint: string): Doc {
    const doc = parseWithFallback<Doc | null>(raw, DocSchema, null, {
      endpoint,
    });
    if (!doc) throw new Error(`Malformed response from ${endpoint}`);
    return doc;
  }
  async listDocTree(): Promise<DocTree> {
    return parseWithFallback(
      await this.fetch<unknown>("/api/docs"),
      DocTreeSchema,
      { folders: [], docs: [] },
      { endpoint: "GET /api/docs" },
    );
  }
  // Server-side doc search: titles and Markdown content, ranked title-first.
  async searchDocs(params: { q: string; limit?: number; offset?: number; signal?: AbortSignal }): Promise<SearchDocsResponse> {
    const search = new URLSearchParams({ q: params.q });
    if (params.limit !== undefined) search.set("limit", String(params.limit));
    if (params.offset !== undefined) search.set("offset", String(params.offset));
    return parseWithFallback(
      await this.fetch<unknown>(`/api/docs/search?${search}`, params.signal ? { signal: params.signal } : undefined),
      DocSearchResponseSchema,
      { docs: [] },
      { endpoint: "GET /api/docs/search" },
    );
  }
  async getDoc(id: string): Promise<Doc> {
    return this.parseDoc(
      await this.fetch<unknown>(`/api/docs/${id}`),
      "GET /api/docs/{id}",
    );
  }
  async createDoc({ folderId, ...data }: CreateDocRequest): Promise<Doc> {
    return this.parseDoc(
      await this.fetch<unknown>("/api/docs", {
        method: "POST",
        body: JSON.stringify({ ...data, folder_id: folderId }),
      }),
      "POST /api/docs",
    );
  }
  async updateDoc(
    id: string,
    { baseRevision, actionRef, ...data }: UpdateDocRequest,
  ): Promise<Doc> {
    return this.parseDoc(
      await this.fetch<unknown>(`/api/docs/${id}`, {
        method: "PATCH",
        body: JSON.stringify({
          ...data,
          base_revision: baseRevision,
          action_ref: actionRef,
        }),
        // The text is saved one save at a time. A title on its own is not.
        failUnanswered: data.content !== undefined,
      }),
      "PATCH /api/docs/{id}",
    );
  }
  async moveDoc(
    id: string,
    folderId: string | null,
    visibility?: "workspace" | "private",
  ): Promise<DocSummary> {
    const raw = await this.fetch<unknown>(`/api/docs/${id}/move`, {
      method: "POST",
      body: JSON.stringify({
        folder_id: folderId,
        ...(visibility ? { visibility } : {}),
      }),
    });
    const doc = parseWithFallback<DocSummary | null>(
      raw,
      DocSummarySchema,
      null,
      { endpoint: "POST /api/docs/{id}/move" },
    );
    if (!doc) throw new Error("Malformed document response");
    return doc;
  }
  async deleteDoc(id: string): Promise<void> {
    await this.fetch(`/api/docs/${id}`, { method: "DELETE" });
  }
  async listDocComments(docId: string): Promise<DocComment[]> {
    return parseWithFallback(
      await this.fetch<unknown>(`/api/docs/${docId}/comments`),
      DocCommentListSchema,
      { comments: [] },
      { endpoint: "GET /api/docs/{id}/comments" },
    ).comments;
  }
  // Writes reject a malformed body instead of inventing a comment.
  async createDocComment(docId: string, data: CreateDocCommentRequest): Promise<DocComment> {
    const raw = await this.fetch<unknown>(`/api/docs/${docId}/comments`, {
      method: "POST",
      body: JSON.stringify({
        content: data.content,
        ...(data.parentId ? { parent_id: data.parentId } : {}),
        ...(data.anchorQuote !== undefined
          ? { anchor_quote: data.anchorQuote, anchor_prefix: data.anchorPrefix ?? "", anchor_suffix: data.anchorSuffix ?? "" }
          : {}),
      }),
    });
    return DocCommentSchema.parse(raw);
  }
  async setDocCommentResolved(docId: string, commentId: string, resolved: boolean): Promise<DocComment> {
    const raw = await this.fetch<unknown>(
      `/api/docs/${docId}/comments/${commentId}/${resolved ? "resolve" : "reopen"}`,
      { method: "POST" },
    );
    return DocCommentSchema.parse(raw);
  }
  async deleteDocComment(docId: string, commentId: string): Promise<void> {
    await this.fetch(`/api/docs/${docId}/comments/${commentId}`, { method: "DELETE" });
  }
  async listDocTaskRuns(docId: string): Promise<DocTaskRun[]> {
    return parseWithFallback(
      await this.fetch<unknown>(`/api/docs/${docId}/task-runs`),
      DocTaskRunListSchema,
      { tasks: [] },
      { endpoint: "GET /api/docs/{id}/task-runs" },
    ).tasks;
  }
  async listDocVersions(id: string): Promise<DocVersion[]> {
    return parseWithFallback(
      await this.fetch<unknown>(`/api/docs/${id}/versions`),
      DocVersionListSchema,
      { versions: [] },
      { endpoint: "GET /api/docs/{id}/versions" },
    ).versions;
  }
  /** `state` also asks for the Yjs state saved with the doc, to show it
   *  before the live session syncs. */
  async createDocCollabTicket(id: string, options?: { state?: boolean }): Promise<DocCollabTicket> {
    return parseWithFallback<DocCollabTicket>(
      await this.fetch<unknown>(`/api/docs/${id}/collab-ticket`, {
        method: "POST",
        ...(options?.state ? { body: JSON.stringify({ state: true }) } : {}),
      }),
      DocCollabTicketSchema,
      { enabled: false },
      { endpoint: "POST /api/docs/{id}/collab-ticket" },
    );
  }
  /** Joins the live session of an issue's description; same shape as a doc's. */
  async createIssueCollabTicket(id: string, options?: { state?: boolean }): Promise<DocCollabTicket> {
    return parseWithFallback<DocCollabTicket>(
      await this.fetch<unknown>(`/api/issues/${id}/collab-ticket`, {
        method: "POST",
        ...(options?.state ? { body: JSON.stringify({ state: true }) } : {}),
      }),
      DocCollabTicketSchema,
      { enabled: false },
      { endpoint: "POST /api/issues/{id}/collab-ticket" },
    );
  }
  async getDocVersion(id: string, number: number): Promise<DocVersion | null> {
    return parseWithFallback<DocVersion | null>(
      await this.fetch<unknown>(`/api/docs/${id}/versions/${number}`),
      DocVersionSchema,
      null,
      { endpoint: "GET /api/docs/{id}/versions/{number}" },
    );
  }
  private async writeDocFolder(
    path: string,
    method: string,
    data: unknown,
  ): Promise<DocFolder> {
    const folder = parseWithFallback<DocFolder | null>(
      await this.fetch<unknown>(path, { method, body: JSON.stringify(data) }),
      DocFolderSchema,
      null,
      { endpoint: `${method} ${path}` },
    );
    if (!folder) throw new Error("Malformed folder response");
    return folder;
  }
  createDocFolder({ parentId, title, visibility }: CreateDocFolderRequest) {
    return this.writeDocFolder("/api/doc-folders", "POST", {
      parent_id: parentId,
      title,
      ...(visibility ? { visibility } : {}),
    });
  }
  renameDocFolder(id: string, title: string) {
    return this.writeDocFolder(`/api/doc-folders/${id}`, "PATCH", { title });
  }
  moveDocFolder(
    id: string,
    parentId: string | null,
    visibility?: "workspace" | "private",
  ) {
    return this.writeDocFolder(`/api/doc-folders/${id}/move`, "POST", {
      parent_id: parentId,
      ...(visibility ? { visibility } : {}),
    });
  }
  async deleteDocFolder(id: string): Promise<void> {
    await this.fetch(`/api/doc-folders/${id}`, { method: "DELETE" });
  }
  async reorderDocTree({
    kind,
    parentId,
    visibility,
    orderedIds,
  }: {
    kind: "folder" | "doc";
    parentId: string | null;
    visibility?: "workspace" | "private";
    orderedIds: string[];
  }): Promise<void> {
    await this.fetch("/api/docs/reorder", {
      method: "POST",
      body: JSON.stringify({
        kind,
        parent_id: parentId,
        ...(visibility ? { visibility } : {}),
        ordered_ids: orderedIds,
      }),
    });
  }
  private baseUrl: string;
  private token: string | null = null;
  private logger: Logger;
  private options: ApiClientOptions;
  private secondFactorPrompt: SecondFactorPrompt | null = null;

  constructor(baseUrl: string, options?: ApiClientOptions) {
    this.baseUrl = baseUrl;
    this.options = options ?? {};
    this.logger = options?.logger ?? noopLogger;
  }

  getBaseUrl(): string {
    return this.baseUrl;
  }

  /**
   * Installs the dialog that answers `second_factor_required`. Without one the
   * refusal reaches the caller like any other. Returns the uninstall.
   */
  setSecondFactorPrompt(prompt: SecondFactorPrompt): () => void {
    this.secondFactorPrompt = prompt;
    return () => {
      if (this.secondFactorPrompt === prompt) this.secondFactorPrompt = null;
    };
  }

  setToken(token: string | null) {
    this.token = token;
  }

  /**
   * The bearer token this client is currently using, or null in cookie mode.
   *
   * Prefers the shared-storage reader when one is configured, so every window
   * agrees on the current credential rather than each trusting its own copy.
   */
  getToken(): string | null {
    const shared = this.options.getToken?.();
    if (shared !== undefined) return shared;
    return this.token;
  }

  /**
   * Which of the two CSRF cookies to echo (MUL-7436).
   *
   * The session-bound value is preferred: it survives a sliding renewal, so a
   * request another tab built before a renewal still validates after it. The
   * token-bound value is the fallback, and it is what a server running the
   * PREVIOUS release can verify — after a rollback the session-bound value is
   * meaningless to it.
   *
   * Both travel in the same header. A second header name would have to be in
   * that server's CORS allowlist, and a rolled-back server allowlists only the
   * names it shipped with: the preflight would fail and no retry could help.
   *
   * `csrfSessionValueRejected` records the exact session-bound value a server
   * refused, so the fallback is used for as long as that value is current and
   * no longer — a renewal or a new login replaces the cookie and the preferred
   * binding is tried again. Keying on the value rather than a boolean is what
   * stops this from oscillating once per renewal against a current server.
   */
  private csrfSessionValueRejected: string | null = null;

  private readCsrfValue(): string | null {
    const sessionBound = this.readCookie(SESSION_CSRF_COOKIE);
    if (sessionBound && sessionBound !== this.csrfSessionValueRejected) {
      return sessionBound;
    }
    return this.readCookie(CSRF_COOKIE) ?? sessionBound;
  }

  private readCookie(name: string): string | null {
    if (typeof document === "undefined") return null;
    const prefix = `${name}=`;
    const match = document.cookie.split("; ").find((c) => c.startsWith(prefix));
    return match ? match.slice(prefix.length) || null : null;
  }

  private authHeaders(): Record<string, string> {
    const headers: Record<string, string> = {};
    const token = this.getToken();
    if (token) headers["Authorization"] = `Bearer ${token}`;
    const slug = getCurrentSlug();
    if (slug) {
      headers["X-Workspace-Slug"] = slug;
      // The server counts a request against a workspace's rate limit by this
      // id; the slug still decides which workspace the request acts on.
      const wsId = getCurrentWsId();
      if (wsId) headers["X-Workspace-ID"] = wsId;
    }
    const csrf = this.readCsrfValue();
    if (csrf) headers[CSRF_HEADER] = csrf;
    const id = this.options.identity;
    if (id?.platform) headers["X-Client-Platform"] = id.platform;
    if (id?.version) headers["X-Client-Version"] = id.version;
    if (id?.os) headers["X-Client-OS"] = id.os;
    return headers;
  }

  /**
   * A 401 ends the session — unless the credential it answered has already
   * been replaced.
   *
   * A request that went out just before a renewal (or from another window
   * still finishing one) carries the previous token, and its 401 arrives
   * AFTER the new one is in storage. Treating that as expiry would tear down
   * a session that is demonstrably alive, clearing drafts and tabs with it
   * (MUL-7028). Comparing against the credential in use now is what tells the
   * two apart: a genuinely expired session still has the same token stored,
   * so the real case is unaffected.
   *
   * "Replaced" includes going from no credential to one. A flow that was
   * already running at logout can still send a bearer-less request, and its
   * 401 may land after the user has signed in again (#10190). Cookie mode is
   * null on both sides, so its expiries still end the session.
   */
  private handleUnauthorized(credentialUsed: string | null, reason?: SessionEndReason) {
    if (this.getToken() !== credentialUsed) {
      this.logger.info("ignoring 401 for a credential that has since been replaced");
      return;
    }
    this.token = null;
    // Workspace id is owned by the URL-driven workspace-storage singleton
    // (set by [workspaceSlug]/layout.tsx). On 401, the auth flow navigates
    // to /login which leaves the workspace route, and the next workspace
    // entry will overwrite the id. No clear needed here.
    this.options.onUnauthorized?.(reason);
  }

  private async parseErrorMessage(res: Response, fallback: string): Promise<string> {
    try {
      const data = await res.json() as { error?: string };
      if (typeof data.error === "string" && data.error) return data.error;
    } catch {
      // Ignore non-JSON error bodies.
    }
    return fallback;
  }

  // Reads the response body once for both human-readable error message and
  // structured fields. The Response stream can only be consumed once, so
  // both pieces have to come from a single read.
  private async parseErrorBody(res: Response, fallback: string): Promise<{ message: string; body: unknown }> {
    try {
      const data = await res.json() as { error?: string };
      const message = typeof data.error === "string" && data.error ? data.error : fallback;
      return { message, body: data };
    } catch {
      return { message: fallback, body: undefined };
    }
  }

  // Sends the request with the standard headers (auth, CSRF, request id,
  // client identity) and runs the shared error path (401 → handleUnauthorized,
  // structured ApiError, status-aware log level). Returns the raw Response so
  // callers can decide how to decode the body — JSON for the typed `fetch<T>`
  // path, plain text for the attachment-preview proxy, etc.
  private async fetchRaw(
    path: string,
    init?: ApiRequestInit & { extraHeaders?: Record<string, string> },
  ): Promise<Response> {
    const rid = createRequestId();
    const start = Date.now();
    const method = init?.method ?? "GET";
    const observer = getApiRequestObserver();
    const refusal = observer?.refuse?.({ method, path, readOnly: init?.readOnly === true });
    if (refusal) throw new Error(refusal);

    // Rebuilt per attempt rather than captured once: authHeaders() reads the
    // CSRF cookie at call time, and the retry below exists precisely because
    // that cookie may have just been replaced.
    const buildHeaders = (): Record<string, string> => {
      const callHeaders: Record<string, string> = {
        ...(init?.extraHeaders ?? {}),
        ...((init?.headers as Record<string, string>) ?? {}),
      };
      const headers: Record<string, string> = {
        "X-Request-ID": rid,
        ...this.authHeaders(),
        ...callHeaders,
      };
      // A per-call slug names another workspace: drop the ambient id rather
      // than send one that contradicts it.
      if ("X-Workspace-Slug" in callHeaders && !("X-Workspace-ID" in callHeaders)) {
        delete headers["X-Workspace-ID"];
      }
      return headers;
    };

    // Captured before the request so a late 401 can be matched against the
    // credential it actually used, not whatever is current when it lands.
    const credentialUsed = this.getToken();

    this.logger.info(`→ ${method} ${path}`, { rid });

    observer?.onStart({
      requestId: rid,
      method,
      path,
      body: path !== "/api/me/browser-push" && typeof init?.body === "string" ? init.body : null,
    });

    const { readOnly: _readOnly, failUnanswered, ...requestInit } = init ?? {};
    const send = async () => {
      const keepaliveBytes = takeKeepaliveBytes(init?.body);
      try {
        const request = fetch(`${this.baseUrl}${path}`, {
          ...requestInit,
          headers: buildHeaders(),
          credentials: "include",
          ...(keepaliveBytes > 0 ? { keepalive: true } : {}),
        });
        return await (failUnanswered && keepaliveBytes > 0 ? answerOrTimeout(request) : request);
      } catch (err) {
        observer?.onEnd({
          requestId: rid,
          status: null,
          error: err instanceof Error && err.name === "AbortError" ? "aborted" : String(err),
        });
        throw err;
      } finally {
        keepaliveBytesInFlight -= keepaliveBytes;
      }
    };

    let res = await send();

    // Two things can make a CSRF value the server refuses, and one retry
    // covers both (MUL-7436):
    //
    //   - It went stale. The first renewal of a session that predates the
    //     session-bound binding rotates the cookie the old value was keyed to,
    //     and a request another tab had already built carries the previous
    //     one. Rebuilding the headers re-reads the cookie.
    //   - The server does not understand it. After a rollback, the previous
    //     release can only verify the token-bound binding. Recording the
    //     rejected value switches this client to that binding until the cookie
    //     changes again.
    //
    // Neither is an attack, and neither should surface as a failed write.
    if (res.status === 403 && isReplayableBody(init?.body)) {
      const { message } = await this.parseErrorBody(res.clone(), "");
      if (message === CSRF_REJECTED_ERROR) {
        this.csrfSessionValueRejected = this.readCookie(SESSION_CSRF_COOKIE);
        this.logger.info(`↻ ${method} ${path} (CSRF token rejected, retrying once)`, { rid });
        res = await send();
      }
    }

    if (!res.ok) {
      const { message, body } = await this.parseErrorBody(res, `API error: ${res.status} ${res.statusText}`);
      if (res.status === 401) this.handleUnauthorized(credentialUsed);
      else if (res.status === 403 && isAccessNotAllowedBody(body)) {
        this.handleUnauthorized(credentialUsed, ACCESS_NOT_ALLOWED_CODE);
      }
      const headers = init?.headers as Record<string, string> | undefined;
      const prompt =
        res.status === 403 &&
        !headers?.[SECOND_FACTOR_HEADER] &&
        isSecondFactorRequiredBody(body) &&
        isReplayableBody(init?.body)
          ? this.secondFactorPrompt
          : null;
      const logLevel = res.status === 404 || prompt ? "warn" : "error";
      this.logger[logLevel](`← ${res.status} ${path}`, { rid, duration: `${Date.now() - start}ms`, error: message });
      observer?.onEnd({ requestId: rid, status: res.status, error: message });
      if (prompt) {
        return prompt((proof) =>
          this.fetchRaw(path, { ...init, headers: { ...headers, ...secondFactorHeader(proof) } }),
        );
      }
      throw new ApiError(message, res.status, res.statusText, body, parseRetryAfter(res.headers.get("Retry-After")));
    }

    this.logger.info(`← ${res.status} ${path}`, { rid, duration: `${Date.now() - start}ms` });
    observer?.onEnd({ requestId: rid, status: res.status, error: null });
    return res;
  }

  private async fetch<T>(path: string, init?: ApiRequestInit): Promise<T> {
    const res = await this.fetchRaw(path, {
      ...init,
      extraHeaders: { "Content-Type": "application/json" },
    });
    // Handle 204 No Content
    if (res.status === 204) {
      return undefined as T;
    }
    return res.json() as Promise<T>;
  }

  /**
   * A JSON request to an endpoint this client has no method for, with the
   * same auth, workspace scoping and errors. For packages that own their
   * endpoints (packages/ee); parse the result before using it.
   */
  request(path: string, init?: RequestInit): Promise<unknown> {
    return this.fetch<unknown>(path, init);
  }

  // Auth
  async sendCode(email: string): Promise<void> {
    await this.fetch("/auth/send-code", {
      method: "POST",
      body: JSON.stringify({ email }),
    });
  }

  async verifyCode(email: string, code: string): Promise<LoginResponse> {
    const signupSource = getSignupSourcePayload();
    return this.fetch("/auth/verify-code", {
      method: "POST",
      body: JSON.stringify(
        signupSource ? { email, code, signup_source: signupSource } : { email, code },
      ),
    });
  }

  async googleLogin(code: string, redirectUri: string): Promise<LoginResponse> {
    const signupSource = getSignupSourcePayload();
    return this.fetch("/auth/google", {
      method: "POST",
      body: JSON.stringify(
        signupSource
          ? { code, redirect_uri: redirectUri, signup_source: signupSource }
          : { code, redirect_uri: redirectUri },
      ),
    });
  }

  /**
   * The second step of sign-in, for an account with two-step verification on
   * (MUL-11964). `challenge` comes from the 403 `two_factor_required` that
   * `verifyCode` / `googleLogin` reject with (see `parseTwoFactorRequired`).
   * Resolves with the same session as the first step would have. Rejects with
   * 400 `invalid_code`, 400 `passkey_failed`, 400
   * `two_factor_challenge_expired` (start sign-in again) or 429
   * `two_factor_locked`. An answer that is not a session is an error too:
   * nobody is signed in as an empty user.
   */
  async verifyTwoFactorLogin(data: { challenge: string } & TwoFactorVerification): Promise<LoginResponse> {
    const raw = await this.fetch<unknown>("/auth/two-factor", {
      method: "POST",
      body: JSON.stringify(data),
    });
    return this.parseSession(raw);
  }

  /** A sign-in answer that is not a session is an error: nobody is signed in as an empty user. */
  private parseSession(raw: unknown): LoginResponse {
    const parsed = TwoFactorLoginResponseSchema.safeParse(raw);
    if (!parsed.success || !parsed.data.user.id) {
      throw new Error("Invalid sign-in response");
    }
    return parsed.data as LoginResponse;
  }

  /**
   * Starts signing in with a passkey alone, from the sign-in page: no account
   * is named, the browser offers the passkeys the device holds for this site.
   * Offer it only when the server's config says `passkey_sign_in_available`.
   * Rejects with 403 `passkeys_not_available`.
   */
  async beginPasskeyLogin(): Promise<PasskeyCeremony> {
    const raw = await this.fetch<unknown>("/auth/passkey/begin", { method: "POST" });
    return this.parsePasskeyCeremony(raw);
  }

  /**
   * Signs in the account the answering passkey belongs to. There is no second
   * step. Rejects with 400 `passkey_failed` whatever was wrong with the
   * answer, including a passkey the server no longer knows.
   */
  async completePasskeyLogin(answer: PasskeySignInAnswer): Promise<LoginResponse> {
    const raw = await this.fetch<unknown>("/auth/passkey/finish", {
      method: "POST",
      body: JSON.stringify(answer),
    });
    return this.parseSession(raw);
  }

  /**
   * Starts a passkey ceremony for a sign-in waiting on its second step. The
   * browser's answer goes to `verifyTwoFactorLogin` as a passkey proof.
   * Rejects with 400 `two_factor_challenge_expired`, 403
   * `passkeys_not_available` or 409 `passkey_not_registered`.
   */
  async beginTwoFactorLoginPasskey(challenge: string): Promise<PasskeyCeremony> {
    const raw = await this.fetch<unknown>("/auth/two-factor/passkey", {
      method: "POST",
      body: JSON.stringify({ challenge }),
    });
    return this.parsePasskeyCeremony(raw);
  }

  async logout(): Promise<void> {
    await this.fetch("/auth/logout", { method: "POST" });
  }

  async issueCliToken(): Promise<{ token: string }> {
    return this.fetch("/api/cli-token", { method: "POST" });
  }

  /**
   * Mint the one-time code `multica login --remote` asks the user to paste,
   * bound to the CLI's PKCE S256 challenge.
   */
  async createCliLoginCode(codeChallenge: string): Promise<CliLoginCodeResponse> {
    const raw = await this.fetch<unknown>("/api/cli-login-code", {
      method: "POST",
      body: JSON.stringify({ code_challenge: codeChallenge }),
    });
    return parseWithFallback<CliLoginCodeResponse>(
      raw,
      CliLoginCodeResponseSchema,
      EMPTY_CLI_LOGIN_CODE_RESPONSE,
      { endpoint: "POST /api/cli-login-code" },
    );
  }

  /**
   * Ask the server to extend this session if it has entered its renewal
   * window. The server owns that decision — no client reads `exp` or
   * compares it against a local clock, which is what keeps clock skew out of
   * the picture entirely.
   *
   * Cookie-mode callers never need this: middleware.Auth re-issues their
   * cookie inline on any authenticated safe request.
   */
  async refreshSession(): Promise<RefreshSessionResponse> {
    const raw = await this.fetch<unknown>("/api/auth/refresh", {
      method: "POST",
    });
    return parseWithFallback<RefreshSessionResponse>(
      raw,
      RefreshSessionResponseSchema,
      EMPTY_REFRESH_SESSION_RESPONSE,
      { endpoint: "POST /api/auth/refresh" },
    );
  }

  async getMe(): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me");
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "GET /api/me",
    });
  }

  /**
   * Resolve which user a candidate bearer token belongs to without mutating
   * this client's active token or invoking `onUnauthorized` on 401. Used by
   * Desktop to inspect a deep-link token before asking the user whether to
   * switch accounts.
   */
  async getMeWithToken(token: string): Promise<User> {
    const id = this.options.identity;
    const headers: Record<string, string> = {
      Authorization: `Bearer ${token}`,
      "X-Request-ID": createRequestId(),
    };
    if (id?.platform) headers["X-Client-Platform"] = id.platform;
    if (id?.version) headers["X-Client-Version"] = id.version;
    if (id?.os) headers["X-Client-OS"] = id.os;

    const res = await fetch(`${this.baseUrl}/api/me`, {
      method: "GET",
      headers,
      credentials: "omit",
    });
    if (!res.ok) {
      const { message, body } = await this.parseErrorBody(
        res,
        `Request failed: ${res.status}`,
      );
      throw new ApiError(message, res.status, res.statusText, body);
    }
    const raw: unknown = await res.json();
    const parsed = UserSchema.safeParse(raw);
    if (!parsed.success || !parsed.data.id || !parsed.data.email) {
      throw new Error("Invalid user response");
    }
    return parsed.data;
  }

  async markOnboardingComplete(payload?: {
    completion_path?: OnboardingCompletionPath;
    workspace_id?: string;
  }): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/onboarding/complete", {
      method: "POST",
      body: payload ? JSON.stringify(payload) : undefined,
    });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "POST /api/me/onboarding/complete",
    });
  }

  async joinCloudWaitlist(payload: {
    email: string;
    reason?: string;
  }): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/onboarding/cloud-waitlist", {
      method: "POST",
      body: JSON.stringify(payload),
    });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "POST /api/me/onboarding/cloud-waitlist",
    });
  }

  async patchOnboarding(payload: {
    questionnaire?: Record<string, unknown>;
  }): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/onboarding", {
      method: "PATCH",
      body: JSON.stringify(payload),
    });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "PATCH /api/me/onboarding",
    });
  }

  async markWhatsNewSeen(version: string): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/whats-new/seen", {
      method: "POST",
      body: JSON.stringify({ version }),
    });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "POST /api/me/whats-new/seen",
    });
  }

  async markLayoutTourSeen(): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/layout-tour/seen", { method: "POST" });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "POST /api/me/layout-tour/seen",
    });
  }

  /** Rejects with 409 when the server decides the prompt is not due. */
  async claimStarPromptShowing(): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/star-prompt/claim", { method: "POST" });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "POST /api/me/star-prompt/claim",
    });
  }

  async markStarPromptStarred(): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/star-prompt/starred", { method: "POST" });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "POST /api/me/star-prompt/starred",
    });
  }

  async dismissStarPrompt(): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/star-prompt/dismiss", { method: "POST" });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "POST /api/me/star-prompt/dismiss",
    });
  }

  async checkGithubStarViaDaemon(): Promise<{
    status: "starred" | "not_starred" | "unavailable";
    probe_token?: string;
  }> {
    const raw = await this.fetch<unknown>("/api/me/star-prompt/github-star/check", {
      method: "POST",
    });
    return parseWithFallback(
      raw,
      GithubStarCheckResponseSchema,
      { status: "unavailable" },
      { endpoint: "POST /api/me/star-prompt/github-star/check" },
    );
  }

  async starGithubRepoViaDaemon(probeToken: string): Promise<{ ok: boolean }> {
    const raw = await this.fetch<unknown>("/api/me/star-prompt/github-star/star", {
      method: "POST",
      body: JSON.stringify({ probe_token: probeToken }),
    });
    return parseWithFallback(
      raw,
      GithubStarActionResponseSchema,
      { ok: false },
      { endpoint: "POST /api/me/star-prompt/github-star/star" },
    );
  }

  // Account deletion (MUL-10578). Session-only on the server: a personal
  // access token or an agent task token is refused with 403.

  /** What blocks deleting this account and which workspaces go with it. */
  async getAccountDeletionPreflight(): Promise<AccountDeletionPreflight> {
    const raw = await this.fetch<unknown>("/api/me/deletion/preflight");
    return parseWithFallback(raw, AccountDeletionPreflightSchema, EMPTY_ACCOUNT_DELETION_PREFLIGHT, {
      endpoint: "GET /api/me/deletion/preflight",
    });
  }

  /**
   * Emails a code that only confirms account deletion. `email` is the
   * account email typed back in by the user. Rejects with 400
   * `email_mismatch`, 409 `account_deletion_blocked` (see
   * `parseAccountDeletionBlockers`) or 429 within a minute of the last code.
   */
  async sendAccountDeletionCode(email: string): Promise<void> {
    await this.fetch<unknown>("/api/me/deletion/code", {
      method: "POST",
      body: JSON.stringify({ email }),
    });
  }

  /**
   * Permanently deletes the account. `workspace_ids_to_delete` are the
   * workspaces the user confirmed will be deleted with it (the preflight's
   * `workspaces_to_delete`); nothing outside them is deleted. On success
   * every credential of the account is already refused, so the caller clears
   * local state and returns to sign-in. Rejects with 400 `email_mismatch` /
   * `invalid_code`, 409 `account_deletion_blocked` (see
   * `parseAccountDeletionBlockers`) or `account_deletion_changed` when more
   * workspaces would now be deleted (see `parseAccountDeletionChanged` for the
   * new preflight to confirm), or 429 after too many wrong codes.
   */
  async deleteAccount(data: { email: string; code: string; workspace_ids_to_delete: string[] }): Promise<void> {
    await this.fetch<unknown>("/api/me/deletion", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  /**
   * The protected machines in this workspace and the caller's own held runs
   * (MUL-12583). A server without the feature answers 404.
   */
  async getRunVerification(): Promise<RunVerification> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>("/api/run-verification");
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return RUN_VERIFICATION_UNAVAILABLE;
      throw err;
    }
    return parseWithFallback(raw, RunVerificationSchema, RUN_VERIFICATION_UNAVAILABLE, {
      endpoint: "GET /api/run-verification",
    });
  }

  /** Sets how long one verification lasts on a machine; null turns it off. */
  async setRunVerification(runtimeId: string, windowSeconds: number | null): Promise<void> {
    await this.fetch<unknown>(`/api/runtimes/${runtimeId}/run-verification`, {
      method: "PUT",
      body: JSON.stringify({ window_seconds: windowSeconds }),
    });
  }

  async endRunVerification(runtimeId: string): Promise<void> {
    await this.fetch<unknown>(`/api/runtimes/${runtimeId}/run-verification/grant`, { method: "DELETE" });
  }

  /** Starts the caller's held runs. `proof` verifies for their machines too. */
  async releaseHeldRuns(taskIds: string[], proof?: TwoFactorVerification): Promise<void> {
    await this.fetch<unknown>("/api/run-verification/release", {
      method: "POST",
      body: JSON.stringify({ task_ids: taskIds }),
      ...(proof ? { headers: secondFactorHeader(proof) } : {}),
    });
  }

  /** New instructions that wait for the caller; null once they no longer do. */
  async getInstructionChange(id: string): Promise<InstructionChange | null> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>(`/api/instruction-changes/${id}`);
    } catch (err) {
      if (err instanceof ApiError && (err.status === 404 || err.status === 403)) return null;
      throw err;
    }
    const change = parseWithFallback<InstructionChange | null>(raw, InstructionChangeSchema, null, {
      endpoint: "GET /api/instruction-changes/:id",
    });
    if (!change) throw new Error("unreadable instruction change");
    return change;
  }

  /** Puts the stored instructions into effect. They are not sent again. */
  async confirmInstructionChange(id: string): Promise<void> {
    await this.fetch<unknown>(`/api/instruction-changes/${id}/confirm`, { method: "POST" });
  }

  async rejectInstructionChange(id: string): Promise<void> {
    await this.fetch<unknown>(`/api/instruction-changes/${id}/reject`, { method: "POST" });
  }

  // Two-step verification settings (MUL-11964). Session-only on the server: a
  // personal access token or an agent task token is refused with 403.

  /**
   * Whether two-step verification is offered and on. A server without the
   * feature answers 404, which reads the same as one that has it off.
   */
  async getTwoFactorStatus(): Promise<TwoFactorStatus> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>("/api/me/two-factor");
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return TWO_FACTOR_UNAVAILABLE;
      throw err;
    }
    return parseWithFallback(raw, TwoFactorStatusSchema, TWO_FACTOR_UNAVAILABLE, {
      endpoint: "GET /api/me/two-factor",
    });
  }

  /**
   * Emails the code that starts turning two-step verification on. Rejects
   * with 429 within a minute of the last one, or 409
   * `two_factor_already_enabled`.
   */
  async sendTwoFactorEmailCode(): Promise<void> {
    await this.fetch<unknown>("/api/me/two-factor/email-code", { method: "POST" });
  }

  /**
   * Starts authenticator setup and resolves with the secret to scan. Nothing
   * changes yet: `confirmTwoFactorTotp` finishes it. It takes the emailed
   * code while two-step verification is off, a second step while it is on.
   * Rejects with 400 `invalid_code`, 400 `passkey_failed`, 409
   * `two_factor_already_enabled` (an authenticator app is already set up) or
   * 429.
   */
  async setupTwoFactorTotp(authorization: TwoFactorSetupAuthorization): Promise<TwoFactorTotpSetup> {
    const raw = await this.fetch<unknown>("/api/me/two-factor/totp/setup", {
      method: "POST",
      body: JSON.stringify(twoFactorSetupBody(authorization)),
    });
    const parsed = TwoFactorTotpSetupSchema.safeParse(raw);
    if (!parsed.success) throw new Error("Invalid two-step verification setup response");
    return parsed.data as TwoFactorTotpSetup;
  }

  /**
   * Finishes authenticator setup with a code from the app that scanned the
   * secret. Resolves with the recovery codes when that turned two-step
   * verification on (the server shows them only this once), and with an
   * empty list when the app was added to an account that already had it on.
   * Rejects with 400 `invalid_code` or 400 `two_factor_setup_expired` (start
   * setup again).
   */
  async confirmTwoFactorTotp(code: string): Promise<string[]> {
    const raw = await this.fetch<unknown>("/api/me/two-factor/totp/confirm", {
      method: "POST",
      body: JSON.stringify({ code }),
    });
    const parsed = TwoFactorNewRecoveryCodesSchema.safeParse(raw);
    if (!parsed.success) throw new Error("Invalid recovery codes response");
    return parsed.data.recovery_codes;
  }

  /**
   * Removes the authenticator app from an account that keeps a passkey.
   * Resolves with the status after the change, or null when the answer cannot
   * be read (it is removed either way). Rejects with 409
   * `two_factor_last_method` or like `regenerateTwoFactorRecoveryCodes`.
   */
  async removeTwoFactorTotp(proof: TwoFactorVerification): Promise<TwoFactorStatus | null> {
    const raw = await this.fetch<unknown>("/api/me/two-factor/totp/remove", {
      method: "POST",
      body: JSON.stringify(proof),
    });
    return this.parseTwoFactorStatusAfterChange(raw);
  }

  /**
   * Starts adding a passkey. `options` goes to the browser; its answer goes
   * to `finishTwoFactorPasskeyRegistration`. It takes the emailed code while
   * two-step verification is off, a second step while it is on. Rejects with
   * 400 `invalid_code`, 400 `passkey_failed`, 403 `passkeys_not_available`,
   * 409 `passkey_limit_reached` or 429.
   */
  async beginTwoFactorPasskeyRegistration(
    authorization: TwoFactorSetupAuthorization,
  ): Promise<PasskeyCeremony> {
    const raw = await this.fetch<unknown>("/api/me/two-factor/passkeys/register/begin", {
      method: "POST",
      body: JSON.stringify(twoFactorSetupBody(authorization)),
    });
    return this.parsePasskeyCeremony(raw);
  }

  /**
   * Stores the passkey the browser created. `recovery_codes` is not empty
   * only when this turned two-step verification on; the server shows them
   * only this once. Rejects with 400 `passkey_failed`, 400
   * `two_factor_setup_expired` (start again), 409
   * `passkey_already_registered` or 409 `passkey_limit_reached`.
   */
  async finishTwoFactorPasskeyRegistration(data: {
    ceremony: string;
    credential: PasskeyCredentialJSON;
    name?: string;
  }): Promise<PasskeyRegistration> {
    const raw = await this.fetch<unknown>("/api/me/two-factor/passkeys/register/finish", {
      method: "POST",
      body: JSON.stringify(data),
    });
    const parsed = PasskeyRegistrationSchema.safeParse(raw);
    if (!parsed.success) throw new Error("Invalid passkey response");
    return parsed.data as PasskeyRegistration;
  }

  /**
   * Starts a passkey ceremony whose answer proves the second step for a
   * settings change. Rejects with 409 `passkey_not_registered`.
   */
  async beginTwoFactorPasskeyVerification(): Promise<PasskeyCeremony> {
    const raw = await this.fetch<unknown>("/api/me/two-factor/passkeys/verify/begin", {
      method: "POST",
    });
    return this.parsePasskeyCeremony(raw);
  }

  /** Renames a passkey. Rejects with 404 when it is gone. */
  async renameTwoFactorPasskey(id: string, name: string): Promise<TwoFactorPasskey> {
    const raw = await this.fetch<unknown>(`/api/me/two-factor/passkeys/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify({ name }),
    });
    const parsed = TwoFactorPasskeySchema.safeParse(raw);
    if (!parsed.success) throw new Error("Invalid passkey response");
    return parsed.data as TwoFactorPasskey;
  }

  /**
   * Removes a passkey. Resolves and rejects like `removeTwoFactorTotp`, and
   * with 404 when the passkey is gone.
   */
  async removeTwoFactorPasskey(
    id: string,
    proof: TwoFactorVerification,
  ): Promise<TwoFactorStatus | null> {
    const raw = await this.fetch<unknown>(
      `/api/me/two-factor/passkeys/${encodeURIComponent(id)}/remove`,
      { method: "POST", body: JSON.stringify(proof) },
    );
    return this.parseTwoFactorStatusAfterChange(raw);
  }

  /**
   * Replaces the recovery codes; the old ones stop working. Rejects with 400
   * `invalid_code`, 400 `passkey_failed`, 409 `two_factor_not_enabled` or 429
   * `two_factor_locked`.
   */
  async regenerateTwoFactorRecoveryCodes(data: TwoFactorVerification): Promise<string[]> {
    const raw = await this.fetch<unknown>("/api/me/two-factor/recovery-codes", {
      method: "POST",
      body: JSON.stringify(data),
    });
    // The codes are shown once and cannot be asked for again, so a list that
    // cannot be read is an error to act on, not an empty list to show.
    const parsed = TwoFactorRecoveryCodesSchema.safeParse(raw);
    if (!parsed.success) throw new Error("Invalid recovery codes response");
    return parsed.data.recovery_codes;
  }

  /**
   * Turns two-step verification off. A 2xx means it is off, so that is what
   * an unreadable answer falls back to. Rejects like
   * `regenerateTwoFactorRecoveryCodes`.
   */
  async disableTwoFactor(data: TwoFactorVerification): Promise<TwoFactorStatus> {
    const raw = await this.fetch<unknown>("/api/me/two-factor/disable", {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, TwoFactorStatusSchema, TWO_FACTOR_TURNED_OFF, {
      endpoint: "POST /api/me/two-factor/disable",
    });
  }

  // A ceremony that cannot be read is an error: there is nothing to hand to
  // the browser.
  private parsePasskeyCeremony(raw: unknown): PasskeyCeremony {
    const parsed = PasskeyCeremonySchema.safeParse(raw);
    if (!parsed.success) throw new Error("Invalid passkey response");
    return parsed.data as PasskeyCeremony;
  }

  // The change happened; a status that cannot be read is fetched again by the
  // caller instead of being guessed here.
  private parseTwoFactorStatusAfterChange(raw: unknown): TwoFactorStatus | null {
    const parsed = TwoFactorStatusSchema.safeParse(raw);
    return parsed.success ? (parsed.data as TwoFactorStatus) : null;
  }

  async updateMe(data: UpdateMeRequest): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me", {
      method: "PATCH",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "PATCH /api/me",
    });
  }

  async getMyGitHubConnectURL(options?: { desktop?: boolean }): Promise<GitHubConnectResponse> {
    const query = options?.desktop ? "?desktop=1" : "";
    const raw = await this.fetch<unknown>(`/api/me/github/connect${query}`);
    return parseWithFallback(raw, GitHubConnectResponseSchema, { configured: false }, {
      endpoint: "GET /api/me/github/connect",
    });
  }

  async disconnectMyGitHub(): Promise<User> {
    const raw = await this.fetch<unknown>("/api/me/github", {
      method: "DELETE",
    });
    return parseWithFallback(raw, UserSchema, EMPTY_USER, {
      endpoint: "DELETE /api/me/github",
    });
  }

  // Issues
  async listIssues(params?: ListIssuesParams): Promise<ListIssuesResponse> {
    const search = new URLSearchParams();
    if (params?.blocked) search.set("blocked", "true");
    if (params?.limit) search.set("limit", String(params.limit));
    if (params?.offset) search.set("offset", String(params.offset));
    if (params?.workspace_id) search.set("workspace_id", params.workspace_id);
    if (params?.q?.trim()) search.set("q", params.q.trim());
    if (params?.status) search.set("status", params.status);
    if (params?.statuses?.length) search.set("statuses", params.statuses.join(","));
    if (params?.status_category) search.set("status_category", params.status_category);
    if (params?.status_categories?.length) search.set("status_categories", params.status_categories.join(","));
    if (params?.priority) search.set("priority", params.priority);
    if (params?.priorities?.length) search.set("priorities", params.priorities.join(","));
    if (params?.assignee_id) search.set("assignee_id", params.assignee_id);
    if (params?.assignee_ids?.length) search.set("assignee_ids", params.assignee_ids.join(","));
    if (params?.assignee_types?.length) search.set("assignee_types", params.assignee_types.join(","));
    if (params?.creator_id) search.set("creator_id", params.creator_id);
    if (params?.created_by_user_id) search.set("created_by_user_id", params.created_by_user_id);
    if (params?.project_id) search.set("project_id", params.project_id);
    if (params?.assignee_filters?.length) {
      search.set("assignee_filters", params.assignee_filters.map((f) => `${f.type}:${f.id}`).join(","));
    }
    if (params?.include_no_assignee) search.set("include_no_assignee", "true");
    if (params?.creator_filters?.length) {
      search.set("creator_filters", params.creator_filters.map((f) => `${f.type}:${f.id}`).join(","));
    }
    if (params?.project_ids?.length) search.set("project_ids", params.project_ids.join(","));
    if (params?.include_no_project) search.set("include_no_project", "true");
    if (params?.label_ids?.length) search.set("label_ids", params.label_ids.join(","));
    if (params?.top_level_only) search.set("top_level_only", "true");
    // No `.length` guard on purpose: an empty ids array must still send
    // `ids=` — the server treats a PRESENT-but-empty list as an empty window
    // (nothing running), while an absent param means no restriction.
    if (params?.ids) search.set("ids", params.ids.join(","));
    if (params?.involves_user_id) search.set("involves_user_id", params.involves_user_id);
    if (params?.metadata && Object.keys(params.metadata).length > 0) {
      search.set("metadata", JSON.stringify(params.metadata));
    }
    if (params?.properties && Object.keys(params.properties).length > 0) {
      search.set("properties", JSON.stringify(params.properties));
    }
    if (params?.scheduled) search.set("scheduled", "true");
    if (params?.date_field) search.set("date_field", params.date_field);
    if (params?.date_start) search.set("date_start", params.date_start);
    if (params?.date_end) search.set("date_end", params.date_end);
    if (params?.sort_by) search.set("sort", params.sort_by);
    if (params?.sort_direction) search.set("direction", params.sort_direction);
    // An ids facet can carry hundreds of UUIDs (agents-working filter) —
    // enough to blow the ~8 KB request-line cap of common reverse proxies.
    // Route those windows through the POST twin, which takes the SAME
    // key/value pairs as a JSON body.
    if (params?.ids) {
      const raw = await this.fetch<unknown>("/api/issues/query", {
        method: "POST",
        body: JSON.stringify(Object.fromEntries(search)),
      });
      if (params?.created_by_user_id && (
        !raw || typeof raw !== "object" || !("created_by_user_id" in raw) ||
        raw.created_by_user_id !== params.created_by_user_id
      )) {
        return this.listIssues({ ...params, created_by_user_id: undefined, creator_id: params.creator_id ?? params.created_by_user_id });
      }
      return parseWithFallback(raw, ListIssuesResponseSchema, EMPTY_LIST_ISSUES_RESPONSE, {
        endpoint: "POST /api/issues/query",
      });
    }
    const path = `/api/issues?${search}`;
    const raw = await this.fetch<unknown>(path);
    // Older servers silently ignore unknown query parameters. Never expose
    // their unfiltered response as a Created list.
    if (params?.created_by_user_id && (!raw || typeof raw !== "object" || !("created_by_user_id" in raw) || raw.created_by_user_id !== params.created_by_user_id)) {
      return this.listIssues({ ...params, created_by_user_id: undefined, creator_id: params.creator_id ?? params.created_by_user_id });
    }
    return parseWithFallback(raw, ListIssuesResponseSchema, EMPTY_LIST_ISSUES_RESPONSE, {
      endpoint: "GET /api/issues",
    });
  }

  async listIssueTableGroups(params: IssueTableGroupsRequest): Promise<IssueTableGroupsResponse> {
    const raw = await this.fetch<unknown>("/api/issues/table/groups", {
      method: "POST",
      readOnly: true,
      body: JSON.stringify(params),
    });
    return parseWithFallback(
      raw,
      IssueTableGroupsResponseSchema,
      EMPTY_ISSUE_TABLE_GROUPS_RESPONSE,
      { endpoint: "POST /api/issues/table/groups" },
    );
  }

  async listIssueTableRows(params: IssueTableRowsRequest): Promise<IssueTableRowsResponse> {
    const raw = await this.fetch<unknown>("/api/issues/table/rows", {
      method: "POST",
      readOnly: true,
      body: JSON.stringify(params),
    });
    return parseWithFallback(
      raw,
      IssueTableRowsResponseSchema,
      EMPTY_ISSUE_TABLE_ROWS_RESPONSE,
      { endpoint: "POST /api/issues/table/rows" },
    );
  }

  async listIssueTableFacets(params: IssueTableFacetsRequest): Promise<IssueTableFacetsResponse> {
    const raw = await this.fetch<unknown>("/api/issues/table/facets", {
      method: "POST",
      readOnly: true,
      body: JSON.stringify(params),
    });
    return parseWithFallback(
      raw,
      IssueTableFacetsResponseSchema,
      EMPTY_ISSUE_TABLE_FACETS_RESPONSE,
      { endpoint: "POST /api/issues/table/facets" },
    );
  }

  /**
   * `allow_partial` accepts title and description matches when the comments
   * cannot be searched in time; without it that search fails with a 503. Only
   * set it where `comments_incomplete` is shown, or where comment matches do
   * not matter.
   */
  async searchIssues(params: { q: string; limit?: number; offset?: number; include_closed?: boolean; allow_partial?: boolean; signal?: AbortSignal }): Promise<SearchIssuesResponse> {
    const search = new URLSearchParams({ q: params.q });
    if (params.limit !== undefined) search.set("limit", String(params.limit));
    if (params.offset !== undefined) search.set("offset", String(params.offset));
    if (params.include_closed) search.set("include_closed", "true");
    if (params.allow_partial) search.set("allow_partial", "true");
    const raw = await this.fetch<unknown>(
      `/api/issues/search?${search}`,
      params.signal ? { signal: params.signal } : undefined,
    );
    return parseWithFallback(raw, SearchIssuesResponseSchema, EMPTY_SEARCH_ISSUES_RESPONSE, {
      endpoint: "GET /api/issues/search",
    });
  }

  async searchProjects(params: { q: string; limit?: number; offset?: number; include_closed?: boolean; include_archived?: boolean; signal?: AbortSignal }): Promise<SearchProjectsResponse> {
    const search = new URLSearchParams({ q: params.q });
    if (params.limit !== undefined) search.set("limit", String(params.limit));
    if (params.offset !== undefined) search.set("offset", String(params.offset));
    if (params.include_closed) search.set("include_closed", "true");
    if (params.include_archived) search.set("include_archived", "true");
    const raw = await this.fetch<unknown>(
      `/api/projects/search?${search}`,
      params.signal ? { signal: params.signal } : undefined,
    );
    return parseWithFallback(raw, SearchProjectsResponseSchema, EMPTY_SEARCH_PROJECTS_RESPONSE, {
      endpoint: "GET /api/projects/search",
    });
  }

  // Local search index sync (MUL-7754). Each call names its workspace so a
  // request issued for one workspace cannot be answered for whichever one the
  // tab has switched to since. A body that fails its schema rejects rather
  // than degrading: an empty page would be applied to the local copy as truth.
  async getSearchIndexManifest(params: { workspaceSlug: string; signal?: AbortSignal }): Promise<SearchIndexManifest> {
    const raw = await this.fetch<unknown>("/api/search-index/manifest", {
      headers: { "X-Workspace-Slug": params.workspaceSlug },
      signal: params.signal,
    });
    return parseSearchIndexResponse<SearchIndexManifest>(raw, SearchIndexManifestSchema, "GET /api/search-index/manifest");
  }

  async getSearchIndexSnapshot(params: {
    workspaceSlug: string;
    afterNumber: number;
    limit?: number;
    signal?: AbortSignal;
  }): Promise<SearchIndexSnapshotPage> {
    const search = new URLSearchParams({ after_number: String(params.afterNumber) });
    if (params.limit !== undefined) search.set("limit", String(params.limit));
    const raw = await this.fetch<unknown>(`/api/search-index/snapshot?${search}`, {
      headers: { "X-Workspace-Slug": params.workspaceSlug },
      signal: params.signal,
    });
    return parseSearchIndexResponse<SearchIndexSnapshotPage>(raw, SearchIndexSnapshotPageSchema, "GET /api/search-index/snapshot");
  }

  async getSearchIndexChanges(params: {
    workspaceSlug: string;
    cursor: string;
    limit?: number;
    signal?: AbortSignal;
  }): Promise<SearchIndexChanges> {
    const raw = await this.fetch<unknown>("/api/search-index/changes", {
      method: "POST",
      headers: { "X-Workspace-Slug": params.workspaceSlug },
      body: JSON.stringify({ cursor: params.cursor, limit: params.limit }),
      signal: params.signal,
    });
    return parseSearchIndexResponse<SearchIndexChanges>(raw, SearchIndexChangesSchema, "POST /api/search-index/changes");
  }

  /**
   * Fetch one issue by UUID **or** by bare identifier ("MUL-123"): the server
   * resolves `PREFIX-NUMBER` against the workspace's own prefix through the
   * unique `(workspace_id, number)` index, and 404s on a wrong prefix or a
   * missing number.
   *
   * `signal` remains optional for callers that need to abort an in-flight
   * lookup; identifier autolink resolution intentionally lets it complete.
   *
   * The 2xx body is validated, not cast. A single issue is not a list: there
   * is no safe-empty shape to degrade to, and the identifier-autolink caller
   * caches this result for 5 minutes, so a field-missing or type-drifted 200
   * must not become a truthy issue with an `undefined` id. Like createIssue,
   * an unusable body fails the call — and it fails with a plain Error, never
   * an ApiError 404, so `issueIdentifierOptions` propagates it instead of
   * caching it as "no such issue".
   */
  async listWorkspaceWakeups(filters: WorkspaceWakeupFilters): Promise<WorkspaceWakeupPage> {
    const params = new URLSearchParams(Object.entries(filters).map(([key, value]) => [key, String(value)]));
    const raw = await this.fetch<unknown>(`/api/issue-wakeups?${params}`);
    const parsed = parseWithFallback<WorkspaceWakeupPage | null>(raw, WorkspaceWakeupPageSchema, null, { endpoint: "GET /api/issue-wakeups" });
    if (!parsed) throw new Error("Could not load workspace wakeups");
    return parsed;
  }

  async listIssueWakeups(issueId: string): Promise<IssueWakeup[]> {
    const raw = await this.fetch<unknown>(`/api/issues/${encodeURIComponent(issueId)}/wakeups`);
    const parsed = parseWithFallback<IssueWakeup[] | null>(raw, IssueWakeupSchema.array(), null, { endpoint: "GET /api/issues/:id/wakeups" });
    if (!parsed) throw new Error("Could not load wakeups");
    return parsed;
  }

  async listIssueWakeupSummaries(): Promise<IssueWakeupSummaryRow[]> {
    const raw = await this.fetch<unknown>("/api/issue-wakeup-summaries");
    const parsed = parseWithFallback<IssueWakeupSummaryRow[] | null>(raw, IssueWakeupSummaryRowSchema.array(), null, { endpoint: "GET /api/issue-wakeup-summaries" });
    if (!parsed) throw new Error("Could not load wakeup summaries");
    return parsed;
  }

  async listIssueWaitingSummaries(): Promise<IssueWaitingSummaryRow[] | null> {
    try {
      const raw = await this.fetch<unknown>("/api/issue-waiting-summaries");
      const parsed = parseWithFallback<IssueWaitingSummaryRow[] | null>(raw, IssueWaitingSummaryRowSchema.array(), null, { endpoint: "GET /api/issue-waiting-summaries" });
      if (!parsed) throw new Error("Could not load waiting summaries");
      return parsed;
    } catch (err) {
      // Rolling-deploy compatibility: older servers do not expose this route yet.
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    }
  }

  async enableIssueWakeup(issueId: string, wakeupId: string, input: { revision: number; at?: string; rearm?: boolean }): Promise<void> {
    await this.fetch(`/api/issues/${encodeURIComponent(issueId)}/wakeups/${encodeURIComponent(wakeupId)}/enable`, { method: "POST", body: JSON.stringify(input) });
  }

  /** Undoes a cancel the person just made; the server refuses it later on. */
  async restoreIssueWakeup(issueId: string, wakeupId: string, input: { revision: number }): Promise<void> {
    await this.fetch(`/api/issues/${encodeURIComponent(issueId)}/wakeups/${encodeURIComponent(wakeupId)}/restore`, { method: "POST", body: JSON.stringify(input) });
  }

  async editIssueWakeupInstruction(issueId: string, wakeupId: string, input: { instruction: string; expected_instruction: string; revision: number }): Promise<void> {
    await this.fetch(`/api/issues/${encodeURIComponent(issueId)}/wakeups/${encodeURIComponent(wakeupId)}/instruction`, { method: "PATCH", body: JSON.stringify(input) });
  }

  async createIssueWakeup(issueId: string, input: IssueWakeupInput): Promise<void> {
    await this.fetch(`/api/issues/${encodeURIComponent(issueId)}/wakeups`, { method: "POST", body: JSON.stringify(input) });
  }

  async listIssueSystemWakeups(issueId: string): Promise<SystemWakeup[]> {
    const raw = await this.fetch<unknown>(`/api/issues/${encodeURIComponent(issueId)}/system-wakeups`);
    const parsed = parseWithFallback<SystemWakeup[] | null>(raw, SystemWakeupSchema.array(), null, { endpoint: "GET /api/issues/:id/system-wakeups" });
    if (!parsed) throw new Error("Could not load system wakeups");
    return parsed;
  }

  async listIssueWakeupRuns(issueId: string, wakeupId: string): Promise<WakeupRun[]> {
    const raw = await this.fetch<unknown>(`/api/issues/${encodeURIComponent(issueId)}/wakeups/${encodeURIComponent(wakeupId)}/runs`);
    const parsed = parseWithFallback<WakeupRun[] | null>(raw, WakeupRunSchema.array(), null, { endpoint: "GET /api/issues/:id/wakeups/:wakeupId/runs" });
    if (!parsed) throw new Error("Could not load wakeup runs");
    return parsed;
  }

  async listPausedWakeups(): Promise<PausedWakeup[]> {
    const raw = await this.fetch<unknown>("/api/issue-wakeup-paused");
    return parseWithFallback<PausedWakeup[]>(raw, PausedWakeupSchema.array(), [], { endpoint: "GET /api/issue-wakeup-paused" });
  }

  async triggerIssueWakeup(issueId: string, wakeupId: string): Promise<void> {
    await this.fetch(`/api/issues/${encodeURIComponent(issueId)}/wakeups/${encodeURIComponent(wakeupId)}/trigger`, { method: "POST" });
  }

  async deleteIssueWakeup(issueId: string, wakeupId: string): Promise<void> {
    await this.fetch(`/api/issues/${encodeURIComponent(issueId)}/wakeups/${encodeURIComponent(wakeupId)}`, { method: "DELETE" });
  }

  async updateIssueSystemWakeup(issueId: string, rule: SystemWakeup["rule"], input: SystemWakeupInput): Promise<void> {
    await this.fetch(`/api/issues/${encodeURIComponent(issueId)}/system-wakeups/${encodeURIComponent(rule)}`, { method: "PUT", body: JSON.stringify(input) });
  }

  async listWorkspaceSystemWakeups(): Promise<WorkspaceSystemWakeup[]> {
    const raw = await this.fetch<unknown>("/api/system-wakeups");
    const parsed = parseWithFallback<WorkspaceSystemWakeup[] | null>(raw, WorkspaceSystemWakeupSchema.array(), null, { endpoint: "GET /api/system-wakeups" });
    if (!parsed) throw new Error("Could not load system wakeups");
    return parsed;
  }

  async updateWorkspaceSystemWakeup(rule: WorkspaceSystemWakeup["rule"], input: SystemWakeupInput): Promise<void> {
    await this.fetch(`/api/system-wakeups/${encodeURIComponent(rule)}`, { method: "PUT", body: JSON.stringify(input) });
  }

  async disableIssueWakeup(issueId: string, wakeupId: string): Promise<void> {
    await this.fetch(`/api/issues/${encodeURIComponent(issueId)}/wakeups/${encodeURIComponent(wakeupId)}/disable`, { method: "POST" });
  }

  // `workspace` pins the read to the workspace its cache entry belongs to, so a
  // request issued or retried after a workspace switch cannot be answered by
  // another workspace.
  async getIssue(
    id: string,
    options?: { signal?: AbortSignal; workspace?: WorkspaceScope },
  ): Promise<Issue> {
    const raw = await this.fetch<unknown>(`/api/issues/${encodeURIComponent(id)}?include=sub_issue_layout`, {
      signal: options?.signal,
      headers: workspaceHeader(options?.workspace),
    });
    const issue = parseWithFallback<Issue | null>(raw, IssueSchema, null, {
      endpoint: "GET /api/issues/:id",
    });
    if (!issue) {
      // parseWithFallback already logged the zod issues + raw payload.
      throw new Error("GET /api/issues/:id returned a malformed issue");
    }
    return issue;
  }

  async createIssue(
    data: CreateIssueRequest,
    workspaceSlug?: string,
  ): Promise<Issue> {
    const requestedProperties = requestedIssueCreateProperties(data);
    if (requestedProperties) {
      const config = await this.getConfig();
      if (config.issue_create_properties_supported !== true) {
        throw new Error(
          "This server version does not support atomic custom properties on issue creation. Update the server before creating this issue.",
        );
      }
    }
    // Parse through a schema (not a raw cast): the create modal keys its
    // label-attach compatibility fallback off `labels` being absent vs a
    // validated Label[], so an unvalidated wrong shape must not slip through.
    // Unlike list endpoints, a create that returns an unusable body is a
    // FAILED mutation, not a safe-empty read: fall back to null and reject so
    // the modal keeps the draft and shows a failure toast instead of a blank
    // "created" card pointing at an empty issue id. parseWithFallback already
    // logged the schema issues + raw payload; the empty message lets the modal
    // render its localized "failed to create" toast.
    const raw = await this.fetch<unknown>("/api/issues", {
      method: "POST",
      headers: workspaceHeader(workspaceSlug),
      body: JSON.stringify(data),
    });
    const issue = parseWithFallback<Issue | null>(raw, CreateIssueResponseSchema, null, {
      endpoint: "POST /api/issues",
    });
    if (!issue) {
      throw new Error();
    }
    assertIssueCreatePropertiesSnapshot(requestedProperties, issue);
    return issue;
  }

  async quickCreateIssue(data: {
    agent_id?: string;
    squad_id?: string;
    prompt: string;
    priority?: IssuePriority;
    due_date?: string;
    project_id?: string | null;
    parent_issue_id?: string | null;
    attachment_ids?: string[];
  }): Promise<{ task_id: string; runtime_config_hint?: RuntimeConfigHint }> {
    const raw = await this.fetch<unknown>("/api/issues/quick-create", {
      method: "POST",
      body: JSON.stringify(data),
    });
    const response = parseWithFallback(raw, z.object({
      task_id: z.string().min(1),
      runtime_config_hint: RuntimeConfigHintSchema.optional().catch(undefined),
    }), null, { endpoint: "POST /api/issues/quick-create" });
    if (!response) throw new Error("Invalid quick-create response");
    return response;
  }

  async getCommentSubIssuePreview(anchorCommentId: string): Promise<SourceContextPreview> {
    const raw = await this.fetch<unknown>(`/api/comments/${anchorCommentId}/sub-issue-preview`);
    const preview = parseWithFallback<SourceContextPreview | null>(
      raw,
      SourceContextPreviewSchema,
      null,
      { endpoint: "GET /api/comments/:id/sub-issue-preview" },
    );
    if (!preview) throw new Error("Invalid source context preview response");
    return preview;
  }

  async createCommentSubIssue(
    anchorCommentId: string,
    data: CreateCommentSubIssueManualRequest,
  ): Promise<Issue>;
  async createCommentSubIssue(
    anchorCommentId: string,
    data: CreateCommentSubIssueAgentRequest,
  ): Promise<{ task_id: string }>;
  async createCommentSubIssue(
    anchorCommentId: string,
    data: CreateCommentSubIssueRequest,
  ): Promise<Issue | { task_id: string }> {
    try {
      const requestedProperties =
        data.mode === "manual" ? requestedIssueCreateProperties(data.issue) : undefined;
      if (requestedProperties) {
        const config = await this.getConfig();
        if (config.issue_create_properties_supported !== true) {
          throw new Error(
            "This server version does not support atomic custom properties on issue creation. Update the server before creating this issue.",
          );
        }
      }
      const raw = await this.fetch<unknown>(`/api/comments/${anchorCommentId}/sub-issues`, {
        method: "POST",
        body: JSON.stringify(data),
      });
      if (data.mode === "manual") {
        const issue = parseWithFallback<Issue | null>(raw, CreateIssueResponseSchema, null, {
          endpoint: "POST /api/comments/:id/sub-issues (manual)",
        });
        if (!issue) throw new Error("Invalid sub-issue response");
        assertIssueCreatePropertiesSnapshot(requestedProperties, issue);
        return issue;
      }
      const task = parseWithFallback<{ task_id: string } | null>(
        raw,
        CommentSubIssueTaskResponseSchema,
        null,
        { endpoint: "POST /api/comments/:id/sub-issues (agent)" },
      );
      if (!task) throw new Error("Invalid quick-create response");
      return task;
    } catch (error) {
      if (error instanceof ApiError && (error.status === 404 || error.status === 405)) {
        throw new ApiError(
          "Source-context sub-issues require a newer server",
          error.status,
          error.statusText,
          { code: "source_context_server_unsupported" },
        );
      }
      throw error;
    }
  }

  async createFeedback(data: {
    message: string;
    url?: string;
    workspace_id?: string;
    kind?: FeedbackKind;
    context?: FeedbackContext;
  }): Promise<CreateFeedbackResponse> {
    const raw = await this.fetch<unknown>("/api/feedback", {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, CreateFeedbackResponseSchema, EMPTY_CREATE_FEEDBACK_RESPONSE, {
      endpoint: "POST /api/feedback",
    });
  }

  async upsertClientUsage(data: ClientUsageRequest): Promise<void> {
    await this.fetch("/api/client-usage", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async listRecentDesktopClients(): Promise<RecentDesktopClientsResponse> {
    const raw = await this.fetch<unknown>("/api/me/desktop-clients");
    return parseWithFallback<RecentDesktopClientsResponse>(
      raw,
      RecentDesktopClientsResponseSchema,
      { clients: [] },
      { endpoint: "GET /api/me/desktop-clients" },
    );
  }

  async updateIssue(id: string, data: UpdateIssueRequest): Promise<Issue> {
    return this.fetch(`/api/issues/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async moveIssue(id: string, data: MoveIssueRequest): Promise<Issue> {
    return this.fetch(`/api/issues/${id}/move`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async listIssueDuplicates(id: string): Promise<IssueDuplicates> {
    const raw = await this.fetch<unknown>(`/api/issues/${id}/duplicates`);
    return parseWithFallback(
      raw,
      IssueDuplicatesResponseSchema,
      { duplicate_of: null, duplicates: [] },
      { endpoint: "GET /api/issues/:id/duplicates" },
    );
  }

  async listChildIssues(id: string): Promise<{ issues: Issue[] }> {
    const raw = await this.fetch<unknown>(`/api/issues/${id}/children`);
    return parseWithFallback(raw, ChildIssuesResponseSchema, { issues: [] }, {
      endpoint: "GET /api/issues/:id/children",
    });
  }

  async getIssueTree(
    id: string,
    options?: { signal?: AbortSignal },
  ): Promise<IssueTreeResponse> {
    const raw = await this.fetch<unknown>(
      `/api/issues/${encodeURIComponent(id)}/tree`,
      options?.signal ? { signal: options.signal } : undefined,
    );
    const tree = parseWithFallback<IssueTreeResponse | null>(
      raw,
      IssueTreeResponseSchema,
      null,
      {
        endpoint: "GET /api/issues/:id/tree",
      },
    );
    if (!tree) {
      throw new Error("GET /api/issues/:id/tree returned a malformed response");
    }
    return tree;
  }

  /** Batched variant — returns children for multiple parents in one request.
   *  Avoids an N-request fan-out in Swimlane (one per visible parent lane).
   *  parentIds must be non-empty; pass a sorted, deduplicated list so the
   *  React Query cache key is stable across renders. */
  async listChildrenByParents(parentIds: string[]): Promise<{ issues: Issue[] }> {
    const raw = await this.fetch<unknown>(
      `/api/issues/children?parent_ids=${parentIds.join(",")}`,
    );
    return parseWithFallback(raw, ChildIssuesResponseSchema, { issues: [] }, {
      endpoint: "GET /api/issues/children",
    });
  }

  async getChildIssueProgress(): Promise<{
    progress: { parent_issue_id: string; total: number; done: number }[];
  }> {
    const raw = await this.fetch<unknown>("/api/issues/child-progress");
    return parseWithFallback(
      raw,
      ChildIssueProgressResponseSchema,
      { progress: [] },
      { endpoint: "GET /api/issues/child-progress" },
    );
  }

  async deleteIssue(id: string): Promise<void> {
    await this.fetch(`/api/issues/${id}`, { method: "DELETE" });
  }

  async batchUpdateIssues(
    issueIds: string[],
    updates: UpdateIssueRequest,
    ops: { labels?: BatchIssueLabelOps; properties?: BatchIssuePropertyOps } = {},
  ): Promise<BatchUpdateIssuesResponse> {
    const raw = await this.fetch<unknown>("/api/issues/batch-update", {
      method: "POST",
      body: JSON.stringify({ issue_ids: issueIds, updates, ...ops }),
    });
    const response = parseWithFallback(raw, BatchUpdateIssuesResponseSchema, UNCONFIRMED_BATCH_UPDATE, {
      endpoint: "POST /api/issues/batch-update",
    });
    if (response.unconfirmed) return response;
    // Older servers ignore label and property operations and answer with a
    // bare count, which would read as success.
    if ((ops.labels || ops.properties) && !response.results) {
      throw new BatchOpsUnsupportedError();
    }
    return response;
  }

  async batchDeleteIssues(issueIds: string[]): Promise<{ deleted: number }> {
    return this.fetch("/api/issues/batch-delete", {
      method: "POST",
      body: JSON.stringify({ issue_ids: issueIds }),
    });
  }

  // Comments
  async listComments(issueId: string, options?: { thread: string }): Promise<Comment[]> {
    const query = options ? `?${new URLSearchParams({ thread: options.thread })}` : "";
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/comments${query}`);
    return parseWithFallback(raw, CommentsListSchema, [], {
      endpoint: "GET /api/issues/:id/comments",
    });
  }

  async createComment(
    issueId: string,
    content: string,
    type?: string,
    parentId?: string,
    attachmentIds?: string[],
    suppressAgentIds?: string[],
    steerTaskIds?: string[],
    /**
     * Optional Idempotency-Key (GH #12953 / #8221). Reused on retry so a
     * timed-out POST that already committed cannot create a duplicate.
     */
    idempotencyKey?: string,
    requesterRuntimeAgentIds?: string[],
    /** Pins a sticky "current task" continuation per agent to the run the member picked. */
    runtimeSourceTaskIds?: Record<string, string>,
  ): Promise<Comment> {
    const sourceTaskEntries = Object.entries(runtimeSourceTaskIds ?? {});
    return this.fetch(`/api/issues/${issueId}/comments`, {
      method: "POST",
      // Passed via headers (not extraHeaders): this.fetch overwrites
      // extraHeaders with Content-Type only.
      ...(idempotencyKey
        ? { headers: { "Idempotency-Key": idempotencyKey } }
        : {}),
      body: JSON.stringify({
        content,
        type: type ?? "comment",
        ...(parentId ? { parent_id: parentId } : {}),
        ...(attachmentIds?.length ? { attachment_ids: attachmentIds } : {}),
        ...(suppressAgentIds?.length ? { suppress_agent_ids: suppressAgentIds } : {}),
        ...(steerTaskIds?.length ? { steer_task_ids: steerTaskIds } : {}),
        ...(requesterRuntimeAgentIds?.length ? { runtime_originator_mode: "requester", runtime_originator_agent_ids: requesterRuntimeAgentIds } : {}),
        ...(sourceTaskEntries.length ? { runtime_source_task_ids: runtimeSourceTaskIds } : {}),
      }),
    });
  }

  async previewCommentTriggers(issueId: string, content: string, parentId?: string, editingCommentId?: string): Promise<CommentTriggerPreview> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/comments/trigger-preview`, {
      method: "POST",
      readOnly: true,
      body: JSON.stringify({
        content,
        ...(parentId ? { parent_id: parentId } : {}),
        ...(editingCommentId ? { editing_comment_id: editingCommentId } : {}),
      }),
    });
    return parseWithFallback(raw, CommentTriggerPreviewSchema, { agents: [] }, {
      endpoint: "POST /api/issues/:id/comments/trigger-preview",
    });
  }

  /** Dry-run the unified run-enqueue predicate for a prospective issue write
   *  (create / single assign / single status / batch). Returns the runs that
   *  would start; no side effect. The four entry points consult this instead
   *  of re-implementing the rule (MUL-3375). */
  async previewIssueTrigger(params: IssueTriggerPreviewParams): Promise<IssueTriggerPreview> {
    const raw = await this.fetch<unknown>("/api/issues/preview-trigger", {
      method: "POST",
      readOnly: true,
      body: JSON.stringify({
        ...(params.issueIds?.length ? { issue_ids: params.issueIds } : {}),
        ...(params.isCreate ? { is_create: true } : {}),
        ...(params.assigneeType ? { assignee_type: params.assigneeType } : {}),
        ...(params.assigneeId ? { assignee_id: params.assigneeId } : {}),
        ...(params.status ? { status: params.status } : {}),
      }),
    });
    return parseWithFallback(raw, IssueTriggerPreviewSchema, { triggers: [], total_count: 0 }, {
      endpoint: "POST /api/issues/preview-trigger",
    });
  }

  async listTimeline(issueId: string, options?: { signal?: AbortSignal }): Promise<TimelineEntry[]> {
    const raw = await this.fetch<unknown>(
      `/api/issues/${issueId}/timeline`,
      options,
    );
    return parseWithFallback(raw, TimelineEntriesSchema, EMPTY_TIMELINE_ENTRIES, {
      endpoint: "GET /api/issues/:id/timeline",
    });
  }

  /**
   * Answer an agent question card (MUL-7067). The server records the first
   * valid answer and posts it as the member's reply under the question; a
   * question that was already answered rejects with 409.
   */
  async answerCommentQuestion(
    commentId: string,
    answers: AgentQuestionAnswerItem[],
    note?: string,
    annotations?: AgentQuestionAnnotation[],
  ): Promise<{ question: Comment; answer: Comment; agent_started: boolean }> {
    const raw = await this.fetch<unknown>(`/api/comments/${commentId}/question-answer`, {
      method: "POST",
      body: JSON.stringify({ answers, ...(annotations?.length ? { annotations } : {}), ...(note ? { note } : {}) }),
    });
    return parseWithFallback(raw, AnswerCommentQuestionResponseSchema, EMPTY_ANSWER_COMMENT_QUESTION_RESPONSE, {
      endpoint: "POST /api/comments/:id/question-answer",
    });
  }

  /**
   * Dismiss an agent question card without answering it (MUL-11760). The
   * server answers with the question, now closed; nothing is posted and no
   * agent starts. A question that already closed rejects with 409.
   */
  async dismissCommentQuestion(commentId: string): Promise<Comment> {
    const raw = await this.fetch<unknown>(`/api/comments/${commentId}/question-dismiss`, { method: "POST" });
    return parseWithFallback(raw, CommentSchema, EMPTY_COMMENT, {
      endpoint: "POST /api/comments/:id/question-dismiss",
    });
  }

  async updateComment(commentId: string, content: string, attachmentIds?: string[], suppressAgentIds?: string[], contentBase?: string, expectedRevision?: number, requesterRuntimeAgentIds?: string[], runtimeSourceTaskIds?: Record<string, string>): Promise<Comment> {
    return this.fetch(`/api/comments/${commentId}`, {
      method: "PUT",
      body: JSON.stringify({
        content,
        attachment_ids: attachmentIds,
        ...(suppressAgentIds?.length ? { suppress_agent_ids: suppressAgentIds } : {}),
        ...(contentBase !== undefined ? { content_base: contentBase } : {}),
        ...(expectedRevision !== undefined ? { expected_revision: expectedRevision } : {}),
        ...(requesterRuntimeAgentIds?.length ? { runtime_originator_mode: "requester", runtime_originator_agent_ids: requesterRuntimeAgentIds } : {}),
        ...(runtimeSourceTaskIds && Object.keys(runtimeSourceTaskIds).length ? { runtime_source_task_ids: runtimeSourceTaskIds } : {}),
      }),
    });
  }

  /**
   * `keepReplies` calls the route only servers that keep a deleted comment's
   * replies expose (#8296): if the request reaches an older server it fails
   * instead of deleting the replies too. Pass it only when the server declared
   * `comment_delete_keep_replies_supported`.
   */
  async deleteComment(commentId: string, opts: { keepReplies?: boolean } = {}): Promise<void> {
    const path = opts.keepReplies === true
      ? `/api/comments/${commentId}/keep-replies`
      : `/api/comments/${commentId}`;
    await this.fetch(path, { method: "DELETE" });
  }

  async resolveComment(commentId: string): Promise<Comment> {
    return this.fetch(`/api/comments/${commentId}/resolve`, { method: "POST" });
  }

  async unresolveComment(commentId: string): Promise<Comment> {
    return this.fetch(`/api/comments/${commentId}/resolve`, { method: "DELETE" });
  }

  async pinComment(commentId: string): Promise<Comment> {
    return this.fetch(`/api/comments/${commentId}/pin`, { method: "POST" });
  }

  async unpinComment(commentId: string): Promise<Comment> {
    return this.fetch(`/api/comments/${commentId}/pin`, { method: "DELETE" });
  }

  async addReaction(commentId: string, emoji: string): Promise<Reaction> {
    return this.fetch(`/api/comments/${commentId}/reactions`, {
      method: "POST",
      body: JSON.stringify({ emoji }),
    });
  }

  async removeReaction(commentId: string, emoji: string): Promise<void> {
    await this.fetch(`/api/comments/${commentId}/reactions`, {
      method: "DELETE",
      body: JSON.stringify({ emoji }),
    });
  }

  async addIssueReaction(issueId: string, emoji: string): Promise<IssueReaction> {
    return this.fetch(`/api/issues/${issueId}/reactions`, {
      method: "POST",
      body: JSON.stringify({ emoji }),
    });
  }

  async removeIssueReaction(issueId: string, emoji: string): Promise<void> {
    await this.fetch(`/api/issues/${issueId}/reactions`, {
      method: "DELETE",
      body: JSON.stringify({ emoji }),
    });
  }

  // Subscribers
  async listIssueSubscribers(issueId: string): Promise<IssueSubscriber[]> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/subscribers`);
    return parseWithFallback(raw, SubscribersListSchema, [], {
      endpoint: "GET /api/issues/:id/subscribers",
    });
  }

  async subscribeToIssue(issueId: string, userId?: string, userType?: string): Promise<void> {
    const body: Record<string, string> = {};
    if (userId) body.user_id = userId;
    if (userType) body.user_type = userType;
    await this.fetch(`/api/issues/${issueId}/subscribe`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  async unsubscribeFromIssue(
    issueId: string,
    userId?: string,
    userType?: string,
  ): Promise<void> {
    await this.fetch(`/api/issues/${issueId}/unsubscribe`, {
      method: "POST",
      body: JSON.stringify(subscriberTarget(userId, userType)),
    });
  }

  /**
   * Leaves this issue and every descendant, and keeps future children of the
   * tree from re-subscribing the user — the escape hatch for an agent-built
   * tree that keeps growing (MUL-5483).
   *
   * Deliberately its own endpoint rather than a `subtree` flag on
   * `unsubscribeFromIssue`. Web/desktop staging ships on merge while the
   * backend is deployed by hand, so this client regularly runs against an
   * older server; one that predates the feature would ignore an unknown body
   * field, unsubscribe only the root, and still answer 200. A distinct path
   * 404s there, which surfaces as a failed mutation instead of a silent lie.
   */
  async unsubscribeFromIssueSubtree(
    issueId: string,
    userId?: string,
    userType?: string,
  ): Promise<void> {
    await this.fetch(`/api/issues/${issueId}/unsubscribe/subtree`, {
      method: "POST",
      body: JSON.stringify(subscriberTarget(userId, userType)),
    });
  }

  /**
   * Reverses the caller's own issue-only unsubscribe, restoring the
   * subscription with its original reason (or the project subscription that
   * covered it). Not a subscribe: that would make it a manual subscription.
   */
  async undoUnsubscribeFromIssue(issueId: string): Promise<void> {
    await this.fetch(`/api/issues/${issueId}/unsubscribe/undo`, { method: "POST" });
  }

  // Agents
  async listAgents(params?: { workspace_id?: string; include_archived?: boolean }): Promise<Agent[]> {
    const search = new URLSearchParams();
    if (params?.workspace_id) search.set("workspace_id", params.workspace_id);
    if (params?.include_archived) search.set("include_archived", "true");
    const raw = await this.fetch<unknown>(`/api/agents?${search}`, {
      headers: { "X-Client-Capabilities": AGENT_LIST_SUMMARY_CAPABILITY },
    });
    return parseWithFallback(raw, AgentListSchema, [], { endpoint: "GET /api/agents" });
  }

  /**
   * Agents `listAgents` leaves out for this caller but that appear in content
   * they can read. For display only: they cannot be opened, assigned or
   * mentioned. Null when the server predates the endpoint.
   */
  async listAgentNames(): Promise<AgentName[] | null> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>("/api/agent-names");
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    }
    return parseWithFallback<AgentName[]>(raw, AgentNameListSchema, [], {
      endpoint: "GET /api/agent-names",
    });
  }

  async getAgent(id: string): Promise<AgentDetail> {
    const raw = await this.fetch<unknown>(`/api/agents/${id}`);
    return this.parseAgentResponse(raw, "GET /api/agents/{id}");
  }

  async suggestAgentAvatar(): Promise<string | null> {
    const path = "/api/agent-avatars/suggestion";
    try {
      const raw = await this.fetch<unknown>(path);
      return parseWithFallback<{ avatar_url: string } | null>(
        raw,
        AgentAvatarSuggestionSchema,
        null,
        { endpoint: path },
      )?.avatar_url ?? null;
    } catch (err) {
      // Older servers still assign their own default on create.
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    }
  }

  async createAgent(data: CreateAgentRequest): Promise<AgentDetail> {
    assertAgentConversationStartersWriteSupported(data);
    const raw = await this.fetch<unknown>("/api/agents", {
      method: "POST",
      body: JSON.stringify(data),
    });
    return this.parseAgentResponse(raw, "POST /api/agents");
  }

  /**
   * Provisions the workspace's built-in Chief of Staff, or returns the
   * existing one.
   *
   * Only a runtime and a language are sent: name, description, avatar,
   * permissions, and the system instruction layer are server constants, so a
   * client cannot mint an agent that would claim them. The server is also the
   * idempotency boundary — calling twice yields the same agent.
   */
  async createMikaAgent(
    data: {
      runtime_id: string;
      language: "en" | "zh" | "ko" | "ja";
      /** Empty means "whatever the runtime defaults to". */
      model?: string;
      /** Label for the onboarding conversation, used only if this call is the
       *  one that creates it. The session's identity is the member and Mika,
       *  never this string — it is localized. */
      session_title?: string;
    },
    workspaceSlug?: string,
  ): Promise<MikaBootstrapResponse> {
    return this.fetch("/api/agents/mika", {
      method: "POST",
      headers: workspaceHeader(workspaceSlug),
      body: JSON.stringify(data),
    });
  }

  async createAgentBuilderSession(data: {
    runtime_id: string;
    model?: string;
  }): Promise<AgentBuilderSession> {
    const raw = await this.fetch<unknown>("/api/agent-builder/sessions", {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(
      raw,
      AgentBuilderSessionSchema,
      EMPTY_AGENT_BUILDER_SESSION,
      { endpoint: "POST /api/agent-builder/sessions" },
    );
  }

  /**
   * The caller's unfinished agent-creation conversations.
   *
   * Builder sessions are hidden from every chat list (their carrier agent is
   * `kind = 'system'`), so this is the only route back to one. A 404 means the
   * backend predates the endpoint: degrade to "no drafts" instead of erroring
   * the Agents page, exactly as listChatDraftRestores does.
   */
  async listAgentBuilderSessions(): Promise<AgentBuilderSessionSummary[]> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>("/api/agent-builder/sessions");
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return [];
      throw err;
    }
    return parseWithFallback(
      raw,
      AgentBuilderSessionListSchema,
      EMPTY_AGENT_BUILDER_SESSION_LIST,
      { endpoint: "GET /api/agent-builder/sessions" },
    ).sessions;
  }

  /**
   * Stores the configuration a creation conversation has arrived at, including
   * edits the user typed but has not sent. Whole-object last-write-wins: one
   * conversation has one editor, so a field-level merge could only reconstruct
   * a state nobody saw. Read back through `listAgentBuilderSessions`.
   */
  async saveAgentBuilderDraft(
    sessionId: string,
    draft: StoredAgentDraft,
  ): Promise<void> {
    await this.fetch(`/api/agent-builder/sessions/${sessionId}/draft`, {
      method: "PUT",
      body: JSON.stringify({ draft }),
    });
  }

  /** Rebinds a live builder conversation to another runtime. Callers must not
   *  show the new runtime as selected until this resolves — the whole point is
   *  that the UI's runtime and the executing runtime agree.
   *
   *  A non-2xx throws before we get here and nothing was committed. Reaching the
   *  parse means the server bound `data.runtime_id`, so that is the fallback for
   *  an unparseable body — see agentBuilderRuntimeSwitchFallback. */
  async switchAgentBuilderRuntime(
    sessionId: string,
    data: { runtime_id: string },
  ): Promise<AgentBuilderRuntimeSwitch> {
    const raw = await this.fetch<unknown>(
      `/api/agent-builder/sessions/${sessionId}/runtime`,
      { method: "PATCH", body: JSON.stringify(data) },
    );
    return parseWithFallback(
      raw,
      AgentBuilderRuntimeSwitchSchema,
      agentBuilderRuntimeSwitchFallback(data.runtime_id),
      { endpoint: "PATCH /api/agent-builder/sessions/{id}/runtime" },
    );
  }

  async updateAgent(id: string, data: UpdateAgentRequest): Promise<AgentDetail> {
    assertAgentConversationStartersWriteSupported(data);
    const raw = await this.fetch<unknown>(`/api/agents/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
    return this.parseAgentResponse(raw, "PUT /api/agents/{id}");
  }

  private parseAgentResponse(raw: unknown, endpoint: string): AgentDetail {
    const agent = parseWithFallback(raw, AgentDetailSchema, null, { endpoint });
    if (!agent) throw new Error("Invalid agent response");
    return agent;
  }

  /** The current user's recently used agents in one workspace. */
  async getRecentAgentSelections(
    workspaceId: string,
  ): Promise<RecentAgentSelectionResponse> {
    const raw = await this.fetch<unknown>("/api/agents/recent", {
      headers: workspaceHeader({ workspaceId }),
    });
    return parseWithFallback(
      raw,
      RecentAgentSelectionResponseSchema,
      EMPTY_RECENT_AGENT_SELECTION_RESPONSE,
      { endpoint: "GET /api/agents/recent" },
    );
  }

  /** Records an agent as just used and returns the updated recent list. */
  async recordRecentAgentSelection(
    agentId: string,
    workspaceId: string,
  ): Promise<RecentAgentSelectionResponse> {
    const raw = await this.fetch<unknown>("/api/agents/recent", {
      method: "POST",
      headers: workspaceHeader({ workspaceId }),
      body: JSON.stringify({ agent_id: agentId }),
    });
    return parseWithFallback(
      raw,
      RecentAgentSelectionResponseSchema,
      EMPTY_RECENT_AGENT_SELECTION_RESPONSE,
      { endpoint: "POST /api/agents/recent" },
    );
  }

  /** The caller's resolved (current) runtime configuration for one agent. */
  async getAgentRuntimeCurrentConfig(
    id: string,
  ): Promise<AgentRuntimeConfigSummary> {
    const raw = await this.fetch<unknown>(
      `/api/agents/${id}/runtime-config/current`,
    );
    return parseWithFallback(
      raw,
      AgentRuntimeConfigSummarySchema,
      MALFORMED_AGENT_RUNTIME_CONFIG_SUMMARY,
      { endpoint: "GET /api/agents/{id}/runtime-config/current" },
    );
  }

  /** Saves the caller's personal runtime configuration for one agent. */
  async updateAgentRuntimeCurrentConfig(
    id: string,
    data: UpdateAgentRuntimeCurrentConfigRequest,
  ): Promise<AgentRuntimeConfigSummary> {
    const raw = await this.fetch<unknown>(
      `/api/agents/${id}/runtime-config/current`,
      {
        method: "PUT",
        body: JSON.stringify(data),
      },
    );
    return parseWithFallback(
      raw,
      AgentRuntimeConfigSummarySchema,
      MALFORMED_AGENT_RUNTIME_CONFIG_SUMMARY,
      { endpoint: "PUT /api/agents/{id}/runtime-config/current" },
    );
  }

  /** Marks the caller's personal-config migration notice as seen. */
  async markAgentRuntimeConfigNoticeSeen(
    id: string,
  ): Promise<AgentRuntimeConfigSummary> {
    const raw = await this.fetch<unknown>(
      `/api/agents/${id}/runtime-config/notice-seen`,
      { method: "POST" },
    );
    return parseWithFallback(
      raw,
      AgentRuntimeConfigSummarySchema,
      MALFORMED_AGENT_RUNTIME_CONFIG_SUMMARY,
      { endpoint: "POST /api/agents/{id}/runtime-config/notice-seen" },
    );
  }

  /** Gets the caller's workspace-scoped preferred runtime configuration. */
  async getUserRuntimePreference(): Promise<UserRuntimePreference> {
    const raw = await this.fetch<unknown>("/api/runtime-preferences");
    return parseWithFallback(
      raw,
      UserRuntimePreferenceSchema,
      MALFORMED_USER_RUNTIME_PREFERENCE,
      { endpoint: "GET /api/runtime-preferences" },
    );
  }

  /** Partially updates the caller's workspace-scoped preferred runtime configuration. */
  async updateUserRuntimePreference(
    data: UpdateUserRuntimePreferenceRequest,
  ): Promise<UserRuntimePreference> {
    const raw = await this.fetch<unknown>("/api/runtime-preferences", {
      method: "PUT",
      body: JSON.stringify(data),
    });
    return parseWithFallback(
      raw,
      UserRuntimePreferenceSchema,
      MALFORMED_USER_RUNTIME_PREFERENCE,
      { endpoint: "PUT /api/runtime-preferences" },
    );
  }

  /** Resets the caller's workspace-scoped preferred runtime configuration. */
  async resetUserRuntimePreference(): Promise<UserRuntimePreference> {
    const raw = await this.fetch<unknown>("/api/runtime-preferences", {
      method: "DELETE",
    });
    return parseWithFallback(
      raw,
      UserRuntimePreferenceSchema,
      MALFORMED_USER_RUNTIME_PREFERENCE,
      { endpoint: "DELETE /api/runtime-preferences" },
    );
  }

  /** Previews or applies one uniform configuration to eligible agents. */
  async migrateAgentsToRuntime(
    runtimeId: string,
    data: MigrateAgentsToRuntimeRequest,
  ): Promise<MigrateAgentsToRuntimeResponse> {
    const raw = await this.fetch<unknown>(
      `/api/runtimes/${runtimeId}/migrate-agents`,
      {
        method: "POST",
        body: JSON.stringify({
          agent_ids: data.agentIds,
          dry_run: data.dryRun,
          model: data.model,
          thinking_level: data.thinkingLevel,
          service_tier: data.serviceTier,
          max_concurrent_tasks: data.maxConcurrentTasks,
          ...(data.runtimeConfig === undefined
            ? {}
            : { runtime_config: data.runtimeConfig }),
        }),
      },
    );
    return parseWithFallback(
      raw,
      MigrateAgentsToRuntimeResponseSchema,
      MALFORMED_MIGRATE_AGENTS_TO_RUNTIME_RESPONSE,
      { endpoint: "POST /api/runtimes/{id}/migrate-agents" },
    );
  }

  async archiveAgent(id: string): Promise<AgentDetail> {
    return this.fetch(`/api/agents/${id}/archive`, { method: "POST" });
  }

  /**
   * Returns the plaintext `custom_env` map for an agent. Admits the
   * agent's owner or a workspace owner/admin (MUL-5438); calls from
   * agent-actor sessions get a 403. Every successful call writes an
   * `agent_env_revealed` activity_log row server-side. MUL-2600.
   */
  async getAgentEnv(id: string): Promise<AgentEnvResponse> {
    return this.fetch(`/api/agents/${id}/env`);
  }

  /**
   * Replaces an agent's `custom_env` wholesale. Values equal to
   * `"****"` are preserved server-side (the **** guard) so a partial
   * UI edit doesn't overwrite real secrets with the masked
   * placeholder. Admits the agent's owner or a workspace owner/admin
   * (MUL-5438); agent actors get a 403. Every successful call writes an
   * `agent_env_updated` activity_log row. MUL-2600.
   */
  async updateAgentEnv(id: string, data: UpdateAgentEnvRequest): Promise<AgentEnvResponse> {
    return this.fetch(`/api/agents/${id}/env`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  /**
   * Sets or removes the same env keys on many agents (MUL-7653). The server
   * merges per agent, skips agents the caller cannot manage, and never
   * returns values; `dry_run` reports the outcome without writing.
   */
  async batchUpdateAgentEnv(data: BatchUpdateAgentEnvRequest): Promise<BatchUpdateAgentEnvResponse> {
    const raw = await this.fetch<unknown>("/api/agents/env/batch", {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, BatchUpdateAgentEnvResponseSchema, UNCONFIRMED_BATCH_AGENT_ENV, {
      endpoint: "POST /api/agents/env/batch",
    });
  }

  async restoreAgent(id: string): Promise<AgentDetail> {
    return this.fetch(`/api/agents/${id}/restore`, { method: "POST" });
  }

  // Bulk-cancel every active task (queued/dispatched/running) for the agent.
  // Permission: agent owner or workspace admin/owner. Server returns the
  // count of cancelled rows; broadcasts task:cancelled for each so other
  // surfaces can clear their live cards.
  async cancelAgentTasks(id: string): Promise<{ cancelled: number }> {
    return this.fetch(`/api/agents/${id}/cancel-tasks`, { method: "POST" });
  }

  async listQoderEnvironments(wsId: string, token: string, baseUrl: string, signal?: AbortSignal) {
    return parseQoderCatalog(await this.fetch(`/api/workspaces/${wsId}/qoder/environments`, { method: "POST", readOnly: true, body: JSON.stringify({ qoder_token: token, base_url: baseUrl }), signal }));
  }
  async listQoderAgents(wsId: string) {
    return parseQoderCatalog(await this.fetch(`/api/workspaces/${wsId}/qoder/agents`));
  }
  async stopQoderConnection(wsId: string) {
    return parseQoderConnection(await this.fetch(`/api/workspaces/${wsId}/qoder/stop`, { method: "POST" }));
  }
  // Refuses with 409 `runtime_delete_plan_changed` and the current
  // `active_agents` when the confirmed list no longer matches.
  async disconnectQoderConnection(wsId: string, expectedActiveAgentIds: string[]) {
    return parseQoderConnection(await this.fetch(`/api/workspaces/${wsId}/qoder`, { method: "DELETE", body: JSON.stringify({ expected_active_agent_ids: expectedActiveAgentIds }) }));
  }
  async getQoderConnection(wsId: string) {
    return parseQoderConnection(await this.fetch(`/api/workspaces/${wsId}/qoder`));
  }
  // Saving keeps a paused connection paused; use resumeQoderConnection to run again.
  async saveQoderConnection(wsId: string, input: QoderInput) {
    return parseQoderConnection(await this.fetch(`/api/workspaces/${wsId}/qoder`, { method: "PUT", body: JSON.stringify({ name: input.name, base_url: input.baseUrl, environment_id: input.environmentId, qoder_token: input.qoderToken, github_tokens: input.githubTokens, max_concurrency: input.maxConcurrency, run_timeout_minutes: input.runTimeoutMinutes }) }));
  }
  async resumeQoderConnection(wsId: string, input: QoderInput) {
    return parseQoderConnection(await this.fetch(`/api/workspaces/${wsId}/qoder/resume`, { method: "POST", body: JSON.stringify({ name: input.name, base_url: input.baseUrl, environment_id: input.environmentId, qoder_token: input.qoderToken, github_tokens: input.githubTokens, max_concurrency: input.maxConcurrency, run_timeout_minutes: input.runTimeoutMinutes }) }));
  }
  async checkQoderConnection(wsId: string, input: QoderInput): Promise<void> {
    await this.fetch(`/api/workspaces/${wsId}/qoder/check`, { method: "POST", body: JSON.stringify({ name: input.name, base_url: input.baseUrl, environment_id: input.environmentId, qoder_token: input.qoderToken, github_tokens: input.githubTokens, max_concurrency: input.maxConcurrency, run_timeout_minutes: input.runTimeoutMinutes }) });
  }

  async listRuntimes(
    params?: { workspace_id?: string; owner?: "me" },
    workspaceSlug?: string,
  ): Promise<AgentRuntime[]> {
    const search = new URLSearchParams();
    if (params?.workspace_id) search.set("workspace_id", params.workspace_id);
    if (params?.owner) search.set("owner", params.owner);
    // workspace_id alone is not enough: the server resolves the workspace from
    // the slug header first, so a caller listing another workspace's runtimes
    // must override the header too.
    const raw = await this.fetch<unknown>(`/api/runtimes?${search}`, {
      headers: workspaceHeader(workspaceSlug),
    });
    return parseWithFallback(raw, AgentRuntimeSchema.array(), [], { endpoint: "listRuntimes" });
  }

  // Cloud Billing — proxies to multica-cloud /api/v1/billing/*. The
  // multica-api server stamps X-User-ID and forwards bytes; everything
  // here is upstream-shaped. See packages/core/types/billing.ts for the
  // response field documentation.

  async getCloudBillingBalance(): Promise<BillingBalance> {
    const raw = await this.fetch<unknown>("/api/cloud-billing/balance");
    return parseWithFallback(raw, BillingBalanceSchema, EMPTY_BILLING_BALANCE, {
      endpoint: "GET /api/cloud-billing/balance",
    });
  }

  async listCloudBillingTransactions(
    params?: { page?: number; page_size?: number },
  ): Promise<BillingTransactionsPage> {
    const search = new URLSearchParams();
    if (params?.page !== undefined) search.set("page", String(params.page));
    if (params?.page_size !== undefined) search.set("page_size", String(params.page_size));
    const query = search.toString();
    const raw = await this.fetch<unknown>(
      `/api/cloud-billing/transactions${query ? `?${query}` : ""}`,
    );
    return parseWithFallback(
      raw,
      BillingTransactionsPageSchema,
      EMPTY_BILLING_TRANSACTIONS_PAGE,
      { endpoint: "GET /api/cloud-billing/transactions" },
    );
  }

  async listCloudBillingBatches(
    params?: { page?: number; page_size?: number },
  ): Promise<BillingBatchesPage> {
    const search = new URLSearchParams();
    if (params?.page !== undefined) search.set("page", String(params.page));
    if (params?.page_size !== undefined) search.set("page_size", String(params.page_size));
    const query = search.toString();
    const raw = await this.fetch<unknown>(
      `/api/cloud-billing/batches${query ? `?${query}` : ""}`,
    );
    return parseWithFallback(
      raw,
      BillingBatchesPageSchema,
      EMPTY_BILLING_BATCHES_PAGE,
      { endpoint: "GET /api/cloud-billing/batches" },
    );
  }

  async listCloudBillingTopups(
    params?: { page?: number; page_size?: number },
  ): Promise<BillingTopupsPage> {
    const search = new URLSearchParams();
    if (params?.page !== undefined) search.set("page", String(params.page));
    if (params?.page_size !== undefined) search.set("page_size", String(params.page_size));
    const query = search.toString();
    const raw = await this.fetch<unknown>(
      `/api/cloud-billing/topups${query ? `?${query}` : ""}`,
    );
    return parseWithFallback(
      raw,
      BillingTopupsPageSchema,
      EMPTY_BILLING_TOPUPS_PAGE,
      { endpoint: "GET /api/cloud-billing/topups" },
    );
  }

  async listCloudBillingPriceTiers(): Promise<BillingPriceTier[]> {
    const raw = await this.fetch<unknown>("/api/cloud-billing/price-tiers");
    return parseWithFallback(
      raw,
      BillingPriceTierListSchema,
      EMPTY_BILLING_PRICE_TIER_LIST,
      { endpoint: "GET /api/cloud-billing/price-tiers" },
    );
  }

  async createCloudBillingCheckoutSession(
    data: CreateBillingCheckoutSessionRequest,
  ): Promise<CreateBillingCheckoutSessionResponse> {
    const res = await this.fetchRaw("/api/cloud-billing/checkout-sessions", {
      method: "POST",
      body: JSON.stringify(data),
      extraHeaders: { "Content-Type": "application/json" },
    });
    const raw = (await res.json()) as unknown;
    return parseWithFallback(
      raw,
      CreateBillingCheckoutSessionResponseSchema,
      EMPTY_CREATE_BILLING_CHECKOUT_SESSION_RESPONSE,
      { endpoint: "POST /api/cloud-billing/checkout-sessions" },
    );
  }

  async getCloudBillingCheckoutSession(
    sessionId: string,
  ): Promise<BillingCheckoutSessionStatus> {
    // Stripe session ids are `cs_<base62>` so they're URL-safe by
    // construction; encodeURIComponent is paranoia for the case where a
    // future Stripe format change adds a non-alphanumeric character. The
    // server has its own allow-list rejection for unsafe ids.
    const raw = await this.fetch<unknown>(
      `/api/cloud-billing/checkout-sessions/${encodeURIComponent(sessionId)}`,
    );
    return parseWithFallback(
      raw,
      BillingCheckoutSessionStatusSchema,
      EMPTY_BILLING_CHECKOUT_SESSION_STATUS,
      { endpoint: "GET /api/cloud-billing/checkout-sessions/{sessionId}" },
    );
  }

  async createCloudBillingPortalSession(): Promise<CreateBillingPortalSessionResponse> {
    const res = await this.fetchRaw("/api/cloud-billing/portal-sessions", {
      method: "POST",
      // Body is intentionally absent — the upstream endpoint requires no
      // payload today. fetchRaw with no body skips the Content-Type
      // default; that's fine because there's nothing to declare.
    });
    const raw = (await res.json()) as unknown;
    return parseWithFallback(
      raw,
      CreateBillingPortalSessionResponseSchema,
      EMPTY_CREATE_BILLING_PORTAL_SESSION_RESPONSE,
      { endpoint: "POST /api/cloud-billing/portal-sessions" },
    );
  }

  // Workspace subscriptions — the server resolves the workspace from the
  // authenticated request context, so no caller names one.
  //
  // Two distinct failure paths, both of which a caller must render as
  // "unavailable" and neither of which may look like Free:
  //
  //   - non-2xx (older cloud without the route, 403, 503) throws ApiError from
  //     `fetch`, so a React Query caller sees `isError`;
  //   - a 2xx body that does not match the contract returns null here.

  async getWorkspaceSubscriptionSummary(): Promise<WorkspaceSubscriptionSummary | null> {
    const raw = await this.fetch<unknown>("/api/cloud-subscriptions/summary");
    return parseWithFallback<WorkspaceSubscriptionSummary | null>(
      raw,
      WorkspaceSubscriptionSummarySchema,
      null,
      { endpoint: "GET /api/cloud-subscriptions/summary" },
    );
  }

  // Paid-feature states for read-only and upgrade UI (MUL-9482). A response
  // that cannot be read falls back to every feature available: the server
  // still enforces on write.
  async getWorkspaceFeatures(workspaceId: string): Promise<WorkspaceFeatures> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/features`);
    return parseWithFallback<WorkspaceFeatures>(
      raw,
      WorkspaceFeaturesSchema,
      { features: {}, limits: { dashboardHistoryDays: null } },
      { endpoint: "GET /api/workspaces/:id/features" },
    );
  }

  // The plan's member limit (MUL-9488). A response that cannot be read falls
  // back to no limit: the server still checks every admission.
  async getMemberLimit(workspaceId: string): Promise<MemberLimit> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/member-limit`);
    return parseWithFallback<MemberLimit>(
      raw,
      MemberLimitSchema,
      { action: "off", limit: null, members: null, pendingInvitations: null },
      { endpoint: "GET /api/workspaces/:id/member-limit" },
    );
  }

  // The plan's guest limit (MUL-10513). A response that cannot be read falls
  // back to no limit: the server still checks every guest admission.
  async getGuestLimit(workspaceId: string): Promise<GuestLimit> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/guest-limit`);
    return parseWithFallback<GuestLimit>(
      raw,
      GuestLimitSchema,
      { action: "off", limit: null, guests: null, pendingInvitations: null },
      { endpoint: "GET /api/workspaces/:id/guest-limit" },
    );
  }

  // The plan's attachment storage limit (MUL-9489). A response that cannot
  // be read falls back to no limit: the server still checks every upload.
  async getStorageUsage(workspaceId: string): Promise<StorageUsage> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/storage-usage`);
    return parseWithFallback<StorageUsage>(
      raw,
      StorageUsageSchema,
      { action: "off", usedBytes: null, limitBytes: null, reached: null },
      { endpoint: "GET /api/workspaces/:id/storage-usage" },
    );
  }

  // What a storage cleanup would delete (MUL-11338): attachments older than
  // `olderThanDays` on issues that are done or closed. Admin only.
  // Pins what a cleanup of each age would delete, and reports it.
  async previewStorageCleanup(
    workspaceId: string,
    olderThanDays: readonly number[],
  ): Promise<StorageCleanupPreview> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/storage-cleanup/preview`, {
      method: "POST",
      body: JSON.stringify({ older_than_days: olderThanDays }),
    });
    return parseWithFallback<StorageCleanupPreview>(
      raw,
      StorageCleanupPreviewSchema,
      { previewId: "", options: [], unusedCheckFailed: false },
      { endpoint: "POST /api/workspaces/:id/storage-cleanup/preview" },
    );
  }

  // Deletes, from what a preview pinned for one of its ages, as much as one
  // request gets through; `hasMore` asks the caller to call again.
  async runStorageCleanup(
    workspaceId: string,
    run: { previewId: string; olderThanDays: number },
  ): Promise<StorageCleanupResult> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/storage-cleanup`, {
      method: "POST",
      body: JSON.stringify({ preview_id: run.previewId, older_than_days: run.olderThanDays }),
    });
    return parseWithFallback<StorageCleanupResult>(
      raw,
      StorageCleanupResultSchema,
      { deletedCount: 0, freedBytes: 0, hasMore: false, remainingCount: 0 },
      { endpoint: "POST /api/workspaces/:id/storage-cleanup" },
    );
  }

  // The plan's monthly app call limit (MUL-10047). A response that cannot be
  // read falls back to no limit: the gateway still checks every call.
  async getAppCallUsage(workspaceId: string): Promise<AppCallUsage> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/app-call-usage`);
    return parseWithFallback<AppCallUsage>(
      raw,
      AppCallUsageSchema,
      { action: "off", used: null, limit: null, reached: null, resetAt: null, members: [] },
      { endpoint: "GET /api/workspaces/:id/app-call-usage" },
    );
  }

  async getWorkspaceSubscriptionPrices(): Promise<WorkspaceSubscriptionPrices | null> {
    const raw = await this.fetch<unknown>("/api/cloud-subscriptions/prices");
    return parseWithFallback<WorkspaceSubscriptionPrices | null>(
      raw,
      WorkspaceSubscriptionPricesSchema,
      null,
      { endpoint: "GET /api/cloud-subscriptions/prices" },
    );
  }

  async createWorkspaceSubscriptionCheckout(
    data: CreateWorkspaceSubscriptionCheckoutRequest,
  ): Promise<CreateWorkspaceSubscriptionCheckoutResponse | null> {
    const res = await this.fetchRaw(
      "/api/cloud-subscriptions/checkout-sessions",
      {
        method: "POST",
        body: JSON.stringify({
          plan: data.plan,
          interval: data.interval,
          idempotency_key: data.idempotencyKey,
          ...(data.expectedStorageBytes
            ? { expected_storage_bytes: data.expectedStorageBytes }
            : {}),
          ...(data.additionalSeats
            ? { additional_seats: data.additionalSeats }
            : {}),
          ...(data.triggerSource
            ? { trigger_source: data.triggerSource }
            : {}),
        }),
        extraHeaders: {
          "Content-Type": "application/json",
          "Idempotency-Key": data.idempotencyKey,
        },
      },
    );
    const raw = (await res.json()) as unknown;
    return parseWithFallback<CreateWorkspaceSubscriptionCheckoutResponse | null>(
      raw,
      CreateWorkspaceSubscriptionCheckoutResponseSchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/checkout-sessions" },
    );
  }

  async reconcileWorkspaceSubscriptionSeats(): Promise<
    WorkspaceSubscriptionSeatReconcileResult | null
  > {
    const res = await this.fetchRaw("/api/cloud-subscriptions/seats/reconcile", {
      method: "POST",
    });
    const raw = (await res.json()) as unknown;
    return parseWithFallback<WorkspaceSubscriptionSeatReconcileResult | null>(
      raw,
      WorkspaceSubscriptionSeatReconcileResultSchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/seats/reconcile" },
    );
  }

  async previewWorkspaceSeatPurchase(
    data: PreviewWorkspaceSeatPurchaseRequest,
  ): Promise<WorkspaceSeatPurchasePreview | null> {
    const res = await this.fetchRaw(
      "/api/cloud-subscriptions/seats/purchase-preview",
      {
        method: "POST",
        body: JSON.stringify({ additional_seats: data.additionalSeats }),
        extraHeaders: { "Content-Type": "application/json" },
      },
    );
    const raw = (await res.json()) as unknown;
    return parseWithFallback<WorkspaceSeatPurchasePreview | null>(
      raw,
      WorkspaceSeatPurchasePreviewSchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/seats/purchase-preview" },
    );
  }

  async purchaseWorkspaceSeats(
    data: PurchaseWorkspaceSeatsRequest,
  ): Promise<PurchaseWorkspaceSeatsResponse | null> {
    const res = await this.fetchRaw(
      "/api/cloud-subscriptions/seats/purchases",
      {
        method: "POST",
        body: JSON.stringify({
          additional_seats: data.additionalSeats,
          expected_current_seats: data.expectedCurrentSeats,
          expected_purchase_version: data.expectedPurchaseVersion,
          accepted_proration_amount: data.acceptedProrationAmount,
          currency: data.currency,
          idempotency_key: data.idempotencyKey,
        }),
        extraHeaders: {
          "Content-Type": "application/json",
          "Idempotency-Key": data.idempotencyKey,
        },
      },
    );
    const raw = (await res.json()) as unknown;
    return parseWithFallback<PurchaseWorkspaceSeatsResponse | null>(
      raw,
      PurchaseWorkspaceSeatsResponseSchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/seats/purchases" },
    );
  }

  async previewWorkspacePlanChange(
    data: PreviewWorkspacePlanChangeRequest,
  ): Promise<WorkspacePlanChangePreview | null> {
    const res = await this.fetchRaw(
      "/api/cloud-subscriptions/plan-changes/preview",
      {
        method: "POST",
        // This client shows effective_at and echoes it, so Cloud may quote a
        // downgrade for the end of the paid period.
        body: JSON.stringify({ plan: data.plan, accept_period_end: true }),
        extraHeaders: { "Content-Type": "application/json" },
      },
    );
    const raw = (await res.json()) as unknown;
    return parseWithFallback<WorkspacePlanChangePreview | null>(
      raw,
      WorkspacePlanChangePreviewSchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/plan-changes/preview" },
    );
  }

  async changeWorkspacePlan(
    data: ChangeWorkspacePlanRequest,
  ): Promise<ChangeWorkspacePlanResponse | null> {
    const res = await this.fetchRaw("/api/cloud-subscriptions/plan-changes", {
      method: "POST",
      body: JSON.stringify({
        plan: data.plan,
        expected_subscription_version: data.expectedSubscriptionVersion,
        quoted_at: data.quotedAt,
        accepted_proration_amount: data.acceptedProrationAmount,
        currency: data.currency,
        idempotency_key: data.idempotencyKey,
        ...(data.effectiveAt ? { effective_at: data.effectiveAt } : {}),
      }),
      extraHeaders: {
        "Content-Type": "application/json",
        "Idempotency-Key": data.idempotencyKey,
      },
    });
    const raw = (await res.json()) as unknown;
    return parseWithFallback<ChangeWorkspacePlanResponse | null>(
      raw,
      ChangeWorkspacePlanResponseSchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/plan-changes" },
    );
  }

  async cancelScheduledWorkspacePlanChange(): Promise<void> {
    await this.fetchRaw("/api/cloud-subscriptions/plan-changes/scheduled", {
      method: "DELETE",
    });
  }

  // Starts the Business trial of a workspace that predates automatic trials.
  // Cloud answers with the summary, trial included; a workspace that cannot
  // start one (already had one, has paid), or a caller who has used their own
  // trial, throws ApiError 409 `trial_unavailable`. `triggerSource` names the
  // surface the trial was started from, for the server's trial_started event.
  // It travels as a query parameter: a custom header would need a CORS
  // preflight allowance.
  async startWorkspaceTrial(triggerSource?: string): Promise<WorkspaceSubscriptionSummary | null> {
    const query = triggerSource ? `?${new URLSearchParams({ trigger_source: triggerSource })}` : "";
    const res = await this.fetchRaw(`/api/cloud-subscriptions/trial${query}`, { method: "POST" });
    const raw = (await res.json()) as unknown;
    return parseWithFallback<WorkspaceSubscriptionSummary | null>(
      raw,
      WorkspaceSubscriptionSummarySchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/trial" },
    );
  }

  async createWorkspaceSubscriptionPortal(
    idempotencyKey: string,
  ): Promise<CreateWorkspaceSubscriptionPortalResponse | null> {
    const res = await this.fetchRaw("/api/cloud-subscriptions/portal-sessions", {
      method: "POST",
      extraHeaders: { "Idempotency-Key": idempotencyKey },
    });
    const raw = (await res.json()) as unknown;
    return parseWithFallback<CreateWorkspaceSubscriptionPortalResponse | null>(
      raw,
      CreateWorkspaceSubscriptionPortalResponseSchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/portal-sessions" },
    );
  }

  // Autopilot add-on packs (managers only), paid on Stripe Checkout. A
  // non-2xx answer throws ApiError with Cloud's status: 409 not purchasable or
  // price changed.
  async createWorkspaceAutopilotAddonCheckout(
    data: CreateWorkspaceAutopilotAddonCheckoutRequest,
  ): Promise<CreateWorkspaceAutopilotAddonCheckoutResponse | null> {
    const res = await this.fetchRaw(
      "/api/cloud-subscriptions/autopilot-addon/checkout-sessions",
      {
        method: "POST",
        body: JSON.stringify({
          packs: data.packs,
          expected_unit_amount: data.expectedUnitAmount,
          currency: data.currency,
          idempotency_key: data.idempotencyKey,
          ...(data.triggerSource
            ? { trigger_source: data.triggerSource }
            : {}),
        }),
        extraHeaders: {
          "Content-Type": "application/json",
          "Idempotency-Key": data.idempotencyKey,
        },
      },
    );
    const raw = (await res.json()) as unknown;
    return parseWithFallback<CreateWorkspaceAutopilotAddonCheckoutResponse | null>(
      raw,
      CreateWorkspaceAutopilotAddonCheckoutResponseSchema,
      null,
      { endpoint: "POST /api/cloud-subscriptions/autopilot-addon/checkout-sessions" },
    );
  }

  async getWorkspaceAutopilotAddonCheckout(
    sessionId: string,
  ): Promise<WorkspaceAutopilotAddonCheckout | null> {
    const raw = await this.fetch<unknown>(
      `/api/cloud-subscriptions/autopilot-addon/checkout-sessions/${encodeURIComponent(sessionId)}`,
    );
    return parseWithFallback<WorkspaceAutopilotAddonCheckout | null>(
      raw,
      WorkspaceAutopilotAddonCheckoutSchema,
      null,
      { endpoint: "GET /api/cloud-subscriptions/autopilot-addon/checkout-sessions/:id" },
    );
  }

  async deleteRuntime(runtimeId: string): Promise<void> {
    await this.fetch(`/api/runtimes/${runtimeId}`, { method: "DELETE" });
  }

  // Confirmed variant of deleteRuntime. The strict DELETE refuses with
  // structured 409 (`code: "runtime_has_active_agents"`, body carries the
  // blocking agents) when active agents are bound; the front-end then opens
  // the confirmation dialog and submits the user-confirmed active agent set
  // here. Server compares the snapshot to the live set inside the transaction
  // and refuses with `code: "runtime_delete_plan_changed"` (same shape, fresh
  // `active_agents`) if they don't match — caller should re-render the agent
  // list and force the user to re-confirm.
  //
  // The agents are UNBOUND, not archived or deleted (MUL-5559): they keep their
  // configuration, chats and task history and need a new runtime to run again.
  // `agents_archived` is the server's deprecated mirror of `agents_unbound`,
  // kept because installed clients read it; prefer `agents_unbound`.
  async unbindAgentsAndDeleteRuntime(
    runtimeId: string,
    expectedActiveAgentIds: string[],
  ): Promise<{
    status: string;
    agents_unbound?: number;
    agents_archived?: number;
    tasks_cancelled: number;
    autopilots_paused?: number;
  }> {
    return this.fetch(`/api/runtimes/${runtimeId}/unbind-agents-and-delete`, {
      method: "POST",
      body: JSON.stringify({ expected_active_agent_ids: expectedActiveAgentIds }),
    });
  }

  async updateRuntime(
    runtimeId: string,
    patch: {
      visibility?: "private" | "public";
      shared_with?: string[];
      /**
       * Custom display name. Pass an empty string to clear it (the server
       * reverts to the default name). Omit to leave it unchanged — a JSON
       * `null` is treated as "unchanged", not "clear". See MUL-4217.
       */
      custom_name?: string;
      /** Apply custom_name to every runtime on the same machine. */
      apply_to_machine?: boolean;
      /** Runtime-wide concurrency cap; `null` removes it, omit to leave unchanged. */
      max_concurrent_tasks?: number | null;
    },
  ): Promise<AgentRuntime> {
    const raw = await this.fetch<unknown>(`/api/runtimes/${runtimeId}`, {
      method: "PATCH",
      body: JSON.stringify(patch),
    });
    return parseWithFallback(raw, AgentRuntimeSchema, EMPTY_RUNTIME, { endpoint: "updateRuntime" });
  }

  // Confirmed counterpart to a runtime access restriction PATCH. The PATCH
  // returns a structured 409 when teammates still have bound agents or active
  // tasks on the runtime; callers present that plan, then submit its exact
  // agent/task ID sets here. The server rechecks both sets in one transaction.
  async revokeRuntimeWorkspaceAccess(
    runtimeId: string,
    expectedNonownerAgentIds: string[],
    expectedTaskIds: string[],
    sharedWith?: string[],
  ): Promise<void> {
    await this.fetch(`/api/runtimes/${runtimeId}/revoke-workspace-access`, {
      method: "POST",
      body: JSON.stringify({
        expected_nonowner_agent_ids: expectedNonownerAgentIds,
        expected_task_ids: expectedTaskIds,
        shared_with: sharedWith,
      }),
    });
  }

  // Custom runtime profiles (MUL-3284). All workspace-scoped: the caller
  // passes the workspace id the same way the runtimes list resolves it.

  async listRuntimeProfiles(workspaceId: string): Promise<RuntimeProfile[]> {
    const res = await this.fetch<{ runtime_profiles?: RuntimeProfile[] }>(
      `/api/workspaces/${workspaceId}/runtime-profiles`,
    );
    return parseWithFallback(
      res.runtime_profiles ?? [],
      RuntimeProfileListSchema,
      [] as RuntimeProfile[],
      { endpoint: "listRuntimeProfiles" },
    );
  }

  async createRuntimeProfile(
    workspaceId: string,
    body: CreateRuntimeProfileRequest,
  ): Promise<RuntimeProfile> {
    const result = await this.fetch<RuntimeProfile>(
      `/api/workspaces/${workspaceId}/runtime-profiles`,
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    );
    return parseWithFallback(result, RuntimeProfileSchema, result, {
      endpoint: "runtimeProfile",
    });
  }

  async updateRuntimeProfile(
    workspaceId: string,
    profileId: string,
    patch: UpdateRuntimeProfileRequest,
  ): Promise<RuntimeProfile> {
    const result = await this.fetch<RuntimeProfile>(
      `/api/workspaces/${workspaceId}/runtime-profiles/${profileId}`,
      {
        method: "PATCH",
        body: JSON.stringify(patch),
      },
    );
    return parseWithFallback(result, RuntimeProfileSchema, result, {
      endpoint: "runtimeProfile",
    });
  }

  async deleteRuntimeProfile(
    workspaceId: string,
    profileId: string,
  ): Promise<void> {
    await this.fetch(
      `/api/workspaces/${workspaceId}/runtime-profiles/${profileId}`,
      { method: "DELETE" },
    );
  }

  async getRuntimeRateLimits(runtimeId: string): Promise<RuntimeRateLimitsResponse> {
    const raw = await this.fetch<unknown>(`/api/runtimes/${runtimeId}/rate-limits`);
    return parseWithFallback<RuntimeRateLimitsResponse>(
      raw,
      RuntimeRateLimitsResponseSchema,
      { rate_limits: null },
      { endpoint: "GET /api/runtimes/:id/rate-limits" },
    );
  }

  async listRuntimeRateLimits(): Promise<WorkspaceRuntimeRateLimitsResponse> {
    const raw = await this.fetch<unknown>("/api/runtimes/rate-limits");
    return parseWithFallback<WorkspaceRuntimeRateLimitsResponse>(
      raw,
      WorkspaceRuntimeRateLimitsResponseSchema,
      { rate_limits: {} },
      { endpoint: "GET /api/runtimes/rate-limits" },
    );
  }

  async getRuntimeUsage(
    runtimeId: string,
    params?: { days?: number; tz?: string },
  ): Promise<RuntimeUsage[]> {
    const search = new URLSearchParams();
    if (params?.days) search.set("days", String(params.days));
    // `tz` drives the calendar-day boundary for the trend chart (Viewing
    // layer). Caller-supplied; the backend falls back to user.timezone /
    // UTC if omitted.
    if (params?.tz) search.set("tz", params.tz);
    const raw = await this.fetch<unknown>(
      `/api/runtimes/${runtimeId}/usage?${search}`,
    );
    return parseWithFallback<RuntimeUsage[]>(raw, RuntimeUsageListSchema, [], {
      endpoint: "GET /api/runtimes/:id/usage",
    });
  }

  async getRuntimeUsageByAgent(
    runtimeId: string,
    params?: { days?: number; tz?: string },
  ): Promise<RuntimeUsageByAgent[]> {
    const search = new URLSearchParams();
    if (params?.days) search.set("days", String(params.days));
    if (params?.tz) search.set("tz", params.tz);
    const raw = await this.fetch<unknown>(
      `/api/runtimes/${runtimeId}/usage/by-agent?${search}`,
    );
    return parseWithFallback<RuntimeUsageByAgent[]>(
      raw,
      RuntimeUsageByAgentListSchema,
      [],
      { endpoint: "GET /api/runtimes/:id/usage/by-agent" },
    );
  }

  // Workspace dashboard — six rollups for `/{slug}/usage`. Each accepts an
  // optional `project_id` to narrow the scope to one project and `tz` to cut
  // its day boundary in the viewer's calendar. Cost is computed client-side
  // from the model pricing table (same contract as the per-runtime endpoints
  // above).
  //
  // `onHistoryLimit` receives the plan's enforced history limit the response
  // was served under (X-Dashboard-History-Limit-Days), or null for none, so a
  // page open across a plan change notices it (MUL-9490).
  private async fetchDashboardRows<T>(
    path: string,
    params: DashboardRequestParams,
    schema: ZodType,
    endpoint: string,
  ): Promise<T[]> {
    const search = new URLSearchParams();
    if (params.days) search.set("days", String(params.days));
    if (params.project_id) search.set("project_id", params.project_id);
    if (params.squad_id) search.set("squad_id", params.squad_id);
    if (params.originator_user_id) search.set("originator_user_id", params.originator_user_id);
    if (params.tz) search.set("tz", params.tz);
    const res = await this.fetchRaw(`${path}?${search}`, {
      extraHeaders: { "Content-Type": "application/json" },
    });
    params.onHistoryLimit?.(
      parseDashboardHistoryLimit(res.headers.get(DASHBOARD_HISTORY_LIMIT_HEADER)),
    );
    const raw: unknown = await res.json();
    return parseWithFallback<T[]>(raw, schema, [], { endpoint });
  }

  async getDashboardUsageDaily(params: DashboardRequestParams): Promise<DashboardUsageDaily[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/usage/daily",
      params,
      DashboardUsageDailyListSchema,
      "GET /api/dashboard/usage/daily",
    );
  }

  async getDashboardUsageByAgent(params: DashboardRequestParams): Promise<DashboardUsageByAgent[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/usage/by-agent",
      params,
      DashboardUsageByAgentListSchema,
      "GET /api/dashboard/usage/by-agent",
    );
  }

  async getDashboardAgentRunTime(params: DashboardRequestParams): Promise<DashboardAgentRunTime[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/agent-runtime",
      params,
      DashboardAgentRunTimeListSchema,
      "GET /api/dashboard/agent-runtime",
    );
  }

  async getDashboardRunTimeDaily(params: DashboardRequestParams): Promise<DashboardRunTimeDaily[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/runtime/daily",
      params,
      DashboardRunTimeDailyListSchema,
      "GET /api/dashboard/runtime/daily",
    );
  }

  async getDashboardFailuresDaily(params: DashboardRequestParams): Promise<DashboardFailureDaily[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/failures/daily",
      params,
      DashboardFailureDailyListSchema,
      "GET /api/dashboard/failures/daily",
    );
  }

  async getDashboardFailuresByAgent(params: DashboardRequestParams): Promise<DashboardFailureByAgent[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/failures/by-agent",
      params,
      DashboardFailureByAgentListSchema,
      "GET /api/dashboard/failures/by-agent",
    );
  }

  async getDashboardUsageBySquad(params: DashboardRequestParams): Promise<DashboardUsageBySquad[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/usage/by-squad",
      params,
      DashboardUsageBySquadListSchema,
      "GET /api/dashboard/usage/by-squad",
    );
  }

  async getDashboardSquadRunTime(params: DashboardRequestParams): Promise<DashboardSquadRunTime[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/squad-runtime",
      params,
      DashboardSquadRunTimeListSchema,
      "GET /api/dashboard/squad-runtime",
    );
  }

  async getDashboardFailuresBySquad(params: DashboardRequestParams): Promise<DashboardFailureBySquad[]> {
    return this.fetchDashboardRows(
      "/api/dashboard/failures/by-squad",
      params,
      DashboardFailureBySquadListSchema,
      "GET /api/dashboard/failures/by-squad",
    );
  }

  async runtimeRestart(
    runtimeId: string,
    action?: { instance_id: string; previous_id: string } | { cancel: string },
  ): Promise<RuntimeRestart | null> {
    const cancel = action && "cancel" in action
      ? "/" + encodeURIComponent(action.cancel) + "/cancel"
      : "";
    const raw = await this.fetch<unknown>(
      "/api/runtimes/" + encodeURIComponent(runtimeId) + "/restart" + cancel,
      action ? { method: "POST", body: cancel ? undefined : JSON.stringify(action) } : undefined,
    );
    return parseWithFallback<RuntimeRestart | null>(raw, RuntimeRestartSchema, null, {
      endpoint: "/api/runtimes/:id/restart",
    });
  }

  // queue_when_busy: a busy daemon holds the update and installs it once
  // idle, instead of failing it; this UI can show and cancel the queue.
  async initiateUpdate(
    runtimeId: string,
    targetVersion: string,
  ): Promise<RuntimeUpdate> {
    const raw = await this.fetch<unknown>(`/api/runtimes/${runtimeId}/update`, {
      method: "POST",
      body: JSON.stringify({ target_version: targetVersion, queue_when_busy: true }),
    });
    return parseRuntimeUpdate(raw, "POST /api/runtimes/:id/update");
  }

  async ensureRuntimeCLITool(
    runtimeId: string,
    tool: string = "lark-cli",
  ): Promise<{ status: string }> {
    return this.fetch<{ status: string }>(
      `/api/runtimes/${encodeURIComponent(runtimeId)}/cli-tools/${encodeURIComponent(tool)}/ensure`,
      { method: "POST" },
    );
  }

  async getUpdateResult(
    runtimeId: string,
    updateId: string,
  ): Promise<RuntimeUpdate> {
    const raw = await this.fetch<unknown>(`/api/runtimes/${runtimeId}/update/${updateId}`);
    return parseRuntimeUpdate(raw, "GET /api/runtimes/:id/update/:updateId");
  }

  /** The machine's unfinished update, started through any of its runtimes. */
  async getActiveUpdate(runtimeId: string): Promise<RuntimeUpdate | null> {
    const raw = await this.fetch<unknown>(`/api/runtimes/${runtimeId}/update`);
    return parseWithFallback(raw, ActiveRuntimeUpdateResponseSchema, { update: null }, {
      endpoint: "GET /api/runtimes/:id/update",
    }).update;
  }

  async cancelUpdate(runtimeId: string, updateId: string): Promise<RuntimeUpdate> {
    const raw = await this.fetch<unknown>(`/api/runtimes/${runtimeId}/update/${updateId}/cancel`, {
      method: "POST",
    });
    return parseRuntimeUpdate(raw, "POST /api/runtimes/:id/update/:updateId/cancel");
  }

  // Both discovery endpoints feed a UI state machine (poll while
  // pending/running, then render or fail), so the response is validated rather
  // than cast: an unparseable body degrades to an explicit "failed" record that
  // shows the discovery error and keeps manual model entry usable, instead of a
  // fabricated empty catalog or an endless spinner (MUL-5444).
  async initiateListModels(
    runtimeId: string,
    options: { force?: boolean } = {},
    workspaceSlug?: string,
  ): Promise<RuntimeModelListRequest> {
    const query = options.force === true ? "?force=true" : "";
    const raw = await this.fetch<unknown>(
      `/api/runtimes/${runtimeId}/models${query}`,
      {
        method: "POST",
        headers: workspaceHeader(workspaceSlug),
      },
    );
    return parseWithFallback<RuntimeModelListRequest>(
      raw,
      RuntimeModelListRequestSchema,
      { ...MALFORMED_RUNTIME_MODEL_LIST_REQUEST, runtime_id: runtimeId },
      { endpoint: "POST /api/runtimes/{id}/models" },
    );
  }

  async getListModelsResult(
    runtimeId: string,
    requestId: string,
    workspaceSlug?: string,
  ): Promise<RuntimeModelListRequest> {
    const raw = await this.fetch<unknown>(
      `/api/runtimes/${runtimeId}/models/${requestId}`,
      { headers: workspaceHeader(workspaceSlug) },
    );
    return parseWithFallback<RuntimeModelListRequest>(
      raw,
      RuntimeModelListRequestSchema,
      {
        ...MALFORMED_RUNTIME_MODEL_LIST_REQUEST,
        id: requestId,
        runtime_id: runtimeId,
      },
      { endpoint: "GET /api/runtimes/{id}/models/{requestId}" },
    );
  }

  async initiateListLocalSkills(
    runtimeId: string,
  ): Promise<RuntimeLocalSkillListRequest> {
    return this.fetch(`/api/runtimes/${runtimeId}/local-skills`, {
      method: "POST",
    });
  }

  async getListLocalSkillsResult(
    runtimeId: string,
    requestId: string,
  ): Promise<RuntimeLocalSkillListRequest> {
    return this.fetch(`/api/runtimes/${runtimeId}/local-skills/${requestId}`);
  }

  async initiateImportLocalSkill(
    runtimeId: string,
    data: CreateRuntimeLocalSkillImportRequest,
  ): Promise<RuntimeLocalSkillImportRequest> {
    return this.fetch(`/api/runtimes/${runtimeId}/local-skills/import`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async getImportLocalSkillResult(
    runtimeId: string,
    requestId: string,
  ): Promise<RuntimeLocalSkillImportRequest> {
    return this.fetch(`/api/runtimes/${runtimeId}/local-skills/import/${requestId}`);
  }

  async listAgentTasksPage(
    agentId: string,
    options: { limit?: number; before?: string; signal?: AbortSignal } = {},
  ): Promise<{ tasks: AgentTask[]; nextCursor: string | null }> {
    const search = new URLSearchParams({ limit: String(options.limit ?? 50) });
    if (options.before) search.set("before", options.before);
    const response = await this.fetchRaw(`/api/agents/${agentId}/tasks?${search}`, {
      signal: options.signal,
    });
    const tasks: unknown = await response.json();
    return parseWithFallback(
      { tasks, nextCursor: response.headers.get("X-Agent-Tasks-Next-Cursor") },
      AgentTaskPageSchema,
      { tasks: [], nextCursor: null },
      { endpoint: "GET /api/agents/:id/tasks" },
    );
  }

  // Workspace-scoped agent task snapshot: every active task
  // (queued/dispatched/running) plus each agent's most recent terminal task.
  // Powers the front-end's "active wins, else latest terminal" presence
  // derivation; one fetch backs every per-agent presence read in the app.
  // Workspace is resolved server-side from the X-Workspace-Slug header.
  async getAgentTaskSnapshot(): Promise<AgentTask[]> {
    const raw = await this.fetch<unknown>(`/api/agent-task-snapshot`);
    return parseWithFallback<AgentTask[]>(raw, AgentTaskListSchema, [], {
      endpoint: "GET /api/agent-task-snapshot",
    });
  }

  // Independent workspace-level projection. Unlike the task snapshot, this
  // already deduplicates running agents and returns only the display fields
  // consumers need. Callers may narrow the projection by task source and, for
  // issue work, the authenticated member's My Issues relation.
  // `parentIssueId` narrows the projection to that issue's direct children,
  // which is how the sub-issue header on issue detail reads the same source
  // as the Issues list header. `projectId` narrows it to one project's issues
  // for the Project workbench running-agents pill. The server rejects
  // combining scope, parent, or project, so callers pass at most one.
  async getWorkspaceWorkingAgents(
    type?: WorkspaceWorkingAgentType,
    mineRelation?: WorkspaceWorkingAgentMineRelation,
    parentIssueId?: string,
    projectId?: string,
  ): Promise<WorkspaceWorkingAgent[]> {
    const search = new URLSearchParams();
    if (type) search.set("type", type);
    if (mineRelation) {
      search.set("scope", "mine");
      search.set("relation", mineRelation);
    } else if (parentIssueId) {
      search.set("parent", parentIssueId);
    } else if (projectId) {
      search.set("project", projectId);
    }
    const query = search.toString();
    const raw = await this.fetch<unknown>(`/api/working-agents${query ? `?${query}` : ""}`);
    return parseWithFallback<WorkspaceWorkingAgent[]>(raw, WorkspaceWorkingAgentListSchema, [], {
      endpoint: "GET /api/working-agents",
    });
  }

  // Per-agent daily activity for the last 30 days, anchored on
  // completed_at. One workspace-wide fetch backs both the Agents-list
  // sparkline (uses trailing 7 buckets) and the agent detail "Last 30
  // days" panel (uses all 30).
  async getWorkspaceAgentActivity30d(originatorUserId?: string | null): Promise<AgentActivityBucket[]> {
    const search = originatorUserId ? `?originator_user_id=${encodeURIComponent(originatorUserId)}` : "";
    const raw = await this.fetch<unknown>(`/api/agent-activity-30d${search}`);
    return parseWithFallback<AgentActivityBucket[]>(raw, AgentActivityBucketListSchema, [], {
      endpoint: "GET /api/agent-activity-30d",
    });
  }

  // Per-agent 30-day total run count for the Agents-list RUNS column.
  async getWorkspaceAgentRunCounts(): Promise<AgentRunCount[]> {
    return this.fetch(`/api/agent-run-counts`);
  }

  async listTaskMessages(taskId: string): Promise<TaskMessagePayload[]> {
    const raw = await this.fetch<unknown>(`/api/tasks/${taskId}/messages`);
    return parseWithFallback<TaskMessagePayload[]>(raw, TaskMessageListSchema, [], {
      endpoint: "GET /api/tasks/:id/messages",
    });
  }

  /** Clears a finished run's log. Workspace owners and admins only. */
  async purgeTaskTranscript(taskId: string): Promise<TaskTranscriptPurge> {
    const raw = await this.fetch<unknown>(`/api/tasks/${taskId}/messages`, { method: "DELETE" });
    return parseWithFallback<TaskTranscriptPurge>(raw, TaskTranscriptPurgeSchema, EMPTY_TASK_TRANSCRIPT_PURGE, {
      endpoint: "DELETE /api/tasks/:id/messages",
    });
  }

  async getTaskContextReceipt(taskId: string): Promise<TaskContextReceiptResponse> {
    const raw = await this.fetch<unknown>(`/api/tasks/${taskId}/context-receipt`);
    return parseWithFallback<TaskContextReceiptResponse>(
      raw,
      TaskContextReceiptResponseSchema,
      { receipt: null },
      { endpoint: "GET /api/tasks/:id/context-receipt" },
    );
  }

  async getTaskUsage(taskId: string): Promise<TaskUsage[]> {
    const raw = await this.fetch<unknown>(`/api/tasks/${taskId}/usage`);
    return parseWithFallback<{ usage: TaskUsage[] }>(
      raw,
      TaskUsageResponseSchema,
      { usage: [] },
      { endpoint: "GET /api/tasks/:id/usage" },
    ).usage;
  }

  async listTasksByIssue(issueId: string, includeDescendants = false, options?: { view: "timeline" }): Promise<AgentTask[]> {
    const search = new URLSearchParams();
    if (includeDescendants) search.set("scope", "subtree");
    if (options?.view) search.set("view", options.view);
    const query = search.size ? `?${search}` : "";
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/task-runs${query}`);
    return parseWithFallback<AgentTask[]>(raw, AgentTaskListSchema, [], {
      endpoint: "GET /api/issues/:id/task-runs",
    });
  }

  async retryTaskSupplement(issueId: string, taskId: string, commentId: string): Promise<void> {
    await this.fetch(`/api/issues/${issueId}/tasks/${taskId}/supplements/${commentId}/retry`, {
      method: "POST",
    });
  }

  async cancelTask(issueId: string, taskId: string): Promise<AgentTask> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/tasks/${taskId}/cancel`, {
      method: "POST",
    });
    const task = parseWithFallback<AgentTask | null>(raw, AgentTaskSchema, null, {
      endpoint: "POST /api/issues/:id/tasks/:taskId/cancel",
    });
    if (!task) throw new Error("Invalid task cancellation response");
    return task;
  }

  async rerunIssue(issueId: string, taskId?: string): Promise<AgentTask> {
    return this.fetch(`/api/issues/${issueId}/rerun`, {
      method: "POST",
      body: JSON.stringify(taskId ? { task_id: taskId } : {}),
    });
  }

  async reassignTask(taskId: string, agentId: string): Promise<ReassignTaskResponse> {
    const raw = await this.fetch<unknown>(`/api/tasks/${taskId}/reassign`, {
      method: "POST",
      body: JSON.stringify({ agent_id: agentId }),
    });
    const parsed = parseWithFallback<ReassignTaskResponse | null>(raw, ReassignTaskResponseSchema, null, {
      endpoint: "POST /api/tasks/:taskId/reassign",
    });
    if (!parsed) throw new Error("Invalid task reassignment response");
    return parsed;
  }

  async retrySourceContextQuickCreate(taskId: string): Promise<AgentTask> {
    const raw = await this.fetch<unknown>(`/api/tasks/${taskId}/retry-source-context`, {
      method: "POST",
    });
    const task = parseWithFallback<AgentTask | null>(raw, AgentTaskSchema, null, {
      endpoint: "POST /api/tasks/:id/retry-source-context",
    });
    if (!task) throw new Error("Invalid source-context retry response");
    return task;
  }

  /** Every unread mark, across all pages: a row missing here reads as "read". */
  async listIssueUnread(): Promise<IssueUnread[]> {
    const items: IssueUnread[] = [];
    let cursor: string | null = null;
    do {
      const query: string = cursor ? `?cursor=${encodeURIComponent(cursor)}` : "";
      const raw = await this.fetch<unknown>(`/api/issues/unread${query}`);
      const page = parseWithFallback(raw, IssueUnreadPageSchema, EMPTY_ISSUE_UNREAD_PAGE, {
        endpoint: "GET /api/issues/unread",
      });
      items.push(...page.items);
      cursor = page.next_cursor === cursor ? null : page.next_cursor;
    } while (cursor);
    return items;
  }

  async listSubscribedIssueIds(): Promise<string[]> {
    const raw = await this.fetch<unknown>("/api/issues/subscribed");
    const parsed = parseWithFallback<{ issue_ids: string[] } | null>(raw, SubscribedIssueIdsSchema, null, {
      endpoint: "GET /api/issues/subscribed",
    });
    if (!parsed) throw new Error("GET /api/issues/subscribed returned a malformed body");
    return parsed.issue_ids;
  }

  async markIssueRead(issueId: string): Promise<void> {
    await this.fetch(`/api/issues/${issueId}/read`, { method: "POST" });
  }

  async markIssueUnread(issueId: string): Promise<void> {
    await this.fetch(`/api/issues/${issueId}/unread`, { method: "POST" });
  }

  // Inbox
  async listInbox(signal?: AbortSignal, options?: { fresh?: boolean }): Promise<InboxItem[]> {
    const url = options?.fresh ? "/api/inbox?fresh=1" : "/api/inbox";
    const raw = await this.fetch<unknown>(url, { signal });
    return parseWithFallback(raw, InboxItemListSchema, EMPTY_INBOX_ITEMS, {
      endpoint: "GET /api/inbox",
    });
  }

  /**
   * Reads a notification and every other unread active one on its issue.
   * `count` is how many rows the server read, or `null` when the response did
   * not say; see {@link markIssueInboxRead}.
   */
  async markInboxRead(id: string): Promise<{ count: number | null }> {
    const raw = await this.fetch<unknown>(`/api/inbox/${id}/read`, { method: "POST" });
    return parseWithFallback<{ count: number | null }>(raw, InboxReadSchema, { count: null }, {
      endpoint: "POST /api/inbox/{id}/read",
    });
  }

  async markInboxUnread(id: string): Promise<InboxItem> {
    return this.fetch(`/api/inbox/${id}/unread`, { method: "POST" });
  }

  async archiveInbox(id: string): Promise<InboxItem> {
    return this.fetch(`/api/inbox/${id}/archive`, { method: "POST" });
  }

  async deleteInbox(id: string): Promise<{ count: number | null }> {
    const raw = await this.fetch<unknown>(`/api/inbox/${id}`, { method: "DELETE" });
    return parseWithFallback<{ count: number | null }>(raw, InboxDeleteSchema, { count: null }, {
      endpoint: "DELETE /api/inbox/{id}",
    });
  }

  private archivedInboxParams(filters: ArchivedInboxFilters): URLSearchParams {
    return new URLSearchParams(archivedInboxQuery(filters));
  }

  async listArchivedInboxPage(filters: ArchivedInboxFilters, options: {
    cursor?: string | null; groupId?: string; signal?: AbortSignal; fresh?: boolean;
  } = {}): Promise<ArchivedInboxPage> {
    const params = this.archivedInboxParams(filters);
    params.set("limit", "50");
    if (options.cursor) params.set("cursor", options.cursor);
    if (options.groupId) params.set("group_id", options.groupId);
    if (options.fresh) params.set("fresh", "1");
    const raw = await this.fetch<unknown>(`/api/inbox/archived/page?${params}`, { signal: options.signal });
    const page = parseWithFallback<ArchivedInboxPage | null>(raw, ArchivedInboxPageSchema, null, {
      endpoint: "GET /api/inbox/archived/page",
    });
    if (!page) throw new Error("Invalid archived inbox page response");
    return page;
  }

  async getArchivedInboxFacets(filters: ArchivedInboxFilters, signal?: AbortSignal): Promise<ArchivedInboxFacets> {
    const raw = await this.fetch<unknown>(`/api/inbox/archived/facets?${this.archivedInboxParams(filters)}`, { signal });
    const facets = parseWithFallback<ArchivedInboxFacets | null>(raw, ArchivedInboxFacetsSchema, null, {
      endpoint: "GET /api/inbox/archived/facets",
    });
    if (!facets) throw new Error("Invalid archived inbox facets response");
    return facets;
  }

  async unarchiveInbox(id: string): Promise<InboxUnarchiveResult> {
    const raw = await this.fetch<unknown>(`/api/inbox/${id}/unarchive`, { method: "POST" });
    return parseWithFallback<InboxUnarchiveResult>(raw, InboxUnarchiveSchema, { archived: false, count: null }, {
      endpoint: "POST /api/inbox/{id}/unarchive",
    });
  }

  // The viewer's snoozed issues, soonest back first (MUL-9333).
  async listSnoozedInbox(signal?: AbortSignal): Promise<SnoozedInboxIssue[]> {
    const raw = await this.fetch<unknown>("/api/inbox/snoozed", { signal });
    return parseWithFallback(raw, SnoozedInboxListSchema, EMPTY_SNOOZED_INBOX, {
      endpoint: "GET /api/inbox/snoozed",
    });
  }

  // Snooze the item's issue until `until` (an ISO time). Snoozing a snoozed
  // issue changes its time.
  async snoozeInbox(id: string, until: string): Promise<{ issue_id: string; snoozed_until: string }> {
    return this.fetch(`/api/inbox/${id}/snooze`, { method: "POST", body: JSON.stringify({ until }) });
  }

  // End the snooze on the item's issue. `read` restores it as read; `discard`
  // removes a standalone snooze reminder without moving it into the inbox.
  async unsnoozeInbox(
    id: string,
    options: { read?: boolean; discard?: boolean } = {},
  ): Promise<{ issue_id: string; count?: number; discarded?: number }> {
    const body: { read: boolean; discard?: boolean } = { read: options.read ?? false };
    if (options.discard) body.discard = true;
    const raw = await this.fetch<unknown>(`/api/inbox/${id}/unsnooze`, {
      method: "POST",
      body: JSON.stringify(body),
    });
    return parseWithFallback(
      raw,
      UnsnoozeInboxItemSchema,
      { issue_id: "", count: 0, discarded: 0 },
      { endpoint: "POST /api/inbox/{id}/unsnooze" },
    );
  }

  // Snooze any visible issue until `until` (an ISO time), even when the caller
  // has no active inbox notification on it (MUL-11141).
  async snoozeInboxIssue(
    issueId: string,
    until: string,
  ): Promise<{ issue_id: string; item_id: string; snoozed_until: string; count: number; created: boolean }> {
    const raw = await this.fetch<unknown>(`/api/inbox/issues/${issueId}/snooze`, {
      method: "POST",
      body: JSON.stringify({ until }),
    });
    return parseWithFallback(
      raw,
      SnoozeInboxIssueSchema,
      { issue_id: issueId, item_id: "", snoozed_until: until, count: 0, created: false },
      { endpoint: "POST /api/inbox/issues/{issueId}/snooze" },
    );
  }

  // End or discard the caller's snooze on an issue by issue ID (MUL-11141).
  async unsnoozeInboxIssue(
    issueId: string,
    options: { read?: boolean; readItemId?: string; discard?: boolean } = {},
  ): Promise<{ issue_id: string; count: number; discarded: number }> {
    const body: { read?: boolean; read_item_id?: string; discard?: boolean } = {};
    if (options.read) body.read = true;
    if (options.readItemId) body.read_item_id = options.readItemId;
    if (options.discard) body.discard = true;
    const raw = await this.fetch<unknown>(`/api/inbox/issues/${issueId}/unsnooze`, {
      method: "POST",
      body: JSON.stringify(body),
    });
    return parseWithFallback(
      raw,
      UnsnoozeInboxIssueSchema,
      { issue_id: issueId, count: 0, discarded: 0 },
      { endpoint: "POST /api/inbox/issues/{issueId}/unsnooze" },
    );
  }

  // Cross-workspace unread summary: one entry per workspace the user belongs
  // to that has unread inbox items. Backs the workspace-switcher dot for
  // OTHER workspaces. Schema-guarded so a contract drift hides the dot rather
  // than crashing the sidebar.
  async getInboxUnreadSummary(signal?: AbortSignal, options?: { fresh?: boolean }): Promise<InboxWorkspaceUnread[]> {
    const url = options?.fresh ? "/api/inbox/unread-summary?fresh=1" : "/api/inbox/unread-summary";
    const raw = await this.fetch<unknown>(url, { signal });
    return parseWithFallback(raw, InboxUnreadSummarySchema, EMPTY_INBOX_UNREAD_SUMMARY, {
      endpoint: "GET /api/inbox/unread-summary",
    });
  }

  async markAllInboxRead(): Promise<{ count: number }> {
    return this.fetch("/api/inbox/mark-all-read", { method: "POST" });
  }

  /**
   * Reads every unread notification the caller has on one issue. `count` is
   * how many rows the server read, or `null` when the response did not say:
   * the write itself succeeded, so callers must not read `null` as "nothing
   * changed".
   */
  async markIssueInboxRead(issueId: string): Promise<{ count: number | null }> {
    const raw = await this.fetch<unknown>(`/api/inbox/issues/${issueId}/read`, { method: "POST" });
    return parseWithFallback<{ count: number | null }>(raw, InboxReadSchema, { count: null }, {
      endpoint: "POST /api/inbox/issues/{id}/read",
    });
  }

  async archiveAllInbox(): Promise<{ count: number }> {
    return this.fetch("/api/inbox/archive-all", { method: "POST" });
  }

  async archiveAllReadInbox(): Promise<{ count: number }> {
    return this.fetch("/api/inbox/archive-all-read", { method: "POST" });
  }

  async archiveCompletedInbox(): Promise<{ count: number }> {
    return this.fetch("/api/inbox/archive-completed", { method: "POST" });
  }

  async browserPush(request: {
    action: "check" | "subscribe" | "unsubscribe" | "focus" | "blur";
    user_id: string;
    subscription?: PushSubscriptionJSON;
    application_key?: string;
    tab?: string;
    classic?: boolean;
  }) {
    const raw = await this.fetch<unknown>("/api/me/browser-push", {
      method: "POST",
      body: JSON.stringify(request),
    });
    return parseWithFallback(
      raw, z.object({ public_key: z.string(), active: z.boolean() }),
      { public_key: "", active: false }, { endpoint: "POST /api/me/browser-push" },
    );
  }

  // Notification preferences
  //
  // `workspaceSlug` overrides the default `X-Workspace-Slug` header (which
  // follows the active workspace) so a caller can read a SPECIFIC workspace's
  // preferences — e.g. honoring the mute setting of the workspace an inbox
  // notification came from while the user is viewing a different one (#3766).
  async getNotificationPreferences(workspaceSlug?: string): Promise<NotificationPreferenceResponse> {
    const raw = await this.fetch<unknown>(
      "/api/notification-preferences",
      workspaceSlug ? { headers: { "X-Workspace-Slug": workspaceSlug } } : undefined,
    );
    return parseWithFallback(
      raw,
      NotificationPreferenceResponseSchema,
      EMPTY_NOTIFICATION_PREFERENCE_RESPONSE,
      { endpoint: "GET /api/notification-preferences" },
    );
  }

  async updateNotificationPreferences(
    preferences: NotificationPreferences,
    workspaceSlug?: string,
  ): Promise<NotificationPreferenceResponse> {
    const raw = await this.fetch<unknown>("/api/notification-preferences", {
      method: "PATCH",
      headers: workspaceHeader(workspaceSlug),
      body: JSON.stringify({ preferences }),
    });
    return parseWithFallback(
      raw,
      NotificationPreferenceResponseSchema,
      EMPTY_NOTIFICATION_PREFERENCE_RESPONSE,
      { endpoint: "PATCH /api/notification-preferences" },
    );
  }

  /**
   * Answer the one-time auto-archive question for every workspace where it is
   * pending. Answers with the active workspace's preferences.
   */
  async resolveAutoArchivePrompt(
    preferences: NotificationPreferences,
  ): Promise<NotificationPreferenceResponse> {
    const raw = await this.fetch<unknown>("/api/notification-preferences/auto-archive-prompt", {
      method: "POST",
      body: JSON.stringify({ preferences }),
    });
    return parseWithFallback(
      raw,
      NotificationPreferenceResponseSchema,
      EMPTY_NOTIFICATION_PREFERENCE_RESPONSE,
      { endpoint: "POST /api/notification-preferences/auto-archive-prompt" },
    );
  }

  // App Config
  async getConfig(): Promise<AppConfigResponse> {
    const raw = await this.fetch<unknown>("/api/config");
    return parseWithFallback<AppConfigResponse>(raw, AppConfigSchema, EMPTY_APP_CONFIG, {
      endpoint: "GET /api/config",
    });
  }

  // Theme store
  async listStoreThemes(): Promise<StoreTheme[]> {
    const raw = await this.fetch<unknown>("/api/theme-store/themes");
    return parseWithFallback(raw, StoreThemeListSchema, EMPTY_STORE_THEME_LIST, {
      endpoint: "GET /api/theme-store/themes",
    }).themes as StoreTheme[];
  }

  /** The theme's checked theme.zip, for the same reader as an imported theme. */
  async getStoreThemePackage(id: string): Promise<Uint8Array> {
    const res = await this.fetchRaw(`/api/theme-store/themes/${encodeURIComponent(id)}/package`);
    return new Uint8Array(await res.arrayBuffer());
  }

  // Fetched as bytes rather than linked: Desktop authenticates with a bearer
  // token that an <img> request would not carry.
  // The revision only keeps the browser's HTTP cache from answering for an
  // older screenshot; the server ignores it.
  async getStoreThemeScreenshot(
    id: string,
    mode: StoreThemeMode,
    revision?: string,
    signal?: AbortSignal,
  ): Promise<Blob> {
    const query = revision ? `?revision=${encodeURIComponent(revision)}` : "";
    const res = await this.fetchRaw(
      `/api/theme-store/themes/${encodeURIComponent(id)}/screenshots/${mode}${query}`,
      { signal },
    );
    return res.blob();
  }

  // Workspaces
  async listWorkspaces(): Promise<Workspace[]> {
    const raw = await this.fetch<unknown>("/api/workspaces");
    return parseWithFallback(raw, WorkspaceListItemSchema.array(), [] as Workspace[], {
      endpoint: "GET /api/workspaces",
    }) as Workspace[];
  }

  async setWorkspacePinned(id: string, pinned: boolean): Promise<{ pinned_at: string | null }> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${id}/pin`, {
      method: "PUT", body: JSON.stringify({ pinned }),
    });
    return parseWithFallback(raw, WorkspacePinnedSchema, { pinned_at: null }, { endpoint: "PUT /api/workspaces/{id}/pin" });
  }

  async createWorkspace(data: { name: string; slug: string; description?: string; context?: string; issue_prefix?: string }): Promise<Workspace> {
    return this.fetch("/api/workspaces", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateWorkspace(id: string, data: { name?: string; description?: string; context?: string; settings?: Record<string, unknown>; repos?: WorkspaceRepo[]; issue_prefix?: string; avatar_url?: string }): Promise<Workspace> {
    return this.fetch(`/api/workspaces/${id}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
  }

  async listPluginInstallations(workspaceId: string): Promise<PluginInstallationListResponse> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/plugins`);
    } catch (error) {
      if (error instanceof ApiError && error.status === 404) return EMPTY_PLUGIN_INSTALLATION_LIST;
      throw error;
    }
    return parseWithFallback(raw, PluginInstallationListResponseSchema, EMPTY_PLUGIN_INSTALLATION_LIST, {
      endpoint: "GET /api/workspaces/{id}/plugins",
    });
  }

  /**
   * The workspace's MCP server library. The response carries identity and
   * transport only — the stored entries are write-only server-side, so there
   * is nothing here to redact.
   */
  async listWorkspaceMcpServers(workspaceId: string): Promise<WorkspaceMcpServer[]> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/mcp-servers`);
    return parseWithFallback(raw, WorkspaceMcpServerListSchema, [] as WorkspaceMcpServer[], {
      endpoint: "GET /api/workspaces/{id}/mcp-servers",
    });
  }

  /**
   * Adds a server to the library. It is assigned to NO agent — an agent gets
   * it only through addAgentMcpServer.
   */
  async createWorkspaceMcpServer(
    workspaceId: string,
    name: string,
    config: Record<string, unknown>,
  ): Promise<WorkspaceMcpServer> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/mcp-servers`, {
      method: "POST",
      body: JSON.stringify({ name, config }),
    });
    return parseWithFallback(raw, WorkspaceMcpServerSchema, EMPTY_WORKSPACE_MCP_SERVER, {
      endpoint: "POST /api/workspaces/{id}/mcp-servers",
    });
  }

  /**
   * Renames a library entry, replaces its configuration, or both. Agents keep
   * their assignment across a rename because assignments key off the id.
   */
  async updateWorkspaceMcpServer(
    workspaceId: string,
    serverId: string,
    update: { name?: string; config?: Record<string, unknown> },
  ): Promise<WorkspaceMcpServer> {
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/mcp-servers/${encodeURIComponent(serverId)}`,
      { method: "PUT", body: JSON.stringify(update) },
    );
    return parseWithFallback(raw, WorkspaceMcpServerSchema, EMPTY_WORKSPACE_MCP_SERVER, {
      endpoint: "PUT /api/workspaces/{id}/mcp-servers/{serverId}",
    });
  }

  /** Removes a library entry and every assignment to it. */
  async deleteWorkspaceMcpServer(workspaceId: string, serverId: string): Promise<void> {
    await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/mcp-servers/${encodeURIComponent(serverId)}`,
      { method: "DELETE" },
    );
  }

  /** The workspace MCP servers assigned to this agent, with their toggles. */
  async listAgentMcpServers(agentId: string): Promise<WorkspaceMcpServer[]> {
    const raw = await this.fetch<unknown>(`/api/agents/${agentId}/mcp-servers`);
    return parseWithFallback(raw, WorkspaceMcpServerListSchema, [] as WorkspaceMcpServer[], {
      endpoint: "GET /api/agents/{id}/mcp-servers",
    });
  }

  /**
   * Gives one workspace server to this agent. Every write returns the
   * resulting assignment list, so the client never has to guess the state.
   */
  async addAgentMcpServer(agentId: string, serverId: string): Promise<WorkspaceMcpServer[]> {
    const raw = await this.fetch<unknown>(`/api/agents/${agentId}/mcp-servers`, {
      method: "POST",
      body: JSON.stringify({ server_id: serverId }),
    });
    return parseWithFallback(raw, WorkspaceMcpServerListSchema, [] as WorkspaceMcpServer[], {
      endpoint: "POST /api/agents/{id}/mcp-servers",
    });
  }

  async setAgentMcpServerEnabled(
    agentId: string,
    serverId: string,
    enabled: boolean,
  ): Promise<WorkspaceMcpServer[]> {
    const raw = await this.fetch<unknown>(
      `/api/agents/${agentId}/mcp-servers/${encodeURIComponent(serverId)}/enabled`,
      { method: "PUT", body: JSON.stringify({ enabled }) },
    );
    return parseWithFallback(raw, WorkspaceMcpServerListSchema, [] as WorkspaceMcpServer[], {
      endpoint: "PUT /api/agents/{id}/mcp-servers/{serverId}/enabled",
    });
  }

  async removeAgentMcpServer(agentId: string, serverId: string): Promise<WorkspaceMcpServer[]> {
    const raw = await this.fetch<unknown>(
      `/api/agents/${agentId}/mcp-servers/${encodeURIComponent(serverId)}`,
      { method: "DELETE" },
    );
    return parseWithFallback(raw, WorkspaceMcpServerListSchema, [] as WorkspaceMcpServer[], {
      endpoint: "DELETE /api/agents/{id}/mcp-servers/{serverId}",
    });
  }

  /** Everything published into this workspace, with its versions. */
  async listPluginPackages(workspaceId: string): Promise<PluginPackageListResponse> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/plugins/packages`);
    return parseWithFallback(raw, PluginPackageListResponseSchema, EMPTY_PLUGIN_PACKAGE_LIST, {
      endpoint: "GET /api/workspaces/{id}/plugins/packages",
    });
  }

  /**
   * Publishes an artifact bundle: a zip holding the manifest and every file it
   * names. This is the whole publishing path — a plugin author needs no server
   * of their own, and nothing about a published version changes afterwards.
   *
   * Not routed through `this.fetch`, for the same reason uploadFile is not: the
   * browser has to set the multipart boundary itself.
   */
  async publishPluginPackage(workspaceId: string, bundle: File): Promise<PluginPackage> {
    const formData = new FormData();
    formData.append("bundle", bundle);

    const credentialUsed = this.getToken();
    const res = await fetch(`${this.baseUrl}/api/workspaces/${workspaceId}/plugins/packages`, {
      method: "POST",
      headers: this.authHeaders(),
      body: formData,
      credentials: "include",
    });
    if (!res.ok) {
      if (res.status === 401) this.handleUnauthorized(credentialUsed);
      throw new Error(await this.parseErrorMessage(res, `Publishing failed: ${res.status}`));
    }
    const raw = (await res.json()) as unknown;
    return parseWithFallback(raw, PluginPackageSchema, EMPTY_PLUGIN_PACKAGE, {
      endpoint: "POST /api/workspaces/{id}/plugins/packages",
    });
  }

  async deletePluginPackage(workspaceId: string, packageId: string): Promise<void> {
    await this.fetch<void>(`/api/workspaces/${workspaceId}/plugins/packages/${packageId}`, { method: "DELETE" });
  }

  /** Mint one hosted document URL and its single-use bridge proof. */
  async getPluginSurfaceLaunch(workspaceId: string, installationId: string, surfaceKey: string): Promise<PluginSurfaceLaunch> {
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/plugins/${installationId}/surfaces/${encodeURIComponent(surfaceKey)}/launch`,
    );
    return parseWithFallback(raw, PluginSurfaceLaunchSchema, EMPTY_PLUGIN_SURFACE_LAUNCH, {
      endpoint: "GET /api/workspaces/{id}/plugins/{installationId}/surfaces/{surfaceKey}/launch",
    });
  }

  /**
   * Step one of the two-step install. Nothing is written: the response is what
   * the consent screen shows before an installation exists.
   */
  async previewPlugin(workspaceId: string, request: PluginPreviewRequest): Promise<PluginPreview> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/plugins/preview`, {
      method: "POST",
      readOnly: true,
      body: JSON.stringify(request),
    });
    return parseWithFallback(raw, PluginPreviewSchema, EMPTY_PLUGIN_PREVIEW, {
      endpoint: "POST /api/workspaces/{id}/plugins/preview",
    });
  }

  async installPlugin(workspaceId: string, request: PluginInstallRequest): Promise<PluginInstallation> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/plugins`, {
      method: "POST",
      body: JSON.stringify(request),
    });
    return parseWithFallback(raw, PluginInstallationSchema, EMPTY_PLUGIN_INSTALLATION, {
      endpoint: "POST /api/workspaces/{id}/plugins",
    });
  }

  async configurePlugin(workspaceId: string, installationId: string, request: PluginConfigRequest): Promise<PluginInstallation> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/plugins/${installationId}/config`, {
      method: "PUT",
      body: JSON.stringify(request),
    });
    return parseWithFallback(raw, PluginInstallationSchema, EMPTY_PLUGIN_INSTALLATION, {
      endpoint: "PUT /api/workspaces/{id}/plugins/{installationId}/config",
    });
  }

  async setPluginEnabled(workspaceId: string, installationId: string, enabled: boolean): Promise<PluginInstallation> {
    const action = enabled ? "enable" : "disable";
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/plugins/${installationId}/${action}`, {
      method: "POST",
    });
    return parseWithFallback(raw, PluginInstallationSchema, EMPTY_PLUGIN_INSTALLATION, {
      endpoint: `POST /api/workspaces/{id}/plugins/{installationId}/${action}`,
    });
  }

  /**
   * Performs one Action API call on behalf of a plugin surface.
   *
   * The surface has no credential — it asked the host over postMessage, and
   * this re-issues the call on the signed-in user's session. The installation
   * travels in a header the iframe cannot set for itself; the server derives
   * the workspace from it rather than trusting anything the client sends.
   */
  async callPluginAction(
    installationId: string,
    request: { method: "GET" | "POST" | "PATCH" | "PUT" | "DELETE"; path: string; body?: unknown; issueId?: string },
  ): Promise<unknown> {
    const query = request.path === "/context" && request.issueId
      ? `?issue_id=${encodeURIComponent(request.issueId)}`
      : "";
    return this.fetch<unknown>(`/api/plugin-bridge/v1${request.path}${query}`, {
      method: request.method,
      headers: { "X-Multica-Plugin-Installation": installationId },
      body: request.body === undefined ? undefined : JSON.stringify(request.body),
    });
  }

  /**
   * Invokes one hook on behalf of a person.
   *
   * `ui` comes from a button inside a surface, `manual` from the issue actions
   * menu or the command palette. Both block this request and only this request:
   * somebody is waiting for the answer. The `event` trigger never comes through
   * here — the host dispatches it, so no client can ask for one and inherit an
   * identity that is supposed to be the plugin's.
   */
  async invokePluginHook(
    installationId: string,
    hookKey: string,
    request: { trigger: "ui" | "manual"; issueId?: string; input?: unknown },
  ): Promise<PluginHookResult> {
    const raw = await this.fetch<unknown>(`/api/plugin-bridge/v1/hooks/${encodeURIComponent(hookKey)}`, {
      method: "POST",
      headers: { "X-Multica-Plugin-Installation": installationId },
      body: JSON.stringify({ trigger: request.trigger, issue_id: request.issueId, input: request.input }),
    });
    return parseWithFallback(raw, PluginHookResultSchema, {
      status: "ok",
      hook_key: hookKey,
      trigger: request.trigger,
      latency_ms: 0,
      attempts: 1,
    }, { endpoint: "POST /api/plugin-bridge/v1/hooks/{key}" });
  }

  async listPluginInvocations(workspaceId: string, installationId: string): Promise<PluginInvocation[]> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/plugins/${installationId}/invocations`);
    return parseWithFallback(raw, PluginInvocationListSchema, { invocations: [] }, {
      endpoint: "GET /api/workspaces/{id}/plugins/{installationId}/invocations",
    }).invocations;
  }

  /**
   * Lists what an `mcp`-transport hook's server currently offers.
   *
   * Read-only: discovering a tool adopts nothing. approvePluginMCPTools is the
   * grant, which is the difference from an `http` hook — that one declares a
   * single endpoint in a manifest an administrator already read, while an MCP
   * server decides its own tool list at runtime and can change it later.
   */
  async listPluginMCPTools(workspaceId: string, installationId: string, hookKey: string): Promise<PluginMCPTool[]> {
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/plugins/${installationId}/mcp/${encodeURIComponent(hookKey)}/tools`,
    );
    return parseWithFallback(raw, PluginMCPToolListSchema, { tools: [] }, {
      endpoint: "GET /api/workspaces/{id}/plugins/{installationId}/mcp/{hookKey}/tools",
    }).tools;
  }

  /**
   * Pins the approved tool set for one hook.
   *
   * `tools` is the COMPLETE set, not a delta — removing one is the same request
   * shape as adding one, so there is no way to think you revoked something and
   * have it stay. An empty array withdraws the hook entirely.
   */
  async approvePluginMCPTools(
    workspaceId: string,
    installationId: string,
    hookKey: string,
    tools: string[],
  ): Promise<PluginInstallation> {
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/plugins/${installationId}/mcp/${encodeURIComponent(hookKey)}/tools`,
      { method: "PUT", body: JSON.stringify({ tools }) },
    );
    return parseWithFallback(raw, PluginInstallationSchema, EMPTY_PLUGIN_INSTALLATION, {
      endpoint: "PUT /api/workspaces/{id}/plugins/{installationId}/mcp/{hookKey}/tools",
    });
  }

  async uninstallPlugin(workspaceId: string, installationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/plugins/${installationId}`, {
      method: "DELETE",
    });
  }

  // Members
  async listMembers(workspaceId: string): Promise<MemberWithUser[]> {
    return this.fetch(`/api/workspaces/${workspaceId}/members`, {
      headers: { "X-Client-Capabilities": WORKSPACE_GUESTS_CAPABILITY },
    });
  }

  async createMember(workspaceId: string, data: CreateMemberRequest): Promise<Invitation> {
    return this.fetch(`/api/workspaces/${workspaceId}/members`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateMember(workspaceId: string, memberId: string, data: UpdateMemberRequest): Promise<MemberWithUser> {
    return this.fetch(`/api/workspaces/${workspaceId}/members/${memberId}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
  }

  async setMemberProjects(workspaceId: string, memberId: string, projectIds: string[]): Promise<MemberWithUser> {
    return this.fetch(`/api/workspaces/${workspaceId}/members/${memberId}/projects`, {
      method: "PUT",
      body: JSON.stringify({ project_ids: projectIds }),
    });
  }

  async deleteMember(workspaceId: string, memberId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/members/${memberId}`, {
      method: "DELETE",
    });
  }

  async leaveWorkspace(workspaceId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/leave`, {
      method: "POST",
    });
  }

  // Invitations
  async listWorkspaceInvitations(workspaceId: string): Promise<Invitation[]> {
    return this.fetch(`/api/workspaces/${workspaceId}/invitations`, {
      headers: { "X-Client-Capabilities": WORKSPACE_GUESTS_CAPABILITY },
    });
  }

  async revokeInvitation(workspaceId: string, invitationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/invitations/${invitationId}`, {
      method: "DELETE",
    });
  }

  async listMyInvitations(): Promise<Invitation[]> {
    return this.fetch("/api/invitations");
  }

  async getInvitation(invitationId: string): Promise<Invitation> {
    return this.fetch(`/api/invitations/${invitationId}`);
  }

  async acceptInvitation(invitationId: string): Promise<MemberWithUser> {
    return this.fetch(`/api/invitations/${invitationId}/accept`, {
      method: "POST",
    });
  }

  async declineInvitation(invitationId: string): Promise<void> {
    await this.fetch(`/api/invitations/${invitationId}/decline`, {
      method: "POST",
    });
  }

  async createShareLink(workspaceId: string, data: { role?: string; expires_in?: number; max_uses?: number }): Promise<ShareLink> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/share-links`, {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, ShareLinkSchema, EMPTY_SHARE_LINK, {
      endpoint: "POST /api/workspaces/{id}/share-links",
    });
  }

  async listShareLinks(workspaceId: string): Promise<ShareLink[]> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/share-links`);
    return parseWithFallback(raw, ShareLinkListResponseSchema, [], {
      endpoint: "GET /api/workspaces/{id}/share-links",
    });
  }

  async revokeShareLink(workspaceId: string, linkId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/share-links/${linkId}`, {
      method: "DELETE",
    });
  }

  async joinByShareLink(code: string): Promise<{ member: MemberWithUser; workspace_id: string; workspace_slug: string }> {
    const raw = await this.fetch<unknown>("/api/share-links/join", {
      method: "POST",
      body: JSON.stringify({ code }),
    });
    return parseWithFallback(raw, JoinShareLinkResponseSchema, EMPTY_JOIN_SHARE_LINK_RESPONSE, {
      endpoint: "POST /api/share-links/join",
    });
  }

  async getShareLinkInfo(code: string): Promise<ShareLinkInfo> {
    const raw = await this.fetch<unknown>(`/api/share-links/${encodeURIComponent(code)}`);
    return parseWithFallback(raw, ShareLinkInfoSchema, EMPTY_SHARE_LINK_INFO, {
      endpoint: "GET /api/share-links/{code}",
    });
  }

  async deleteWorkspace(workspaceId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}`, {
      method: "DELETE",
    });
  }

  // Skills
  async listSkills(options?: {
    requireValidResponse?: boolean;
    workspaceSlug?: string;
  }): Promise<SkillSummary[]> {
    const raw = await this.fetch<unknown>("/api/skills", {
      headers: options?.workspaceSlug ? { "X-Workspace-Slug": options.workspaceSlug } : undefined,
    });
    // Rendering can degrade to an empty list; absence checks must fail closed.
    const skills = parseWithFallback<SkillSummary[] | null>(
      raw,
      options?.requireValidResponse ? SkillSummaryListSchema.removeDefault() : SkillSummaryListSchema,
      options?.requireValidResponse ? null : EMPTY_SKILL_SUMMARY_LIST,
      { endpoint: "GET /api/skills" },
    );
    if (skills === null) throw new Error("Invalid skill list response");
    return skills;
  }

  async getSkill(id: string): Promise<Skill> {
    const raw = await this.fetch<unknown>(`/api/skills/${id}`);
    return requireSkill(raw, "GET /api/skills/:id");
  }

  async createSkill(data: CreateSkillRequest): Promise<Skill> {
    return this.fetch("/api/skills", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateSkill(id: string, data: UpdateSkillRequest): Promise<Skill> {
    const raw = await this.fetch<unknown>(`/api/skills/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
    return requireSkill(raw, "PUT /api/skills/:id");
  }

  async deleteSkill(id: string): Promise<void> {
    await this.fetch(`/api/skills/${id}`, { method: "DELETE" });
  }

  async importSkill(data: { url: string }): Promise<Skill> {
    return this.fetch("/api/skills/import", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  /**
   * Imports a skill from a local .skill / .zip archive. Not routed through
   * `this.fetch`: the browser has to set the multipart boundary itself.
   *
   * The archive path always returns a structured `{ status, skill, reason }`
   * body. Created/updated responses yield the skill; anything else throws
   * with the server's reason (or `error`) so the dialog can show it.
   */
  async importSkillArchive(
    file: File,
    onConflict?: "fail" | "overwrite" | "rename" | "skip",
    options?: { workspaceSlug: string },
  ): Promise<Skill> {
    const formData = new FormData();
    formData.append("file", file, file.name || "skill.zip");
    if (onConflict) formData.append("on_conflict", onConflict);

    let res: Response;
    try {
      res = await this.fetchRaw("/api/skills/import", {
        method: "POST",
        body: formData,
        // Pin retries to the workspace that owns this import queue.
        headers: options ? { "X-Workspace-Slug": options.workspaceSlug } : undefined,
      });
    } catch (err) {
      throw remapSkillImportError(err);
    }

    const raw = (await res.json()) as unknown;
    return skillFromImportResult(raw, "POST /api/skills/import");
  }

  // Re-downloads the skill from its stored config.origin source, replacing
  // name/description/content/files in place while preserving the skill id and
  // its agent bindings.
  async refreshSkill(id: string): Promise<Skill> {
    const raw = await this.fetch<unknown>(`/api/skills/${id}/refresh`, {
      method: "POST",
    });
    return parseWithFallback(raw, SkillSchema, EMPTY_SKILL, {
      endpoint: "POST /api/skills/:id/refresh",
    });
  }

  // Content history, newest first. Metadata only; fetch one version for its
  // snapshot.
  async listSkillVersions(skillId: string): Promise<SkillVersionSummary[]> {
    const raw = await this.fetch<unknown>(`/api/skills/${skillId}/versions`);
    return parseWithFallback(
      raw,
      SkillVersionSummaryListSchema,
      EMPTY_SKILL_VERSION_SUMMARY_LIST,
      { endpoint: "GET /api/skills/:id/versions" },
    );
  }

  async getSkillVersion(skillId: string, version: number): Promise<SkillVersion> {
    const raw = await this.fetch<unknown>(
      `/api/skills/${skillId}/versions/${version}`,
    );
    return parseWithFallback(raw, SkillVersionSchema, EMPTY_SKILL_VERSION, {
      endpoint: "GET /api/skills/:id/versions/:version",
    });
  }

  // Writes the version's snapshot back to the skill. The server records the
  // result as a new latest version.
  async restoreSkillVersion(skillId: string, version: number): Promise<Skill> {
    const raw = await this.fetch<unknown>(
      `/api/skills/${skillId}/versions/${version}/restore`,
      { method: "POST" },
    );
    return parseWithFallback(raw, SkillSchema, EMPTY_SKILL, {
      endpoint: "POST /api/skills/:id/versions/:version/restore",
    });
  }

  async setAgentSkills(agentId: string, data: SetAgentSkillsRequest): Promise<void> {
    await this.fetch(`/api/agents/${agentId}/skills`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  // Incremental attach: POST /skills/add only inserts the given ids (the
  // server upserts with ON CONFLICT DO NOTHING), so callers don't need to
  // read the agent's current skill set first.
  async addAgentSkills(agentId: string, data: SetAgentSkillsRequest): Promise<void> {
    await this.fetch(`/api/agents/${agentId}/skills/add`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

	async setAgentSkillEnabled(agentId: string, skillId: string, enabled: boolean): Promise<void> {
		await this.fetch(`/api/agents/${agentId}/skills/${skillId}/enabled`, {
			method: "PUT",
			body: JSON.stringify({ enabled }),
		});
	}

  async setAgentRuntimeSkillEnabled(
    agentId: string,
    data: SetAgentRuntimeSkillEnabledRequest,
  ): Promise<void> {
    await this.fetch(`/api/agents/${agentId}/runtime-skills/enabled`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

	async removeAgentSkill(agentId: string, skillId: string): Promise<void> {
		await this.fetch(`/api/agents/${agentId}/skills/${skillId}`, {
			method: "DELETE",
		});
	}

  // Personal Access Tokens
  async listPersonalAccessTokens(): Promise<PersonalAccessToken[]> {
    return this.fetch("/api/tokens");
  }

  async createPersonalAccessToken(data: CreatePersonalAccessTokenRequest): Promise<CreatePersonalAccessTokenResponse> {
    return this.fetch("/api/tokens", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async revokePersonalAccessToken(id: string): Promise<void> {
    await this.fetch(`/api/tokens/${id}`, { method: "DELETE" });
  }

  // Public MCP OAuth 2.1
  async getMcpOAuthClientInfo(params: {
    client_id: string;
    redirect_uri: string;
    resource?: string;
    scope?: string;
  }): Promise<McpOAuthClientInfo> {
    const query = new URLSearchParams({
      client_id: params.client_id,
      redirect_uri: params.redirect_uri,
    });
    if (params.resource) query.set("resource", params.resource);
    if (params.scope) query.set("scope", params.scope);
    return this.fetch(`/api/oauth/mcp/client?${query.toString()}`);
  }

  async authorizeMcpOAuth(
    data: AuthorizeMcpOAuthRequest,
  ): Promise<AuthorizeMcpOAuthResponse> {
    return this.fetch("/api/oauth/mcp/authorize", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async listMcpOAuthGrants(): Promise<McpOAuthGrant[]> {
    const raw = await this.fetch<unknown>("/api/oauth/mcp/grants");
    return parseWithFallback(raw, McpOAuthGrantListSchema, [], {
      endpoint: "GET /api/oauth/mcp/grants",
    }) as McpOAuthGrant[];
  }

  async revokeMcpOAuthGrant(id: string): Promise<void> {
    await this.fetch(`/api/oauth/mcp/grants/${id}`, { method: "DELETE" });
  }

  async listMcpCallLogs(
    params?: ListMcpCallLogsParams,
  ): Promise<ListMcpCallLogsResponse> {
    const query = new URLSearchParams();
    if (params?.scope) query.set("scope", params.scope);
    if (params?.action && params.action !== "all") query.set("action", params.action);
    if (params?.status && params.status !== "all") query.set("status", params.status);
    if (params?.client) query.set("client", params.client);
    if (params?.comment_id) query.set("comment_id", params.comment_id);
    if (params?.before) query.set("before", params.before);
    if (params?.include_clients === false) query.set("include_clients", "false");
    if (params?.limit) query.set("limit", String(params.limit));
    const qs = query.toString();
    const path = qs ? `/api/mcp/logs?${qs}` : "/api/mcp/logs";
    const raw = await this.fetch<unknown>(path);
    return parseWithFallback(
      raw,
      ListMcpCallLogsResponseSchema,
      { logs: [], clients: [], has_more: false },
      { endpoint: "GET /api/mcp/logs" },
    ) as ListMcpCallLogsResponse;
  }

  // File Upload & Attachments
  async uploadFile(
    file: File,
    opts?: { issueId?: string; commentId?: string; chatSessionId?: string },
    // Optional abort signal so a module-level upload coordinator (MUL-5181)
    // can cancel an in-flight upload on logout. When aborted, `fetch` rejects
    // with an AbortError, which the coordinator distinguishes from a real
    // failure via `signal.aborted` / `err.name === "AbortError"`.
    signal?: AbortSignal,
  ): Promise<Attachment> {
    const formData = new FormData();
    formData.append("file", file);
    if (opts?.issueId) formData.append("issue_id", opts.issueId);
    if (opts?.commentId) formData.append("comment_id", opts.commentId);
    if (opts?.chatSessionId) formData.append("chat_session_id", opts.chatSessionId);

    const rid = createRequestId();
    const start = Date.now();
    this.logger.info("→ POST /api/upload-file", { rid });

    const credentialUsed = this.getToken();
    const res = await fetch(`${this.baseUrl}/api/upload-file`, {
      method: "POST",
      headers: this.authHeaders(),
      body: formData,
      credentials: "include",
      signal,
    });

    if (!res.ok) {
      if (res.status === 401) this.handleUnauthorized(credentialUsed);
      // An ApiError, so callers can branch on the body's `code` (for example
      // storage_limit_reached) instead of the message.
      const { message, body } = await this.parseErrorBody(res, `Upload failed: ${res.status}`);
      this.logger.error(`← ${res.status} /api/upload-file`, { rid, duration: `${Date.now() - start}ms`, error: message });
      throw new ApiError(message, res.status, res.statusText, body);
    }

    this.logger.info(`← ${res.status} /api/upload-file`, { rid, duration: `${Date.now() - start}ms` });
    const raw = (await res.json()) as unknown;
    return parseWithFallback(raw, AttachmentResponseSchema, EMPTY_ATTACHMENT, {
      endpoint: "POST /api/upload-file",
    });
  }

  // Chat Sessions
  async listChatSessions(
    params?: { status?: string },
    workspace?: WorkspaceScope,
  ): Promise<ChatSession[]> {
    const query = params?.status ? `?status=${params.status}` : "";
    const raw: unknown = await this.fetch(`/api/chat/sessions${query}`, {
      headers: workspaceHeader(workspace),
    });
    return parseWithFallback(raw, ChatSessionListSchema, EMPTY_CHAT_SESSION_LIST, {
      endpoint: "GET /api/chat/sessions",
    });
  }

  async createChatSession(
    data: {
      agent_id: string;
      title?: string;
      project_id?: string | null;
    },
    workspace?: WorkspaceScope,
  ): Promise<ChatSession> {
    return this.fetch("/api/chat/sessions", {
      method: "POST",
      headers: workspaceHeader(workspace),
      body: JSON.stringify(data),
    });
  }

  async deleteChatSession(id: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${id}`, { method: "DELETE" });
  }

  // Refresh the quick-action suggestions for a session's latest assistant turn.
  // Fire-and-forget: the server enqueues a background regeneration pass and the
  // refreshed pills arrive over the chat:quick_actions realtime event, so the
  // caller anchors its pending placeholder on the turn it already knows rather
  // than on this response.
  // Refresh the quick actions for the given assistant turn. Sends the message
  // id the caller is refreshing so the server can atomically confirm it is still
  // the session's latest turn (409 otherwise) — that keeps the client's pending
  // marker aligned with the turn chat:quick_actions will resolve, with no
  // response reconciliation needed even under a WS-before-HTTP race (MUL-5149).
  async regenerateChatQuickActions(
    sessionId: string,
    messageId: string,
  ): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/quick-actions/regenerate`, {
      method: "POST",
      body: JSON.stringify({ message_id: messageId }),
    });
  }

  async updateChatSession(
    id: string,
    data: { title: string } | { project_id: string | null },
  ): Promise<ChatSession> {
    return this.fetch(`/api/chat/sessions/${id}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
  }

  async setChatSessionPinned(id: string, pinned: boolean): Promise<ChatSession> {
    return this.fetch(`/api/chat/sessions/${id}/pin`, {
      method: "PATCH",
      body: JSON.stringify({ pinned }),
    });
  }

  async setChatSessionArchived(id: string, archived: boolean): Promise<ChatSession> {
    return this.fetch(`/api/chat/sessions/${id}/archive`, {
      method: "PATCH",
      body: JSON.stringify({ archived }),
    });
  }

  // Quick-agent bar: per-user pinned agents.
  async listChatPinnedAgents(workspace?: WorkspaceScope): Promise<ChatPinnedAgent[]> {
    return this.fetch("/api/chat/pinned-agents", { headers: workspaceHeader(workspace) });
  }

  async pinChatAgent(agentId: string): Promise<ChatPinnedAgent> {
    return this.fetch("/api/chat/pinned-agents", {
      method: "POST",
      body: JSON.stringify({ agent_id: agentId }),
    });
  }

  async unpinChatAgent(agentId: string): Promise<void> {
    await this.fetch(`/api/chat/pinned-agents/${agentId}`, { method: "DELETE" });
  }

  async listChatMessages(sessionId: string): Promise<ChatMessage[]> {
    const raw: unknown = await this.fetch(`/api/chat/sessions/${sessionId}/messages`);
    return parseWithFallback(raw, ChatMessageListSchema, EMPTY_CHAT_MESSAGE_LIST, {
      endpoint: "GET /api/chat/sessions/:id/messages",
    });
  }

  async listChatMessagesPage(
    sessionId: string,
    params: { before?: { created_at: string; id: string } | null; limit?: number } = {},
  ): Promise<ChatMessagesPage> {
    const limit = params.limit ?? 50;
    const query = new URLSearchParams({ limit: String(limit) });
    if (params.before) {
      query.set("before_created_at", params.before.created_at);
      query.set("before_id", params.before.id);
    }
    try {
      const raw: unknown = await this.fetch(
        `/api/chat/sessions/${sessionId}/messages/page?${query.toString()}`,
      );
      return parseWithFallback(
        raw,
        ChatMessagesPageSchema,
        { messages: [], limit, has_more: false, next_cursor: null },
        {
          endpoint: "GET /api/chat/sessions/:id/messages/page",
        },
      );
    } catch (err) {
      // Deployment-order compatibility: a backend deployed before this endpoint
      // existed returns 404 for the unknown route. Fall back to the legacy
      // full-list endpoint so chat never white-screens regardless of whether
      // the server or the client deploys first. Only the initial (cursorless)
      // page falls back — the legacy endpoint returns every message at once, so
      // the fallback page reports has_more: false and there is no follow-up
      // request to translate. A 404 on a cursor request is an unexpected state
      // and propagates instead of duplicating the whole list.
      if (err instanceof ApiError && err.status === 404 && !params.before) {
        const messages = await this.listChatMessages(sessionId);
        return { messages, limit, has_more: false, next_cursor: null };
      }
      throw err;
    }
  }

  async sendChatMessage(
    sessionId: string,
    content: string,
    attachmentIds?: string[],
    options?: ChatSendOptions & { workspace?: WorkspaceScope },
  ): Promise<SendChatMessageResponse> {
    const body: {
      content: string;
      steer: boolean;
      preserve_order?: boolean;
      attachment_ids?: string[];
      quoted_message_id?: string;
      resend_message_id?: string;
      expected_runtime_id?: string;
    } = { content, steer: options?.queue !== true };
    if (options?.preserveOrder) body.preserve_order = true;
    if (options?.quotedMessage) body.quoted_message_id = options.quotedMessage.id;
    if (options?.resendMessageId) body.resend_message_id = options.resendMessageId;
    if (options?.expectedRuntimeId) body.expected_runtime_id = options.expectedRuntimeId;
    if (attachmentIds && attachmentIds.length > 0) {
      body.attachment_ids = attachmentIds;
    }
    const raw = await this.fetch<unknown>(`/api/chat/sessions/${sessionId}/messages`, {
      method: "POST",
      headers: workspaceHeader(options?.workspace),
      body: JSON.stringify(body),
    });
    const response = parseWithFallback<SendChatMessageResponse | null>(
      raw,
      SendChatMessageResponseSchema,
      null,
      { endpoint: "POST /api/chat/sessions/:id/messages" },
    );
    if (!response) throw new Error("invalid send chat message response");
    return response;
  }

  async startMikaOnboarding(
    sessionId: string,
    data: {
      language: "en" | "zh" | "ko" | "ja";
    },
    workspaceSlug?: string,
  ): Promise<StartMikaOnboardingResponse> {
    const raw = await this.fetch<unknown>(`/api/chat/sessions/${sessionId}/onboarding`, {
      method: "POST",
      headers: workspaceHeader(workspaceSlug),
      body: JSON.stringify(data),
    });
    return parseWithFallback(
      raw,
      StartMikaOnboardingResponseSchema,
      { started: false },
      { endpoint: "POST /api/chat/sessions/:id/onboarding" },
    );
  }

  async getPendingChatTask(sessionId: string): Promise<ChatPendingTask> {
    const raw = await this.fetch<unknown>(`/api/chat/sessions/${sessionId}/pending-task`);
    return parseWithFallback(raw, ChatPendingTaskSchema, EMPTY_CHAT_PENDING_TASK, {
      endpoint: "GET /api/chat/sessions/:id/pending-task",
    });
  }

  async prioritizeQueuedChatTask(
    sessionId: string,
    taskId: string,
  ): Promise<PrioritizeQueuedChatTaskResponse> {
    const raw = await this.fetch<unknown>(
      `/api/chat/sessions/${sessionId}/queued-tasks/${taskId}/prioritize`,
      { method: "POST" },
    );
    return parseWithFallback(
      raw,
      PrioritizeQueuedChatTaskResponseSchema,
      EMPTY_PRIORITIZE_QUEUED_CHAT_TASK_RESPONSE,
      { endpoint: "POST /api/chat/sessions/:id/queued-tasks/:taskId/prioritize" },
    );
  }

  async reorderQueuedChatTasks(
    sessionId: string,
    taskIds: string[],
  ): Promise<ReorderQueuedChatTasksResponse> {
    const raw = await this.fetch<unknown>(
      `/api/chat/sessions/${sessionId}/queued-tasks/reorder`,
      {
        method: "POST",
        body: JSON.stringify({ task_ids: taskIds }),
      },
    );
    return parseWithFallback(
      raw,
      ReorderQueuedChatTasksResponseSchema,
      EMPTY_REORDER_QUEUED_CHAT_TASKS_RESPONSE,
      { endpoint: "POST /api/chat/sessions/:id/queued-tasks/reorder" },
    );
  }

  async updateQueuedChatTask(
    sessionId: string,
    taskId: string,
    content: string,
  ): Promise<ChatQueuedTask> {
    const raw = await this.fetch<unknown>(
      `/api/chat/sessions/${sessionId}/queued-tasks/${taskId}`,
      {
        method: "PATCH",
        body: JSON.stringify({ content }),
      },
    );
    return parseWithFallback(
      raw,
      ChatQueuedTaskSchema,
      EMPTY_CHAT_QUEUED_TASK,
      { endpoint: "PATCH /api/chat/sessions/:id/queued-tasks/:taskId" },
    );
  }

  async clearQueuedChatTasks(sessionId: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/queued-tasks`, {
      method: "DELETE",
    });
  }

  /**
   * Pending deferred-cancellation draft restores for a session (#5219).
   * A 404 means the backend predates the endpoint — treat as "nothing
   * pending" so older servers never error the composer.
   */
  async listChatDraftRestores(sessionId: string): Promise<ChatDraftRestoresResponse> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>(`/api/chat/sessions/${sessionId}/draft-restores`);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        return { restores: [] };
      }
      throw err;
    }
    return parseWithFallback(raw, ChatDraftRestoresResponseSchema, EMPTY_CHAT_DRAFT_RESTORES, {
      endpoint: "GET /api/chat/sessions/{id}/draft-restores",
    });
  }

  /** Idempotent consume — deleting an already-consumed restore is a 204 no-op. */
  async consumeChatDraftRestore(sessionId: string, restoreId: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/draft-restores/${restoreId}`, {
      method: "DELETE",
    });
  }

  /** A 404 means the backend predates chat wakeups: nothing to show. */
  async listChatSessionWakeups(sessionId: string): Promise<ChatWakeup[]> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>(`/api/chat/sessions/${sessionId}/wakeups`);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return [];
      throw err;
    }
    return parseWithFallback(raw, ChatWakeupListSchema, EMPTY_CHAT_WAKEUP_LIST, {
      endpoint: "GET /api/chat/sessions/{id}/wakeups",
    });
  }

  async rescheduleChatWakeup(sessionId: string, wakeupId: string, timing: ChatWakeupTiming): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/wakeups/${wakeupId}`, {
      method: "PATCH",
      body: JSON.stringify(timing),
    });
  }

  async cancelChatWakeup(sessionId: string, wakeupId: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/wakeups/${wakeupId}/cancel`, {
      method: "POST",
    });
  }

  /** Undoes a cancel the person just made; the server refuses it later on. */
  async restoreChatWakeup(sessionId: string, wakeupId: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/wakeups/${wakeupId}/restore`, {
      method: "POST",
    });
  }

  async retryChatWakeup(sessionId: string, wakeupId: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/wakeups/${wakeupId}/retry`, {
      method: "POST",
    });
  }

  async fireChatWakeup(sessionId: string, wakeupId: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/wakeups/${wakeupId}/fire`, {
      method: "POST",
    });
  }

  async listMyChatWakeups(): Promise<ChatWakeup[]> {
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>(`/api/chat/my-wakeups`);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return [];
      throw err;
    }
    return parseWithFallback(raw, ChatWakeupListSchema, EMPTY_CHAT_WAKEUP_LIST, {
      endpoint: "GET /api/chat/my-wakeups",
    });
  }

  async listPendingChatTasks(workspace?: WorkspaceScope): Promise<PendingChatTasksResponse> {
    return this.fetch(`/api/chat/pending-tasks`, { headers: workspaceHeader(workspace) });
  }

  async hasAnyPendingChatTasks(workspace?: WorkspaceScope): Promise<HasPendingChatTasksResponse> {
    return this.fetch(`/api/chat/pending-tasks/has-any`, { headers: workspaceHeader(workspace) });
  }

  async projectChatActivity(workspace: WorkspaceScope, session?: string): Promise<ProjectChatActivity[]> {
    const query = session ? `?session=${encodeURIComponent(session)}` : "";
    const raw = await this.fetch<unknown>("/api/chat/project-activity" + query, { headers: workspaceHeader(workspace) });
    return parseWithFallback(raw, ProjectChatActivitySchema, [], { endpoint: "GET /api/chat/project-activity" });
  }

  async readProjectReply(workspaceId: string, session: string, message: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${encodeURIComponent(session)}/read?through=${encodeURIComponent(message)}`, {
      method: "POST",
      headers: workspaceHeader({ workspaceId }),
    });
  }

  async markChatSessionRead(sessionId: string): Promise<void> {
    await this.fetch(`/api/chat/sessions/${sessionId}/read`, { method: "POST" });
  }

  // Advertises the durable draft-restore capability (#5219). The server only
  // defers the empty-transcript judgment — and therefore only withholds the
  // synchronous restore from the response — for clients that send this; without
  // it we would be treated as a pre-#5219 client and get the legacy behaviour.
  async cancelTaskById(
    taskId: string,
    options?: {
      queuedAction?: "edit" | "remove";
      sessionId?: string;
      workspace?: WorkspaceScope;
    },
  ): Promise<CancelTaskResponse> {
    const params = new URLSearchParams();
    if (options?.queuedAction) {
      if (!options.sessionId) throw new Error("sessionId is required for queued-only cancellation");
      params.set("expected_status", "queued");
      params.set("chat_session_id", options.sessionId);
      params.set("queue_action", options.queuedAction);
    }
    const query = params.size > 0 ? `?${params}` : "";
    const raw = await this.fetch<unknown>(`/api/tasks/${taskId}/cancel${query}`, {
      method: "POST",
      headers: {
        ...workspaceHeader(options?.workspace),
        "X-Client-Capabilities": CHAT_DRAFT_RESTORE_CAPABILITY,
      },
    });
    return parseWithFallback(raw, CancelTaskResponseSchema, EMPTY_CANCEL_TASK_RESPONSE, {
      endpoint: "POST /api/tasks/{taskId}/cancel",
    });
  }

  async listAttachments(issueId: string): Promise<Attachment[]> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/attachments`);
    return parseWithFallback<Attachment[]>(raw, AttachmentListSchema, [], {
      endpoint: "GET /api/issues/:id/attachments",
    });
  }

  // Fetches a fresh attachment metadata record. The server re-signs
  // `download_url` on every call (30 min expiry), so the click-time
  // download flow uses this endpoint to avoid handing the user a stale
  // signed URL cached in TanStack Query.
  // `workspace` targets the workspace that owns the attachment when it is not
  // the current one (a link pasted from another workspace).
  async getAttachment(id: string, workspace?: WorkspaceScope): Promise<Attachment> {
    const raw = await this.fetch<unknown>(`/api/attachments/${id}`, {
      headers: workspaceHeader(workspace),
    });
    return parseWithFallback(raw, AttachmentResponseSchema, EMPTY_ATTACHMENT, {
      endpoint: "GET /api/attachments/{id}",
    });
  }

  // The Markdown download path resolves the attachment's own workspace and
  // checks membership there. Its link may be pasted into another workspace.
  async getAttachmentForDownload(id: string): Promise<Attachment> {
    const raw = await this.fetch<unknown>(`/api/attachments/${id}/download-metadata`);
    return parseWithFallback(raw, AttachmentResponseSchema, EMPTY_ATTACHMENT, {
      endpoint: "GET /api/attachments/{id}/download-metadata",
    });
  }

  // Fetches the text of a text-previewable attachment. The server converts
  // UTF-16 files with a byte order mark to UTF-8 and sends other bytes as is.
  //
  // The endpoint sidesteps CloudFront CORS (not configured on the CDN) and
  // bypasses Content-Disposition: attachment for the `text/*` family, both
  // of which would otherwise prevent the renderer from getting the body.
  // The server always replies with `text/plain; charset=utf-8` for safety;
  // the original MIME ships back in the `X-Original-Content-Type` header so
  // the preview dispatcher can choose between markdown / html / plain code.
  //
  // Routes through `fetchRaw` so it inherits the standard auth headers,
  // 401 → handleUnauthorized recovery, request-id logging, and ApiError
  // shape. 413 / 415 are translated to typed `Preview*Error` instances so
  // the modal can render specific fallbacks instead of generic failure.
  async getAttachmentTextContent(
    id: string,
    workspace?: WorkspaceScope,
  ): Promise<{ text: string; originalContentType: string }> {
    let res: Response;
    try {
      res = await this.fetchRaw(`/api/attachments/${id}/content`, {
        headers: workspaceHeader(workspace),
      });
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.status === 413) throw new PreviewTooLargeError();
        if (err.status === 415) throw new PreviewUnsupportedError();
      }
      throw err;
    }
    return {
      text: await res.text(),
      originalContentType: res.headers.get("X-Original-Content-Type") ?? "",
    };
  }

  // Fetches the raw bytes of an allowlisted client-parsed binary attachment
  // (XLSX, DOCX, ZIP, TAR/TGZ/TAR.GZ) through the authenticated binary-preview
  // proxy. Mirrors getAttachmentTextContent so 413 / 415 translate to the same
  // typed Preview*Error fallbacks.
  async getAttachmentBinaryContent(
    id: string,
    workspace?: WorkspaceScope,
  ): Promise<{ data: ArrayBuffer; originalContentType: string }> {
    let res: Response;
    try {
      res = await this.fetchRaw(`/api/attachments/${id}/preview-binary`, {
        headers: workspaceHeader(workspace),
      });
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.status === 413) throw new PreviewTooLargeError();
        if (err.status === 415) throw new PreviewUnsupportedError();
      }
      throw err;
    }
    return {
      data: await res.arrayBuffer(),
      originalContentType: res.headers.get("X-Original-Content-Type") ?? "",
    };
  }

  // Fetches the raw bytes of an attachment through the unified download
  // endpoint.
  //
  // This is the last-resort inline-media path for deployments where the
  // server has no natively-loadable URL to offer. `GET /api/attachments/{id}`
  // only upgrades `download_url` to a signed storage URL under CloudFront
  // signing or presign mode; in **proxy** mode (self-hosted MinIO or any
  // storage endpoint on an internal host, which the default `auto` mode
  // classifies as proxy) it returns the auth-gated API path again. Clients
  // that cannot ride the session cookie on a native `<img>` resource fetch —
  // Desktop's file:// renderer, the mobile webview, split-origin web — get
  // the bytes here and render them from an object URL instead.
  //
  // Routes through `fetchRaw` so it inherits the standard auth headers,
  // 401 → handleUnauthorized recovery, request-id logging and ApiError shape.
  // Callers must only reach for this once the metadata refresh has shown
  // there is no signed URL: in the other modes the endpoint 302s to storage,
  // where CORS is not configured for a JS fetch.
  async getAttachmentBlob(id: string, signal?: AbortSignal): Promise<Blob> {
    const res = await this.fetchRaw(`/api/attachments/${id}/download`, { signal });
    return res.blob();
  }

  // Thumbnail bytes for clients that cannot load the auth-gated thumbnail
  // path as a native <img> src (see getAttachmentBlob). Always proxied by the
  // API, so unlike /download there is no storage redirect to worry about.
  async getAttachmentThumbnailBlob(id: string, signal?: AbortSignal): Promise<Blob> {
    const res = await this.fetchRaw(`/api/attachments/${id}/thumbnail`, { signal });
    return res.blob();
  }

  // The original bytes of an image that has a thumbnail, for copying it from
  // a tile. Proxied by the API in every storage mode, so script can read it.
  async getAttachmentOriginalBlob(id: string, signal?: AbortSignal): Promise<Blob> {
    const res = await this.fetchRaw(`/api/attachments/${id}/original`, { signal });
    return res.blob();
  }

  // Projects
  async listProjects(params?: { status?: string; include_archived?: boolean }): Promise<ListProjectsResponse> {
    const search = new URLSearchParams();
    if (params?.status) search.set("status", params.status);
    if (params?.include_archived) search.set("include_archived", "true");
    const raw = await this.fetch<unknown>(`/api/projects?${search}`);
    return parseWithFallback(raw, ListProjectsResponseSchema, EMPTY_LIST_PROJECTS_RESPONSE, {
      endpoint: "GET /api/projects",
    });
  }

  async getProject(id: string, workspace?: WorkspaceScope): Promise<Project> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}`, {
      headers: workspaceHeader(workspace),
    });
    return parseWithFallback(raw, ProjectSchema, EMPTY_PROJECT, { endpoint: "GET /api/projects/:id" });
  }

  async getProjectCheckin(id: string): Promise<ProjectCheckinStatus> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/checkin`);
    return parseWithFallback<ProjectCheckinStatus>(raw, ProjectCheckinStatusSchema,
      { status: "unknown", manual: false, overdue: false }, { endpoint: "GET /api/projects/:id/checkin" });
  }

  async runProjectCheckin(id: string): Promise<ProjectCheckinStatus> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/checkin/run`, { method: "POST" });
    return parseWithFallback<ProjectCheckinStatus>(raw, ProjectCheckinStatusSchema,
      { status: "unknown", manual: false, overdue: false }, { endpoint: "POST /api/projects/:id/checkin/run" });
  }

  async compactProjectChat(id: string): Promise<CompactProjectChatResponse> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/chat/compact`, { method: "POST" });
    return parseWithFallback<CompactProjectChatResponse>(raw, CompactProjectChatResponseSchema,
      { compacted: false, already_compact: false, summary_updated: false }, { endpoint: "POST /api/projects/:id/chat/compact" });
  }

  async listProjectActivity(
    id: string,
    params: { before?: string; limit?: number } = {},
  ): Promise<ProjectActivityPage> {
    const search = new URLSearchParams();
    if (params.before) search.set("before", params.before);
    if (params.limit) search.set("limit", String(params.limit));
    const query = search.toString();
    const raw = await this.fetch<unknown>(`/api/projects/${id}/activity${query ? `?${query}` : ""}`);
    return parseWithFallback(raw, ProjectActivityPageSchema, EMPTY_PROJECT_ACTIVITY_PAGE, {
      endpoint: "GET /api/projects/:id/activity",
    });
  }

  async createProject(data: CreateProjectRequest): Promise<Project> {
    const raw = await this.fetch<unknown>("/api/projects", {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, ProjectSchema, EMPTY_PROJECT, { endpoint: "POST /api/projects" });
  }

  async updateProject(id: string, data: UpdateProjectRequest): Promise<Project> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, ProjectSchema, EMPTY_PROJECT, { endpoint: "PUT /api/projects/:id" });
  }

  async editProjectDescription(id: string, data: EditProjectDescriptionRequest): Promise<Project> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/description/edits`, {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, ProjectSchema, EMPTY_PROJECT, { endpoint: "POST /api/projects/:id/description/edits" });
  }

  async deleteProject(id: string): Promise<void> {
    await this.fetch(`/api/projects/${id}`, { method: "DELETE" });
  }

  async archiveProject(id: string): Promise<ArchiveProjectResponse> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/archive`, { method: "POST" });
    return parseWithFallback(raw, ArchiveProjectResponseSchema, { ...EMPTY_PROJECT, paused_autopilot_ids: [] }, {
      endpoint: "POST /api/projects/:id/archive",
    });
  }

  async restoreProject(id: string): Promise<Project> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/restore`, { method: "POST" });
    return parseWithFallback(raw, ProjectSchema, EMPTY_PROJECT, { endpoint: "POST /api/projects/:id/restore" });
  }

  async getProjectMembers(id: string): Promise<ListProjectMembersResponse> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/members`);
    return parseWithFallback(raw, ListProjectMembersResponseSchema, { members: [], total: 0, manager_id: null }, {
      endpoint: "GET /api/projects/:id/members",
    });
  }

  async getProjectSubscription(id: string): Promise<boolean> {
    return this.parseProjectSubscription(
      await this.fetch<unknown>(`/api/projects/${id}/subscription`),
      "GET /api/projects/:id/subscription",
    );
  }

  async setProjectSubscription(id: string, subscribed: boolean): Promise<boolean> {
    const method = subscribed ? "PUT" : "DELETE";
    return this.parseProjectSubscription(
      await this.fetch<unknown>(`/api/projects/${id}/subscription`, { method }),
      `${method} /api/projects/:id/subscription`,
    );
  }

  private parseProjectSubscription(raw: unknown, endpoint: string): boolean {
    return parseWithFallback(raw, ProjectSubscriptionSchema, { subscribed: false }, { endpoint }).subscribed;
  }

  async addProjectMembers(id: string, userIds: string[]): Promise<ListProjectMembersResponse> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/members`, {
      method: "POST", body: JSON.stringify({ user_ids: userIds }),
    });
    return parseWithFallback(raw, ListProjectMembersResponseSchema, { members: [], total: 0, manager_id: null }, {
      endpoint: "POST /api/projects/:id/members",
    });
  }

  async removeProjectMember(id: string, userId: string): Promise<void> {
    await this.fetch(`/api/projects/${id}/members/${userId}`, { method: "DELETE" });
  }

  // Workspace owners only: every private project with its member list, so an
  // owner who is not in one can still find it and add themselves.
  async listPrivateProjectsForOwner(): Promise<ListPrivateProjectsResponse> {
    const raw = await this.fetch<unknown>("/api/projects/private");
    return parseWithFallback(raw, ListPrivateProjectsResponseSchema, { projects: [], total: 0 }, {
      endpoint: "GET /api/projects/private",
    });
  }

  async joinPrivateProject(id: string): Promise<Project> {
    const raw = await this.fetch<unknown>(`/api/projects/${id}/join`, { method: "POST" });
    return parseWithFallback(raw, ProjectSchema, EMPTY_PROJECT, { endpoint: "POST /api/projects/:id/join" });
  }

  // Project resources
  async listProjectResources(
    projectId: string,
  ): Promise<ListProjectResourcesResponse> {
    return this.fetch(`/api/projects/${projectId}/resources`);
  }

  async createProjectResource(
    projectId: string,
    data: CreateProjectResourceRequest,
  ): Promise<ProjectResource> {
    return this.fetch(`/api/projects/${projectId}/resources`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateProjectResource(
    projectId: string,
    resourceId: string,
    data: UpdateProjectResourceRequest,
  ): Promise<ProjectResource> {
    return this.fetch(`/api/projects/${projectId}/resources/${resourceId}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  async deleteProjectResource(
    projectId: string,
    resourceId: string,
  ): Promise<void> {
    await this.fetch(`/api/projects/${projectId}/resources/${resourceId}`, {
      method: "DELETE",
    });
  }

  // Labels
  async listLabels(resourceType: LabelResourceType = "issue"): Promise<ListLabelsResponse> {
    const raw = await this.fetch<unknown>(`/api/labels?resource_type=${resourceType}`);
    return parseWithFallback(raw, ListLabelsResponseSchema, EMPTY_LIST_LABELS_RESPONSE, {
      endpoint: "GET /api/labels",
    });
  }

  async getLabel(id: string): Promise<Label> {
    const raw = await this.fetch<unknown>(`/api/labels/${id}`);
    return parseWithFallback(raw, LabelSchema, EMPTY_LABEL, {
      endpoint: "GET /api/labels/{id}",
    });
  }

  async createLabel(data: CreateLabelRequest): Promise<Label> {
    const raw = await this.fetch<unknown>(`/api/labels`, {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, LabelSchema, EMPTY_LABEL, {
      endpoint: "POST /api/labels",
    });
  }

  async updateLabel(id: string, data: UpdateLabelRequest): Promise<Label> {
    const raw = await this.fetch<unknown>(`/api/labels/${id}`, {
      method: "PUT",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, LabelSchema, EMPTY_LABEL, {
      endpoint: "PUT /api/labels/{id}",
    });
  }

  async deleteLabel(id: string): Promise<void> {
    await this.fetch(`/api/labels/${id}`, { method: "DELETE" });
  }

  // Workspace workflows (MUL-7420). Any workspace member may read and create
  // workflows; only the workflow owner and workspace admins may edit or delete.
  async listIssueWorkflows(options: { workspaceId: string; signal?: AbortSignal }): Promise<ListIssueWorkflowsResponse> {
    const raw = await this.fetch<unknown>(`/api/issue-workflows`, {
      headers: workspaceHeader({ workspaceId: options.workspaceId }),
      signal: options.signal,
    });
    return parseWithFallback(raw, ListIssueWorkflowsResponseSchema, EMPTY_LIST_ISSUE_WORKFLOWS_RESPONSE, {
      endpoint: "GET /api/issue-workflows",
    });
  }

  async createIssueWorkflow(data: IssueWorkflowWriteRequest): Promise<IssueWorkflow> {
    const raw = await this.fetch<unknown>(`/api/issue-workflows`, {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, IssueWorkflowSchema, EMPTY_ISSUE_WORKFLOW, {
      endpoint: "POST /api/issue-workflows",
    });
  }

  /**
   * Saves a workflow edit. When the edit removes statuses that issues of the
   * workflow's projects still use, the server answers 409
   * `workflow_status_mapping_required` with a plan; resend with
   * `status_mapping`.
   */
  async updateIssueWorkflow(id: string, data: IssueWorkflowWriteRequest): Promise<IssueWorkflow> {
    const raw = await this.fetch<unknown>(`/api/issue-workflows/${id}`, {
      method: "PATCH",
      body: JSON.stringify({ ...data, dry_run: false }),
    });
    return parseWithFallback(raw, IssueWorkflowSchema, EMPTY_ISSUE_WORKFLOW, {
      endpoint: "PATCH /api/issue-workflows/{id}",
    });
  }

  async deleteIssueWorkflow(id: string): Promise<void> {
    await this.fetch(`/api/issue-workflows/${id}`, { method: "DELETE" });
  }

  /**
   * Renders the brief a column's handler would receive, from an unsaved
   * handoff. `project_id` names the project the preview is for, if any.
   */
  async previewWorkflowBrief(
    workflowId: string,
    data: SetWorkflowHandoffRequest & {
      status_key: string;
      project_id?: string;
      /** The editor's unsaved steps, so the preview's map matches the draft. */
      steps?: (SetWorkflowHandoffRequest & { status_key: string })[];
    },
  ): Promise<string> {
    const raw = await this.fetch<unknown>(`/api/issue-workflows/${workflowId}/brief`, {
      method: "POST",
      body: JSON.stringify(data),
    });
    const parsed = parseWithFallback(raw, IssueWorkflowBriefPreviewSchema, { brief: "" }, {
      endpoint: "POST /api/issue-workflows/{id}/brief",
    });
    return parsed.brief;
  }

  /**
   * Saves a workflow's handoff for one column, for every project using it;
   * handler "none" clears it. With `copyForProjectId` the workflow stays as
   * it is: the handoff lands on a copy that project switches to, and the copy
   * is returned. Admin only.
   */
  async setWorkflowHandoff(
    workflowId: string,
    statusKey: string,
    data: SetWorkflowHandoffRequest,
    copyForProjectId?: string,
  ): Promise<IssueWorkflow> {
    const body = copyForProjectId ? { ...data, copy_for_project_id: copyForProjectId } : data;
    const raw = await this.fetch<unknown>(
      `/api/issue-workflows/${workflowId}/handoffs/${encodeURIComponent(statusKey)}`,
      { method: "PUT", body: JSON.stringify(body) },
    );
    return parseWithFallback(raw, IssueWorkflowSchema, EMPTY_ISSUE_WORKFLOW, {
      endpoint: "PUT /api/issue-workflows/{id}/handoffs/{status}",
    });
  }

  /**
   * What moving an issue to `status` would do under its project's workflow:
   * who it goes to, the current agent's active runs, and the brief. Writes
   * nothing; a status outside the workflow answers 400. With `projectId` it
   * previews moving the issue into that project instead, entering the column
   * it lands on (`status` may then be empty).
   */
  async previewWorkflowHandoff(issueId: string, status: string, projectId?: string): Promise<WorkflowHandoffPreview> {
    const query = new URLSearchParams();
    if (status) query.set("status", status);
    if (projectId) query.set("project_id", projectId);
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/workflow-handoff?${query.toString()}`);
    return parseWithFallback(raw, WorkflowHandoffPreviewSchema, EMPTY_WORKFLOW_HANDOFF_PREVIEW, {
      endpoint: "GET /api/issues/{id}/workflow-handoff",
    });
  }

  /**
   * Switches a project's workflow; issues on unlisted statuses need a mapping.
   * Callers refetch the project and its issues, so the response is not read.
   */
  async setProjectWorkflow(projectId: string, data: SetProjectWorkflowRequest): Promise<void> {
    await this.fetch<unknown>(`/api/projects/${projectId}/workflow`, {
      method: "POST",
      body: JSON.stringify({ ...data, dry_run: false }),
    });
  }

  async dryRunProjectWorkflow(projectId: string, workflowId: string | null): Promise<IssueWorkflowDryRunResponse> {
    const raw = await this.fetch<unknown>(`/api/projects/${projectId}/workflow`, {
      method: "POST",
      readOnly: true,
      body: JSON.stringify({ workflow_id: workflowId, dry_run: true }),
    });
    return parseWithFallback(raw, IssueWorkflowDryRunResponseSchema, EMPTY_ISSUE_WORKFLOW_DRY_RUN, {
      endpoint: "POST /api/projects/{id}/workflow (dry run)",
    });
  }

  // Issue status catalog (MUL-6243). Reads are open to any workspace member;
  // the mutations below are owner/admin only and return 403 otherwise.
  async listIssueStatuses(includeArchived = false): Promise<ListIssueStatusesResponse> {
    const query = includeArchived ? "?include_archived=true" : "";
    const raw = await this.fetch<unknown>(`/api/issue-statuses${query}`);
    return parseWithFallback(raw, ListIssueStatusesResponseSchema, EMPTY_LIST_ISSUE_STATUSES_RESPONSE, {
      endpoint: "GET /api/issue-statuses",
    });
  }

  async createIssueStatus(data: CreateIssueStatusRequest): Promise<IssueStatusEntry> {
    const raw = await this.fetch<unknown>(`/api/issue-statuses`, {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, IssueStatusEntrySchema, EMPTY_ISSUE_STATUS_ENTRY, {
      endpoint: "POST /api/issue-statuses",
    });
  }

  async updateIssueStatus(id: string, data: UpdateIssueStatusRequest): Promise<IssueStatusEntry> {
    const raw = await this.fetch<unknown>(`/api/issue-statuses/${id}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, IssueStatusEntrySchema, EMPTY_ISSUE_STATUS_ENTRY, {
      endpoint: "PATCH /api/issue-statuses/{id}",
    });
  }

  /**
   * Rewrites one category's status order in a single server-side
   * statement. Not expressible as a sequence of `updateIssueStatus` calls: a
   * row rejected mid-sequence would leave the earlier rows already reordered
   * while the caller sees a failure. (MUL-6243)
   */
  async reorderIssueStatuses(
    category: IssueStatusCategory,
    ids: string[],
    includeSystem = false,
  ): Promise<ListIssueStatusesResponse> {
    const raw = await this.fetch<unknown>(`/api/issue-statuses/reorder`, {
      method: "PATCH",
      body: JSON.stringify({ category, ids, include_system: includeSystem }),
    });
    return parseWithFallback(raw, ListIssueStatusesResponseSchema, EMPTY_LIST_ISSUE_STATUSES_RESPONSE, {
      endpoint: "PATCH /api/issue-statuses/reorder",
    });
  }

  /**
   * Archives a custom status, retiring it from future use. Issues already on it
   * keep it and keep behaving as their category prescribes; only new
   * assignments are refused. Built-in statuses return 403.
   */
  async archiveIssueStatus(id: string): Promise<IssueStatusEntry> {
    const raw = await this.fetch<unknown>(`/api/issue-statuses/${id}`, { method: "DELETE" });
    return parseWithFallback(raw, IssueStatusEntrySchema, EMPTY_ISSUE_STATUS_ENTRY, {
      endpoint: "DELETE /api/issue-statuses/{id}",
    });
  }

  // Custom issue properties
  /**
   * Usage counts cost the server a pass over the workspace's issues, so they
   * are opt-in: without `includeUsage` every `usage_count` comes back 0.
   */
  async listProperties(
    includeArchived = false,
    { includeUsage = false }: { includeUsage?: boolean } = {},
  ): Promise<ListPropertiesResponse> {
    const params = new URLSearchParams();
    if (includeArchived) params.set("include_archived", "true");
    if (!includeUsage) params.set("include_usage", "false");
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>(`/api/properties?${params}`);
    } catch (error) {
      // A backend predating custom properties 404s here (e.g. after a
      // server-only rollback). Treat it as an empty catalog: the property
      // UI sections disappear and the active-catalog reconciliation strips
      // persisted property sorts/filters, so no property params ever reach
      // the old server. Other errors keep normal query-error semantics.
      if (error instanceof Error && "status" in error && (error as { status?: number }).status === 404) {
        return EMPTY_LIST_PROPERTIES_RESPONSE;
      }
      throw error;
    }
    return parseWithFallback(raw, ListPropertiesResponseSchema, EMPTY_LIST_PROPERTIES_RESPONSE, {
      endpoint: "GET /api/properties",
    });
  }

  /**
   * Quick actions catalog — one projection for every caller.
   *
   * The server hides nothing beyond `private` ownership; whether the caller
   * may RUN an action is answered by runQuickAction, not here. There is
   * deliberately no "runnable only" mode: filtering the sidebar by permission
   * made two people looking at one issue see different sidebars with no
   * explanation.
   *
   * A backend predating quick actions 404s here; treat that as an empty
   * catalog so the sidebar section and settings tab simply do not render.
   */
  async listQuickActions(opts?: { includeArchived?: boolean }): Promise<ListQuickActionsResponse> {
    const suffix = opts?.includeArchived === true ? "?include_archived=true" : "";
    let raw: unknown;
    try {
      raw = await this.fetch<unknown>(`/api/quick-actions${suffix}`);
    } catch (error) {
      if (error instanceof Error && "status" in error && (error as { status?: number }).status === 404) {
        return EMPTY_LIST_QUICK_ACTIONS_RESPONSE;
      }
      throw error;
    }
    return parseWithFallback(raw, ListQuickActionsResponseSchema, EMPTY_LIST_QUICK_ACTIONS_RESPONSE, {
      endpoint: "GET /api/quick-actions",
    });
  }

  async createQuickAction(data: CreateQuickActionRequest): Promise<QuickAction> {
    const raw = await this.fetch<unknown>(`/api/quick-actions`, {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, QuickActionSchema, EMPTY_QUICK_ACTION, {
      endpoint: "POST /api/quick-actions",
    });
  }

  async updateQuickAction(id: string, data: UpdateQuickActionRequest): Promise<QuickAction> {
    const raw = await this.fetch<unknown>(`/api/quick-actions/${id}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, QuickActionSchema, EMPTY_QUICK_ACTION, {
      endpoint: "PATCH /api/quick-actions/{id}",
    });
  }

  async deleteQuickAction(id: string): Promise<void> {
    await this.fetch<void>(`/api/quick-actions/${id}`, { method: "DELETE" });
  }

  /**
   * Run a quick action against one issue. The response is a Comment carrying
   * `trigger_outcomes` — the same shape POST /comments returns — so callers
   * reuse one result handler and inherit `queued` / `coalesced` / `deferred` /
   * `blocked` instead of a parallel vocabulary that would drift.
   */
  async runQuickAction(issueId: string, quickActionId: string): Promise<Comment> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/quick-actions/${quickActionId}/run`, {
      method: "POST",
    });
    return parseWithFallback(raw, CommentSchema, EMPTY_COMMENT, {
      endpoint: "POST /api/issues/{id}/quick-actions/{quickActionId}/run",
    });
  }

  async createProperty(data: CreatePropertyRequest): Promise<IssueProperty> {
    const raw = await this.fetch<unknown>(`/api/properties`, {
      method: "POST",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, IssuePropertySchema, EMPTY_ISSUE_PROPERTY, {
      endpoint: "POST /api/properties",
    });
  }

  async updateProperty(id: string, data: UpdatePropertyRequest): Promise<IssueProperty> {
    const raw = await this.fetch<unknown>(`/api/properties/${id}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, IssuePropertySchema, EMPTY_ISSUE_PROPERTY, {
      endpoint: "PATCH /api/properties/{id}",
    });
  }

  async setIssueProperty(issueId: string, propertyId: string, value: IssuePropertyValue): Promise<IssuePropertiesResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/properties/${propertyId}`, {
      method: "PUT",
      body: JSON.stringify({ value }),
    });
    return parseWithFallback(raw, IssuePropertiesResponseSchema, EMPTY_ISSUE_PROPERTIES_RESPONSE, {
      endpoint: "PUT /api/issues/{id}/properties/{propertyId}",
    });
  }

  async unsetIssueProperty(issueId: string, propertyId: string): Promise<IssuePropertiesResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/properties/${propertyId}`, {
      method: "DELETE",
    });
    return parseWithFallback(raw, IssuePropertiesResponseSchema, EMPTY_ISSUE_PROPERTIES_RESPONSE, {
      endpoint: "DELETE /api/issues/{id}/properties/{propertyId}",
    });
  }

  async listLabelsForIssue(issueId: string): Promise<IssueLabelsResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/labels`);
    return parseWithFallback(raw, ResourceLabelsResponseSchema, EMPTY_RESOURCE_LABELS_RESPONSE, {
      endpoint: "GET /api/issues/{id}/labels",
    });
  }

  async attachLabel(issueId: string, labelId: string): Promise<IssueLabelsResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/labels`, {
      method: "POST",
      body: JSON.stringify({ label_id: labelId }),
    });
    return parseWithFallback(raw, ResourceLabelsResponseSchema, EMPTY_RESOURCE_LABELS_RESPONSE, {
      endpoint: "POST /api/issues/{id}/labels",
    });
  }

  async detachLabel(issueId: string, labelId: string): Promise<IssueLabelsResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/labels/${labelId}`, {
      method: "DELETE",
    });
    return parseWithFallback(raw, ResourceLabelsResponseSchema, EMPTY_RESOURCE_LABELS_RESPONSE, {
      endpoint: "DELETE /api/issues/{id}/labels/{labelId}",
    });
  }

  async listLabelsForResource(
    resourceType: "agent" | "skill",
    resourceId: string,
  ): Promise<ResourceLabelsResponse> {
    const raw = await this.fetch<unknown>(`/api/${resourceType === "agent" ? "agents" : "skills"}/${resourceId}/labels`);
    return parseWithFallback(raw, ResourceLabelsResponseSchema, EMPTY_RESOURCE_LABELS_RESPONSE, {
      endpoint: `GET /api/${resourceType === "agent" ? "agents" : "skills"}/{id}/labels`,
    });
  }

  async attachLabelToResource(
    resourceType: "agent" | "skill",
    resourceId: string,
    labelId: string,
  ): Promise<ResourceLabelsResponse> {
    const raw = await this.fetch<unknown>(`/api/${resourceType === "agent" ? "agents" : "skills"}/${resourceId}/labels`, {
      method: "POST",
      body: JSON.stringify({ label_id: labelId }),
    });
    return parseWithFallback(raw, ResourceLabelsResponseSchema, EMPTY_RESOURCE_LABELS_RESPONSE, {
      endpoint: `POST /api/${resourceType === "agent" ? "agents" : "skills"}/{id}/labels`,
    });
  }

  async detachLabelFromResource(
    resourceType: "agent" | "skill",
    resourceId: string,
    labelId: string,
  ): Promise<ResourceLabelsResponse> {
    const raw = await this.fetch<unknown>(`/api/${resourceType === "agent" ? "agents" : "skills"}/${resourceId}/labels/${labelId}`, {
      method: "DELETE",
    });
    return parseWithFallback(raw, ResourceLabelsResponseSchema, EMPTY_RESOURCE_LABELS_RESPONSE, {
      endpoint: `DELETE /api/${resourceType === "agent" ? "agents" : "skills"}/{id}/labels/{labelId}`,
    });
  }

  // Saved issue views (MUL-4796). Responses go through zod so installed
  // desktop builds survive backend drift; a malformed list degrades to []
  // (selector shows only built-ins) rather than blanking the page.
  async listIssueViews(params: {
    scope_type: string;
    scope_id?: string | null;
  }): Promise<IssueView[]> {
    const qs = new URLSearchParams({ scope_type: params.scope_type });
    if (params.scope_id) qs.set("scope_id", params.scope_id);
    const raw = await this.fetch<unknown>(`/api/issue-views?${qs.toString()}`);
    return parseWithFallback(raw, IssueViewListSchema, [], {
      endpoint: "GET /api/issue-views",
    });
  }

  async createIssueView(data: CreateIssueViewRequest): Promise<IssueView | null> {
    const raw = await this.fetch<unknown>("/api/issue-views", {
      method: "POST",
      body: JSON.stringify(data),
    });
    // null fallback: the create itself succeeded server-side; a response we
    // cannot parse must not crash the dialog — callers refetch the list.
    return parseWithFallback(raw, IssueViewSchema.nullable(), null, {
      endpoint: "POST /api/issue-views",
    });
  }

  async updateIssueView(
    id: string,
    data: {
      name?: string;
      visibility?: "private" | "workspace";
      scope_variant?: string | null;
      query?: Record<string, unknown>;
      display?: Record<string, unknown>;
      expected_revision: number;
    },
  ): Promise<IssueView | null> {
    const raw = await this.fetch<unknown>(`/api/issue-views/${id}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
    return parseWithFallback(raw, IssueViewSchema.nullable(), null, {
      endpoint: "PATCH /api/issue-views/{id}",
    });
  }

  async getIssueView(id: string): Promise<IssueView | null> {
    const raw = await this.fetch<unknown>(`/api/issue-views/${id}`);
    return parseWithFallback(raw, IssueViewSchema.nullable(), null, {
      endpoint: "GET /api/issue-views/{id}",
    });
  }

  async deleteIssueView(id: string): Promise<void> {
    await this.fetch(`/api/issue-views/${id}`, { method: "DELETE" });
  }

  async getIssueViewPreference(params: {
    scope_type: string;
    scope_id?: string | null;
  }): Promise<IssueViewPreference> {
    const qs = new URLSearchParams({ scope_type: params.scope_type });
    if (params.scope_id) qs.set("scope_id", params.scope_id);
    const raw = await this.fetch<unknown>(`/api/issue-view-preferences?${qs.toString()}`);
    return parseWithFallback(raw, IssueViewPreferenceSchema, EMPTY_ISSUE_VIEW_PREFERENCE, {
      endpoint: "GET /api/issue-view-preferences",
    });
  }

  async putIssueViewPreference(
    data: {
      scope_type: string;
      scope_id?: string | null;
      prefs: Record<string, unknown>;
      changed_keys?: string[];
    },
    workspaceSlug?: string,
  ): Promise<IssueViewPreference> {
    const raw = await this.fetch<unknown>("/api/issue-view-preferences", {
      method: "PUT",
      body: JSON.stringify(data),
      headers: workspaceHeader(workspaceSlug),
    });
    return parseWithFallback(raw, IssueViewPreferenceSchema, EMPTY_ISSUE_VIEW_PREFERENCE, {
      endpoint: "PUT /api/issue-view-preferences",
    });
  }

  // Pins
  async listPins(): Promise<PinnedItem[]> {
    // include=view is the capability opt-in: the server withholds view pins
    // from clients that don't declare support (old builds treated any
    // non-issue pin as a project pin and auto-deleted it on 404).
    return this.fetch("/api/pins?include=view");
  }

  async createPin(data: CreatePinRequest): Promise<PinnedItem> {
    return this.fetch("/api/pins", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async deletePin(itemType: PinnedItemType, itemId: string): Promise<void> {
    await this.fetch(`/api/pins/${itemType}/${itemId}`, { method: "DELETE" });
  }

  async reorderPins(data: ReorderPinsRequest): Promise<void> {
    await this.fetch("/api/pins/reorder", {
      method: "PUT",
      body: JSON.stringify(data),
    });
  }

  // Squads
  async listSquads(): Promise<Squad[]> {
    const raw = await this.fetch<unknown>(`/api/squads`);
    return parseWithFallback(raw, SquadListSchema, EMPTY_SQUAD_LIST, {
      endpoint: "GET /api/squads",
    }) as Squad[];
  }

  async listInvolvedSquadIds(): Promise<string[]> {
    const raw = await this.fetch<unknown>("/api/squads/involved");
    const parsed = parseWithFallback<{ squad_ids: string[] } | null>(raw, InvolvedSquadIdsSchema, null, {
      endpoint: "GET /api/squads/involved",
    });
    if (!parsed) throw new Error("GET /api/squads/involved returned a malformed body");
    return parsed.squad_ids;
  }

  async getSquad(id: string): Promise<Squad> {
    const raw = await this.fetch<unknown>(`/api/squads/${id}`);
    return parseWithFallback(raw, SquadSchema, EMPTY_SQUAD, {
      endpoint: "GET /api/squads/:id",
    }) as Squad;
  }

  async createSquad(data: { name: string; description?: string; instructions?: string; handoff_mode?: SquadHandoffMode; leader_id: string; avatar_url?: string }): Promise<Squad> {
    const raw = await this.fetch<unknown>("/api/squads", { method: "POST", body: JSON.stringify(data) });
    return parseWithFallback(raw, SquadSchema, EMPTY_SQUAD, {
      endpoint: "POST /api/squads",
    }) as Squad;
  }

  async updateSquad(id: string, data: { name?: string; description?: string; instructions?: string; leader_id?: string; avatar_url?: string; handoff_mode?: SquadHandoffMode }): Promise<Squad> {
    const raw = await this.fetch<unknown>(`/api/squads/${id}`, { method: "PUT", body: JSON.stringify(data) });
    return parseWithFallback(raw, SquadSchema, EMPTY_SQUAD, {
      endpoint: "PUT /api/squads/:id",
    }) as Squad;
  }

  async deleteSquad(id: string): Promise<void> {
    await this.fetch(`/api/squads/${id}`, { method: "DELETE" });
  }

  async listSquadMembers(squadId: string): Promise<SquadMember[]> {
    return this.fetch(`/api/squads/${squadId}/members`);
  }

  async addSquadMember(squadId: string, data: { member_type: string; member_id: string; role?: string }): Promise<SquadMember> {
    return this.fetch(`/api/squads/${squadId}/members`, { method: "POST", body: JSON.stringify(data) });
  }

  async removeSquadMember(squadId: string, data: { member_type: string; member_id: string }): Promise<void> {
    await this.fetch(`/api/squads/${squadId}/members`, { method: "DELETE", body: JSON.stringify(data) });
  }

  async updateSquadMemberRole(squadId: string, data: { member_type: string; member_id: string; role: string }): Promise<SquadMember> {
    return this.fetch(`/api/squads/${squadId}/members/role`, { method: "PATCH", body: JSON.stringify(data) });
  }

  // Per-squad members status snapshot: one row per member with derived
  // working/idle/offline/unstable plus the issues each agent is currently
  // running. Parsed with a lenient schema so a new server-side status
  // value or extra field can't white-screen the Squad page (#2143).
  async getSquadMemberStatus(squadId: string): Promise<SquadMemberStatusListResponse> {
    const raw = await this.fetch<unknown>(`/api/squads/${squadId}/members/status`);
    return parseWithFallback(raw, SquadMemberStatusListResponseSchema, EMPTY_SQUAD_MEMBER_STATUS_LIST, {
      endpoint: "GET /api/squads/:id/members/status",
    }) as SquadMemberStatusListResponse;
  }

  // What each agent of the squad receives as squad context on its runs.
  // Restricted server-side to the people who can edit the squad.
  async getSquadBriefs(squadId: string): Promise<SquadBriefsResponse> {
    const raw = await this.fetch<unknown>(`/api/squads/${squadId}/briefs`);
    return parseWithFallback(raw, SquadBriefsResponseSchema, EMPTY_SQUAD_BRIEFS, {
      endpoint: "GET /api/squads/:id/briefs",
    }) as SquadBriefsResponse;
  }

  async getSquadExportPreview(squadId: string): Promise<SquadExportPreview> {
    const raw = await this.fetch<unknown>(`/api/squads/${squadId}/export-preview`);
    return parseWithFallback(raw, SquadExportPreviewSchema, EMPTY_SQUAD_EXPORT_PREVIEW, {
      endpoint: "GET /api/squads/:id/export-preview",
    }) as SquadExportPreview;
  }

  async exportSquad(squadId: string, body?: ExportSquadRequest): Promise<ExportSquadResult> {
    const rid = createRequestId();
    const start = Date.now();
    this.logger.info(`→ POST /api/squads/${squadId}/export`, { rid });

    const credentialUsed = this.getToken();
    const res = await fetch(`${this.baseUrl}/api/squads/${squadId}/export`, {
      method: "POST",
      headers: {
        ...this.authHeaders(),
        "Content-Type": "application/json",
      },
      body: JSON.stringify(body ?? {}),
      credentials: "include",
    });

    if (!res.ok) {
      if (res.status === 401) this.handleUnauthorized(credentialUsed);
      const { message, body: errBody } = await this.parseErrorBody(res, `Export failed: ${res.status}`);
      this.logger.error(`← ${res.status} /api/squads/${squadId}/export`, {
        rid,
        duration: `${Date.now() - start}ms`,
        error: message,
      });
      throw new ApiError(message, res.status, res.statusText, errBody);
    }

    const disposition = res.headers.get("content-disposition") ?? "";
    const match = disposition.match(/filename="?([^";]+)"?/i);
    const filename = match?.[1]?.trim() || "squad.squad";
    const blob = await res.blob();
    this.logger.info(`← ${res.status} /api/squads/${squadId}/export`, {
      rid,
      duration: `${Date.now() - start}ms`,
    });
    return { blob, filename };
  }

  // Autopilots
  async listAutopilots(params?: { status?: string }): Promise<ListAutopilotsResponse> {
    const search = new URLSearchParams();
    if (params?.status) search.set("status", params.status);
    const raw = await this.fetch<unknown>(`/api/autopilots?${search}`);
    return parseWithFallback(
      raw,
      ListAutopilotsResponseSchema,
      EMPTY_LIST_AUTOPILOTS_RESPONSE as ListAutopilotsResponse,
      { endpoint: "GET /api/autopilots" },
    );
  }

  async getAutopilot(id: string): Promise<GetAutopilotResponse> {
    return this.fetch(`/api/autopilots/${id}`);
  }

  async createAutopilot(data: CreateAutopilotRequest): Promise<Autopilot> {
    return this.fetch("/api/autopilots", {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateAutopilot(id: string, data: UpdateAutopilotRequest): Promise<Autopilot> {
    return this.fetch(`/api/autopilots/${id}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
  }

  async deleteAutopilot(id: string): Promise<void> {
    await this.fetch(`/api/autopilots/${id}`, { method: "DELETE" });
  }

  // Grant a workspace member explicit write access to the autopilot. Both
  // grant and revoke return the full updated collaborator list so callers can
  // refresh without a second round-trip.
  async grantAutopilotAccess(id: string, userId: string): Promise<AutopilotCollaboratorsResponse> {
    return this.fetch(`/api/autopilots/${id}/collaborators`, {
      method: "POST",
      body: JSON.stringify({ user_id: userId }),
    });
  }

  async revokeAutopilotAccess(id: string, userId: string): Promise<AutopilotCollaboratorsResponse> {
    return this.fetch(`/api/autopilots/${id}/collaborators/${userId}`, {
      method: "DELETE",
    });
  }

  /** Requests with the same key start one run; the later ones get that run back. */
  async triggerAutopilot(id: string, idempotencyKey = createSafeId()): Promise<AutopilotRun> {
    // Manual "run now" usually returns a run, including downstream admission
    // failures. Quota rejection is the exception and returns 429. The UI
    // handles both paths without presenting a false-success toast.
    const raw = await this.fetch<unknown>(`/api/autopilots/${id}/trigger`, {
      method: "POST",
      headers: { "Idempotency-Key": idempotencyKey },
    });
    return parseWithFallback(raw, AutopilotRunSchema, FALLBACK_AUTOPILOT_RUN, {
      endpoint: "POST /api/autopilots/:id/trigger",
    });
  }

  async getAutopilotQuotaUsage(): Promise<AutopilotQuotaUsage> {
    const raw = await this.fetch<unknown>("/api/autopilots/usage");
    return parseWithFallback(
      raw,
      AutopilotQuotaUsageSchema,
      {
        action: "off",
        used: null,
        reserved: null,
        total: null,
        limit: null,
        reached: null,
        period_start: null,
        period_end: null,
        reset_at: null,
        blocked_counts: null,
      },
      { endpoint: "GET /api/autopilots/usage" },
    );
  }

  async listAutopilotRuns(id: string, params?: { limit?: number; offset?: number }): Promise<ListAutopilotRunsResponse> {
    const search = new URLSearchParams();
    if (params?.limit) search.set("limit", params.limit.toString());
    if (params?.offset) search.set("offset", params.offset.toString());
    return this.fetch(`/api/autopilots/${id}/runs?${search}`);
  }

  // Returns a single run including its full trigger_payload. List responses
  // omit trigger_payload to keep them small (a webhook envelope can be
  // up to 256 KiB × limit rows), so the detail view fetches via this route.
  async getAutopilotRun(autopilotId: string, runId: string): Promise<AutopilotRun> {
    return this.fetch(`/api/autopilots/${autopilotId}/runs/${runId}`);
  }

  async createAutopilotTrigger(autopilotId: string, data: CreateAutopilotTriggerRequest): Promise<AutopilotTrigger> {
    assertWebhookPayloadConditionsWriteSupported(data);
    return this.fetch(`/api/autopilots/${autopilotId}/triggers`, {
      method: "POST",
      body: JSON.stringify(data),
    });
  }

  async updateAutopilotTrigger(autopilotId: string, triggerId: string, data: UpdateAutopilotTriggerRequest): Promise<AutopilotTrigger> {
    assertWebhookPayloadConditionsWriteSupported(data);
    return this.fetch(`/api/autopilots/${autopilotId}/triggers/${triggerId}`, {
      method: "PATCH",
      body: JSON.stringify(data),
    });
  }

  async deleteAutopilotTrigger(autopilotId: string, triggerId: string): Promise<void> {
    await this.fetch(`/api/autopilots/${autopilotId}/triggers/${triggerId}`, { method: "DELETE" });
  }

  async cronPreview(params: { expr: string; tz: string }): Promise<CronPreviewResponse> {
    const search = new URLSearchParams();
    search.set("expr", params.expr);
    search.set("tz", params.tz);
    const raw = await this.fetch<unknown>(`/api/autopilots/cron-preview?${search}`);
    return parseWithFallback(
      raw,
      CronPreviewResponseSchema,
      UNREADABLE_CRON_PREVIEW_RESPONSE,
      { endpoint: "GET /api/autopilots/cron-preview" },
    );
  }

  async rotateAutopilotTriggerWebhookToken(
    autopilotId: string,
    triggerId: string,
  ): Promise<AutopilotTrigger> {
    return this.fetch(
      `/api/autopilots/${autopilotId}/triggers/${triggerId}/rotate-webhook-token`,
      { method: "POST" },
    );
  }

  // Webhook deliveries — list is slim (no raw_body / selected_headers /
  // response_body); detail returns the full row. Both responses are parsed
  // through a lenient schema so an unknown server-side `status` /
  // `signature_status` value degrades to a generic row instead of dropping
  // the whole list.
  async listAutopilotDeliveries(
    autopilotId: string,
    params?: { limit?: number; offset?: number },
  ): Promise<ListWebhookDeliveriesResponse> {
    const search = new URLSearchParams();
    if (params?.limit) search.set("limit", params.limit.toString());
    if (params?.offset) search.set("offset", params.offset.toString());
    const raw = await this.fetch<unknown>(
      `/api/autopilots/${autopilotId}/deliveries?${search}`,
    );
    return parseWithFallback(
      raw,
      ListWebhookDeliveriesResponseSchema,
      EMPTY_LIST_WEBHOOK_DELIVERIES_RESPONSE,
      { endpoint: "GET /api/autopilots/:id/deliveries" },
    );
  }

  async getAutopilotDelivery(
    autopilotId: string,
    deliveryId: string,
  ): Promise<WebhookDelivery> {
    const raw = await this.fetch<unknown>(
      `/api/autopilots/${autopilotId}/deliveries/${deliveryId}`,
    );
    return parseWithFallback(
      raw,
      WebhookDeliveryResponseSchema,
      { ...EMPTY_WEBHOOK_DELIVERY, id: deliveryId, autopilot_id: autopilotId },
      { endpoint: "GET /api/autopilots/:id/deliveries/:deliveryId" },
    );
  }

  // Replay creates a NEW delivery row referencing the original via
  // `replayed_from_delivery_id`. Server rejects replays of
  // signature-invalid / rejected deliveries with 400 — the UI keeps the
  // button disabled for those rows, but the server is the source of truth.
  async replayAutopilotDelivery(
    autopilotId: string,
    deliveryId: string,
  ): Promise<WebhookDelivery> {
    const raw = await this.fetch<unknown>(
      `/api/autopilots/${autopilotId}/deliveries/${deliveryId}/replay`,
      { method: "POST", headers: { "Idempotency-Key": createSafeId() } },
    );
    return parseWithFallback(
      raw,
      WebhookDeliveryResponseSchema,
      { ...EMPTY_WEBHOOK_DELIVERY, autopilot_id: autopilotId },
      { endpoint: "POST /api/autopilots/:id/deliveries/:deliveryId/replay" },
    );
  }

  // GitHub integration
  async getGitHubConnectURL(
    workspaceId: string,
    options?: { desktop?: boolean; mode?: "existing" | "install" },
  ): Promise<GitHubConnectResponse> {
    const params = new URLSearchParams();
    if (options?.desktop) params.set("desktop", "1");
    if (options?.mode === "existing" || options?.mode === "install") {
      params.set("mode", options.mode);
    }
    const qs = params.toString();
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/github/connect${qs ? `?${qs}` : ""}`,
    );
    return parseWithFallback(
      raw,
      GitHubConnectResponseSchema,
      EMPTY_GITHUB_CONNECT_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/github/connect" },
    );
  }

  /**
   * Connects the installation an admin confirmed. Returns null when the server
   * saved it but answered in a shape this client does not know.
   */
  async bindGitHubInstallation(
    workspaceId: string,
    body: { grant: string; installation_id: number },
  ): Promise<GitHubInstallation | null> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/github/installations`, {
      method: "POST",
      body: JSON.stringify(body),
    });
    return parseWithFallback<GitHubInstallation | null>(raw, GitHubInstallationSchema, null, {
      endpoint: "POST /api/workspaces/:id/github/installations",
    });
  }

  async listGitHubInstallations(workspaceId: string): Promise<ListGitHubInstallationsResponse> {
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/github/installations`,
    );
    return parseWithFallback(
      raw,
      ListGitHubInstallationsResponseSchema,
      EMPTY_LIST_GITHUB_INSTALLATIONS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/github/installations" },
    );
  }

  async listGitHubInstallationRepositories(
    workspaceId: string,
    installationId: string,
    params: { page?: number; per_page?: number } = {},
  ): Promise<ListGitHubRepositoriesResponse> {
    const search = new URLSearchParams();
    if (params.page !== undefined) search.set("page", String(params.page));
    if (params.per_page !== undefined) search.set("per_page", String(params.per_page));
    const suffix = search.size > 0 ? `?${search.toString()}` : "";
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/github/installations/${installationId}/repositories${suffix}`,
    );
    return parseWithFallback(
      raw,
      ListGitHubRepositoriesResponseSchema,
      EMPTY_LIST_GITHUB_REPOSITORIES_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/github/installations/:installationId/repositories" },
    );
  }

  async deleteGitHubInstallation(workspaceId: string, installationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/github/installations/${installationId}`, {
      method: "DELETE",
    });
  }

  async listIssuePullRequests(issueId: string): Promise<IssuePullRequestsResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/pull-requests`);
    return parseWithFallback(
      raw,
      IssuePullRequestsResponseSchema,
      EMPTY_ISSUE_PULL_REQUESTS_RESPONSE,
      { endpoint: "GET /api/issues/:id/pull-requests" },
    );
  }

  /** Environments the issue's runs started, live ones plus recently ended. */
  async listIssueEnvironments(issueId: string): Promise<IssueEnvironmentsResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/environments`);
    return parseWithFallback(
      raw,
      IssueEnvironmentsResponseSchema,
      EMPTY_ISSUE_ENVIRONMENTS_RESPONSE,
      { endpoint: "GET /api/issues/:id/environments" },
    );
  }

  /** Ask the environment's machine to stop it. Resolves once queued. */
  async stopIssueEnvironment(issueId: string, environmentId: string): Promise<IssueEnvironmentCommand> {
    return this.issueEnvironmentCommand(`/api/issues/${issueId}/environments/${environmentId}/stop`, "stop", { method: "POST" });
  }

  /** Ask the environment's machine to start it again from the same code. */
  async restartIssueEnvironment(issueId: string, environmentId: string): Promise<IssueEnvironmentCommand> {
    return this.issueEnvironmentCommand(`/api/issues/${issueId}/environments/${environmentId}/restart`, "restart", { method: "POST" });
  }

  /** Ask the environment's machine for the end of its log; poll the command for it. */
  async readIssueEnvironmentLogs(issueId: string, environmentId: string): Promise<IssueEnvironmentCommand> {
    return this.issueEnvironmentCommand(`/api/issues/${issueId}/environments/${environmentId}/logs`, "logs", { method: "POST" });
  }

  /** Start an environment the latest run on a machine declared. */
  async startIssueEnvironment(issueId: string, body: StartIssueEnvironmentRequest): Promise<IssueEnvironmentCommand> {
    return this.issueEnvironmentCommand(`/api/issues/${issueId}/environments/start`, "start", {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  async getIssueEnvironmentCommand(issueId: string, commandId: string): Promise<IssueEnvironmentCommand> {
    return this.issueEnvironmentCommand(`/api/issues/${issueId}/environment-commands/${commandId}`, "logs");
  }

  private async issueEnvironmentCommand(path: string, action: IssueEnvironmentAction, init?: RequestInit): Promise<IssueEnvironmentCommand> {
    const raw = await this.fetch<unknown>(path, init);
    const fallback: IssueEnvironmentCommand = {
      id: "", action, status: "failed", error: "", environment_id: null, runtime_id: "", task_id: null, repo: "", name: "",
      actor_type: "member", actor_id: null, created_at: new Date().toISOString(), completed_at: null, output: null,
    };
    return parseWithFallback(raw, IssueEnvironmentCommandSchema, fallback, { endpoint: `${init?.method ?? "GET"} ${path.replace(/[0-9a-f-]{36}/g, ":id")}` });
  }

  /** Every linked PR in the workspace, for PR chips on issue cards and rows. */
  async listIssuePullRequestSummaries(): Promise<IssuePullRequestSummariesResponse> {
    const raw = await this.fetch<unknown>("/api/issues/pull-requests");
    return parseWithFallback(
      raw,
      IssuePullRequestSummariesResponseSchema,
      EMPTY_ISSUE_PULL_REQUEST_SUMMARIES_RESPONSE,
      { endpoint: "GET /api/issues/pull-requests" },
    );
  }

  /** Link a PR the workspace already mirrors, by pasted URL or by id (undo). */
  async linkIssuePullRequest(
    issueId: string,
    body: { url: string } | { pull_request_id: string },
  ): Promise<IssuePullRequestsResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/pull-requests`, {
      method: "POST",
      body: JSON.stringify(body),
    });
    return parseWithFallback(
      raw,
      IssuePullRequestsResponseSchema,
      EMPTY_ISSUE_PULL_REQUESTS_RESPONSE,
      { endpoint: "POST /api/issues/:id/pull-requests" },
    );
  }

  /** Remove a PR from an issue; later webhooks will not link it again. */
  async unlinkIssuePullRequest(issueId: string, pullRequestId: string): Promise<IssuePullRequestsResponse> {
    const raw = await this.fetch<unknown>(
      `/api/issues/${issueId}/pull-requests/${pullRequestId}`,
      { method: "DELETE" },
    );
    return parseWithFallback(
      raw,
      IssuePullRequestsResponseSchema,
      EMPTY_ISSUE_PULL_REQUESTS_RESPONSE,
      { endpoint: "DELETE /api/issues/:id/pull-requests/:prId" },
    );
  }

  /** Turn PR auto-complete off (or back on) for one issue. */
  async setIssuePRAutoComplete(issueId: string, disabled: boolean): Promise<IssuePullRequestsResponse> {
    const raw = await this.fetch<unknown>(`/api/issues/${issueId}/pr-auto-complete`, {
      method: "PUT",
      body: JSON.stringify({ disabled }),
    });
    return parseWithFallback(
      raw,
      IssuePullRequestsResponseSchema,
      EMPTY_ISSUE_PULL_REQUESTS_RESPONSE,
      { endpoint: "PUT /api/issues/:id/pr-auto-complete" },
    );
  }

  // VCS integration (Forgejo / Gitea / GitLab)
  async listVCSConnections(workspaceId: string): Promise<ListVCSConnectionsResponse> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/vcs/connections`);
    return parseWithFallback(raw, ListVCSConnectionsResponseSchema, EMPTY_LIST_VCS_CONNECTIONS_RESPONSE, {
      endpoint: "GET /api/workspaces/:id/vcs/connections",
    });
  }

  async listVCSConnectionRepositories(
    workspaceId: string,
    connectionId: string,
    page: number,
    signal?: AbortSignal,
  ): Promise<ListVCSRepositoriesResponse> {
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/vcs/connections/${connectionId}/repositories?page=${page}`,
      { signal },
    );
    return parseWithFallback(raw, ListVCSRepositoriesResponseSchema, EMPTY_LIST_VCS_REPOSITORIES_RESPONSE, {
      endpoint: "GET /api/workspaces/:id/vcs/connections/:connectionId/repositories",
    });
  }

  async connectVCS(
    workspaceId: string,
    body: ConnectVCSRequest,
  ): Promise<ConnectVCSResponse> {
    return this.fetch(`/api/workspaces/${workspaceId}/vcs/connections`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  async deleteVCSConnection(workspaceId: string, connectionId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/vcs/connections/${connectionId}`, {
      method: "DELETE",
    });
  }

  async rotateVCSWebhook(
    workspaceId: string,
    connectionId: string,
  ): Promise<ConnectVCSResponse> {
    return this.fetch(
      `/api/workspaces/${workspaceId}/vcs/connections/${connectionId}/rotate-webhook`,
      { method: "POST" },
    );
  }

  // Lark integration
  async listLarkInstallations(workspaceId: string): Promise<ListLarkInstallationsResponse> {
    const endpoint = `/api/workspaces/${workspaceId}/lark/installations`;
    return parseWithFallback(
      await this.fetch(endpoint),
      ListLarkInstallationsResponseSchema,
      EMPTY_LIST_LARK_INSTALLATIONS_RESPONSE,
      { endpoint },
    );
  }

  async beginLarkInstall(
    workspaceId: string,
    agentId: string,
    region: "feishu" | "lark",
  ): Promise<BeginLarkInstallResponse> {
    // The user picks the cloud explicitly in the UI ("Bind to Feishu"
    // vs "Bind to Lark"), and the backend POSTs the device-flow `begin`
    // against the corresponding accounts host (accounts.feishu.cn vs
    // accounts.larksuite.com) so the QR renders against the right
    // cloud up front. Empty / omitted region still resolves to Feishu
    // server-side (RegionOrDefault) — we surface region as a required
    // arg here so every call site is forced to make a deliberate
    // choice rather than silently defaulting to mainland.
    const search = new URLSearchParams({ agent_id: agentId, region });
    return this.fetch(`/api/workspaces/${workspaceId}/lark/install/begin?${search.toString()}`, {
      method: "POST",
    });
  }

  async getLarkInstallStatus(workspaceId: string, sessionId: string): Promise<LarkInstallStatusResponse> {
    return this.fetch(`/api/workspaces/${workspaceId}/lark/install/${sessionId}/status`);
  }

  async deleteLarkInstallation(workspaceId: string, installationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/lark/installations/${installationId}`, {
      method: "DELETE",
    });
  }

  async redeemLarkBindingToken(token: string): Promise<RedeemLarkBindingTokenResponse> {
    return this.fetch(`/api/lark/binding/redeem`, {
      method: "POST",
      body: JSON.stringify({ token }),
    });
  }

  // Composio integration (MUL-3720). All routes are user-scoped (a connection
  // belongs to a user, not a workspace), so none take a workspaceId.

  /** The project's connectable Composio toolkits (those with an enabled auth
   * config). Since MUL-4009 the backend filters out non-connectable toolkits,
   * so every entry has `connectable: true`. A resolver/upstream failure is a
   * 502 rather than an empty list. */
  async listComposioToolkits(): Promise<ComposioToolkit[]> {
    return this.fetch(`/api/integrations/composio/toolkits`);
  }

  /** Disconnects a Composio connection the caller owns. */
  async deleteComposioConnection(connectionId: string): Promise<void> {
    await this.fetch(`/api/integrations/composio/connections/${connectionId}`, {
      method: "DELETE",
    });
  }

  // Connected Apps (MUL-8516). Workspace-scoped: team accounts belong to the
  // workspace, personal accounts to the caller.

  async getAppsOverview(): Promise<AppsOverview> {
    const raw = await this.fetch<unknown>(`/api/apps`);
    return parseWithFallback(raw, AppsOverviewSchema, EMPTY_APPS_OVERVIEW, { endpoint: "GET /api/apps" });
  }

  /** The workspace's catalog; `view: "all"` (admins) lists every app with
   * whether the catalog allows it. */
  async listAppCatalog(view?: "all"): Promise<AppCatalogResponse> {
    const raw = await this.fetch<unknown>(`/api/apps/catalog${view ? `?view=${view}` : ""}`);
    return parseWithFallback(raw, AppCatalogResponseSchema, EMPTY_APP_CATALOG, { endpoint: "GET /api/apps/catalog" });
  }

  /** Starts connecting an account; the browser is sent to the returned URL
   * and comes back to `returnTo` (an app path) when given. When `options.desktop`
   * is true, the callback hands off back to Desktop instead of the web app. */
  async connectApp(
    scope: AppAccountScope,
    toolkitSlug: string,
    returnTo?: string,
    options?: { desktop?: boolean },
  ): Promise<ComposioConnectInitResponse> {
    const raw = await this.fetch<unknown>(`/api/apps/${scope}/connect`, {
      method: "POST",
      body: JSON.stringify({
        toolkit_slug: toolkitSlug,
        ...(returnTo ? { return_to: returnTo } : {}),
        ...(options?.desktop ? { desktop: true } : {}),
      }),
    });
    const endpoint = `POST /api/apps/${scope}/connect`;
    const parsed = parseWithFallback<ComposioConnectInitResponse | null>(raw, AppConnectInitSchema, null, { endpoint });
    if (!parsed) throw new Error(`Malformed response from ${endpoint}`);
    return parsed;
  }

  async disconnectTeamApp(connectionId: string): Promise<void> {
    await this.fetch(`/api/apps/team/connections/${connectionId}`, { method: "DELETE" });
  }

  // Native Lark / Feishu CLI app connect flow (MUL-11014).
  async getLarkAppDomains(): Promise<LarkDomainsResponse> {
    const raw = await this.fetch<unknown>("/api/apps/lark/domains");
    return parseWithFallback<LarkDomainsResponse>(raw, LarkDomainsResponseSchema, EMPTY_LARK_DOMAINS_RESPONSE, {
      endpoint: "GET /api/apps/lark/domains",
    });
  }

  async beginLarkAppRegister(
    scope: AppAccountScope,
    brand: "feishu" | "lark",
  ): Promise<LarkRegisterBeginResponse> {
    const raw = await this.fetch<unknown>("/api/apps/lark/register/begin", {
      method: "POST",
      body: JSON.stringify({ scope, brand }),
    });
    const endpoint = "POST /api/apps/lark/register/begin";
    const parsed = parseWithFallback<LarkRegisterBeginResponse | null>(raw, LarkRegisterBeginResponseSchema, null, { endpoint });
    if (!parsed) throw new Error(`Malformed response from ${endpoint}`);
    return parsed;
  }

  async pollLarkAppRegister(
    scope: AppAccountScope,
    sessionToken: string,
  ): Promise<LarkRegisterPollResponse> {
    const raw = await this.fetch<unknown>("/api/apps/lark/register/poll", {
      method: "POST",
      body: JSON.stringify({ scope, session_token: sessionToken }),
    });
    const endpoint = "POST /api/apps/lark/register/poll";
    const parsed = parseWithFallback<LarkRegisterPollResponse | null>(raw, LarkRegisterPollResponseSchema, null, { endpoint });
    if (!parsed) throw new Error(`Malformed response from ${endpoint}`);
    return parsed;
  }

  async saveLarkManualApp(
    scope: AppAccountScope,
    brand: "feishu" | "lark",
    appId: string,
    appSecret: string,
  ): Promise<{ status: string; app_id: string; brand: string }> {
    const raw = await this.fetch<unknown>("/api/apps/lark/manual-app", {
      method: "POST",
      body: JSON.stringify({ scope, brand, app_id: appId, app_secret: appSecret }),
    });
    const endpoint = "POST /api/apps/lark/manual-app";
    const parsed = parseWithFallback<{ status: string; app_id: string; brand: string } | null>(raw, LarkManualAppResponseSchema, null, { endpoint });
    if (!parsed) throw new Error(`Malformed response from ${endpoint}`);
    return parsed;
  }

  async beginLarkAppAuth(
    scope: AppAccountScope,
    options?: { domains?: string[]; scopes?: string[]; replaceScopes?: boolean },
  ): Promise<LarkAuthBeginResponse> {
    const raw = await this.fetch<unknown>("/api/apps/lark/auth/begin", {
      method: "POST",
      body: JSON.stringify({
        scope,
        ...(options?.domains ? { domains: options.domains } : {}),
        ...(options?.scopes ? { scopes: options.scopes } : {}),
        ...(options?.replaceScopes ? { replace_scopes: true } : {}),
      }),
    });
    const endpoint = "POST /api/apps/lark/auth/begin";
    const parsed = parseWithFallback<LarkAuthBeginResponse | null>(raw, LarkAuthBeginResponseSchema, null, { endpoint });
    if (!parsed) throw new Error(`Malformed response from ${endpoint}`);
    return parsed;
  }

  async pollLarkAppAuth(
    scope: AppAccountScope,
    sessionToken: string,
  ): Promise<LarkAuthPollResponse> {
    const raw = await this.fetch<unknown>("/api/apps/lark/auth/poll", {
      method: "POST",
      body: JSON.stringify({ scope, session_token: sessionToken }),
    });
    const endpoint = "POST /api/apps/lark/auth/poll";
    const parsed = parseWithFallback<LarkAuthPollResponse | null>(raw, LarkAuthPollResponseSchema, null, { endpoint });
    if (!parsed) throw new Error(`Malformed response from ${endpoint}`);
    return parsed;
  }

  async getTeamAppImpact(toolkitSlug: string): Promise<TeamAppImpact> {
    const raw = await this.fetch<unknown>(`/api/apps/team/impact?toolkit_slug=${encodeURIComponent(toolkitSlug)}`);
    return parseWithFallback(raw, TeamAppImpactSchema, EMPTY_TEAM_APP_IMPACT, { endpoint: "GET /api/apps/team/impact" });
  }

  /** Asks the workspace's admins to connect a team account for an app. */
  async requestTeamApp(toolkitSlug: string, agentId?: string): Promise<void> {
    await this.fetch(`/api/apps/team/requests`, {
      method: "POST",
      body: JSON.stringify({ toolkit_slug: toolkitSlug, ...(agentId ? { agent_id: agentId } : {}) }),
    });
  }

  /** An admin declines every open team-account request for an app; a member
   * withdraws their own. */
  async dismissTeamAppRequests(toolkitSlug: string): Promise<void> {
    await this.fetch(`/api/apps/team/requests?toolkit_slug=${encodeURIComponent(toolkitSlug)}`, { method: "DELETE" });
  }

  /** What disconnecting one of the caller's personal accounts would stop in
   * its workspace. */
  async getPersonalAppImpact(connectionId: string): Promise<PersonalAppImpact> {
    const raw = await this.fetch<unknown>(`/api/integrations/composio/connections/${connectionId}/impact`);
    return parseWithFallback(raw, PersonalAppImpactSchema, { agents: [] }, {
      endpoint: "GET /api/integrations/composio/connections/:id/impact",
    });
  }

  // Write responses parse to null when malformed; callers refetch instead of
  // caching a guess.

  async updateAppSettings(body: {
    catalog_mode: AppCatalogMode;
    allowed_toolkits?: string[];
  }): Promise<{ catalog_mode: AppCatalogMode; allowed_toolkits: string[] } | null> {
    const raw = await this.fetch<unknown>(`/api/apps/settings`, {
      method: "PUT",
      body: JSON.stringify(body),
    });
    return parseWithFallback(raw, AppSettingsResponseSchema, null, { endpoint: "PUT /api/apps/settings" });
  }

  async listIssueAppCalls(issueId: string): Promise<{ calls: IssueAppCall[] }> {
    const raw = await this.fetch<unknown>(`/api/app-calls?issue_id=${encodeURIComponent(issueId)}`);
    return parseWithFallback(raw, IssueAppCallsResponseSchema, { calls: [] }, { endpoint: "GET /api/app-calls" });
  }

  async updateAppRules(
    toolkitSlug: string,
    scope: AppAccountScope,
    rules: { action_class: AppActionClass; policy: AppActionPolicy }[],
  ): Promise<{ rules: AppRule[] } | null> {
    const raw = await this.fetch<unknown>(`/api/apps/rules?toolkit_slug=${encodeURIComponent(toolkitSlug)}&scope=${scope}`, {
      method: "PUT",
      body: JSON.stringify({ rules }),
    });
    return parseWithFallback(raw, AppRulesResponseSchema, null, { endpoint: "PUT /api/apps/rules" });
  }

  async listAppActivity(toolkitSlug: string, scope: AppAccountScope): Promise<{ calls: AppToolCall[] }> {
    const raw = await this.fetch<unknown>(`/api/apps/activity?toolkit_slug=${encodeURIComponent(toolkitSlug)}&scope=${scope}`);
    return parseWithFallback(raw, AppActivityResponseSchema, { calls: [] }, { endpoint: "GET /api/apps/activity" });
  }

  async listAgentApps(agentId: string): Promise<{ apps: AgentApp[] }> {
    const raw = await this.fetch<unknown>(`/api/agents/${agentId}/apps`);
    return parseWithFallback(raw, AgentAppsResponseSchema, { apps: [] }, { endpoint: "GET /api/agents/:id/apps" });
  }

  async updateAgentApps(agentId: string, body: UpdateAgentAppsRequest): Promise<{ apps: AgentApp[] } | null> {
    const raw = await this.fetch<unknown>(`/api/agents/${agentId}/apps`, {
      method: "PUT",
      body: JSON.stringify(body),
    });
    return parseWithFallback(raw, AgentAppsResponseSchema, null, { endpoint: "PUT /api/agents/:id/apps" });
  }

  /** Requests of an issue, of a chat, or (neither given) the caller's
   * pending ones. The first page holds every pending request and the newest
   * decided ones; `before` (a `next_before`) pages back through history. */
  async listAppRequests(
    params: { issueId?: string; chatSessionId?: string; before?: string } = {},
  ): Promise<AppRequestList> {
    const qs = new URLSearchParams();
    if (params.issueId) qs.set("issue_id", params.issueId);
    if (params.chatSessionId) qs.set("chat_session_id", params.chatSessionId);
    if (params.before) qs.set("before", params.before);
    const query = qs.toString();
    const raw = await this.fetch<unknown>(`/api/app-requests${query ? `?${query}` : ""}`);
    return parseWithFallback(raw, AppRequestListSchema, { requests: [], next_before: null }, {
      endpoint: "GET /api/app-requests",
    });
  }

  async approveAppRequest(requestId: string, args?: Record<string, unknown>): Promise<AppRequest | null> {
    const raw = await this.fetch<unknown>(`/api/app-requests/${requestId}/approve`, {
      method: "POST",
      body: JSON.stringify(args ? { arguments: args } : {}),
    });
    return parseWithFallback(raw, AppRequestSchema, null, { endpoint: "POST /api/app-requests/:id/approve" });
  }

  async rejectAppRequest(requestId: string, reason?: string): Promise<AppRequest | null> {
    const raw = await this.fetch<unknown>(`/api/app-requests/${requestId}/reject`, {
      method: "POST",
      body: JSON.stringify(reason ? { reason } : {}),
    });
    return parseWithFallback(raw, AppRequestSchema, null, { endpoint: "POST /api/app-requests/:id/reject" });
  }

  // Slack integration (MUL-3666)
  async listSlackInstallations(workspaceId: string): Promise<ListSlackInstallationsResponse> {
    return this.fetch(`/api/workspaces/${workspaceId}/slack/installations`);
  }

  // registerSlackBYO performs a bring-your-own-app install: the admin pastes the
  // bot token (xoxb-) + app-level token (xapp-) of the Slack app they created,
  // and the backend validates + persists it, returning the new installation.
  async registerSlackBYO(
    workspaceId: string,
    agentId: string,
    body: RegisterSlackBYORequest,
  ): Promise<SlackInstallation> {
    const search = new URLSearchParams({ agent_id: agentId });
    return this.fetch(`/api/workspaces/${workspaceId}/slack/install/byo?${search.toString()}`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  }

  async deleteSlackInstallation(workspaceId: string, installationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/slack/installations/${installationId}`, {
      method: "DELETE",
    });
  }

  async redeemSlackBindingToken(token: string): Promise<RedeemSlackBindingTokenResponse> {
    return this.fetch(`/api/slack/binding/redeem`, {
      method: "POST",
      body: JSON.stringify({ token }),
    });
  }

  // DingTalk integration
  async listDingTalkInstallations(
    workspaceId: string,
  ): Promise<ListDingTalkInstallationsResponse> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/dingtalk/installations`);
    return parseWithFallback(
      raw,
      ListDingTalkInstallationsResponseSchema,
      EMPTY_LIST_DINGTALK_INSTALLATIONS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/dingtalk/installations" },
    );
  }

  async listDingTalkGroups(
    workspaceId: string,
    params: ListDingTalkGroupsParams = {},
  ): Promise<ListDingTalkGroupsResponse> {
    let raw: unknown;
    try {
      const search = dingTalkGroupSearch(params);
      raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/dingtalk/groups${search}`);
    } catch (error) {
      // Installed clients can be newer than the server they reconnect to. A
      // backend predating group discovery 404s this additive endpoint. The
      // first admin-only version returns 403 to members; both mean this client
      // cannot use the workspace inventory, while real failures stay visible.
      if (
        error instanceof ApiError &&
        (error.status === 404 || error.status === 403)
      ) {
        return EMPTY_LIST_DINGTALK_GROUPS_RESPONSE;
      }
      throw error;
    }
    return parseWithFallback(
      raw,
      ListDingTalkGroupsResponseSchema,
      EMPTY_LIST_DINGTALK_GROUPS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/dingtalk/groups" },
    );
  }

  async listAgentDingTalkGroups(
    agentId: string,
    params: ListDingTalkGroupsParams = {},
  ): Promise<ListDingTalkGroupsResponse> {
    let raw: unknown;
    try {
      const search = dingTalkGroupSearch(params);
      raw = await this.fetch<unknown>(`/api/agents/${agentId}/dingtalk/groups${search}`);
    } catch (error) {
      // Keep installed clients compatible with servers that predate agent-
      // scoped group discovery. Authorization failures must remain visible.
      if (error instanceof ApiError && error.status === 404) {
        return EMPTY_LIST_DINGTALK_GROUPS_RESPONSE;
      }
      throw error;
    }
    return parseWithFallback(
      raw,
      ListDingTalkGroupsResponseSchema,
      EMPTY_LIST_DINGTALK_GROUPS_RESPONSE,
      { endpoint: "GET /api/agents/:id/dingtalk/groups" },
    );
  }

  async forgetDingTalkGroup(
    workspaceId: string,
    installationId: string,
    conversationId: string,
  ): Promise<void> {
    await this.fetch(
      `/api/workspaces/${workspaceId}/dingtalk/installations/${installationId}/groups/${encodeURIComponent(conversationId)}`,
      { method: "DELETE" },
    );
  }

  // registerDingTalkBYO performs a bring-your-own-app install: the agent owner
  // or a workspace owner/admin pastes the AppKey (client id) + AppSecret
  // (client secret) of the DingTalk Stream-mode robot they created, and the
  // backend validates + persists it, returning the new installation.
  async registerDingTalkBYO(
    workspaceId: string,
    agentId: string,
    body: RegisterDingTalkBYORequest,
  ): Promise<DingTalkInstallation> {
    const search = new URLSearchParams({ agent_id: agentId });
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/dingtalk/install/byo?${search.toString()}`,
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    );
    return parseWithFallback(raw, DingTalkInstallationSchema, EMPTY_DINGTALK_INSTALLATION, {
      endpoint: "POST /api/workspaces/:id/dingtalk/install/byo",
    });
  }

  async deleteDingTalkInstallation(workspaceId: string, installationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/dingtalk/installations/${installationId}`, {
      method: "DELETE",
    });
  }

  async redeemDingTalkBindingToken(
    token: string,
  ): Promise<RedeemDingTalkBindingTokenResponse> {
    const raw = await this.fetch<unknown>(`/api/dingtalk/binding/redeem`, {
      method: "POST",
      body: JSON.stringify({ token }),
    });
    return parseWithFallback(
      raw,
      RedeemDingTalkBindingTokenResponseSchema,
      EMPTY_REDEEM_DINGTALK_BINDING_TOKEN_RESPONSE,
      { endpoint: "POST /api/dingtalk/binding/redeem" },
    );
  }
  // WeCom smart-bot ("智能机器人" / aibot) integration. The bot dials a
  // WebSocket long connection to wss://openws.work.weixin.qq.com and stays
  // authenticated with (bot_id, secret); no public callback URL is required.
  // These three methods drive the Settings-page BYO Connect dialog + list +
  // disconnect only — the inbound WebSocket loop runs entirely server-side.
  async listWecomInstallations(workspaceId: string): Promise<ListWecomInstallationsResponse> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/wecom/installations`);
    return parseWithFallback(
      raw,
      ListWecomInstallationsResponseSchema,
      EMPTY_LIST_WECOM_INSTALLATIONS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/wecom/installations" },
    );
  }

  // registerWecomBYO performs a bring-your-own-app install: the admin pastes
  // the bot id and long-connection secret from the WeCom admin console,
  // and the backend seals the secret with MULTICA_WECOM_SECRET_KEY before
  // persisting, returning the new installation.
  async registerWecomBYO(
    workspaceId: string,
    agentId: string,
    body: RegisterWecomBYORequest,
  ): Promise<WecomInstallation> {
    const search = new URLSearchParams({ agent_id: agentId });
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/wecom/install/byo?${search.toString()}`,
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    );
    return parseWithFallback(raw, WecomInstallationSchema, EMPTY_WECOM_INSTALLATION, {
      endpoint: "POST /api/workspaces/:id/wecom/install/byo",
    });
  }

  // beginWecomInstall starts (or resumes) a scan-code install: the backend
  // hands back a session id, and the install worker fetches the QR from WeCom
  // out of band. Callers poll getWecomInstallStatus for the QR itself.
  //
  // idempotencyKey must be stable for one user gesture — a retried or
  // double-submitted request with the same key reuses the existing session
  // rather than burning a WeCom generate quota slot on a second QR.
  async beginWecomInstall(
    workspaceId: string,
    agentId: string,
    idempotencyKey: string,
  ): Promise<BeginWecomInstallResponse> {
    const search = new URLSearchParams({ agent_id: agentId });
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/wecom/install/begin?${search.toString()}`,
      {
        method: "POST",
        headers: { "Idempotency-Key": idempotencyKey },
      },
    );
    return parseWithFallback(
      raw,
      BeginWecomInstallResponseSchema,
      MALFORMED_BEGIN_WECOM_INSTALL_RESPONSE,
      { endpoint: "POST /api/workspaces/:id/wecom/install/begin" },
    );
  }

  // getWecomInstallStatus is one poll of a scan-install session. The response
  // carries the QR while pending, and the installation id once bound.
  async getWecomInstallStatus(
    workspaceId: string,
    sessionId: string,
  ): Promise<WecomInstallStatusResponse> {
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/wecom/install/${sessionId}`,
    );
    return parseWithFallback(
      raw,
      WecomInstallStatusResponseSchema,
      MALFORMED_WECOM_INSTALL_STATUS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/wecom/install/:sessionId" },
    );
  }

  async deleteWecomInstallation(workspaceId: string, installationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/wecom/installations/${installationId}`, {
      method: "DELETE",
    });
  }

  // redeemWecomBindingToken binds the WeCom aibot userid carried by the
  // token to the logged-in Multica user. Called by the /wecom/bind redeem
  // page after the user clicks through the "link your Multica account"
  // prompt the bot sent in WeCom. Status codes:
  //   410 Gone      → invalid / expired / already consumed
  //   409 Conflict  → the WeCom user is already bound to a different user
  //   403 Forbidden → the logged-in user is not a workspace member
  async redeemWecomBindingToken(token: string): Promise<RedeemWecomBindingTokenResponse> {
    const raw = await this.fetch<unknown>(`/api/wecom/binding/redeem`, {
      method: "POST",
      body: JSON.stringify({ token }),
    });
    return parseWithFallback(
      raw,
      RedeemWecomBindingTokenResponseSchema,
      EMPTY_REDEEM_WECOM_BINDING_TOKEN_RESPONSE,
      { endpoint: "POST /api/wecom/binding/redeem" },
    );
  }

  async listWeixinInstallations(workspaceId: string): Promise<ListWeixinInstallationsResponse> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/weixin/installations`);
    return parseWithFallback(raw, ListWeixinInstallationsSchema, EMPTY_WEIXIN_INSTALLATIONS, { endpoint: "GET /api/workspaces/:id/weixin/installations" });
  }

  async beginWeixinLogin(workspaceId: string, agentId: string): Promise<WeixinLogin> {
    const search = new URLSearchParams({ agent_id: agentId });
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/weixin/logins?${search}`, { method: "POST" });
    return parseWithFallback(raw, WeixinLoginSchema, INVALID_WEIXIN_LOGIN, { endpoint: "POST /api/workspaces/:id/weixin/logins" });
  }

  async pollWeixinLogin(workspaceId: string, loginId: string, verifyCode = "", signal?: AbortSignal): Promise<WeixinLogin> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/weixin/logins/${loginId}/poll`, { method: "POST", body: JSON.stringify({ verify_code: verifyCode }), signal });
    return parseWithFallback(raw, WeixinLoginSchema, INVALID_WEIXIN_LOGIN, { endpoint: "POST /api/workspaces/:id/weixin/logins/:loginId/poll" });
  }

  async cancelWeixinLogin(workspaceId: string, loginId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/weixin/logins/${loginId}`, { method: "DELETE" });
  }

  async deleteWeixinInstallation(workspaceId: string, installationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/weixin/installations/${installationId}`, { method: "DELETE" });
  }

  async listTelegramInstallations(
    workspaceId: string,
  ): Promise<ListTelegramInstallationsResponse> {
    const raw = await this.fetch<unknown>(`/api/workspaces/${workspaceId}/telegram/installations`);
    return parseWithFallback(
      raw,
      ListTelegramInstallationsResponseSchema,
      EMPTY_LIST_TELEGRAM_INSTALLATIONS_RESPONSE,
      { endpoint: "GET /api/workspaces/:id/telegram/installations" },
    );
  }

  async registerTelegramBot(
    workspaceId: string,
    agentId: string,
    body: RegisterTelegramRequest,
  ): Promise<TelegramInstallation> {
    const search = new URLSearchParams({ agent_id: agentId });
    const raw = await this.fetch<unknown>(
      `/api/workspaces/${workspaceId}/telegram/install?${search.toString()}`,
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    );
    return parseWithFallback(raw, TelegramInstallationSchema, EMPTY_TELEGRAM_INSTALLATION, {
      endpoint: "POST /api/workspaces/:id/telegram/install",
    });
  }

  async deleteTelegramInstallation(workspaceId: string, installationId: string): Promise<void> {
    await this.fetch(`/api/workspaces/${workspaceId}/telegram/installations/${installationId}`, {
      method: "DELETE",
    });
  }

  async redeemTelegramBindingToken(token: string): Promise<RedeemTelegramBindingTokenResponse> {
    const raw = await this.fetch<unknown>(`/api/telegram/binding/redeem`, {
      method: "POST",
      body: JSON.stringify({ token }),
    });
    return parseWithFallback(
      raw,
      RedeemTelegramBindingTokenResponseSchema,
      EMPTY_REDEEM_TELEGRAM_BINDING_TOKEN_RESPONSE,
      { endpoint: "POST /api/telegram/binding/redeem" },
    );
  }

  // The token travels in the body: a query string would put it in access logs.
  async previewChannelBinding(
    platform: ChannelBindingPlatform,
    token: string,
  ): Promise<ChannelBindingPreview> {
    const raw = await this.fetch<unknown>(`/api/channel-binding/preview`, {
      method: "POST",
      body: JSON.stringify({ channel_type: platform, token }),
    });
    return parseWithFallback(raw, ChannelBindingPreviewSchema, EMPTY_CHANNEL_BINDING_PREVIEW, {
      endpoint: "POST /api/channel-binding/preview",
    });
  }

  async listMyChannelBindings(): Promise<ListMyChannelBindingsResponse> {
    const raw = await this.fetch<unknown>(`/api/me/channel-bindings`);
    return parseWithFallback(
      raw,
      ListMyChannelBindingsResponseSchema,
      EMPTY_LIST_MY_CHANNEL_BINDINGS_RESPONSE,
      { endpoint: "GET /api/me/channel-bindings" },
    );
  }

  async deleteMyChannelBinding(bindingId: string): Promise<void> {
    await this.fetch(`/api/me/channel-bindings/${bindingId}`, { method: "DELETE" });
  }
}
