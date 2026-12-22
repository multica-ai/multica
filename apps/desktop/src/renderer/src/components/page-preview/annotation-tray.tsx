import { useRef, useState } from "react";
import { useT } from "@multica/views/i18n";
import { MessageSquare, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import type { PageAnnotation } from "@shared/element-grab/grab-types";
import { useAnnotationStore } from "@/stores/annotation-store";
import { NoteEditor } from "./note-editor";

/** Match the text-annotation entry point and list; all controls stay in the host. */
export function AnnotationTray({ annotations, disabled = false }: { annotations: PageAnnotation[]; disabled?: boolean }) {
  const { t } = useT("layout");
  const { t: issuesT } = useT("issues");
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState<string | null>(null);
  const editingRef = useRef<string | null>(null);
  const edit = (id: string | null) => {
    editingRef.current = id;
    setEditing(id);
  };
  const selected = annotations.find((a) => a.id === editing);
  const label = issuesT(($) => $.reply.annotations.count, { count: annotations.length });
  return <div data-slot="page-annotations" className="shrink-0 px-3 py-1">
    <Popover open={open} onOpenChange={(next, details) => {
      // Replacing a hovered row can move the popup out from under the pointer.
      // Ignore delayed hover/focus dismissal once the user has entered editing.
      if (!next && editingRef.current && (details.reason === "trigger-hover" || details.reason === "focus-out")) {
        details.cancel();
        return;
      }
      setOpen(next);
      if (!next) edit(null);
    }}>
      <PopoverTrigger openOnHover={!selected} delay={150} closeDelay={200} render={<Button variant="outline" size="sm" />}>
        <MessageSquare />{label}
      </PopoverTrigger>
      <PopoverContent side="top" align="start" aria-label={label} initialFocus={false}
        className={selected ? "w-96 max-w-[calc(100vw-16px)] p-0" : "w-80 max-w-[calc(100vw-16px)]"}
        onClick={(event) => event.stopPropagation()}>
        {selected ? <>
          <NoteEditor key={selected.id} initialNote={selected.note || ""} disabled={disabled}
            onCancel={() => edit(null)}
            onSave={(note) => { useAnnotationStore.getState().updateNote(selected.id, note); edit(null); }}
            onRemove={() => { useAnnotationStore.getState().remove(selected.id); edit(null); }} />
          {selected.screenshotStatus === "failed" && <Button variant="ghost" size="sm" disabled={disabled}
            onClick={() => void useAnnotationStore.getState().retry(selected.id)}>{t(($) => $.preview.screenshot_retry)}</Button>}
        </> : <div className="flex max-h-64 flex-col gap-2 overflow-y-auto">
          {annotations.map((a, index) => <div key={a.id} className="flex items-start gap-1">
            <span aria-hidden="true" className="mt-1 flex size-6 shrink-0 items-center justify-center rounded-md bg-muted text-caption tabular-nums">{index + 1}</span>
            <button type="button" disabled={disabled}
              aria-label={issuesT(($) => $.reply.annotations.edit, { number: index + 1 })}
              className="min-w-0 flex-1 rounded-sm p-1 text-left text-body hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
              onClick={() => edit(a.id)}>
              <blockquote className="truncate border-l-2 border-border pl-2 text-muted-foreground">{a.payload.target.selector?.split(" > ").at(-1) || `<${a.payload.target.tagName}>`}</blockquote>
              {a.note && <p className="mt-1 whitespace-pre-wrap break-words">{a.note}</p>}
              {a.screenshotStatus && <p className="mt-1 text-caption text-muted-foreground">{t(($) => a.screenshotStatus === "uploading" ? $.preview.screenshot_uploading : $.preview.screenshot_retry)}</p>}
            </button>
            <IconButton variant="ghost" size="icon-sm" disabled={disabled}
              label={issuesT(($) => $.reply.annotations.remove, { number: index + 1 })}
              onClick={() => useAnnotationStore.getState().remove(a.id)}><X /></IconButton>
          </div>)}
        </div>}
      </PopoverContent>
    </Popover>
  </div>;
}
