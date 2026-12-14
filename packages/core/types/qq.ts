/** A QQ official bot installation bound to a single Multica agent.
 *
 * Wire shape mirrors `QQInstallationResponse` in
 * `server/internal/handler/qq.go`. Webhook URL is what the admin pastes into
 * the QQ Open Platform console. */
export interface QQInstallation {
  id: string;
  workspace_id: string;
  agent_id: string;
  /** The bot's AppID from the QQ Open Platform. */
  app_id: string;
  /** The bot's display name, resolved from the platform at install time. */
  bot_name: string;
  installer_user_id: string;
  status: "active" | "revoked" | string;
  /** Public callback URL to configure in the QQ console. */
  webhook_url: string;
  installed_at: string;
  created_at: string;
  updated_at: string;
}

export interface ListQQInstallationsResponse {
  installations: QQInstallation[];
  configured: boolean;
  install_supported?: boolean;
}

/** Request body for a bot install: AppID + AppSecret from q.qq.com. */
export interface RegisterQQBotRequest {
  app_id: string;
  app_secret: string;
  bot_name?: string;
}

/** Post-redemption echo: the QQ openid the token carried is now bound to the
 * logged-in Multica user in this workspace/installation. */
export interface RedeemQQBindingTokenResponse {
  workspace_id: string;
  installation_id: string;
  qq_user_id: string;
}

/** Begin response for the official QQ QR bind-task flow. */
export interface QQScanSession {
  session_id: string;
  /** URL to render as a QR code. Opens inside mobile QQ. */
  qr_code_url: string;
  expires_in_seconds: number;
  poll_interval_seconds: number;
}

/** One poll of an in-flight QQ QR bind task. */
export interface QQScanStatus {
  status: "pending" | "success" | "error" | "expired" | string;
  installation_id?: string;
  /** Callback URL to configure in the QQ console after a successful scan. */
  webhook_url?: string;
  error_reason?: string;
  error_message?: string;
}
