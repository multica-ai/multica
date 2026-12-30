import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "../api";
import type { ChannelBindingPlatform } from "../types";
import { channelBindingKeys } from "./queries";

function redeem(platform: ChannelBindingPlatform, token: string) {
  switch (platform) {
    case "feishu":
      return api.redeemLarkBindingToken(token);
    case "slack":
      return api.redeemSlackBindingToken(token);
    case "dingtalk":
      return api.redeemDingTalkBindingToken(token);
    case "telegram":
      return api.redeemTelegramBindingToken(token);
    case "wecom":
      return api.redeemWecomBindingToken(token);
  }
}

/** Links the chat account a link was issued to. The link works once. */
export function useRedeemChannelBinding(userId: string, platform: ChannelBindingPlatform) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (token: string) => {
      const redeemed = await redeem(platform, token);
      if (!redeemed.workspace_id) {
        throw new Error("Binding returned a malformed response");
      }
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: channelBindingKeys.mine(userId) }),
  });
}

/** Unlinks one of the signed-in user's chat accounts. */
export function useUnlinkChannelBinding(userId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (bindingId: string) => {
      try {
        await api.deleteMyChannelBinding(bindingId);
      } catch (error) {
        // Already unlinked, from another tab or through another Slack bot.
        if (!(error instanceof ApiError && error.status === 404)) throw error;
      }
    },
    // One unlink can remove several rows, so the list is read again.
    onSettled: () => qc.invalidateQueries({ queryKey: channelBindingKeys.mine(userId) }),
  });
}
