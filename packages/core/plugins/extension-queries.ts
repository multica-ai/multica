/**
 * Query options for the plugins_v1 extension Action API. Reads go through the
 * signed-in user's host session via api.callPluginAction, so every key is
 * workspace-scoped and installation-scoped.
 */

import { queryOptions } from "@tanstack/react-query";
import {
  listPluginAgents,
  listPluginDataRecords,
  listPluginMembers,
  listPluginTasks,
  getPluginDataRecord,
  type PluginDataListOptions,
} from "../api/plugin-extension-client";
import { pluginKeys } from "./queries";

export const pluginExtensionKeys = {
  dataList: (wsId: string, installationId: string, entity: string, options?: PluginDataListOptions) =>
    [...pluginKeys.all(wsId), installationId, "data", entity, "list", options ?? {}] as const,
  dataRecord: (wsId: string, installationId: string, entity: string, recordId: string) =>
    [...pluginKeys.all(wsId), installationId, "data", entity, "record", recordId] as const,
  tasks: (wsId: string, installationId: string, issueId?: string) =>
    [...pluginKeys.all(wsId), installationId, "tasks", issueId ?? ""] as const,
  agents: (wsId: string, installationId: string) =>
    [...pluginKeys.all(wsId), installationId, "agents"] as const,
  members: (wsId: string, installationId: string) =>
    [...pluginKeys.all(wsId), installationId, "members"] as const,
};

export function pluginDataListOptions(
  wsId: string,
  installationId: string,
  entity: string,
  options?: PluginDataListOptions,
) {
  return queryOptions({
    queryKey: pluginExtensionKeys.dataList(wsId, installationId, entity, options),
    queryFn: () => listPluginDataRecords(installationId, entity, options),
    enabled: wsId.length > 0 && installationId.length > 0 && entity.length > 0,
  });
}

export function pluginDataRecordOptions(
  wsId: string,
  installationId: string,
  entity: string,
  recordId: string,
) {
  return queryOptions({
    queryKey: pluginExtensionKeys.dataRecord(wsId, installationId, entity, recordId),
    queryFn: () => getPluginDataRecord(installationId, entity, recordId),
    enabled: wsId.length > 0 && installationId.length > 0 && entity.length > 0 && recordId.length > 0,
  });
}

export function pluginTaskListOptions(wsId: string, installationId: string, issueId?: string) {
  return queryOptions({
    queryKey: pluginExtensionKeys.tasks(wsId, installationId, issueId),
    queryFn: () => listPluginTasks(installationId, issueId),
    enabled: wsId.length > 0 && installationId.length > 0,
    staleTime: 5_000,
  });
}

export function pluginAgentListOptions(wsId: string, installationId: string) {
  return queryOptions({
    queryKey: pluginExtensionKeys.agents(wsId, installationId),
    queryFn: () => listPluginAgents(installationId),
    enabled: wsId.length > 0 && installationId.length > 0,
  });
}

export function pluginMemberListOptions(wsId: string, installationId: string) {
  return queryOptions({
    queryKey: pluginExtensionKeys.members(wsId, installationId),
    queryFn: () => listPluginMembers(installationId),
    enabled: wsId.length > 0 && installationId.length > 0,
  });
}
