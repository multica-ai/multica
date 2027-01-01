"use client";

import { useQuery } from "@tanstack/react-query";
import {
  runtimeListOptions,
  readRuntimeCliVersion,
  chatProjectContextSupported,
} from "@multica/core/runtimes";

/**
 * Whether the active agent's runtime includes the chat session's project
 * description in the run brief. `null` means "cannot tell" (no
 * agent, no bound runtime, or the runtime row not in cache yet) and must NOT
 * warn: this is a soft gate, and a spurious warning is worse than a
 * description an old daemon drops.
 *
 * Shared by both send chains (chat tab controller and floating ChatWindow) so
 * the resolution rule cannot drift between the two surfaces.
 */
export function useChatProjectContextSupport(
  wsId: string,
  agent: { runtime_id?: string | null } | null | undefined,
): boolean | null {
  const { data: runtimes = [] } = useQuery({ ...runtimeListOptions(wsId), enabled: !!wsId });
  if (!agent?.runtime_id) return null;
  const runtime = runtimes.find((r) => r.id === agent.runtime_id);
  if (!runtime) return null;
  if (runtime.provider === "agents_api") return true;
  return chatProjectContextSupported(readRuntimeCliVersion(runtime.metadata));
}
