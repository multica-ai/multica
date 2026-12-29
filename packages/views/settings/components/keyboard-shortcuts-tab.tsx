"use client";

import { useMemo, useState } from "react";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { Keyboard, RotateCcw, Search, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Input } from "@multica/ui/components/ui/input";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { cn } from "@multica/ui/lib/utils";
import {
  canStartShortcutSequence,
  findShortcutConflict,
  createShortcutChord,
  isFixedShortcutConflictId,
  isReservedShortcut,
  isShortcutAllowedForAction,
  isShortcutModifierKey,
  isPlainShortcut,
  resolveShortcut,
  shortcutFirstStep,
  shortcutFromEvent,
  SHORTCUT_ACTIONS,
  useShortcutOverrides,
  useShortcutStore,
  type ShortcutActionDefinition,
  type ShortcutActionId,
  type ShortcutCategory,
  type ShortcutChord,
  type ShortcutConflictId,
} from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { useT } from "../../i18n";
import enSettings from "../../locales/en/settings.json";
import { ShortcutKeycaps } from "../../common/shortcut-keycaps";
import {
  SETTINGS_SEARCH_INPUT_CLASS,
  SettingsCard,
  SettingsRow,
  SettingsSection,
  SettingsTab,
} from "./settings-layout";

type CaptureError =
  | { kind: "conflict"; conflictId: ShortcutConflictId }
  | { kind: "reserved" }
  | { kind: "send" }
  | { kind: "unsafe" }
  | { kind: "unrecognized" }
  | null;

