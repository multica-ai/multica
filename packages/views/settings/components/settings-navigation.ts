import type { ListWecomInstallationsResponse, MemberRole } from "@multica/core/types";

/** Messaging integrations that live under the Channels page. */
export const CHANNEL_INTEGRATIONS = [
  "lark",
  "slack",
  "dingtalk",
  "wecom",
  "telegram",
  "weixin",
  "sharecrm",
] as const;

export type ChannelIntegration = (typeof CHANNEL_INTEGRATIONS)[number];

// Don't advertise WeCom before the deployment enables it. Keep existing
// bots reachable from both the settings list and its search results.
export function showWecomInSettings(data: ListWecomInstallationsResponse | undefined) {
  return !!data && (data.configured || data.installations.some((bot) => bot.status === "active"));
}

export function isChannelIntegration(
  value: string | null,
): value is ChannelIntegration {
  return (CHANNEL_INTEGRATIONS as readonly string[]).includes(value ?? "");
}

/**
 * Preferences anchors that moved to the Appearance page, and where they land
 * there. The light/dark picker was `theme` under Preferences; on the
 * Appearance page that row is `mode` and `theme` is the theme gallery.
 */
const APPEARANCE_SECTIONS: Record<string, string | null> = {
  appearance: null,
  theme: "mode",
  style: "theme",
};

export interface SettingsLocation {
  tab: string;
  /** In-page anchor or sub-view to focus (see `SettingsSection`/`SettingsRow`). */
  section: string | null;
  /** Reserved for settings locations outside messaging. */
  integration: string | null;
}

function isComposioCallback(params: URLSearchParams) {
  return params.has("connected") || params.get("error") === "composio_connect_failed";
}

// A plan refusal (`reason=feature_locked`) can only be for a team account.
function isPersonalComposioCallback(params: URLSearchParams) {
  return isComposioCallback(params) && params.get("scope") !== "team" && params.get("reason") !== "feature_locked";
}

/**
 * Resolve a settings URL, including links that predate the current layout.
 * Server redirects still point at some of them — the GitHub App install flow
 * returns to `?tab=github` / `?tab=repositories` and the Composio OAuth flow to
 * `?tab=apps&connected=…[&scope=team]` (once `?tab=integrations&connected=…`)
 * — so these mappings are part of the URL contract, not bookmarks we can drop.
 *
 * Merged tabs keep every historical entry working seamlessly:
 * - `tokens` / `multica-mcp` -> `access` (sub-view `tokens` / `mcp`)
 * - `labels` (with optional `scope=skill`) / `properties` -> `taxonomy`
 *   (sub-view `issue` / `skill` / `properties`)
 */
export function resolveSettingsLocation(
  params: URLSearchParams,
): SettingsLocation {
  const tab = params.get("tab") ?? "profile";
  const section = params.get("section");
  const integration = params.get("integration");
  switch (tab) {
    case "tokens":
      return { tab: "access", section: section ?? "tokens", integration: null };
    case "multica-mcp":
      return { tab: "access", section: section ?? "mcp", integration: null };
    case "labels":
      return {
        tab: "taxonomy",
        section: section ?? (params.get("scope") === "skill" ? "skill" : "issue"),
        integration: null,
      };
    case "properties":
      return { tab: "taxonomy", section: section ?? "properties", integration: null };
    case "issue-statuses":
      return { tab: "workflows", section: null, integration: null };
    case "issue":
    case "chat":
      return { tab: "preferences", section: tab, integration: null };
    case "preferences":
      if (section && Object.hasOwn(APPEARANCE_SECTIONS, section)) {
        return { tab: "appearance", section: APPEARANCE_SECTIONS[section] ?? null, integration: null };
      }
      return { tab, section, integration };
    case "labs":
      return { tab: "workspace", section: null, integration: null };
    case "github":
      return { tab: "code", section, integration: null };
    case "repositories":
      return { tab: "code", section: section ?? "repositories", integration: null };
    case "channels":
      return { tab: "channels", section, integration: null };
    case "accounts":
    case "connected-accounts":
      return { tab: "apps", section: "accounts", integration: null };
    case "apps":
      if (isPersonalComposioCallback(params)) {
        return { tab: "apps", section: "accounts", integration: null };
      }
      return { tab: "apps", section: null, integration: null };
    case "integrations": {
      if (isPersonalComposioCallback(params)) {
        return { tab: "apps", section: "accounts", integration: null };
      }
      if (isComposioCallback(params) || integration === "composio") {
        return { tab: "apps", section: null, integration: null };
      }
      if (integration === "github") {
        return { tab: "code", section: null, integration: null };
      }
      if (integration === "vcs") {
        return { tab: "code", section: "code-hosting", integration: null };
      }
      return {
        tab: "channels",
        section: null,
        integration: null,
      };
    }
    default:
      if (isChannelIntegration(tab)) {
        return { tab: "channels", section: null, integration: null };
      }
      return { tab, section, integration };
  }
}

