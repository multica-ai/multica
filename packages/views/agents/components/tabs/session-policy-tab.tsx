"use client";

import { useEffect, useState } from "react";
import { Loader2, Save } from "@multica/ui/icons";
import type { Agent } from "@multica/core/types";
import {
  type AgentSessionPolicy,
  parseAgentSessionPolicy,
  withAgentSessionPolicy,
} from "@multica/core/agents";
import { Button } from "@multica/ui/components/ui/button";
import { toast } from "sonner";
import { useT } from "../../../i18n";

const POLICIES: AgentSessionPolicy[] = ["auto", "fresh", "resume"];

export function SessionPolicyTab({
  agent,
  onSave,
  onDirtyChange,
}: {
  agent: Agent;
  onSave: (updates: { runtime_config: Record<string, unknown> }) => Promise<void>;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const { t } = useT("agents");
  const saved = parseAgentSessionPolicy(agent.runtime_config);
  const [policy, setPolicy] = useState<AgentSessionPolicy>(saved);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setPolicy(saved);
  }, [saved]);

  const dirty = policy !== saved;
  useEffect(() => {
    onDirtyChange?.(dirty);
  }, [dirty, onDirtyChange]);

  const handleSave = async () => {
    if (!dirty || saving) return;
    setSaving(true);
    try {
      await onSave({
        runtime_config: withAgentSessionPolicy(agent.runtime_config, policy),
      });
      toast.success(t(($) => $.tab_body.session_policy.saved_toast));
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.tab_body.session_policy.save_failed_toast),
      );
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-5">
      <p className="text-caption text-muted-foreground">
        {t(($) => $.tab_body.session_policy.description)}
      </p>
      <fieldset className="space-y-2">
        <legend className="sr-only">
          {t(($) => $.tab_body.session_policy.description)}
        </legend>
        <div className="flex flex-wrap gap-2" role="radiogroup">
          {POLICIES.map((option) => (
            <button
              key={option}
              type="button"
              role="radio"
              aria-checked={policy === option}
              onClick={() => setPolicy(option)}
              className={`rounded-md border px-3 py-1.5 text-caption ${
                policy === option
                  ? "border-foreground bg-foreground text-background"
                  : "border-border bg-background text-foreground hover:bg-muted"
              }`}
            >
              {t(($) => $.tab_body.session_policy[`${option}_label`])}
            </button>
          ))}
        </div>
        <p className="text-caption text-muted-foreground">
          {t(($) => $.tab_body.session_policy[`${policy}_hint`])}
        </p>
      </fieldset>

      <div className="flex items-center justify-end gap-3 pt-2">
        {dirty && (
          <span className="text-caption text-muted-foreground">
            {t(($) => $.tab_body.common.unsaved_changes)}
          </span>
        )}
        <Button onClick={handleSave} disabled={!dirty || saving} size="sm">
          {saving ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
          ) : (
            <Save className="h-3.5 w-3.5" />
          )}
          {t(($) => $.tab_body.common.save)}
        </Button>
      </div>
    </div>
  );
}
