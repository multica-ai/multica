"use client";

import { useMemo } from "react";
import type {
  AgentRuntime,
  FallbackRuntimeConfig,
  MemberWithUser,
} from "@multica/core/types";
import { isRuntimeUsableForUser } from "@multica/core/runtimes";
import { Button } from "@multica/ui/components/ui/button";
import { ArrowDown, ArrowUp, Plus, Trash2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { ModelPicker } from "./inspector/model-picker";
import { RuntimePicker } from "./inspector/runtime-picker";
import { ThinkingSettingField } from "./inspector/thinking-prop-row";
import { ServiceTierSettingField } from "./inspector/service-tier-setting-field";

export const MAX_FALLBACK_RUNTIMES = 5;

function fallbackTupleKey(
  runtimeId: string,
  model?: string,
  thinkingLevel?: string,
  serviceTier?: string,
): string {
  return `${runtimeId}|${(model ?? "").trim()}|${(thinkingLevel ?? "").trim()}|${(serviceTier ?? "").trim()}`;
}

export function findDuplicateFallbackIndices(
  entries: FallbackRuntimeConfig[],
  primary: {
    runtimeId: string;
    model?: string;
    thinkingLevel?: string;
    serviceTier?: string;
  },
): Set<number> {
  const seen = new Set<string>();
  if (primary.runtimeId) {
    seen.add(
      fallbackTupleKey(
        primary.runtimeId,
        primary.model,
        primary.thinkingLevel,
        primary.serviceTier,
      ),
    );
  }
  const dups = new Set<number>();
  entries.forEach((entry, index) => {
    const key = fallbackTupleKey(
      entry.runtime_id,
      entry.model,
      entry.thinking_level,
      entry.service_tier,
    );
    if (!entry.runtime_id || seen.has(key)) {
      dups.add(index);
    } else {
      seen.add(key);
    }
  });
  return dups;
}

export interface FallbackRuntimesEditorProps {
  value: FallbackRuntimeConfig[];
  primaryRuntimeId: string;
  primaryModel?: string;
  primaryThinkingLevel?: string;
  primaryServiceTier?: string;
  runtimes: AgentRuntime[];
  members: MemberWithUser[];
  currentUserId: string | null;
  canEdit?: boolean;
  onChange: (next: FallbackRuntimeConfig[]) => Promise<void> | void;
}

export function FallbackRuntimesEditor({
  value,
  primaryRuntimeId,
  primaryModel,
  primaryThinkingLevel,
  primaryServiceTier,
  runtimes,
  members,
  currentUserId,
  canEdit = true,
  onChange,
}: FallbackRuntimesEditorProps) {
  const { t } = useT("agents");

  const usableRuntimes = useMemo(
    () => runtimes.filter((rt) => isRuntimeUsableForUser(rt, currentUserId)),
    [runtimes, currentUserId],
  );

  const duplicateIndices = useMemo(
    () =>
      findDuplicateFallbackIndices(value, {
        runtimeId: primaryRuntimeId,
        model: primaryModel,
        thinkingLevel: primaryThinkingLevel,
        serviceTier: primaryServiceTier,
      }),
    [
      value,
      primaryRuntimeId,
      primaryModel,
      primaryThinkingLevel,
      primaryServiceTier,
    ],
  );

  const pickDefaultRuntimeId = (): string => {
    const usedIds = new Set([
      primaryRuntimeId,
      ...value.map((item) => item.runtime_id),
    ]);
    const unusedOnline = usableRuntimes.find(
      (rt) => rt.status === "online" && !usedIds.has(rt.id),
    );
    if (unusedOnline) return unusedOnline.id;
    const unusedAny = usableRuntimes.find((rt) => !usedIds.has(rt.id));
    if (unusedAny) return unusedAny.id;
    return usableRuntimes[0]?.id ?? primaryRuntimeId ?? "";
  };

  const handleAdd = () => {
    if (!canEdit || value.length >= MAX_FALLBACK_RUNTIMES) return;
    const nextRuntimeId = pickDefaultRuntimeId();
    if (!nextRuntimeId) return;
    void onChange([...value, { runtime_id: nextRuntimeId }]);
  };

  const handleUpdateAt = (index: number, patch: Partial<FallbackRuntimeConfig>) => {
    const next = value.map((item, idx) =>
      idx === index ? { ...item, ...patch } : item,
    );
    void onChange(next);
  };

  const handleMove = (index: number, delta: -1 | 1) => {
    const target = index + delta;
    if (!canEdit || target < 0 || target >= value.length) return;
    const next = [...value];
    const [item] = next.splice(index, 1);
    if (!item) return;
    next.splice(target, 0, item);
    void onChange(next);
  };

  const handleRemove = (index: number) => {
    if (!canEdit) return;
    void onChange(value.filter((_, idx) => idx !== index));
  };

  const atLimit = value.length >= MAX_FALLBACK_RUNTIMES;
  const canAdd = canEdit && !atLimit && (usableRuntimes.length > 0 || Boolean(primaryRuntimeId));

  return (
    <div className="space-y-3 p-4">
      {value.length === 0 ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.fallback.empty)}
        </p>
      ) : (
        <div className="space-y-3">
          {value.map((entry, index) => {
            const rt = runtimes.find((r) => r.id === entry.runtime_id) ?? null;
            const isOnline = rt?.status === "online";
            const isQoder = rt?.provider === "qoder_cloud";
            const isDuplicate = duplicateIndices.has(index);

            return (
              <div
                key={`${index}-${entry.runtime_id}`}
                data-testid={`fallback-entry-${index}`}
                className={cn(
                  "rounded-md border bg-background/60 p-3 space-y-2.5",
                  isDuplicate && "border-destructive/60",
                )}
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="inline-flex items-center rounded-sm bg-muted px-1.5 py-0.5 text-micro font-medium text-foreground">
                      {t(($) => $.fallback.priority_label, { index: index + 1 })}
                    </span>
                    <span className="inline-flex items-center gap-1.5 text-micro text-muted-foreground">
                      <span
                        className={cn(
                          "size-1.5 rounded-full",
                          isOnline ? "bg-success" : "bg-muted-foreground/40",
                        )}
                      />
                      {isOnline
                        ? t(($) => $.fallback.status_online)
                        : t(($) => $.fallback.status_offline)}
                    </span>
                  </div>
                  {canEdit && (
                    <div className="flex items-center gap-1">
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t(($) => $.fallback.move_up)}
                        disabled={index === 0}
                        onClick={() => handleMove(index, -1)}
                      >
                        <ArrowUp className="size-3.5" />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t(($) => $.fallback.move_down)}
                        disabled={index === value.length - 1}
                        onClick={() => handleMove(index, 1)}
                      >
                        <ArrowDown className="size-3.5" />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-xs"
                        aria-label={t(($) => $.fallback.remove)}
                        onClick={() => handleRemove(index)}
                      >
                        <Trash2 className="size-3.5 text-muted-foreground hover:text-destructive" />
                      </Button>
                    </div>
                  )}
                </div>

                <div className="grid gap-2.5 sm:grid-cols-2">
                  <div className="min-w-0 space-y-1">
                    <div className="text-micro text-muted-foreground">
                      {t(($) => $.fallback.runtime_label)}
                    </div>
                    <RuntimePicker
                      variant="field"
                      showLabel={false}
                      value={entry.runtime_id}
                      runtimes={runtimes}
                      members={members}
                      currentUserId={currentUserId}
                      canEdit={canEdit}
                      onChange={(nextRuntimeId) =>
                        handleUpdateAt(index, {
                          runtime_id: nextRuntimeId,
                          model: undefined,
                          thinking_level: undefined,
                          service_tier: undefined,
                        })
                      }
                    />
                  </div>
                  {!isQoder && (
                    <div className="min-w-0 space-y-1">
                      <div className="text-micro text-muted-foreground">
                        {t(($) => $.fallback.model_label)}
                      </div>
                      <ModelPicker
                        variant="field"
                        showLabel={false}
                        runtimeId={entry.runtime_id}
                        runtimeOnline={isOnline}
                        value={entry.model ?? ""}
                        canEdit={canEdit}
                        onChange={(nextModel) =>
                          handleUpdateAt(index, {
                            model: nextModel || undefined,
                            thinking_level: undefined,
                            service_tier: undefined,
                          })
                        }
                      />
                    </div>
                  )}
                </div>

                {!isQoder && (
                  <div className="-mx-4 border-t pt-1">
                    <ThinkingSettingField
                      label={t(($) => $.inspector.prop_thinking)}
                      runtimeId={entry.runtime_id}
                      runtimeOnline={isOnline}
                      provider={rt?.provider ?? ""}
                      model={entry.model ?? ""}
                      value={entry.thinking_level ?? ""}
                      canEdit={canEdit}
                      onChange={(nextThinking) =>
                        handleUpdateAt(index, {
                          thinking_level: nextThinking || undefined,
                        })
                      }
                    />
                    <ServiceTierSettingField
                      label={t(($) => $.inspector.prop_speed)}
                      runtimeId={entry.runtime_id}
                      runtimeOnline={isOnline}
                      provider={rt?.provider ?? ""}
                      model={entry.model ?? ""}
                      value={entry.service_tier ?? ""}
                      canEdit={canEdit}
                      onChange={(nextTier) =>
                        handleUpdateAt(index, {
                          service_tier: nextTier || undefined,
                        })
                      }
                    />
                  </div>
                )}

                {isDuplicate && (
                  <p className="text-micro text-destructive">
                    {t(($) => $.fallback.duplicate_error)}
                  </p>
                )}
              </div>
            );
          })}
        </div>
      )}

      {canEdit && (
        <div className="flex items-center justify-between gap-2 pt-1">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={!canAdd}
            onClick={handleAdd}
          >
            <Plus className="mr-1.5 size-3.5" />
            {t(($) => $.fallback.add)}
          </Button>
          {atLimit && (
            <span className="text-micro text-muted-foreground">
              {t(($) => $.fallback.max_reached, { max: MAX_FALLBACK_RUNTIMES })}
            </span>
          )}
        </div>
      )}
    </div>
  );
}
