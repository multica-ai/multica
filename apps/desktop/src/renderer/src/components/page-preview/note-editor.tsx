import { useState } from "react";
import { useT } from "@multica/views/i18n";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { CornerDownLeft, Trash2, X } from "@multica/ui/icons";
import { isImeComposing } from "@multica/core/utils";

/** Host-owned controls: no input markup or React state is injected into the guest. */
export function NoteEditor({ initialNote, onSave, onCancel, onRemove, disabled = false }: {
  initialNote: string;
  onSave: (note: string) => void;
  onCancel: () => void;
  onRemove?: () => void;
  disabled?: boolean;
}) {
  const { t } = useT("layout");
  const [note, setNote] = useState(initialNote);
  const save = () => { if (note.trim() && !disabled) onSave(note.trim()); };
  return <div role="dialog" aria-label={t(($) => $.preview.note_label)}
    className="bubble-menu flex w-96 max-w-full flex-col gap-1 focus-within:outline-1 focus-within:outline-ring"
    onKeyDown={(event) => {
      if (isImeComposing(event)) return;
      if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); onCancel(); }
    }}>
    <textarea autoFocus aria-label={t(($) => $.preview.note_label)} placeholder={t(($) => $.preview.note_label)}
      value={note} maxLength={4000} disabled={disabled} rows={2}
      className="min-h-8 max-h-32 w-full resize-none overflow-y-auto border-0 bg-transparent px-2 py-1.5 text-body text-foreground outline-none placeholder:text-muted-foreground"
      onChange={(event) => setNote(event.target.value)}
      onKeyDown={(event) => {
        if (isImeComposing(event)) return;
        if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); save(); }
      }} />
    <div className="flex w-full items-center gap-1 px-1 pb-1">
      {onRemove && <IconButton variant="ghost" size="icon-sm" disabled={disabled} onClick={onRemove}
        className="text-muted-foreground hover:text-destructive" label={t(($) => $.preview.remove)}><Trash2 /></IconButton>}
      <div className="min-w-0 flex-1" />
      <IconButton variant="ghost" size="icon-sm" onClick={onCancel} label={t(($) => $.preview.note_cancel)}><X /></IconButton>
      <Button size="sm" disabled={disabled || !note.trim()} onClick={save}>{t(($) => $.preview.note_save)}<CornerDownLeft className="size-3 opacity-60" /></Button>
    </div>
  </div>;
}
