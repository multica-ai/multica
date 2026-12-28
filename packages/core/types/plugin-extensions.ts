/**
 * Additive types for the plugins_v1 extension contract. Kept in a separate
 * file so the original v1 manifest types stay small and easy to merge with
 * upstream releases.
 */

export type PluginExtensionSurfaceType = "page";

/** Fixed scopes accepted by the extension Action API routes. */
export type PluginExtensionScope =
  | "data:read"
  | "data:write"
  | "tasks:read"
  | "tasks:write"
  | "agents:read"
  | "members:read";

export type PluginEntityFieldType =
  | "string"
  | "number"
  | "bool"
  | "datetime"
  | "reference";

export type PluginEntityRefType = "issue" | "task" | "agent" | "member";

/** One typed, validated column of a host-managed plugin entity table. */
export interface PluginEntityField {
  key: string;
  type: PluginEntityFieldType | string;
  required?: boolean;
  index?: boolean;
  ref_type?: PluginEntityRefType | string;
}

/** A host-managed structured table declared by a plugin manifest. */
export interface PluginEntityContribution {
  key: string;
  name: string;
  fields: PluginEntityField[];
}

/** A workspace-scoped agent owned by a plugin installation. */
export interface PluginAgentContribution {
  key: string;
  name: string;
  description?: string;
  instructions: string;
  model?: string;
  permission_mode?: string;
  /** Agent-trigger hook keys of the same plugin. Empty means all of them. */
  tools?: string[];
}

export interface PluginExtensionContributes {
  agents?: PluginAgentContribution[];
  entities?: PluginEntityContribution[];
}

/** One row of a host-managed plugin entity table. */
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

export interface PluginTaskSummary {
  id: string;
  issue_id: string;
  agent_id: string;
  status: string;
  created_at?: string;
}

export interface PluginAgentSummary {
  id: string;
  name: string;
  description: string;
  system_key: string;
}

export interface PluginMemberSummary {
  id: string;
  name: string;
  role: string;
}
