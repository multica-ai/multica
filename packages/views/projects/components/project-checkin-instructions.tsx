"use client";

import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useUpdateProjectCheckinInstructions } from "@multica/core/projects/mutations";
import { projectCheckinOptions } from "@multica/core/projects/queries";
import type { ProjectCheckinStatus } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { PopoverTitle } from "@multica/ui/components/ui/popover";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { ChevronLeft, ChevronRight } from "@multica/ui/icons";
import { toast } from "sonner";
import { useT } from "../../i18n";

/** Mirrors ProjectCheckinInstructionsMax on the server. */
const MAX_LENGTH = 4000;

/** Names the page in the wakeup panel, so focus returns to its row. */
export const INSTRUCTIONS_PAGE = "instructions";

type Instructions = Pick<ProjectCheckinStatus, "instructions" | "default_instructions">;

/** What saving the text would store: "" for blank or for the default itself. */
function toStored(text: string, { default_instructions = "" }: Instructions) {
  const trimmed = text.trim();
  return trimmed === default_instructions ? "" : trimmed;
}

function isUnsaved(draft: string | undefined, saved: Instructions): draft is string {
  return draft !== undefined && toStored(draft, saved) !== (saved.instructions ?? "");
}

export function CheckinInstructionsRow({ saved, draft, onOpen }: {
  /** Undefined until the server has answered. */
  saved: Instructions | undefined;
  draft: string | undefined;
  onOpen: () => void;
}) {
  const { t } = useT("projects");
  // A server that cannot change the instructions does not send a default.
  if (saved && !saved.default_instructions) return null;
  return (
    <Button
      variant="ghost"
      size="sm"
      data-panel-page={INSTRUCTIONS_PAGE}
      disabled={!saved}
      onClick={onOpen}
      className="-mx-2 mt-2 w-[calc(100%+1rem)] justify-start gap-2 border-0 px-2 text-label font-normal"
    >
      <span className="truncate text-foreground">{t(($) => $.wakeup.instructions.title)}</span>
      <span className="ml-auto shrink-0 text-caption text-muted-foreground">
        {saved && (isUnsaved(draft, saved)
          ? t(($) => $.wakeup.instructions.unsaved)
          : saved.instructions
            ? t(($) => $.wakeup.instructions.custom)
            : t(($) => $.wakeup.instructions.default))}
      </span>
      <ChevronRight aria-hidden className="size-3.5 shrink-0 text-faint-foreground" />
    </Button>
  );
}

export function CheckinInstructionsPage({ projectId, leadId, sessionId, draft, onDraftChange, onBack, startFresh }: {
  startFresh?: boolean;
  projectId: string;
  leadId: string | null | undefined;
  sessionId: string;
  draft: string | undefined;
  onDraftChange: (draft: string | undefined) => void;
  onBack: () => void;
}) {
  const { t } = useT("projects");
  const wsId = useWorkspaceId();
  const { data } = useQuery(projectCheckinOptions(wsId, projectId, sessionId));
  // A legacy instruction belongs to its private chat. The first public edit
  // starts from the default, even when the editor owns the old room.
  const saved: Instructions = startFresh
    ? { instructions: "", default_instructions: data?.default_instructions }
    : data ?? {};
  const save = useUpdateProjectCheckinInstructions(projectId, sessionId, leadId);
  const title = t(($) => $.wakeup.instructions.title);
  const defaultText = saved.default_instructions ?? "";
  const text = draft ?? (saved.instructions || defaultText);
  const unsaved = isUnsaved(draft, saved);

  return (
    <>
      <div className="flex min-h-10 items-center justify-between gap-2 border-b border-surface-border px-3">
        <Button size="xs" variant="ghost" className="-ml-2 gap-1 px-1.5 font-normal text-muted-foreground" onClick={onBack}>
          <ChevronLeft aria-hidden className="size-3.5" />
          {t(($) => $.wakeup.title)}
        </Button>
        <PopoverTitle className="text-right text-caption font-normal text-muted-foreground">{title}</PopoverTitle>
      </div>
      <section className="p-4">
        <Textarea
          aria-label={title}
          // Only used where the field cannot size itself to its content.
          rows={12}
          maxLength={MAX_LENGTH}
          disabled={save.isPending}
          placeholder={defaultText}
          value={text}
          onChange={(e) => onDraftChange(e.target.value)}
          className="max-h-100 resize-none text-label leading-relaxed md:text-label"
        />
        <p className="mt-2 text-pretty text-caption leading-relaxed text-muted-foreground">
          {t(($) => $.wakeup.instructions.note)}
        </p>
        <div className="mt-3 flex items-center justify-between gap-2">
          <Button
            variant="ghost"
            size="sm"
            className="-ml-2 px-2 text-caption font-normal text-muted-foreground"
            disabled={save.isPending || text.trim() === defaultText}
            onClick={() => onDraftChange(defaultText)}
          >
            {t(($) => $.wakeup.instructions.restore)}
          </Button>
          <Button
            size="sm"
            className="px-3 text-caption"
            disabled={save.isPending || !unsaved}
            onClick={() => {
              void save.mutateAsync(toStored(text, saved) || null).then(
                () => {
                  onDraftChange(undefined);
                  onBack();
                },
                () => toast.error(t(($) => $.wakeup.update_failed)),
              );
            }}
          >
            {t(($) => $.wakeup.instructions.save)}
          </Button>
        </div>
      </section>
    </>
  );
}
