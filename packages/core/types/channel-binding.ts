/** The platform key a chat-account link is stored under ("feishu" covers Lark). */
export type ChannelBindingPlatform = "feishu" | "slack" | "dingtalk" | "telegram" | "wecom";

/** What a chat bot's account link would link. */
export interface ChannelBindingPreview {
  channel_user_id: string;
  /** Empty when the platform gave no name. */
  channel_user_name: string;
  workspace_name: string;
  agent_name: string;
}

/** One chat account linked to the signed-in user. */
export interface MyChannelBinding {
  id: string;
  workspace_id: string;
  workspace_name: string;
  /**
   * Open-ended: "weixin" accounts are linked when their bot is connected
   * rather than through a link, and a newer server may know more platforms.
   */
  channel_type: string;
  channel_user_id: string;
  channel_user_name: string;
  /** Empty when the bot's agent no longer exists. */
  agent_name: string;
  bound_at: string;
}

export interface ListMyChannelBindingsResponse {
  bindings: MyChannelBinding[];
}
