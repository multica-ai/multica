export type ManagedCloudProvider = "qoder_cloud" | "agents_api";

export function isManagedCloudProvider(provider?: string): provider is ManagedCloudProvider {
  return provider === "qoder_cloud" || provider === "agents_api";
}

export interface ManagedConnectionStatus {
  configured: boolean;
  available: boolean;
  enabled: boolean;
  status: string;
  lastError: string;
  activeRuns: number;
  queuedRuns: number;
  maxConcurrency: number;
}
