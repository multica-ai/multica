"use client";

import { useEffect, useId, useState } from "react";
import type { Agent } from "@multica/core/types";
import { opencodeRuntimeMode, withOpencodeRuntimeMode } from "@multica/core/agents";
import { Loader2, Save } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { useT } from "../../../i18n";

export function OpencodeRuntimeConfigTab({
  agent,
  canEdit,
  onSave,
  onDirtyChange,
}: {
  agent: Pick<Agent, "runtime_config">;
  canEdit: boolean;
  onSave: (updates: Pick<Agent, "runtime_config">) => Promise<void>;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const { t } = useT("agents");
  const id = useId();
  const [draft, setDraft] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const original = opencodeRuntimeMode(agent.runtime_config);
  const value = draft ?? original;
  const dirty = draft !== null && draft.trim() !== original;

  useEffect(() => {
    onDirtyChange?.(dirty || saving);
  }, [dirty, saving, onDirtyChange]);

  async function save() {
    if (!canEdit || !dirty || saving) return;
    setSaving(true);
    try {
      await onSave({ runtime_config: withOpencodeRuntimeMode(agent.runtime_config, value) });
      setDraft(null);
    } catch {
      // The parent owns request feedback. Keep the draft through its rollback.
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="space-y-6">
      <div className="space-y-2">
        <Label htmlFor={id}>{t(($) => $.tab_body.opencode_mode.label)}</Label>
        <Input
          id={id}
          aria-describedby={`${id}-hint`}
          value={value}
          onChange={(event) => setDraft(event.target.value)}
          placeholder={t(($) => $.tab_body.opencode_mode.placeholder)}
          disabled={!canEdit || saving}
          autoComplete="off"
          className="font-mono text-caption"
        />
        <p id={`${id}-hint`} className="text-caption text-muted-foreground">
          {t(($) => $.tab_body.opencode_mode.hint)}
        </p>
      </div>
      <div className="flex items-center justify-end gap-3">
        {dirty && <span className="text-caption text-muted-foreground">{t(($) => $.tab_body.common.unsaved_changes)}</span>}
        <Button type="button" size="sm" onClick={save} disabled={!canEdit || !dirty || saving} aria-busy={saving}>
          {saving ? <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" /> : <Save className="size-3.5" />}
          {t(($) => $.tab_body.common.save)}
        </Button>
      </div>
    </div>
  );
}
