"use client";

import { useCallback, useEffect, useState } from "react";
import type { ClipboardEvent, ReactNode } from "react";
import {
  Eye,
  EyeOff,
  List,
  Loader2,
  Lock,
  Plus,
  Save,
  Trash2,
  WrapText,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { toast } from "sonner";
import { useT } from "../../../i18n";
import type { EnvParseError } from "./env-file";
import {
  formatEnvFile,
  isEnvFilePaste,
  parseEnvFile,
  parseEnvFileResult,
} from "./env-file";

// Env values never reach this component until the user clicks
// "Reveal & edit" — the resource that owns them (an agent, a squad member)
// carries only a key count, never the values. The caller supplies where the
// values come from and go to, so every surface that edits an env map shares
// one implementation: masked rows, bulk edit, paste parsing, dirty tracking.

export interface EnvVarEditorSource {
  // Count shown before the reveal. Read from the resource, never fetched.
  keyCount: number;
  // Fetches the plaintext map. Called only on an explicit reveal, because
  // every reveal is recorded in the workspace audit log.
  reveal: () => Promise<Record<string, string>>;
  // Replaces the whole map and returns what the server stored.
  save: (env: Record<string, string>) => Promise<Record<string, string>>;
}

let nextEnvId = 0;

// What a masked read returns in place of a stored value. It only means "keep
// what is stored" for a variable that IS stored.
const MASKED_VALUE = "****";

interface EnvEntry {
  id: number;
  key: string;
  // What the user typed. A row that still stands for a stored value holds ""
  // here, never the mask: the mask is a placeholder on screen, not text in the
  // input. So nothing the user types can extend it, and no asterisk the user
  // typed is ever removed from a value.
  value: string;
  visible: boolean;
  // True while the row still stands for a stored value that a read returned
  // masked. Only such an untouched row submits the mask, which is what tells
  // the server to keep what is stored.
  masked: boolean;
}

// maskedKeysOf lists the keys whose stored value came back masked — the keys a
// line reading exactly "****" still means "keep" for.
function maskedKeysOf(original: Record<string, string>): Set<string> {
  return new Set(
    Object.entries(original)
      .filter(([, value]) => value === MASKED_VALUE)
      .map(([key]) => key),
  );
}

// assignmentToEntry turns one parsed KEY=VALUE line into a row. A line that
// still reads exactly the mask for a stored key keeps that value; every other
// value is the user's own text and is submitted exactly as written, asterisks
// included.
function assignmentToEntry(
  key: string,
  value: string,
  maskedKeys: Set<string>,
  id: number,
): EnvEntry {
  const masked = maskedKeys.has(key) && value === MASKED_VALUE;
  return { id, key, value: masked ? "" : value, visible: false, masked };
}

function envMapToEntries(env: Record<string, string>): EnvEntry[] {
  const entries = Object.entries(env).map(([key, value]) => {
    const masked = value === MASKED_VALUE;
    return {
      id: nextEnvId++,
      key,
      value: masked ? "" : value,
      visible: false,
      masked,
    };
  });

  return entries.length > 0
    ? entries
    : [{ id: nextEnvId++, key: "", value: "", visible: true, masked: false }];
}

// Bulk mode round-trips through the same parser the paste path uses, so the
// two entry points can never disagree about what a line means.
function entriesToBulkText(entries: EnvEntry[]) {
  return formatEnvFile(
    entries
      .filter((entry) => entry.key.trim() !== "")
      .map((entry) => ({
        key: entry.key.trim(),
        value: entry.masked ? MASKED_VALUE : entry.value,
      })),
  );
}

function entriesToEnvMap(entries: EnvEntry[]): Record<string, string> {
  const map = Object.create(null) as Record<string, string>;
  for (const entry of entries) {
    const key = entry.key.trim();
    if (key) {
      map[key] = entry.masked ? MASKED_VALUE : entry.value;
    }
  }
  return map;
}

export function EnvVarEditor({
  source,
  intro,
  maskedValues,
  onDirtyChange,
  onSaved,
}: {
  source: EnvVarEditorSource;
  // Line above the rows saying what the values apply to. Defaults to the
  // wording for an agent's own process.
  intro?: ReactNode;
  // The source never returns a value: rows come back masked and can only be
  // kept, replaced or removed. The pre-reveal copy must not promise a reveal
  // in that mode, so the caller supplies its own explanation above.
  maskedValues?: boolean;
  onDirtyChange?: (dirty: boolean) => void;
  // Notifier so the owner of the resource can refresh its copy after a
  // successful save — the count it displays comes from the resource, not
  // from this editor.
  onSaved?: () => void;
}) {
  const { t } = useT("agents");

  // revealed === null means "haven't fetched yet"; revealed === [] is
  // a legitimate empty map after a successful reveal. We do NOT
  // pre-populate from `agent` here because the agent resource shape
  // no longer carries values — only the dedicated `/env` endpoint
  // does, and that endpoint writes an audit row per call so we never
  // fetch implicitly on mount.
  const [revealed, setRevealed] = useState<EnvEntry[] | null>(null);
  const [originalMap, setOriginalMap] = useState<Record<string, string>>({});
  const [revealing, setRevealing] = useState(false);
  const [saving, setSaving] = useState(false);

  // Bulk mode is a second editor over the same `revealed` state rather than a
  // staging buffer: every keystroke that parses is written straight through,
  // so dirty tracking and Save behave identically in both modes. A keystroke
  // that does not parse leaves `revealed` on its last good value and raises
  // `bulkError`, which disables Save so the user can never ship the stale
  // state that is no longer on screen.
  const [bulkEditing, setBulkEditing] = useState(false);
  const [bulkText, setBulkText] = useState("");
  const [bulkError, setBulkError] = useState<EnvParseError | null>(null);


  const currentEnvMap = revealed ? entriesToEnvMap(revealed) : originalMap;
  const dirty =
    revealed !== null &&
    JSON.stringify(currentEnvMap) !== JSON.stringify(originalMap);

  // Bulk text that does not parse never reaches `revealed`, so `dirty` alone
  // would report a clean tab while the textarea still holds the user's work —
  // and the parent's discard guard would let a tab switch drop it silently.
  const hasUnsavedWork = dirty || (bulkEditing && bulkError !== null);

  // A masked value under a name that is not stored cannot be resolved: the
  // server drops the row, and because a save replaces the whole map the stored
  // key would go with its credential. Such a row is a rename (or a brand-new
  // variable) that still needs a real value — in row mode and in bulk mode
  // alike, since bulk edits write straight through to these entries.
  const maskedNewKeys = revealed
    ? revealed.filter((entry) => {
        if (
          Object.prototype.hasOwnProperty.call(originalMap, entry.key.trim())
        ) {
          return false;
        }
        // Either the row still stands for a stored value under a name that is
        // not stored (a rename), or the user wrote the mask itself for a name
        // that is not stored. Neither resolves without a real value.
        return entry.masked || entry.value === MASKED_VALUE;
      })
    : [];

  useEffect(() => {
    onDirtyChange?.(hasUnsavedWork);
  }, [hasUnsavedWork, onDirtyChange]);

  const handleReveal = useCallback(async () => {
    setRevealing(true);
    try {
      const env = await source.reveal();
      setOriginalMap(env);
      setRevealed(envMapToEntries(env));
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.tab_body.env.reveal_failed_toast),
      );
    } finally {
      setRevealing(false);
    }
  }, [source, t]);

  const addEnvEntry = () => {
    setRevealed((prev) => [
      ...(prev ?? []),
      { id: nextEnvId++, key: "", value: "", visible: true, masked: false },
    ]);
  };

  const removeEnvEntry = (index: number) => {
    setRevealed((prev) => {
      const entries = (prev ?? []).filter((_, i) => i !== index);
      return entries.length > 0
        ? entries
        : [{ id: nextEnvId++, key: "", value: "", visible: true, masked: false }];
    });
  };

  const updateEnvEntry = (index: number, field: "key", val: string) => {
    setRevealed((prev) =>
      (prev ?? []).map((entry, i) =>
        i === index ? { ...entry, [field]: val } : entry,
      ),
    );
  };

  // The mask is never part of a row's value, so an edit needs no repair: what
  // the input reports is exactly what the user typed, and the row stops
  // standing for a stored value. A row left untouched keeps the mask, which is
  // what preserves the stored value on save.
  const updateEnvValue = (index: number, next: string) => {
    setRevealed((prev) =>
      (prev ?? []).map((entry, i) =>
        i === index ? { ...entry, value: next, masked: false } : entry,
      ),
    );
  };

  const describeParseError = (error: EnvParseError) =>
    error.kind === "duplicate"
      ? t(($) => $.tab_body.env.parse_error_duplicate, {
          line: error.line,
          key: error.key,
        })
      : t(($) => $.tab_body.env.parse_error_malformed, { line: error.line });

  const handleEnvPaste = (
    index: number,
    event: ClipboardEvent<HTMLInputElement>,
  ) => {
    const text = event.clipboardData.getData("text/plain");
    const assignments = parseEnvFile(text);
    if (!assignments) {
      if (isEnvFilePaste(text)) {
        event.preventDefault();
        const result = parseEnvFileResult(text);
        toast.error(
          result.ok
            ? t(($) => $.tab_body.env.paste_invalid_toast)
            : describeParseError(result.error),
        );
      }
      return;
    }

    event.preventDefault();
    setRevealed((prev) => {
      const currentEntries = prev ?? [];
      const currentEntry = currentEntries[index];
      const maskedKeys = maskedKeysOf(originalMap);
      const pastedEntries = assignments.map(({ key, value }, pasteIndex) =>
        assignmentToEntry(
          key,
          value,
          maskedKeys,
          pasteIndex === 0 && currentEntry ? currentEntry.id : nextEnvId++,
        ),
      );

      return [
        ...currentEntries.slice(0, index),
        ...pastedEntries,
        ...currentEntries.slice(index + 1),
      ];
    });
  };

  const enterBulkEditing = () => {
    const formatted = entriesToBulkText(revealed ?? []);
    if (!formatted.ok) {
      // Refuse rather than hand back text that cannot be read again — the
      // user would edit an unrelated line and silently truncate this one.
      toast.error(
        formatted.reason === "duplicate"
          ? t(($) => $.tab_body.env.duplicate_keys_toast)
          : formatted.reason === "invalid_key"
            ? t(($) => $.tab_body.env.bulk_invalid_key_toast, {
                key: formatted.key,
              })
            : t(($) => $.tab_body.env.bulk_unsupported_toast, {
                key: formatted.key,
              }),
      );
      return;
    }

    setBulkText(formatted.text);
    setBulkError(null);
    setBulkEditing(true);
  };

  const leaveBulkEditing = () => {
    setBulkEditing(false);
    setBulkError(null);
  };

  const handleBulkTextChange = (text: string) => {
    setBulkText(text);

    const result = parseEnvFileResult(text);
    if (!result.ok) {
      setBulkError(result.error);
      return;
    }

    setBulkError(null);
    // Bulk text round-trips through the same rows: a line that still reads
    // exactly a stored variable's mask keeps that value, and every other line
    // is submitted exactly as written — a value that contains asterisks keeps
    // them, and a line that extends the mask is the user's own text.
    const maskedKeys = maskedKeysOf(originalMap);
    setRevealed(
      result.assignments.length > 0
        ? result.assignments.map(({ key, value }) =>
            assignmentToEntry(key, value, maskedKeys, nextEnvId++),
          )
        : [{ id: nextEnvId++, key: "", value: "", visible: true, masked: false }],
    );
  };

  const toggleEnvVisibility = (index: number) => {
    setRevealed((prev) =>
      (prev ?? []).map((entry, i) =>
        i === index ? { ...entry, visible: !entry.visible } : entry,
      ),
    );
  };

  const handleSave = async () => {
    if (revealed === null) return;
    const keys = revealed.filter((e) => e.key.trim()).map((e) => e.key.trim());
    const uniqueKeys = new Set(keys);
    if (uniqueKeys.size < keys.length) {
      toast.error(t(($) => $.tab_body.env.duplicate_keys_toast));
      return;
    }
    if (maskedNewKeys.length > 0) {
      toast.error(t(($) => $.tab_body.env.masked_new_key_hint));
      return;
    }

    setSaving(true);
    try {
      const env = await source.save(currentEnvMap);
      const savedEntries = envMapToEntries(env);
      setOriginalMap(env);
      setRevealed(savedEntries);
      // Keep the textarea in step with what the server accepted rather than
      // dropping the user out of bulk mode on every save. If the server hands
      // back something bulk text cannot express, fall back to rows — the data
      // is already saved, so the only wrong move would be showing lossy text.
      if (bulkEditing) {
        const formatted = entriesToBulkText(savedEntries);
        if (formatted.ok) {
          setBulkText(formatted.text);
        } else {
          leaveBulkEditing();
        }
      }
      toast.success(t(($) => $.tab_body.env.saved_toast));
      onSaved?.();
    } catch (err) {
      toast.error(
        err instanceof Error && err.message
          ? err.message
          : t(($) => $.tab_body.env.save_failed_toast),
      );
    } finally {
      setSaving(false);
    }
  };

  // Pre-reveal state: show count + Reveal button. We never auto-fetch
  // on mount so a member just navigating between tabs doesn't trigger
  // an audit-log entry; the reveal must be intentional.
  if (revealed === null) {
    return (
      <div className="space-y-4">
        <div className="flex items-start justify-between gap-3">
          <div className="space-y-1">
            <p className="flex items-center gap-2 text-body font-medium">
              <Lock className="h-3.5 w-3.5 text-muted-foreground" />
              {source.keyCount > 0
                ? t(($) => $.tab_body.env.not_revealed_title, {
                    count: source.keyCount,
                  })
                : t(($) => $.tab_body.env.not_revealed_empty)}
            </p>
            {!maskedValues && (
              <p className="text-caption text-muted-foreground">
                {t(($) => $.tab_body.env.not_revealed_hint)}
              </p>
            )}
          </div>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={revealing}
            onClick={handleReveal}
            className="shrink-0"
          >
            {revealing ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
            ) : maskedValues ? null : (
              <Eye className="h-3.5 w-3.5" />
            )}
            {maskedValues
              ? revealing
                ? t(($) => $.tab_body.env.masked_loading)
                : t(($) => $.tab_body.env.masked_edit_action)
              : revealing
                ? t(($) => $.tab_body.env.revealing)
                : t(($) => $.tab_body.env.reveal_action)}
          </Button>
        </div>
      </div>
    );
  }

  // Editable state — only entered after a successful reveal.
  return (
    <div className="space-y-4">
      <div className="flex items-start justify-between gap-3">
        <div className="space-y-1 text-caption text-muted-foreground">
          {intro ?? (
            <p>
              {t(($) => $.tab_body.env.intro_prefix)}
              <code className="rounded-xs bg-muted px-1 py-0.5 font-mono text-micro">
                {"ANTHROPIC_API_KEY"}
              </code>
              {t(($) => $.tab_body.env.intro_separator)}
              <code className="rounded-xs bg-muted px-1 py-0.5 font-mono text-micro">
                {"ANTHROPIC_BASE_URL"}
              </code>
              {t(($) => $.tab_body.env.intro_suffix)}
            </p>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={bulkEditing ? leaveBulkEditing : enterBulkEditing}
            disabled={bulkEditing && bulkError !== null}
          >
            {bulkEditing ? (
              <List className="h-3 w-3" />
            ) : (
              <WrapText className="h-3 w-3" />
            )}
            {bulkEditing
              ? t(($) => $.tab_body.env.row_edit_action)
              : t(($) => $.tab_body.env.bulk_edit_action)}
          </Button>
          {!bulkEditing && (
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={addEnvEntry}
            >
              <Plus className="h-3 w-3" />
              {t(($) => $.tab_body.common.add)}
            </Button>
          )}
        </div>
      </div>

      {bulkEditing ? (
        <div className="space-y-2">
          <Textarea
            value={bulkText}
            onChange={(e) => handleBulkTextChange(e.target.value)}
            placeholder={t(($) => $.tab_body.env.bulk_placeholder)}
            aria-label={t(($) => $.tab_body.env.bulk_edit_action)}
            aria-invalid={bulkError !== null}
            spellCheck={false}
            className="min-h-48 font-mono text-caption"
          />
          {bulkError ? (
            <p className="text-caption text-destructive">
              {describeParseError(bulkError)}
            </p>
          ) : (
            <p className="text-caption text-muted-foreground">
              {t(($) => $.tab_body.env.bulk_plaintext_notice)}
            </p>
          )}
        </div>
      ) : revealed.length > 0 ? (
        <div className="space-y-2">
          {revealed.map((entry, index) => (
            <div key={entry.id} className="flex items-center gap-2">
              <Input
                value={entry.key}
                onChange={(e) => updateEnvEntry(index, "key", e.target.value)}
                onPaste={(event) => handleEnvPaste(index, event)}
                placeholder={t(($) => $.tab_body.env.key_placeholder)}
                className="w-[40%] font-mono text-caption"
              />
              <div className="relative flex-1">
                <Input
                  type={entry.visible ? "text" : "password"}
                  // A masked row holds no text: the mask is its placeholder, so
                  // typing starts from an empty value and submits exactly what
                  // was typed.
                  value={entry.masked ? "" : entry.value}
                  onChange={(e) => updateEnvValue(index, e.target.value)}
                  // Deliberately no paste interception here: a value is
                  // arbitrary text, and `foo=bar` pasted as a value is a value,
                  // not an assignment. Bulk edit is the entry point for files.
                  placeholder={
                    entry.masked
                      ? MASKED_VALUE
                      : t(($) => $.tab_body.env.value_placeholder)
                  }
                  className="pr-8 font-mono text-caption"
                />
                <TooltipHint
                  label={
                    entry.visible
                      ? t(($) => $.tab_body.env.hide_value_aria)
                      : t(($) => $.tab_body.env.show_value_aria)
                  }
                >
                  <button
                    type="button"
                    onClick={() => toggleEnvVisibility(index)}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                    aria-label={
                      entry.visible
                        ? t(($) => $.tab_body.env.hide_value_aria)
                        : t(($) => $.tab_body.env.show_value_aria)
                    }
                  >
                    {entry.visible ? (
                      <EyeOff className="h-3.5 w-3.5" />
                    ) : (
                      <Eye className="h-3.5 w-3.5" />
                    )}
                  </button>
                </TooltipHint>
              </div>
              <IconButton
                variant="ghost"
                size="icon-sm"
                onClick={() => removeEnvEntry(index)}
                className="text-muted-foreground hover:text-destructive"
                label={t(($) => $.tab_body.env.remove_aria)}
              >
                <Trash2 className="h-3.5 w-3.5" />
              </IconButton>
            </div>
          ))}
        </div>
      ) : (
        <p className="text-caption italic text-muted-foreground">
          {t(($) => $.tab_body.env.empty_editable)}
        </p>
      )}

      <div className="flex items-center justify-end gap-3">
        {maskedNewKeys.length > 0 && (
          <span className="text-caption text-destructive">
            {t(($) => $.tab_body.env.masked_new_key_hint)}
          </span>
        )}
        {hasUnsavedWork && (
          <span className="text-caption text-muted-foreground">
            {t(($) => $.tab_body.common.unsaved_changes)}
          </span>
        )}
        <Button
          onClick={handleSave}
          disabled={!dirty || saving || bulkError !== null || maskedNewKeys.length > 0}
          size="sm"
        >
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
