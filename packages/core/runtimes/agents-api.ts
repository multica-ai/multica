import { queryOptions } from "@tanstack/react-query";
export { agentsApiAgentId, agentsApiEnvironmentId } from "./agents-api-binding";
import { api } from "../api";
import { connectionQueries } from "./connection-queries";
import type { AgentsApiInput, AgentsApiConnection, AgentsApiCatalogItem } from "./agents-api-schema";
export type { AgentsApiInput, AgentsApiConnection } from "./agents-api-schema";
export {
  DEFAULT_CONCURRENCY,
  MAX_CONCURRENCY, LIMIT_BOUNDS,
  DEFAULT_RUN_TIMEOUT,
  MIN_RUN_TIMEOUT,
  MAX_RUN_TIMEOUT,
} from "./agents-api-schema";

export const {
  key: agentsApiKey,
  options: agentsApiOptions,
  agentsOptions: agentsApiAgentsOptions,
  useSave: useSaveAgentsApi,
  useResume: useResumeAgentsApi,
  useCheck: useCheckAgentsApi,
  useDisconnect: useDisconnectAgentsApi,
  useStop: useStopAgentsApi,
} = connectionQueries<AgentsApiInput, AgentsApiConnection, AgentsApiCatalogItem>("agents-api", {
  get: (...args) => api.getAgentsApiConnection(...args),
  save: (...args) => api.saveAgentsApiConnection(...args),
  resume: (...args) => api.resumeAgentsApiConnection(...args),
  check: (...args) => api.checkAgentsApiConnection(...args),
  stop: (wsId) => api.stopAgentsApiConnection(wsId),
  disconnect: (...args) => api.disconnectAgentsApiConnection(...args),
  agents: (...args) => api.listAgentsApiAgents(...args),
});

export const agentsApiEnvironmentsOptions = (wsId: string) => queryOptions({
  queryKey: [...agentsApiKey(wsId), "environments"],
  queryFn: () => api.listAgentsApiEnvironments(wsId),
  staleTime: 30_000,
});
