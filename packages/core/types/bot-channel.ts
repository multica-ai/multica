export type BotChannelProvider = "max" | "express";

export interface BotChannelCredentials {
  max: { bot_token: string };
  express: { bot_id: string; bot_secret: string; server_url: string };
}

export interface BotChannelInstallation {
  id: string;
  workspace_id: string;
  agent_id: string;
  bot_id: string;
  bot_username: string;
  installer_user_id: string;
  status: "active" | "revoked";
  installed_at: string;
  created_at: string;
  updated_at: string;
  webhook_url?: string;
  server_url?: string;
}

export interface BotChannelInstallationsResponse {
  installations: BotChannelInstallation[];
  configured: boolean;
  install_supported: boolean;
}

export interface BotChannelBindingResponse {
  status: "bound" | "";
  workspace_id: string;
  installation_id: string;
}
