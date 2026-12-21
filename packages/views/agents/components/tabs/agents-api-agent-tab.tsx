"use client";

import { useT } from "../../../i18n";

import { useEffect, useState } from "react";
import { toast } from "sonner";
import type { Agent } from "@multica/core/types";
import { agentsApiAgentId, agentsApiEnvironmentId } from "@multica/core/runtimes/agents-api";
import { Button } from "@multica/ui/components/ui/button";
import { AgentsApiAgentSelect } from "../agents-api-agent-select";

export function AgentsApiAgentTab({
  agent,
  onSave,
  onDirtyChange,
  canEdit = true,
}: {
  agent: Agent;
  canEdit?: boolean;
  onSave: (updates: {
    runtime_config: Record<string, unknown>;
  }) => Promise<void>;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const { t } = useT("runtimes");
  const savedAgentId = agentsApiAgentId(agent.runtime_config);
  const [draft, setDraft] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const value = draft ?? savedAgentId;
  const [environmentDraft, setEnvironmentDraft] = useState<string | null>(null);
  const savedEnvironment = agentsApiEnvironmentId(agent.runtime_config);
  const environment = environmentDraft ?? savedEnvironment;
  const dirty = value !== savedAgentId || environment !== savedEnvironment;
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);
  const disabled = saving || !canEdit;
  return (
    <form
      className="space-y-5"
      onSubmit={async (event) => {
        event.preventDefault();
        if (!dirty || !value || !environment || disabled) return;
        setSaving(true);
        try {
          const { repository: _previous, ...rest } = agent.runtime_config;
          await onSave({
            runtime_config: {
              ...rest,
              agent_id: value,
              environment_id: environment,
            },
          });
          setDraft(null);
          setEnvironmentDraft(null);
          toast.success(t(($) => $.agents_api.agent_saved));
        } catch (error) {
          toast.error(
            error instanceof Error
              ? error.message
              : t(($) => $.agents_api.agent_save_failed),
          );
        } finally {
          setSaving(false);
        }
      }}
    >
      <AgentsApiAgentSelect environmentId={environment} onEnvironmentChange={setEnvironmentDraft} value={value} onChange={setDraft} disabled={disabled} />
      <Button type="submit" disabled={!dirty || !value || !environment || disabled}>
        {saving ? t(($) => $.managed_connection.working) : t(($) => $.managed_connection.save_agent)}
      </Button>
    </form>
  );
}
