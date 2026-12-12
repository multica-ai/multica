"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { larkInstallationsOptions } from "@multica/core/lark";
import { slackInstallationsOptions } from "@multica/core/slack";
import { dingtalkInstallationsOptions } from "@multica/core/dingtalk";
import { wecomInstallationsOptions } from "@multica/core/wecom";
import { weixinInstallationsOptions } from "@multica/core/weixin";
import { telegramInstallationsOptions } from "@multica/core/telegram";
import { botChannelInstallationsOptions } from "@multica/core/messaging-channels";
import type {
  Agent,
  BotChannelInstallation,
  LarkInstallation,
  SlackInstallation,
  DingTalkInstallation,
  WecomInstallation,
  TelegramInstallation,
  WeixinInstallation,
} from "@multica/core/types";
import type { ChannelIntegration } from "./settings-navigation";

export type ChannelConnection =
  | { channel: "lark"; installation: LarkInstallation }
  | { channel: "slack"; installation: SlackInstallation }
  | { channel: "dingtalk"; installation: DingTalkInstallation }
  | { channel: "wecom"; installation: WecomInstallation }
  | { channel: "telegram"; installation: TelegramInstallation }
  | { channel: "weixin"; installation: WeixinInstallation }
  | { channel: "max" | "express"; installation: BotChannelInstallation };

export function channelChatLink(
  connection: ChannelConnection,
): string | undefined {
  switch (connection.channel) {
    case "lark":
      return connection.installation.app_id
        ? `https://${connection.installation.region === "lark" ? "applink.larksuite.com" : "applink.feishu.cn"}/client/bot/open?appId=${encodeURIComponent(connection.installation.app_id)}`
        : undefined;
    case "slack":
      return connection.installation.team_id &&
        connection.installation.bot_user_id
        ? `https://app.slack.com/client/${encodeURIComponent(connection.installation.team_id)}/${encodeURIComponent(connection.installation.bot_user_id)}`
        : undefined;
    case "telegram":
      return connection.installation.bot_username
        ? `https://t.me/${encodeURIComponent(connection.installation.bot_username)}`
        : undefined;
    case "max": {
      const username = connection.installation.bot_username;
      return username && /^[a-zA-Z0-9_]+$/.test(username)
        ? `https://max.ru/${username}`
        : undefined;
    }
    default:
      return undefined;
  }
}

export function useMessagingChannels() {
  const wsId = useWorkspaceId();
  const { member, userId, role } = useCurrentMember(wsId);
  const enabled = !!wsId && !!member;
  const lark = useQuery({ ...larkInstallationsOptions(wsId), enabled });
  const slack = useQuery({ ...slackInstallationsOptions(wsId), enabled });
  const dingtalk = useQuery({ ...dingtalkInstallationsOptions(wsId), enabled });
  const wecom = useQuery({ ...wecomInstallationsOptions(wsId), enabled });
  const telegram = useQuery({ ...telegramInstallationsOptions(wsId), enabled });
  const weixin = useQuery({ ...weixinInstallationsOptions(wsId), enabled });
  const max = useQuery({ ...botChannelInstallationsOptions("max", wsId), enabled });
  const express = useQuery({ ...botChannelInstallationsOptions("express", wsId), enabled });
  const queries = { lark, slack, dingtalk, wecom, telegram, weixin, max, express };
  const connections: ChannelConnection[] = [
    ...(lark.data?.installations ?? []).map((installation) => ({
      channel: "lark" as const,
      installation,
    })),
    ...(slack.data?.installations ?? []).map((installation) => ({
      channel: "slack" as const,
      installation,
    })),
    ...(dingtalk.data?.installations ?? []).map((installation) => ({
      channel: "dingtalk" as const,
      installation,
    })),
    ...(wecom.data?.installations ?? []).map((installation) => ({
      channel: "wecom" as const,
      installation,
    })),
    ...(weixin.data?.installations ?? []).map((installation) => ({
      channel: "weixin" as const,
      installation,
    })),
    ...(telegram.data?.installations ?? []).map((installation) => ({
      channel: "telegram" as const,
      installation,
    })),
    ...(max.data?.installations ?? []).map((installation) => ({
      channel: "max" as const,
      installation,
    })),
    ...(express.data?.installations ?? []).map((installation) => ({
      channel: "express" as const,
      installation,
    })),
  ].filter(({ installation }) => installation.status === "active");
  const isAdmin = role === "owner" || role === "admin";
  const canManage = (channel: ChannelIntegration, agent: Agent) =>
    !!member &&
    (isAdmin ||
      ((channel === "lark" ||
        channel === "slack" ||
        channel === "dingtalk" ||
        channel === "weixin") &&
        agent.owner_id === userId));
  const available = (channel: ChannelIntegration) =>
    queries[channel].data?.configured === true &&
    queries[channel].data?.install_supported === true;

  return { wsId, queries, connections, isAdmin, canManage, available };
}
