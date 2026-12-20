import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

/** Query key namespace for everything QQ-installation-related. Realtime sync
 * invalidates `installations(wsId)` on `qq_installation:*` events so the
 * Channels panel updates without a manual refetch. */
export const qqKeys = {
  all: (wsId: string) => ["qq", wsId] as const,
  installations: (wsId: string) => [...qqKeys.all(wsId), "installations"] as const,
};

export const qqInstallationsOptions = (wsId: string) =>
  queryOptions({
    queryKey: qqKeys.installations(wsId),
    queryFn: () => api.listQQInstallations(wsId),
    enabled: !!wsId,
  });
