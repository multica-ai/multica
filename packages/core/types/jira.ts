/**
 * Jira Cloud integration types. Each workspace stores token-based connections
 * to Jira Cloud sites (base URL + account email + API token). Sync now mirrors
 * matching issues into Multica and writes App metadata (jira.key / jira.url /
 * jira.status). Mirrors the VCS connection shapes (see vcs.ts).
 */

export interface JiraConnection {
  id: string;
  workspace_id: string;
  /** Jira Cloud site base URL, e.g. https://acme.atlassian.net (no trailing slash). */
  base_url: string;
  /** Email of the Atlassian account the stored API token authenticates as. */
  account_email: string;
  /** JQL filter used by Sync now. Empty means the server default
   * `assignee = currentUser()` is applied at sync time. */
  jql: string;
  created_at: string;
}

export interface ListJiraConnectionsResponse {
  connections: JiraConnection[];
  /** Whether the deployment has MULTICA_JIRA_SECRET_KEY configured. */
  configured?: boolean;
  /** Whether the caller can connect / disconnect / sync. */
  can_manage?: boolean;
}

export interface ConnectJiraRequest {
  base_url: string;
  account_email: string;
  api_token: string;
  /** Optional JQL filter for Sync now. */
  jql?: string;
}

export interface SyncJiraConnectionResponse {
  created: number;
  updated: number;
  total: number;
}

export type ConnectJiraResponse = JiraConnection;
