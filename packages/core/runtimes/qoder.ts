import { useMutation } from "@tanstack/react-query";
import { api } from "../api";
import { connectionQueries } from "./connection-queries";
import type { QoderInput, QoderConnection, QoderCatalogItem } from "./qoder-schema";
export type { QoderInput, QoderConnection, QoderRegion } from "./qoder-schema";
export {
  QODER_REGIONS,
  DEFAULT_CONCURRENCY,
  MAX_CONCURRENCY, LIMIT_BOUNDS,
  DEFAULT_RUN_TIMEOUT,
  MIN_RUN_TIMEOUT,
  MAX_RUN_TIMEOUT,
} from "./qoder-schema";

export const {
  key: qoderKey,
  options: qoderOptions,
  agentsOptions: qoderAgentsOptions,
  useSave: useSaveQoder,
  useResume: useResumeQoder,
  useCheck: useCheckQoder,
  useDisconnect: useDisconnectQoder,
  useStop: useStopQoder,
} = connectionQueries<QoderInput, QoderConnection, QoderCatalogItem>("qoder", {
  get: (...args) => api.getQoderConnection(...args),
  save: (...args) => api.saveQoderConnection(...args),
  resume: (...args) => api.resumeQoderConnection(...args),
  check: (...args) => api.checkQoderConnection(...args),
  stop: (wsId) => api.stopQoderConnection(wsId),
  disconnect: (...args) => api.disconnectQoderConnection(...args),
  agents: (...args) => api.listQoderAgents(...args),
});

export function useQoderEnvironments(wsId: string) {
  return useMutation({
    mutationFn: ({ token, baseUrl, signal }: { token: string; baseUrl: string; signal?: AbortSignal }) =>
      api.listQoderEnvironments(wsId, token, baseUrl, signal),
    gcTime: 0,
  });
}
