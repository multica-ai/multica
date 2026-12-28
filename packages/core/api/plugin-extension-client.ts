/**
 * Typed client helpers for the plugins_v1 extension Action API routes.
 *
 * These are thin wrappers over `api.callPluginAction`, which issues the request
 * on the signed-in user's session with the installation header. They live in a
 * separate file so `client.ts` stays untouched when upstream releases land.
 */

import { z } from "zod";
import { parseWithFallback } from "./schema";
import { api } from "./index";
import type {
  PluginAgentSummary,
  PluginDataList,
  PluginDataRecord,
  PluginMemberSummary,
  PluginTaskSummary,
} from "../types";

const PluginDataRecordSchema = z.object({
  id: z.string().default(""),
  created_at: z.string().default(""),
  updated_at: z.string().default(""),
}).loose();

const PluginDataListSchema = z.object({
  items: z.array(PluginDataRecordSchema).default([]),
  has_more: z.boolean().default(false),
  next_cursor: z.string().optional(),
}).loose();

const PluginTaskSummarySchema = z.object({
  id: z.string().default(""),
  issue_id: z.string().default(""),
  agent_id: z.string().default(""),
  status: z.string().default(""),
  created_at: z.string().optional(),
}).loose();

const PluginTaskListSchema = z.object({ tasks: z.array(PluginTaskSummarySchema).default([]) }).loose();

const PluginAgentSummarySchema = z.object({
  id: z.string().default(""),
  name: z.string().default(""),
  description: z.string().default(""),
  system_key: z.string().default(""),
}).loose();

const PluginAgentListSchema = z.object({ agents: z.array(PluginAgentSummarySchema).default([]) }).loose();

const PluginMemberSummarySchema = z.object({
  id: z.string().default(""),
  name: z.string().default(""),
  role: z.string().default(""),
}).loose();

const PluginMemberListSchema = z.object({ members: z.array(PluginMemberSummarySchema).default([]) }).loose();

const EMPTY_RECORD: PluginDataRecord = { id: "", created_at: "", updated_at: "" };
const EMPTY_DATA_LIST: PluginDataList = { items: [], has_more: false };
const EMPTY_TASK: PluginTaskSummary = { id: "", issue_id: "", agent_id: "", status: "" };

export interface PluginDataListOptions {
  limit?: number;
  cursor?: string;
  /** Exact-match values for declared indexed fields only. */
  filters?: Record<string, string | number | boolean>;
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

export function listPluginDataRecords(installationId: string, entity: string, options?: PluginDataListOptions): Promise<PluginDataList> {
  const path = dataPath(entity, undefined, dataListQuery(options));
  return api.callPluginAction(installationId, { method: "GET", path }).then((raw) =>
    parseWithFallback(raw, PluginDataListSchema, EMPTY_DATA_LIST, { endpoint: `GET /api/plugin-bridge/v1${path}` }),
  );
}

export function getPluginDataRecord(installationId: string, entity: string, recordId: string): Promise<PluginDataRecord> {
  const path = dataPath(entity, recordId);
  return api.callPluginAction(installationId, { method: "GET", path }).then((raw) =>
    parseWithFallback(raw, PluginDataRecordSchema, EMPTY_RECORD, { endpoint: `GET /api/plugin-bridge/v1${path}` }),
  );
}

export function createPluginDataRecord(
  installationId: string,
  entity: string,
  data: Record<string, unknown>,
): Promise<PluginDataRecord> {
  const path = dataPath(entity);
  return api.callPluginAction(installationId, { method: "POST", path, body: data }).then((raw) =>
    parseWithFallback(raw, PluginDataRecordSchema, EMPTY_RECORD, { endpoint: `POST /api/plugin-bridge/v1${path}` }),
  );
}

export function updatePluginDataRecord(
  installationId: string,
  entity: string,
  recordId: string,
  patch: Record<string, unknown>,
): Promise<PluginDataRecord> {
  const path = dataPath(entity, recordId);
  return api.callPluginAction(installationId, { method: "PATCH", path, body: patch }).then((raw) =>
    parseWithFallback(raw, PluginDataRecordSchema, EMPTY_RECORD, { endpoint: `PATCH /api/plugin-bridge/v1${path}` }),
  );
}

export function deletePluginDataRecord(installationId: string, entity: string, recordId: string): Promise<void> {
  return api.callPluginAction(installationId, { method: "DELETE", path: dataPath(entity, recordId) }).then(() => undefined);
}

export function listPluginTasks(installationId: string, issueId?: string): Promise<PluginTaskSummary[]> {
  const path = issueId ? `/tasks?issue_id=${encodeURIComponent(issueId)}` : "/tasks";
  return api.callPluginAction(installationId, { method: "GET", path }).then((raw) =>
    parseWithFallback(raw, PluginTaskListSchema, { tasks: [] }, { endpoint: `GET /api/plugin-bridge/v1${path}` }).tasks,
  );
}

export function createPluginTask(
  installationId: string,
  input: { issue_id: string; agent_id?: string },
): Promise<PluginTaskSummary> {
  return api.callPluginAction(installationId, { method: "POST", path: "/tasks", body: input }).then((raw) =>
    parseWithFallback(raw, PluginTaskSummarySchema, EMPTY_TASK, { endpoint: "POST /api/plugin-bridge/v1/tasks" }),
  );
}

export function listPluginAgents(installationId: string): Promise<PluginAgentSummary[]> {
  return api.callPluginAction(installationId, { method: "GET", path: "/agents" }).then((raw) =>
    parseWithFallback(raw, PluginAgentListSchema, { agents: [] }, { endpoint: "GET /api/plugin-bridge/v1/agents" }).agents,
  );
}

export function listPluginMembers(installationId: string): Promise<PluginMemberSummary[]> {
  return api.callPluginAction(installationId, { method: "GET", path: "/members" }).then((raw) =>
    parseWithFallback(raw, PluginMemberListSchema, { members: [] }, { endpoint: "GET /api/plugin-bridge/v1/members" }).members,
  );
}
