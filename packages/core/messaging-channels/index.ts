import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import type { BotChannelProvider } from "../types";

export const botChannelInstallationsOptions = (
  provider: BotChannelProvider,
  wsId: string,
) =>
  queryOptions({
    queryKey: [provider, wsId, "installations"] as const,
    queryFn: () => api.listChannelInstallations(provider, wsId),
    enabled: !!wsId,
  });
