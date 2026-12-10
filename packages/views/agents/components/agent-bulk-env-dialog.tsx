"use client";

import { useMemo, useState } from "react";
import type { ClipboardEvent, ReactNode } from "react";
import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { agentEnvBatchPreviewOptions } from "@multica/core/agents/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import type {
  BatchAgentEnvResult,
  BatchUpdateAgentEnvRequest,
  BatchUpdateAgentEnvResponse,
} from "@multica/core/types";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Clock, Eye, EyeOff, Loader2, Plus, Trash2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../../common/actor-avatar";
import { useDebouncedValue } from "../../common/use-debounced-value";
import { useLocale, useT } from "../../i18n";
import type { AgentListRow } from "./agents-page";
import { KEY_PATTERN, isEnvFilePaste, parseEnvFile } from "./tabs/env-file";

type Mode = "set" | "unset";

interface EnvRow {
  id: number;
  key: string;
  value: string;
  visible: boolean;
}

let nextRowId = 0;
const blankRow = (): EnvRow => ({ id: nextRowId++, key: "", value: "", visible: false });

const PREVIEW_DEBOUNCE_MS = 300;

/**
 * Sets or removes the same env keys on every selected agent (GH #8765).
 *
 * Values only leave the browser on Apply. The preview is a server dry run fed
 * key names alone, so it can say per agent which keys would be added,
 * overwritten or removed — and which agents would be skipped — without anyone
 * revealing an agent's env.
 */