export function KeyboardShortcutsTab() {
  const { t } = useT("settings");
  const [query, setQuery] = useState("");
  const [recording, setRecording] = useState<ShortcutActionId | null>(null);
  // The first key of a sequence being recorded, waiting for the second.
  const [pendingFirst, setPendingFirst] = useState<ShortcutChord | null>(null);
  const [captureError, setCaptureError] = useState<CaptureError>(null);
  const [resetConfirmOpen, setResetConfirmOpen] = useState(false);
  const overrides = useShortcutOverrides();
  const [saving, setSaving] = useState(false);
  const setLocal = useShortcutStore((state) => state.setShortcut);
  const resetLocal = useShortcutStore((state) => state.resetShortcut);
  const resetAll = useShortcutStore((state) => state.resetAll);

  async function saveSend(shortcut: ShortcutChord | null, resetEverything = false) {
    const user = useAuthStore.getState?.().user;
    if (user?.send_shortcut === undefined) {
      if (resetEverything) resetAll();
      else setLocal("send", shortcut);
      return;
    }

    const send = !shortcut ? "disabled" : shortcut.modifiers.primary ? "mod_enter" : "enter";
    setSaving(true);
    try {
      const updated = await api.updateMe({ send_shortcut: send });
      const auth = useAuthStore.getState();
      if (auth.user?.id !== user.id) return;
      if (updated.id !== user.id || updated.send_shortcut !== send) {
        toast.error(t(($) => $.auto_save.failed));
        return;
      }
      auth.setUser({ ...auth.user, send_shortcut: send });
      if (resetEverything) resetAll();
    } catch {
      toast.error(t(($) => $.auto_save.failed));
    } finally {
      setSaving(false);
    }
  }

  function setShortcut(id: ShortcutActionId, shortcut: ShortcutChord | null) {
    if (id === "send") void saveSend(shortcut);
    else setLocal(id, shortcut);
  }

  const visibleActions = useMemo(() => {
    const needle = query.trim().toLocaleLowerCase();
    if (!needle) return SHORTCUT_ACTIONS;
    return SHORTCUT_ACTIONS.filter((action) => {
      const label = t(($) => $.shortcuts.actions[action.id].label);
      const description = t(
        ($) => $.shortcuts.actions[action.id].description,
      );
      const enAction = enSettings.shortcuts.actions[action.id];
      return `${label} ${description} ${enAction.label} ${enAction.description}`
        .toLocaleLowerCase()
        .includes(needle);
    });
  }, [query, t]);

  const groups: readonly ShortcutCategory[] = ["general", "issue", "navigation"];

  const stopRecording = () => {
    setRecording(null);
    setPendingFirst(null);
    setCaptureError(null);
  };

  const capture = (actionId: ShortcutActionId, event: React.KeyboardEvent) => {
    event.preventDefault();
    event.stopPropagation();
    if (event.repeat || isImeComposing(event)) return;
    if (event.key === "Escape") {
      stopRecording();
      return;
    }

    if (pendingFirst) {
      // Backspace takes the first key back; Enter keeps it as a single key.
      if (event.key === "Backspace" || event.key === "Delete") {
        setPendingFirst(null);
        setCaptureError(null);
        return;
      }
      if (event.key === "Enter") {
        commit(actionId, pendingFirst);
        return;
      }
      const then = shortcutFromEvent(event.nativeEvent);
      if (!then) {
        if (!isShortcutModifierKey(event.key)) setCaptureError({ kind: "unrecognized" });
        return;
      }
      commit(actionId, { ...pendingFirst, then });
      return;
    }

    if (event.key === "Backspace" || event.key === "Delete") {
      setShortcut(actionId, null);
      stopRecording();
      return;
    }

    const shortcut = shortcutFromEvent(event.nativeEvent);
    if (!shortcut) {
      if (!isShortcutModifierKey(event.key)) {
        setCaptureError({ kind: "unrecognized" });
      }
      return;
    }
    if (canStartShortcutSequence(actionId, shortcut)) {
      setPendingFirst(shortcut);
      setCaptureError(null);
      return;
    }
    commit(actionId, shortcut, event.nativeEvent);
  };

  const commit = (actionId: ShortcutActionId, shortcut: ShortcutChord, event?: KeyboardEvent) => {
    if (isReservedShortcut(shortcutFirstStep(shortcut))) {
      setCaptureError({ kind: "reserved" });
      return;
    }
    if (!isShortcutAllowedForAction(actionId, shortcut)) {
      setCaptureError({ kind: actionId === "send" ? "send" : "unsafe" });
      return;
    }
    const conflict = findShortcutConflict(actionId, shortcut, event);
    if (conflict) {
      setCaptureError({ kind: "conflict", conflictId: conflict });
      return;
    }

    setShortcut(actionId, shortcut);
    stopRecording();
  };

  return (
    <SettingsTab
      title={t(($) => $.shortcuts.title)}
      description={t(($) => $.shortcuts.description)}
      actions={
        <Button
          variant="ghost"
          size="sm"
          onClick={() => setResetConfirmOpen(true)}
          disabled={saving || Object.keys(overrides).length === 0}
        >
          <RotateCcw className="size-3.5" />
          {t(($) => $.shortcuts.reset_all)}
        </Button>
      }
    >
      <div className="relative w-full sm:max-w-xs">
        <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder={t(($) => $.shortcuts.search_placeholder)}
          aria-label={t(($) => $.shortcuts.search_placeholder)}
          className={cn("h-8 pl-8", SETTINGS_SEARCH_INPUT_CLASS)}
        />
      </div>

      {groups.map((category) => {
        const actions = visibleActions.filter(
          (action) => action.category === category,
        );
        if (actions.length === 0) return null;
        return (
          <SettingsSection
            key={category}
            title={t(($) => $.shortcuts.categories[category])}
            description={category === "issue" ? t(($) => $.shortcuts.issue_scope) : undefined}
          >
            <SettingsCard>
              {actions.map((action) => (
                <ShortcutRow
                  key={action.id}
                  action={action}
                  saving={saving && action.id === "send"}
                  shortcut={resolveShortcut(overrides, action.id)}
                  customized={Object.prototype.hasOwnProperty.call(
                    overrides,
                    action.id,
                  )}
                  recording={recording === action.id}
                  pendingFirst={recording === action.id ? pendingFirst : null}
                  error={recording === action.id ? captureError : null}
                  onStartRecording={() => {
                    setRecording(action.id);
                    setPendingFirst(null);
                    setCaptureError(null);
                  }}
                  onCancelRecording={stopRecording}
                  onCapture={(event) => capture(action.id, event)}
                  onDisable={() => {
                    setShortcut(action.id, null);
                    setCaptureError(null);
                  }}
                  onReset={() => {
                    if (action.id === "send") void saveSend(action.defaultShortcut);
                    else resetLocal(action.id);
                    setCaptureError(null);
                  }}
                />
              ))}
            </SettingsCard>
          </SettingsSection>
        );
      })}

      {visibleActions.length === 0 ? (
        <div className="rounded-lg border border-dashed px-4 py-10 text-center text-body text-muted-foreground">
          {t(($) => $.shortcuts.no_results)}
        </div>
      ) : null}

      <SettingsSection
        title={t(($) => $.shortcuts.fixed.title)}
        description={t(($) => $.shortcuts.fixed.description)}
      >
        <SettingsCard>
          <FixedShortcutRow label={t(($) => $.shortcuts.fixed.open_settings)} shortcut={createShortcutChord(",", { primary: true })} />
          <FixedShortcutRow label={t(($) => $.shortcuts.fixed.close_tab)} shortcut={createShortcutChord("W", { primary: true })} />
          <FixedShortcutRow label={t(($) => $.shortcuts.fixed.select_tab_1_to_8)} shortcut={createShortcutChord("1–8", { primary: true })} />
          <FixedShortcutRow label={t(($) => $.shortcuts.fixed.select_last_tab)} shortcut={createShortcutChord("9", { primary: true })} />
          <FixedShortcutRow label={t(($) => $.shortcuts.fixed.zoom_in)} shortcut={createShortcutChord("Plus", { primary: true })} />
          <FixedShortcutRow label={t(($) => $.shortcuts.fixed.zoom_out)} shortcut={createShortcutChord("Minus", { primary: true })} />
          <FixedShortcutRow label={t(($) => $.shortcuts.fixed.reset_zoom)} shortcut={createShortcutChord("0", { primary: true })} />
          <FixedShortcutRow label={t(($) => $.shortcuts.fixed.close_dialog)} shortcut={createShortcutChord("Escape")} />
        </SettingsCard>
      </SettingsSection>

      <AlertDialog open={resetConfirmOpen} onOpenChange={setResetConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.shortcuts.reset_confirm.title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.shortcuts.reset_confirm.description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>
              {t(($) => $.shortcuts.reset_confirm.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                if ("send" in overrides) void saveSend(createShortcutChord("Enter", { primary: true }), true);
                else resetAll();
                stopRecording();
                setResetConfirmOpen(false);
              }}
            >
              {t(($) => $.shortcuts.reset_confirm.confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}

function ShortcutRow({
  action,
  shortcut,
  customized,
  saving,
  recording,
  pendingFirst,
  error,
  onStartRecording,
  onCancelRecording,
  onCapture,
  onDisable,
  onReset,
}: {
  action: ShortcutActionDefinition;
  shortcut: ShortcutChord | null;
  customized: boolean;
  saving: boolean;
  recording: boolean;
  pendingFirst: ShortcutChord | null;
  error: CaptureError;
  onStartRecording: () => void;
  onCancelRecording: () => void;
  onCapture: (event: React.KeyboardEvent) => void;
  onDisable: () => void;
  onReset: () => void;
}) {
  const { t } = useT("settings");
  const label = t(($) => $.shortcuts.actions[action.id].label);
  // Keep all descriptions in the search index, but only render descriptions
  // whose behavior isn't obvious from the shortcut label alone.
  const description = [
    "cyclePageWidth",
    "unsubscribeArchiveInboxItem",
    "runIssueQuickAction",
    "replyToIssue",
    "send",
  ].includes(action.id)
    ? t(($) => $.shortcuts.actions[action.id].description)
    : undefined;
  const errorText = error?.kind === "reserved"
    ? t(($) => $.shortcuts.reserved_error)
    : error?.kind === "send"
      ? t(($) => $.shortcuts.send_error)
    : error?.kind === "unsafe"
      ? t(($) => $.shortcuts.unsafe_error)
    : error?.kind === "unrecognized"
      ? t(($) => $.shortcuts.unrecognized_error)
    : error?.kind === "conflict"
      ? (() => {
          const { conflictId } = error;
          const actionLabel = isFixedShortcutConflictId(conflictId)
            ? t(($) => $.shortcuts.fixed_conflicts[conflictId])
            : t(($) => $.shortcuts.actions[conflictId].label);
          return t(($) => $.shortcuts.conflict_error, { action: actionLabel });
        })()
      : null;

  return (
    <SettingsRow
      className="group/shortcut"
      label={label}
      description={
        action.id === "send" && isPlainShortcut(shortcut, "Enter") ? (
          <>
            {description}
            <span className="mt-1 block text-brand">
              {t(($) => $.shortcuts.send_enter_hint)}
            </span>
          </>
        ) : description
      }
      align="start"
      size="select-wide"
    >
      <div className="flex flex-col items-stretch gap-1.5 sm:items-end">
        <div className="flex items-center justify-end gap-1">
          <IconButton
            type="button"
            variant="ghost"
            size="icon-sm"
            onClick={onReset}
            disabled={saving || !customized}
            label={t(($) => $.shortcuts.reset_action, { action: label })}
            className={cn(!customized && "invisible pointer-events-none")}
          >
            <RotateCcw className="size-3.5" />
          </IconButton>
          <IconButton
            type="button"
            variant="ghost"
            size="icon-sm"
            onClick={onDisable}
            disabled={saving || shortcut === null}
            label={t(($) => $.shortcuts.disable_action, { action: label })}
            className={cn(
              !customized &&
                !recording &&
                "opacity-0 transition-opacity duration-100 ease-ui-out group-hover/shortcut:opacity-100 group-focus-within/shortcut:opacity-100 focus-visible:opacity-100 motion-reduce:transition-none",
            )}
          >
            <X className="size-3.5" />
          </IconButton>
          <button
            type="button"
            disabled={saving}
            onClick={onStartRecording}
            onKeyDown={recording ? onCapture : undefined}
            onBlur={onCancelRecording}
            className={cn(
              "inline-flex h-8 min-w-28 items-center justify-center rounded-md border bg-background px-2.5 font-mono text-caption font-medium shadow-surface outline-none transition-colors hover:bg-surface-hover focus-visible:ring-2 focus-visible:ring-ring",
              recording && "border-brand bg-brand/5 text-brand ring-2 ring-brand/20",
              error && "border-destructive text-destructive ring-destructive/20",
            )}
            aria-label={t(($) => $.shortcuts.record_aria, { action: label })}
            aria-pressed={recording}
            data-shortcut-recorder={recording ? "" : undefined}
          >
            {pendingFirst ? (
              <span className="inline-flex items-center gap-1.5 font-sans">
                <ShortcutKeycaps shortcut={pendingFirst} layout="split" decorative />
                {t(($) => $.shortcuts.then)}…
              </span>
            ) : recording ? (
              <span className="inline-flex items-center gap-1.5 font-sans">
                <Keyboard className="size-3.5" />
                {t(($) => $.shortcuts.recording)}
              </span>
            ) : shortcut ? (
              <ShortcutKeycaps shortcut={shortcut} layout="split" decorative thenLabel={t(($) => $.shortcuts.then)} />
            ) : (
              <span className="font-sans font-normal text-muted-foreground">
                {t(($) => $.shortcuts.unassigned)}
              </span>
            )}
          </button>
        </div>
        {errorText ? (
          <span role="alert" className="max-w-72 text-right text-caption text-destructive">
            {errorText}
          </span>
        ) : pendingFirst ? (
          <span className="max-w-72 text-right text-micro text-muted-foreground">
            {t(($) => $.shortcuts.record_then_hint)}
          </span>
        ) : recording ? (
          <span className="max-w-72 text-right text-micro text-muted-foreground">
            {action.category === "navigation"
              ? t(($) => $.shortcuts.record_sequence_hint)
              : t(($) => $.shortcuts.record_hint)}
          </span>
        ) : null}
      </div>
    </SettingsRow>
  );
}

function FixedShortcutRow({ label, shortcut }: { label: string; shortcut: ShortcutChord }) {
  return (
    <SettingsRow label={label}>
      <ShortcutKeycaps shortcut={shortcut} size="md" layout="split" className="justify-end" />
    </SettingsRow>
  );
}