/** Clear page-specific state while preserving unrelated callback parameters. */
export function settingsHref(
  pathname: string,
  searchParams: URLSearchParams,
  tab: string,
  detail: { section?: string; integration?: string; view?: string } = {},
) {
  const params = new URLSearchParams(searchParams);
  params.set("tab", tab);
  params.delete("section");
  params.delete("integration");
  params.delete("scope");
  params.delete("view");
  params.delete("comment");
  if (detail.section) params.set("section", detail.section);
  if (detail.integration) params.set("integration", detail.integration);
  if (detail.view) params.set("view", detail.view);
  return `${pathname}?${params.toString()}`;
}

/** The Apps page for a retired settings link, keeping the connect result. */
export function movedAppsHref(appsPath: string, searchParams: URLSearchParams, section: string | null = null) {
  const params = new URLSearchParams();
  if (section) params.set("tab", section);
  for (const key of ["connected", "error", "reason"]) {
    const value = searchParams.get(key);
    if (value) params.set(key, value);
  }
  const search = params.toString();
  return search ? `${appsPath}?${search}` : appsPath;
}

export type DeveloperAccessView = "mcp" | "logs" | "tokens";
export type TaxonomyView = "issue" | "skill" | "properties";

/**
 * Workspace MCP authorization and audit logs are blocked on the server for
 * guests (`mcpoauth/service.go`, `middleware/guest.go`). Fail closed before
 * the workspace role resolves as well as in guest mode so segmented views,
 * search results, and legacy links all share one visibility contract.
 */
export function canAccessWorkspaceMcp(
  role: MemberRole | null | undefined,
  hasWorkspace: boolean,
): boolean {
  return (
    hasWorkspace &&
    (role === "owner" || role === "admin" || role === "member")
  );
}

export function visibleDeveloperAccessViews(
  role: MemberRole | null | undefined,
  hasWorkspace: boolean,
): readonly DeveloperAccessView[] {
  return canAccessWorkspaceMcp(role, hasWorkspace)
    ? (["mcp", "logs", "tokens"] as const)
    : (["tokens"] as const);
}

export function resolveDeveloperAccessView(
  searchParams: URLSearchParams,
  options: { role: MemberRole | null | undefined; hasWorkspace: boolean },
): DeveloperAccessView {
  const allowed = visibleDeveloperAccessViews(options.role, options.hasWorkspace);
  const explicit = searchParams.get("view");
  if (explicit === "tokens") return "tokens";
  if (explicit === "logs" && allowed.includes("logs")) return "logs";
  if (explicit === "mcp" && allowed.includes("mcp")) return "mcp";
  const location = resolveSettingsLocation(searchParams);
  if (location.section === "tokens") return "tokens";
  if (location.section === "logs" && allowed.includes("logs")) return "logs";
  if (location.section === "mcp" && allowed.includes("mcp")) return "mcp";
  return allowed[0]!;
}

export function resolveTaxonomyView(searchParams: URLSearchParams): TaxonomyView {
  const explicit = searchParams.get("view");
  if (explicit === "issue" || explicit === "skill" || explicit === "properties") {
    return explicit;
  }
  const scope = searchParams.get("scope");
  if (scope === "skill") return "skill";
  const location = resolveSettingsLocation(searchParams);
  if (location.section === "properties") return "properties";
  if (location.section === "skill") return "skill";
  return "issue";
}
