"use client";

import { useEffect, useState } from "react";
import { toast } from "sonner";
import type { Agent } from "@multica/core/types";
import {
  qoderAgentId,
  qoderContextWindowFromConfig,
  qoderDefaultRepository,
} from "@multica/core/agents";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { QoderAgentSelect } from "../qoder-agent-select";
import {
  QoderModelFields,
  type QoderModelSelection,
} from "../qoder-model-fields";
import { useT } from "../../../i18n";

export function QoderAgentTab({
  agent,
  onSave,
  onDirtyChange,
  canEdit = true,
}: {
  agent: Agent;
  canEdit?: boolean;
  onSave: (updates: {
    runtime_config: Record<string, unknown>;
    model?: string;
    thinking_level?: string;
  }) => Promise<void>;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const { t } = useT("runtimes");
  const savedAgentId = qoderAgentId(agent.runtime_config);
  const savedRepo = qoderDefaultRepository(agent.runtime_config);
  const savedSelection: QoderModelSelection = {
    model: agent.model ?? "",
    thinkingLevel: agent.thinking_level ?? "",
    contextWindow: qoderContextWindowFromConfig(agent.runtime_config),
  };
  const [draft, setDraft] = useState<string | null>(null);
  const [repoUrl, setRepoUrl] = useState<string | null>(null);
  const [repoRef, setRepoRef] = useState<string | null>(null);
  const [selection, setSelection] = useState<QoderModelSelection | null>(null);
  const [saving, setSaving] = useState(false);
  const value = draft ?? savedAgentId;
  const url = repoUrl ?? savedRepo.url;
  const ref = repoRef ?? savedRepo.ref;
  const modelSelection = selection ?? savedSelection;
  const dirty =
    value !== savedAgentId ||
    url.trim() !== savedRepo.url ||
    ref.trim() !== savedRepo.ref ||
    modelSelection.model !== savedSelection.model ||
    modelSelection.thinkingLevel !== savedSelection.thinkingLevel ||
    modelSelection.contextWindow !== savedSelection.contextWindow;
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);
  const disabled = saving || !canEdit;
  return (
    <form
      className="space-y-5"
      onSubmit={async (event) => {
        event.preventDefault();
        if (!dirty || !value || disabled) return;
        setSaving(true);
        try {
          const { repository: _previous, ...rest } = agent.runtime_config;
          await onSave({
            runtime_config: {
              ...rest,
              qoder_agent_id: value,
              ...(modelSelection.contextWindow !==
              savedSelection.contextWindow
                ? { qoder_context_window: modelSelection.contextWindow }
                : {}),
              ...(url.trim()
                ? { repository: { url: url.trim(), ref: ref.trim() } }
                : {}),
            },
            ...(modelSelection.model !== savedSelection.model
              ? { model: modelSelection.model }
              : {}),
            ...(modelSelection.thinkingLevel !== savedSelection.thinkingLevel
              ? { thinking_level: modelSelection.thinkingLevel }
              : {}),
          });
          setDraft(null);
          setRepoUrl(null);
          setRepoRef(null);
          setSelection(null);
          toast.success(t(($) => $.qoder.agent_saved));
        } catch (error) {
          toast.error(
            error instanceof Error
              ? error.message
              : t(($) => $.qoder.agent_save_failed),
          );
        } finally {
          setSaving(false);
        }
      }}
    >
      <QoderAgentSelect value={value} onChange={setDraft} disabled={disabled} />
      <QoderModelFields
        stacked
        disabled={disabled}
        value={modelSelection}
        onChange={setSelection}
      />
      <fieldset className="space-y-3">
        <legend className="text-caption font-medium">
          {t(($) => $.qoder.default_repository)}
        </legend>
        <div className="grid gap-3 sm:grid-cols-[1fr_10rem]">
          <Input
            type="url"
            aria-label={t(($) => $.qoder.github_url)}
            placeholder="https://github.com/owner/repo"
            value={url}
            disabled={disabled}
            autoComplete="off"
            onChange={(event) => setRepoUrl(event.target.value)}
          />
          <Input
            aria-label={t(($) => $.qoder.default_branch)}
            placeholder={t(($) => $.qoder.default_branch_placeholder)}
            value={ref}
            disabled={disabled || !url.trim()}
            autoComplete="off"
            spellCheck={false}
            onChange={(event) => setRepoRef(event.target.value)}
          />
        </div>
        <p className="text-caption text-muted-foreground">
          {t(($) => $.qoder.default_repository_hint)}
        </p>
      </fieldset>
      <Button type="submit" disabled={!dirty || !value || disabled}>
        {saving ? t(($) => $.qoder.working) : t(($) => $.qoder.save_agent)}
      </Button>
    </form>
  );
}
