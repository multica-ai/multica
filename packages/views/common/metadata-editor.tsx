"use client";

import { useState, type FormEvent } from "react";
import { toast } from "sonner";
import { Plus, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Input } from "@multica/ui/components/ui/input";
import type { IssueMetadata, IssueMetadataValue } from "@multica/core/types";
import { isValidMetadataKey, parseMetadataInput, type MetadataWrite } from "@multica/core/metadata";
import { isImeComposing } from "@multica/core/utils";
import { useT } from "../i18n";
import { ObjectPanelSection } from "../layout/object-page";

/** A detail page's Metadata section: one row per key, edited in place. */
export function MetadataPanelSection({
  metadata = {},
  canWrite,
  onWrite,
}: {
  metadata?: IssueMetadata;
  canWrite: boolean;
  onWrite: (write: MetadataWrite) => Promise<unknown>;
}) {
  const { t } = useT("common");
  const [adding, setAdding] = useState(false);
  const entries = Object.entries(metadata).sort(([a], [b]) => a.localeCompare(b));

  const write = (next: MetadataWrite) =>
    onWrite(next).then(
      () => true,
      () => {
        toast.error(t(($) => $.metadata.save_failed));
        return false;
      },
    );

  return (
    <ObjectPanelSection
      title={t(($) => $.metadata.title)}
      action={
        canWrite && !adding ? (
          <IconButton size="icon-xs" label={t(($) => $.metadata.add)} onClick={() => setAdding(true)}>
            <Plus />
          </IconButton>
        ) : undefined
      }
    >
      {entries.map(([key, value]) => (
        <MetadataRow
          // Remounts on a new server value, so the draft never shows a stale one.
          key={`${key}:${JSON.stringify(value)}`}
          name={key}
          value={value}
          canWrite={canWrite}
          onWrite={write}
        />
      ))}
      {entries.length === 0 && !adding && (
        <p className="text-caption leading-8 text-muted-foreground">{t(($) => $.metadata.empty)}</p>
      )}
      {adding && <AddMetadataForm onWrite={write} onClose={() => setAdding(false)} />}
    </ObjectPanelSection>
  );
}

function MetadataRow({
  name,
  value,
  canWrite,
  onWrite,
}: {
  name: string;
  value: IssueMetadataValue;
  canWrite: boolean;
  onWrite: (write: MetadataWrite) => Promise<boolean>;
}) {
  const { t } = useT("common");
  const saved = String(value);
  const [draft, setDraft] = useState(saved);

  const commit = async () => {
    if (draft.trim() === saved) return setDraft(saved);
    if (!(await onWrite({ key: name, value: parseMetadataInput(draft, value) }))) setDraft(saved);
  };

  return (
    <div className="group/metadata flex min-h-8 items-center gap-2">
      <span className="w-20 shrink-0 truncate font-mono text-caption text-muted-foreground" title={name}>
        {name}
      </span>
      {canWrite ? (
        <>
          <Input
            className="h-7 min-w-0 flex-1 text-caption"
            aria-label={name}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onBlur={() => void commit()}
            onKeyDown={(e) => {
              if (isImeComposing(e)) return;
              if (e.key === "Enter") e.currentTarget.blur();
            }}
          />
          <IconButton
            size="icon-xs"
            label={t(($) => $.metadata.remove, { key: name })}
            onClick={() => void onWrite({ key: name, value: null })}
          >
            <X />
          </IconButton>
        </>
      ) : (
        <span className="min-w-0 flex-1 truncate text-caption" title={saved}>
          {saved}
        </span>
      )}
    </div>
  );
}

function AddMetadataForm({
  onWrite,
  onClose,
}: {
  onWrite: (write: MetadataWrite) => Promise<boolean>;
  onClose: () => void;
}) {
  const { t } = useT("common");
  const [key, setKey] = useState("");
  const [value, setValue] = useState("");
  const [saving, setSaving] = useState(false);
  const name = key.trim();
  const invalidKey = name !== "" && !isValidMetadataKey(name);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!isValidMetadataKey(name) || value.trim() === "" || saving) return;
    setSaving(true);
    const ok = await onWrite({ key: name, value: parseMetadataInput(value) });
    setSaving(false);
    if (ok) onClose();
  };

  return (
    <form className="space-y-2 py-1" onSubmit={(e) => void submit(e)}>
      <div className="flex gap-2">
        <Input
          autoFocus
          className="h-7 min-w-0 flex-1 font-mono text-caption"
          aria-label={t(($) => $.metadata.key)}
          aria-invalid={invalidKey}
          placeholder={t(($) => $.metadata.key)}
          value={key}
          onChange={(e) => setKey(e.target.value)}
        />
        <Input
          className="h-7 min-w-0 flex-1 text-caption"
          aria-label={t(($) => $.metadata.value)}
          placeholder={t(($) => $.metadata.value)}
          value={value}
          onChange={(e) => setValue(e.target.value)}
        />
      </div>
      {invalidKey && <p className="text-caption text-destructive">{t(($) => $.metadata.key_hint)}</p>}
      <div className="flex justify-end gap-2">
        <Button type="button" size="sm" variant="ghost" onClick={onClose}>
          {t(($) => $.cancel)}
        </Button>
        <Button
          type="submit"
          size="sm"
          disabled={saving || value.trim() === "" || !isValidMetadataKey(name)}
        >
          {t(($) => $.save)}
        </Button>
      </div>
    </form>
  );
}
