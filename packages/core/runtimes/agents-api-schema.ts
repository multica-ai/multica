import { z } from "zod";
import { parseWithFallback } from "../api/schema";

// Agents API connection limits.
export const DEFAULT_CONCURRENCY = 3;
export const MAX_CONCURRENCY = 1000;
export const DEFAULT_RUN_TIMEOUT = 60;
export const MIN_RUN_TIMEOUT = 5;
export const MAX_RUN_TIMEOUT = 1440;
export const LIMIT_BOUNDS = {
  maxConcurrency: MAX_CONCURRENCY,
  minTimeout: MIN_RUN_TIMEOUT,
  maxTimeout: MAX_RUN_TIMEOUT,
};
const schema = z
  .object({
    configured: z.boolean().catch(false),
    available: z.boolean().catch(false),
    name: z.string().catch(""),
    base_url: z.string().catch(""),
    has_token: z.boolean().catch(false),
    pass_token_via_environment: z.boolean().catch(false),
    enabled: z.boolean().catch(false),
    status: z.string().catch(""),
    last_error: z.string().catch(""),
    max_concurrency: z.number().int().positive().catch(DEFAULT_CONCURRENCY),
    run_timeout_minutes: z.number().int().positive().catch(DEFAULT_RUN_TIMEOUT),
    active_runs: z.number().int().nonnegative().catch(0),
    queued_runs: z.number().int().nonnegative().catch(0),
  })
  .transform((v) => ({
    configured: v.configured,
    available: v.available,
    name: v.name,
    baseUrl: v.base_url,
    hasToken: v.has_token,
    passTokenViaEnvironment: v.pass_token_via_environment,
    enabled: v.enabled,
    status: v.status,
    lastError: v.last_error,
    maxConcurrency: v.max_concurrency,
    runTimeoutMinutes: v.run_timeout_minutes,
    activeRuns: v.active_runs,
    queuedRuns: v.queued_runs,
  }));
export type AgentsApiConnection = z.output<typeof schema>;
export type AgentsApiInput = {
  name: string;
  baseUrl: string;
  token: string;
  passTokenViaEnvironment: boolean;
  maxConcurrency: number;
  runTimeoutMinutes: number;
};
export function parseAgentsApiConnection(data: unknown): AgentsApiConnection {
  return parseWithFallback(
    data,
    schema,
    {
      configured: false,
      available: false,
      name: "",
      baseUrl: "",
      hasToken: false,
      passTokenViaEnvironment: false,
      enabled: false,
      status: "",
      lastError: "",
      maxConcurrency: DEFAULT_CONCURRENCY,
      runTimeoutMinutes: DEFAULT_RUN_TIMEOUT,
      activeRuns: 0,
      queuedRuns: 0,
    },
    { endpoint: "agents-api" },
  );
}

const catalogSchema = z.object({
  items: z.array(z.object({ id: z.string().min(1), name: z.string() })),
});
export type AgentsApiCatalogItem = z.output<typeof catalogSchema>["items"][number];
export function parseAgentsApiCatalog(data: unknown): AgentsApiCatalogItem[] {
  return parseWithFallback(
    data,
    catalogSchema,
    { items: [] },
    { endpoint: "agents-api/catalog" },
  ).items;
}

export function agentsApiConnectionBody(input: AgentsApiInput) {
  return {
    name: input.name,
    base_url: input.baseUrl,
    token: input.token,
    pass_token_via_environment: input.passTokenViaEnvironment,
    max_concurrency: input.maxConcurrency,
    run_timeout_minutes: input.runTimeoutMinutes,
  };
}
