import { queryOptions } from "@tanstack/react-query";
import { api, ApiError } from "../api";
import { defaultQueryRetry } from "../query-client";
import type { ChannelBindingPlatform } from "../types";

// Account-scoped, and keyed by the account they describe: links span
// workspaces, and one account's answer must never show as another's.
export const channelBindingKeys = {
  preview: (userId: string, platform: ChannelBindingPlatform, token: string) =>
    ["channel-binding", "preview", userId, platform, token] as const,
  mine: (userId: string) => ["channel-binding", "mine", userId] as const,
};

/**
 * What a chat bot's account link would link. Reading it links nothing and
 * leaves the link usable. A 4xx is the link's final answer, so it is not
 * asked for twice.
 */
export function channelBindingPreviewOptions(
  userId: string,
  platform: ChannelBindingPlatform,
  token: string,
) {
  return queryOptions({
    queryKey: channelBindingKeys.preview(userId, platform, token),
    queryFn: async () => {
      const preview = await api.previewChannelBinding(platform, token);
      // Nobody can confirm a link the page cannot describe.
      if (!preview.channel_user_id || !preview.workspace_name) {
        throw new Error("Binding preview returned a malformed response");
      }
      return preview;
    },
    retry: (failureCount, error) =>
      !(error instanceof ApiError && error.status >= 400 && error.status < 500) &&
      defaultQueryRetry(failureCount, error),
  });
}

/**
 * The chat accounts linked to the signed-in user. Read again on every visit:
 * accounts are linked from a chat app, usually in another tab.
 */
export function myChannelBindingsOptions(userId: string) {
  return queryOptions({
    queryKey: channelBindingKeys.mine(userId),
    queryFn: () => api.listMyChannelBindings(),
    staleTime: 0,
  });
}
