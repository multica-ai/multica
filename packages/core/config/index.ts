import { createStore } from "zustand/vanilla";
import { useStore } from "zustand";
import type { DaemonConfigStatus, DaemonSetupTarget } from "../runtimes/commands";
import { DEFAULT_PUBLIC_LINKS, type PublicLinks } from "./public-links";

export * from "./public-links";

export type AppConfigLoadStatus = "idle" | "loading" | "ready" | "error";

interface ConfigState {
  configStatus: AppConfigLoadStatus;
  cdnDomain: string;
  attachmentPublicUrl: string;
  // True when cdnDomain serves private content via time-bounded signed URLs
  // (CloudFront signing enabled server-side). Renderers must not treat a raw
  // storage URL on that domain as a loadable media source (MUL-3254).
  cdnSigned: boolean;
  allowSignup: boolean;
  googleClientId: string;
  // Explicit self-host opt-in for RFC 1918 IPv4 CLI callback hosts. Defaults
  // to false so only loopback hosts (localhost, 127.0.0.1, [::1]) are accepted.
  allowPrivateCliCallback: boolean;
  daemonServerUrl: string;
  daemonAppUrl: string;
  daemonConfigStatus: DaemonConfigStatus;
  daemonSetupTarget: DaemonSetupTarget;
  // Self-host gate (#3433): when true, every "Create workspace" affordance
  // must be hidden. Defaults to false so unknown / older servers behave like
  // the managed-cloud case.
  workspaceCreationDisabled: boolean;
  // Self-host-only gate for the Git provider integration (Forgejo / Gitea /
  // GitLab). When false the whole Settings → Integrations "Git providers"
  // section is hidden. Defaults to false so unknown / older servers and the
  // managed cloud (which omits the field) keep it hidden.
  vcsIntegrationAvailable: boolean;
  featureFlags: Record<string, boolean>;
  // The running API build version, surfaced in the Help popover so
  // self-hosted operators can confirm what's deployed. Empty for dev builds
  // or servers older than this feature.
  serverVersion: string;
  // Whether the connected server validates local_directory execution_mode.
  // Defaults to false, and stays false for any server that does not declare it:
  // the dangerous ones accept worktree mode, drop the field, and run the task
  // in the user's working copy anyway (#7113). Servers that validate but
  // predate this signal are caught by the same net — indistinguishable from
  // here, and only one of the two answers is safe to guess.
  localWorktreeSupported: boolean;
  // Whether this server persists conversation_starters on agent create/update.
  // Older handlers accepted the unknown field and returned success while
  // dropping it, so absent must fail closed.
  agentConversationStartersSupported: boolean;
  webhookPayloadConditionsSupported: boolean;
  // Whether POST /api/issues atomically persists custom-property values.
  // Older servers silently drop the field, so absent must fail closed.
  issueCreatePropertiesSupported: boolean;
  // Whether POST /api/issues and comment sub-issue creation accept an empty
  // title with auto_title=true when description is non-empty. Absent fails
  // closed so rolling-deploy web builds never send empty titles to old servers.
  issueAutoTitleSupported: boolean;
  // Whether the deployment's assist LLM is enabled so the unified create modal
  // can accurately describe AI title summarization vs first-sentence fallback.
  issueAutoTitleLlmEnabled: boolean;
  // Whether deleting a comment keeps its replies (#8296). Older servers
  // deleted the replies too, so absent must fail closed: the client then
  // promises nothing about replies and uses the legacy delete route.
  commentDeleteKeepRepliesSupported: boolean;
  // Whether the server serves the community theme store. Absent on older
  // servers and off when the operator turned it off: no Browse entry, no
  // store requests.
  themeStoreEnabled: boolean;
  // Whether the server signs in with a passkey alone. Absent on older servers
  // and off unless the operator turned two-step verification on: the sign-in
  // page then offers no passkey button.
  passkeySignInAvailable: boolean;
  // Self-hosted public links and entry-point switches. Defaults keep the
  // official links and every entry point, as older servers and the managed
  // cloud omit the fields.
  publicLinks: PublicLinks;
  setConfigStatus: (status: AppConfigLoadStatus) => void;
  setCdnConfig: (config: { cdnDomain: string; cdnSigned?: boolean }) => void;
  setAttachmentPublicUrl: (url?: string) => void;
  setAuthConfig: (config: {
    allowSignup: boolean;
    googleClientId?: string;
    allowPrivateCliCallback?: boolean;
    workspaceCreationDisabled?: boolean;
    vcsIntegrationAvailable?: boolean;
  }) => void;
  setDaemonConfig: (config: {
    daemonServerUrl?: string;
    daemonAppUrl?: string;
    daemonSetupTarget?: DaemonSetupTarget;
  }) => void;
  setDaemonConfigStatus: (status: DaemonConfigStatus) => void;
  setFeatureFlags: (flags?: Record<string, boolean>) => void;
  setFeatureFlag: (key: string, enabled: boolean) => void;
  setServerVersion: (version?: string) => void;
  setLocalWorktreeSupported: (supported?: boolean) => void;
  setAgentConversationStartersSupported: (supported?: boolean) => void;
  setWebhookPayloadConditionsSupported: (supported?: boolean) => void;
  setIssueCreatePropertiesSupported: (supported?: boolean) => void;
  setIssueAutoTitleConfig: (config: { supported?: boolean; llmEnabled?: boolean }) => void;
  setCommentDeleteKeepRepliesSupported: (supported?: boolean) => void;
  setThemeStoreEnabled: (enabled?: boolean) => void;
  setPasskeySignInAvailable: (available?: boolean) => void;
  setPublicLinks: (links?: PublicLinks) => void;
}

