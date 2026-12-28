/**
 * Extension helpers for `@multica/plugin-sdk`: host-managed entity data and
 * the minimal cross-resource Action API. Kept in a separate file so the v1 SDK
 * stays small and easy to merge with upstream releases.
 *
 * Every call goes through the host's bridge port — the surface holds no
 * credential and the host performs the call on the signed-in user's session.
 */

import type { BridgeMethod } from "./protocol";

export interface PluginDataRecord extends Record<string, unknown> {
  id: string;
  created_at: string;
  updated_at: string;
}

export interface PluginDataList<T extends PluginDataRecord = PluginDataRecord> {
  items: T[];
  has_more: boolean;
  next_cursor?: string;
}

export interface PluginDataListOptions {
  limit?: number;
  cursor?: string;
  /** Exact-match values for declared indexed fields only. */
  filters?: Record<string, string | number | boolean>;
}

export interface PluginTask {
  id: string;
  issue_id: string;
  agent_id: string;
  status: string;
  /** Included by `tasks.list`, omitted by `tasks.create`. */
  created_at?: string;
}

export interface PluginAgent {
  id: string;
  name: string;
  description: string;
  system_key: string;
}

export interface PluginMember {
  id: string;
  name: string;
  role: string;
}

export interface PluginExtensionsTransport {
  request<T>(method: BridgeMethod, path: string, body?: unknown): Promise<T>;
}

function dataPath(entity: string, recordId?: string, query?: URLSearchParams): string {
  const base = `/data/${encodeURIComponent(entity)}${recordId === undefined ? "" : `/${encodeURIComponent(recordId)}`}`;
  const qs = query?.toString();
  return qs ? `${base}?${qs}` : base;
}

function dataListQuery(options?: PluginDataListOptions): URLSearchParams {
  const query = new URLSearchParams();
  if (options?.limit !== undefined) query.set("limit", String(options.limit));
  if (options?.cursor) query.set("cursor", options.cursor);
  for (const [key, value] of Object.entries(options?.filters ?? {})) {
    query.set(key, String(value));
  }
  return query;
}

export function createPluginExtensions(transport: PluginExtensionsTransport) {
  return {
    /** CRUD on this installation's host-managed entity tables (`data:read` / `data:write`). */
    data: {
      async list<T extends PluginDataRecord = PluginDataRecord>(
        entity: string,
        options?: PluginDataListOptions,
      ): Promise<PluginDataList<T>> {
        return transport.request<PluginDataList<T>>("GET", dataPath(entity, undefined, dataListQuery(options)));
      },
      async get<T extends PluginDataRecord = PluginDataRecord>(
        entity: string,
        recordId: string,
      ): Promise<T> {
        return transport.request<T>("GET", dataPath(entity, recordId));
      },
      async create<T extends PluginDataRecord = PluginDataRecord>(
        entity: string,
        data: Record<string, unknown>,
      ): Promise<T> {
        return transport.request<T>("POST", dataPath(entity), data);
      },
      async update<T extends PluginDataRecord = PluginDataRecord>(
        entity: string,
        recordId: string,
        patch: Record<string, unknown>,
      ): Promise<T> {
        return transport.request<T>("PATCH", dataPath(entity, recordId), patch);
      },
      async delete(entity: string, recordId: string): Promise<void> {
        await transport.request<void>("DELETE", dataPath(entity, recordId));
      },
    },

    /** Read and enqueue tasks on workspace issues (`tasks:read` / `tasks:write`). */
    tasks: {
      async list(issueId?: string): Promise<PluginTask[]> {
        const query = issueId ? `?issue_id=${encodeURIComponent(issueId)}` : "";
        const result = await transport.request<{ tasks: PluginTask[] }>("GET", `/tasks${query}`);
        return result.tasks ?? [];
      },
      async create(input: { issueId: string; agentId?: string }): Promise<PluginTask> {
        return transport.request<PluginTask>("POST", "/tasks", {
          issue_id: input.issueId,
          agent_id: input.agentId,
        });
      },
    },

    /** Workspace agents (`agents:read`). */
    agents: {
      async list(): Promise<PluginAgent[]> {
        const result = await transport.request<{ agents: PluginAgent[] }>("GET", "/agents");
        return result.agents ?? [];
      },
    },

    /** Workspace members, identified by opaque id only (`members:read`). */
    members: {
      async list(): Promise<PluginMember[]> {
        const result = await transport.request<{ members: PluginMember[] }>("GET", "/members");
        return result.members ?? [];
      },
    },
  };
}