export function AgentBulkEnvDialog({
  open,
  onOpenChange,
  rows,
  onApplied,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  rows: AgentListRow[];
  /** Called after every selected agent took the change. */
  onApplied: () => void;
}) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();

  const [mode, setMode] = useState<Mode>("set");
  const [setRows, setSetRows] = useState<EnvRow[]>(() => [blankRow()]);
  const [unsetRows, setUnsetRows] = useState<EnvRow[]>(() => [blankRow()]);
  const editing = mode === "set" ? setRows : unsetRows;
  const setEditing = mode === "set" ? setSetRows : setUnsetRows;

  const locale = useLocale();
  const agentIds = useMemo(() => rows.map((row) => row.agent.id), [rows]);
  const agentNames = useMemo(
    () => new Intl.ListFormat(locale, { type: "conjunction" }).format(rows.map((row) => row.agent.name)),
    [locale, rows],
  );
  const keys = useMemo(
    () => editing.map((row) => row.key.trim()).filter((key) => key !== ""),
    [editing],
  );
  const invalidKey = keys.find((key) => !KEY_PATTERN.test(key));
  const duplicateKey = keys.find((key, index) => keys.indexOf(key) !== index);
  const ready = keys.length > 0 && !invalidKey && !duplicateKey;

  // Debounce the request, not the inputs: typing a key name should not fire a
  // dry run per keystroke.
  const request = useMemo(() => ({ mode, keys: ready ? keys : [] }), [mode, keys, ready]);
  const settled = useDebouncedValue(request, PREVIEW_DEBOUNCE_MS);
  const settledMatches =
    settled.mode === request.mode && settled.keys.join("\n") === request.keys.join("\n");

  const preview = useQuery({
    ...agentEnvBatchPreviewOptions(
      wsId,
      agentIds,
      settled.mode === "set" ? settled.keys : [],
      settled.mode === "unset" ? settled.keys : [],
    ),
    enabled: open && settled.keys.length > 0,
    placeholderData: keepPreviousData,
  });
  const previewCurrent =
    ready &&
    settledMatches &&
    !preview.isError &&
    !preview.isPlaceholderData &&
    !!preview.data &&
    !preview.data.unconfirmed;
  // A rejected dry run (a 400 naming a limit, a 5xx, a dropped connection) or
  // a response that could not be read leaves Apply disabled; say why and let
  // the user ask again instead of leaving an empty preview.
  const previewError =
    ready && settledMatches
      ? preview.isError
        ? preview.error instanceof Error && preview.error.message
          ? preview.error.message
          : t(($) => $.bulk_env.preview_failed)
        : preview.data?.unconfirmed
          ? t(($) => $.bulk_env.preview_failed)
          : null
      : null;
  const resultsById = useMemo(() => {
    const map = new Map<string, BatchAgentEnvResult>();
    if (ready && preview.data) {
      for (const result of preview.data.results) map.set(result.agent_id, result);
    }
    return map;
  }, [ready, preview.data]);

  const totals = useMemo(() => {
    const sum = { agents: 0, added: 0, overwritten: 0, removed: 0, skipped: 0 };
    for (const result of resultsById.values()) {
      if (result.status === "updated") {
        sum.agents += 1;
        sum.added += result.added.length;
        sum.overwritten += result.overwritten.length;
        sum.removed += result.removed.length;
      } else if (result.status === "skipped" || result.status === "failed") {
        sum.skipped += 1;
      }
    }
    return sum;
  }, [resultsById]);

  const apply = useMutation({
    mutationFn: (req: BatchUpdateAgentEnvRequest) => api.batchUpdateAgentEnv(req),
  });

  const handleApply = () => {
    const req: BatchUpdateAgentEnvRequest =
      mode === "set"
        ? {
            agent_ids: agentIds,
            set: Object.fromEntries(
              setRows
                .filter((row) => row.key.trim() !== "")
                .map((row) => [row.key.trim(), row.value]),
            ),
          }
        : { agent_ids: agentIds, unset: keys };
    // Toasts hang off the request promise so they still fire if the dialog
    // closes or the selection clears before the request settles.
    apply.mutateAsync(req).then(
      (response) => handleApplied(response),
      (err: unknown) => {
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : t(($) => $.bulk_env.apply_failed_toast),
        );
      },
    );
  };

  const handleApplied = (response: BatchUpdateAgentEnvResponse) => {
    void qc.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });
    if (response.unconfirmed) {
      toast.error(t(($) => $.bulk_env.unconfirmed_toast));
      return;
    }
    const updated = response.results.filter((r) => r.status === "updated").length;
    const failed = response.results.filter((r) => r.status === "failed").length;
    if (failed > 0) {
      // Keep the dialog and its input so the user can retry; the preview
      // refetches and shows which agents already have the change.
      toast.error(t(($) => $.bulk_env.partial_toast, { updated, failed }));
      void preview.refetch();
      return;
    }
    toast.success(t(($) => $.bulk_env.applied_toast, { count: updated }));
    onApplied();
  };

  const updateRow = (index: number, patch: Partial<EnvRow>) =>
    setEditing((prev) => prev.map((row, i) => (i === index ? { ...row, ...patch } : row)));
  const removeRow = (index: number) =>
    setEditing((prev) => {
      const next = prev.filter((_, i) => i !== index);
      return next.length > 0 ? next : [blankRow()];
    });
  const addRow = () => setEditing((prev) => [...prev, blankRow()]);

  // Pasting a .env block into a name field fills one row per assignment, the
  // same as the single-agent editor. In remove mode only the names are kept.
  const handleKeyPaste = (index: number, event: ClipboardEvent<HTMLInputElement>) => {
    const text = event.clipboardData.getData("text/plain");
    const assignments = parseEnvFile(text);
    if (!assignments) {
      if (isEnvFilePaste(text)) {
        event.preventDefault();
        toast.error(t(($) => $.tab_body.env.paste_invalid_toast));
      }
      return;
    }
    event.preventDefault();
    setEditing((prev) => [
      ...prev.slice(0, index),
      ...assignments.map(({ key, value }) => ({
        id: nextRowId++,
        key,
        value: mode === "set" ? value : "",
        visible: false,
      })),
      ...prev.slice(index + 1),
    ]);
  };

  const keyError = invalidKey
    ? t(($) => $.bulk_env.invalid_key, { key: invalidKey })
    : duplicateKey
      ? t(($) => $.bulk_env.duplicate_key, { key: duplicateKey })
      : null;

  const summaryParts = [
    totals.added > 0 ? t(($) => $.bulk_env.summary_added, { count: totals.added }) : null,
    totals.overwritten > 0
      ? t(($) => $.bulk_env.summary_overwritten, { count: totals.overwritten })
      : null,
    totals.removed > 0 ? t(($) => $.bulk_env.summary_removed, { count: totals.removed }) : null,
    totals.skipped > 0 ? t(($) => $.bulk_env.summary_skipped, { count: totals.skipped }) : null,
  ].filter((part): part is string => part !== null);

  const canApply = previewCurrent && totals.agents > 0 && !apply.isPending;

  return (
    <Dialog open={open} onOpenChange={(next) => !apply.isPending && onOpenChange(next)}>
      <DialogContent className="flex max-h-[min(85%,48rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl">
        <DialogHeader className="shrink-0 gap-1 border-b px-5 py-4 pr-12">
          <DialogTitle>
            {mode === "set"
              ? t(($) => $.bulk_env.title_set, { count: rows.length })
              : t(($) => $.bulk_env.title_unset, { count: rows.length })}
          </DialogTitle>
          <DialogDescription className="truncate">{agentNames}</DialogDescription>
        </DialogHeader>

        <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-4">
          <Tabs value={mode} onValueChange={(value) => setMode(value as Mode)}>
            <TabsList>
              <TabsTrigger value="set" className="px-3">
                {t(($) => $.bulk_env.mode_set)}
              </TabsTrigger>
              <TabsTrigger value="unset" className="px-3">
                {t(($) => $.bulk_env.mode_unset)}
              </TabsTrigger>
            </TabsList>
          </Tabs>

          <div className="space-y-2">
            {editing.map((row, index) => (
              <div key={row.id} className="flex items-center gap-2">
                <Input
                  value={row.key}
                  onChange={(e) => updateRow(index, { key: e.target.value })}
                  onPaste={(event) => handleKeyPaste(index, event)}
                  placeholder={t(($) => $.tab_body.env.key_placeholder)}
                  aria-label={t(($) => $.tab_body.env.key_placeholder)}
                  aria-invalid={
                    row.key.trim() !== "" &&
                    (row.key.trim() === invalidKey || row.key.trim() === duplicateKey)
                  }
                  spellCheck={false}
                  className={cn("font-mono text-caption", mode === "set" ? "w-[40%]" : "flex-1")}
                />
                {mode === "set" && (
                  <div className="relative flex-1">
                    <Input
                      type={row.visible ? "text" : "password"}
                      value={row.value}
                      onChange={(e) => updateRow(index, { value: e.target.value })}
                      placeholder={t(($) => $.tab_body.env.value_placeholder)}
                      aria-label={t(($) => $.tab_body.env.value_placeholder)}
                      autoComplete="off"
                      spellCheck={false}
                      className="pr-8 font-mono text-caption"
                    />
                    <TooltipHint
                      label={
                        row.visible
                          ? t(($) => $.tab_body.env.hide_value_aria)
                          : t(($) => $.tab_body.env.show_value_aria)
                      }
                    >
                      <button
                        type="button"
                        onClick={() => updateRow(index, { visible: !row.visible })}
                        className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                        aria-label={
                          row.visible
                            ? t(($) => $.tab_body.env.hide_value_aria)
                            : t(($) => $.tab_body.env.show_value_aria)
                        }
                      >
                        {row.visible ? (
                          <EyeOff className="size-3.5" />
                        ) : (
                          <Eye className="size-3.5" />
                        )}
                      </button>
                    </TooltipHint>
                  </div>
                )}
                <IconButton
                  variant="ghost"
                  size="icon-sm"
                  onClick={() => removeRow(index)}
                  className="text-muted-foreground hover:text-destructive"
                  label={t(($) => $.tab_body.env.remove_aria)}
                >
                  <Trash2 className="size-3.5" />
                </IconButton>
              </div>
            ))}
            <div className="flex items-center justify-between gap-3">
              <p
                className={cn(
                  "text-caption",
                  keyError ? "text-destructive" : "text-muted-foreground",
                )}
                aria-live="polite"
              >
                {keyError ?? (mode === "set" ? t(($) => $.bulk_env.set_hint) : null)}
              </p>
              <Button type="button" variant="ghost" size="sm" onClick={addRow}>
                <Plus className="size-3.5" />
                {t(($) => $.bulk_env.add_row)}
              </Button>
            </div>
          </div>

          <section className="space-y-2" aria-labelledby="bulk-env-preview-heading">
            <div className="flex items-center gap-2">
              <h3 id="bulk-env-preview-heading" className="text-label font-medium">
                {t(($) => $.bulk_env.preview_heading)}
              </h3>
              {ready && preview.isFetching && (
                <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none text-muted-foreground" aria-hidden="true" />
              )}
            </div>
            <ul className="divide-y divide-surface-border rounded-lg border border-surface-border">
              {rows.map((row) => (
                <PreviewRow
                  key={row.agent.id}
                  row={row}
                  mode={mode}
                  result={resultsById.get(row.agent.id)}
                  stale={!previewCurrent}
                />
              ))}
            </ul>
            {previewError && (
              <div className="flex items-center justify-between gap-3" role="alert">
                <p className="min-w-0 text-caption text-destructive">{previewError}</p>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={preview.isFetching}
                  onClick={() => void preview.refetch()}
                >
                  {preview.isFetching && <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />}
                  {t(($) => $.bulk_env.preview_retry)}
                </Button>
              </div>
            )}
          </section>
        </div>

        <DialogFooter className="mx-0 mb-0 shrink-0 items-center rounded-none px-5 py-3 sm:justify-between">
          <p className="min-w-0 truncate text-caption text-muted-foreground" aria-live="polite">
            {previewCurrent ? summaryParts.join(" · ") : null}
          </p>
          <div className="flex shrink-0 gap-2">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={apply.isPending}
              onClick={() => onOpenChange(false)}
            >
              {t(($) => $.row_actions.archive_dialog_cancel)}
            </Button>
            <Button
              type="button"
              size="sm"
              variant={mode === "unset" ? "destructive" : "default"}
              disabled={!canApply}
              onClick={handleApply}
            >
              {apply.isPending && <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />}
              {mode === "set"
                ? t(($) => $.bulk_env.apply_set, { count: totals.agents })
                : t(($) => $.bulk_env.apply_unset, { count: totals.agents })}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function PreviewRow({
  row,
  mode,
  result,
  stale,
}: {
  row: AgentListRow;
  mode: Mode;
  result: BatchAgentEnvResult | undefined;
  stale: boolean;
}) {
  const { t } = useT("agents");
  const running = (row.presence?.runningCount ?? 0) > 0;

  let outcome: ReactNode = null;
  if (result?.status === "updated") {
    outcome = (
      <>
        {result.added.map((key) => (
          <KeyChip key={`a:${key}`} name={key} tone="added" label={t(($) => $.bulk_env.chip_added)} />
        ))}
        {result.overwritten.map((key) => (
          <KeyChip
            key={`o:${key}`}
            name={key}
            tone="overwritten"
            label={t(($) => $.bulk_env.chip_overwritten)}
          />
        ))}
        {result.removed.map((key) => (
          <KeyChip key={`r:${key}`} name={key} tone="removed" label={t(($) => $.bulk_env.chip_removed)} />
        ))}
      </>
    );
  } else if (result?.status === "unchanged") {
    outcome = (
      <span className="text-caption text-muted-foreground">
        {mode === "unset" ? t(($) => $.bulk_env.unchanged_unset) : t(($) => $.bulk_env.unchanged)}
      </span>
    );
  } else if (result?.status === "skipped" || result?.status === "failed") {
    outcome = (
      <span className="text-caption text-muted-foreground">
        {result.reason === "forbidden"
          ? t(($) => $.bulk_env.skipped_forbidden)
          : result.reason === "unsupported_runtime"
            ? t(($) => $.bulk_env.skipped_runtime)
            : result.reason === "not_found"
              ? t(($) => $.bulk_env.skipped_not_found)
              : t(($) => $.bulk_env.skipped_error)}
      </span>
    );
  }

  return (
    <li className="flex min-h-10 items-center gap-3 px-3 py-2">
      <ActorAvatar actorType="agent" actorId={row.agent.id} size="sm" />
      <span className="w-32 shrink-0 truncate text-body">{row.agent.name}</span>
      <span
        className={cn(
          "flex min-w-0 flex-1 flex-wrap gap-1.5 transition-opacity",
          stale && "opacity-50",
        )}
      >
        {outcome}
      </span>
      {running && result?.status === "updated" && (
        <span className="flex shrink-0 items-center gap-1 text-caption text-muted-foreground">
          <Clock className="size-3" aria-hidden="true" />
          {t(($) => $.bulk_env.running_note)}
        </span>
      )}
    </li>
  );
}

const CHIP_TONE = {
  added: "bg-success/12 text-success",
  overwritten: "bg-warning/16 text-foreground",
  removed: "bg-destructive/10 text-destructive",
} as const;

function KeyChip({
  name,
  tone,
  label,
}: {
  name: string;
  tone: keyof typeof CHIP_TONE;
  label: string;
}) {
  return (
    <span
      className={cn(
        "inline-flex h-5 max-w-full items-center gap-1 rounded-full px-2 text-caption font-medium",
        CHIP_TONE[tone],
      )}
    >
      <span className="truncate font-mono text-micro">{name}</span>
      <span className="shrink-0">{label}</span>
    </span>
  );
}