export const configStore = createStore<ConfigState>((set) => ({
  configStatus: "idle",
  cdnDomain: "",
  attachmentPublicUrl: "",
  cdnSigned: false,
  allowSignup: true,
  googleClientId: "",
  allowPrivateCliCallback: false,
  daemonServerUrl: "",
  daemonAppUrl: "",
  daemonConfigStatus: "loading",
  daemonSetupTarget: "unknown",
  workspaceCreationDisabled: false,
  vcsIntegrationAvailable: false,
  featureFlags: {},
  serverVersion: "",
  localWorktreeSupported: false,
  agentConversationStartersSupported: false,
  webhookPayloadConditionsSupported: false,
  issueCreatePropertiesSupported: false,
  issueAutoTitleSupported: false,
  issueAutoTitleLlmEnabled: false,
  commentDeleteKeepRepliesSupported: false,
  themeStoreEnabled: false,
  passkeySignInAvailable: false,
  publicLinks: DEFAULT_PUBLIC_LINKS,
  setConfigStatus: (configStatus) => set({ configStatus }),
  setCdnConfig: ({ cdnDomain, cdnSigned = false }) => set({ cdnDomain, cdnSigned }),
  setAttachmentPublicUrl: (url = "") => set({ attachmentPublicUrl: url }),
  setAuthConfig: ({
    allowSignup,
    googleClientId = "",
    allowPrivateCliCallback = false,
    workspaceCreationDisabled = false,
    vcsIntegrationAvailable = false,
  }) =>
    set({
      allowSignup,
      googleClientId,
      allowPrivateCliCallback,
      workspaceCreationDisabled,
      vcsIntegrationAvailable,
    }),
  setDaemonConfig: ({
    daemonServerUrl = "",
    daemonAppUrl = "",
    daemonSetupTarget = "unknown",
  }) => set({
    daemonServerUrl,
    daemonAppUrl,
    daemonSetupTarget,
    daemonConfigStatus: "ready",
  }),
  setDaemonConfigStatus: (daemonConfigStatus) => set({ daemonConfigStatus }),
  setFeatureFlags: (flags = {}) => set({ featureFlags: { ...flags } }),
  setFeatureFlag: (key, enabled) =>
    set((state) =>
      state.featureFlags[key] === enabled
        ? state
        : { featureFlags: { ...state.featureFlags, [key]: enabled } },
    ),
  setServerVersion: (version = "") => set({ serverVersion: version }),
  setLocalWorktreeSupported: (supported = false) =>
    set({ localWorktreeSupported: supported === true }),
  setAgentConversationStartersSupported: (supported = false) =>
    set({ agentConversationStartersSupported: supported === true }),
  setWebhookPayloadConditionsSupported: (supported = false) =>
    set({ webhookPayloadConditionsSupported: supported === true }),
  setIssueCreatePropertiesSupported: (supported = false) =>
    set({ issueCreatePropertiesSupported: supported === true }),
  setIssueAutoTitleConfig: ({ supported = false, llmEnabled = false }) =>
    set({
      issueAutoTitleSupported: supported === true,
      issueAutoTitleLlmEnabled: llmEnabled === true,
    }),
  setCommentDeleteKeepRepliesSupported: (supported = false) =>
    set({ commentDeleteKeepRepliesSupported: supported === true }),
  setThemeStoreEnabled: (enabled = false) => set({ themeStoreEnabled: enabled === true }),
  setPasskeySignInAvailable: (available = false) =>
    set({ passkeySignInAvailable: available === true }),
  setPublicLinks: (links = DEFAULT_PUBLIC_LINKS) => set({ publicLinks: links }),
}));

export function useConfigStore(): ConfigState;
export function useConfigStore<T>(selector: (state: ConfigState) => T): T;
export function useConfigStore<T>(selector?: (state: ConfigState) => T) {
  return useStore(configStore, selector as (state: ConfigState) => T);
}

export function featureFlagEnabled(
  flags: Readonly<Record<string, boolean>> | undefined,
  key: string,
  defaultValue = false,
): boolean {
  return flags?.[key] ?? defaultValue;
}

export function useFeatureEnabled(key: string, defaultValue = false): boolean {
  return useConfigStore((state) =>
    featureFlagEnabled(state.featureFlags, key, defaultValue),
  );
}
