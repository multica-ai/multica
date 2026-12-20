"use client";

import { useMemo } from "react";
import { api } from "@multica/core/api";
import type { Agent } from "@multica/core/types";
import { EnvVarEditor, type EnvVarEditorSource } from "./env-var-editor";

// Env values never reach this tab until the user clicks "Reveal & edit" — the
// agent resource carries only `custom_env_key_count` after MUL-2600. The
// editor itself is shared with the squad member env dialog; this wrapper only
// binds it to the agent env endpoints.
export function EnvTab({
  agent,
  onDirtyChange,
  onSaved,
}: {
  agent: Agent;
  onDirtyChange?: (dirty: boolean) => void;
  // Notifier so the parent page can refresh its agent cache after a
  // successful PUT — the parent owns the `Agent` object the rest of the
  // page reads (name, has_custom_env, etc.). Optional so call sites
  // without invalidation logic stay simple.
  onSaved?: () => void;
}) {
  const source = useMemo<EnvVarEditorSource>(
    () => ({
      keyCount: agent.custom_env_key_count ?? 0,
      reveal: async () => (await api.getAgentEnv(agent.id)).custom_env ?? {},
      save: async (env) =>
        (await api.updateAgentEnv(agent.id, { custom_env: env })).custom_env ??
        {},
    }),
    [agent.id, agent.custom_env_key_count],
  );

  return (
    <EnvVarEditor source={source} onDirtyChange={onDirtyChange} onSaved={onSaved} />
  );
}
