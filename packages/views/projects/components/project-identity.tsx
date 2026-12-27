import { useImperativeHandle, useRef, useState, type Ref } from "react";
import type { Project, UpdateProjectRequest } from "@multica/core/types";
import { isImeComposing } from "@multica/core/utils";
import { EmojiPicker } from "@multica/ui/components/common/emoji-picker";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useSaveOnLeave } from "../../common/use-save-on-leave";
import { useT } from "../../i18n";
import { ProjectIcon } from "./project-icon";

export interface ProjectIdentityHandle {
  rename: () => void;
  changeIcon: () => void;
}

// Only the member workbench mounts this control. Guests use the read-only detail page.
export function ProjectIdentity({ project, compact = false, onUpdate, ref }: {
  project: Pick<Project, "title" | "icon">;
  compact?: boolean;
  onUpdate: (change: UpdateProjectRequest) => void;
  ref?: Ref<ProjectIdentityHandle>;
}) {
  const { t } = useT("projects");
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<string | null>(null);
  const input = useRef<HTMLInputElement | HTMLTextAreaElement>(null);
  const base = useRef(project.title);
  const composing = useRef(false);
  const cancel = useRef(false);
  const icon = t(($) => $.detail.icon_tooltip);
  const rename = t(($) => $.detail.rename_action);
  const hint = t(($) => $.detail.identity_hint);

  useImperativeHandle(ref, () => ({
    rename: () => {
      input.current?.focus();
      input.current?.select();
    },
    changeIcon: () => setOpen(true),
  }), []);
  useSaveOnLeave(() => input.current?.blur());

  function finish(value: string) {
    setDraft(null);
    const title = value.trim();
    if (!cancel.current && title && title !== base.current && title !== project.title) {
      onUpdate({ title });
    }
  }

  // Keep the native control mounted so clicks, drag selection and touch caret
  // placement work without measuring text or replaying pointer events.
  type Field = HTMLInputElement | HTMLTextAreaElement;
  const field = {
    ref: (node: Field | null) => { input.current = node; },
    "aria-label": rename,
    value: draft ?? project.title,
    className: cn(
      "col-start-1 row-start-1 w-full min-w-0 rounded-sm bg-transparent text-left text-foreground outline-none hover:bg-surface-hover focus:bg-surface focus:ring-1 focus:ring-ring",
      compact && "h-7 px-1 text-label font-medium [&:not(:focus)]:truncate",
      compact && "@max-[410px]/project-header:focus:absolute @max-[410px]/project-header:focus:right-0 @max-[410px]/project-header:focus:w-[calc(100%+8px)] @max-[410px]/project-header:max-[901px]:focus:w-[calc(100%+40px)]",
      !compact &&
        "resize-none overflow-hidden px-1 text-title font-semibold tracking-tight [overflow-wrap:anywhere]",
    ),
    onFocus: (event: React.FocusEvent<Field>) => {
      base.current = project.title;
      cancel.current = false;
      composing.current = false;
      setDraft(project.title);
      if (event.currentTarget.matches(":focus-visible") && !event.currentTarget.matches(":active")) {
        event.currentTarget.select();
      }
    },
    onChange: (event: React.ChangeEvent<Field>) => setDraft(event.target.value.replace(/[\r\n]+/g, " ")),
    onCompositionStart: () => { composing.current = true; },
    onCompositionEnd: (event: React.CompositionEvent<Field>) => {
      composing.current = false;
      if (document.activeElement !== event.currentTarget) finish(event.currentTarget.value);
    },
    onBlur: (event: React.FocusEvent<Field>) => {
      if (!composing.current) finish(event.currentTarget.value);
      else {
        // A browser may deliver compositionend just after blur. Never save partial input.
        setTimeout(() => { if (composing.current) setDraft(null); }, 0);
      }
    },
    onKeyDown: (event: React.KeyboardEvent<Field>) => {
      if (isImeComposing(event) || composing.current) return;
      if (event.key !== "Enter" && event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      cancel.current = event.key === "Escape";
      event.currentTarget.blur();
    },
  };

  return (
    <div className={cn("flex min-w-0 gap-1", compact ? "items-center" : "flex-1 items-start")}>
      <Popover open={open} onOpenChange={setOpen}>
        <TooltipHint label={<>{icon}<br />{hint}</>}>
          <PopoverTrigger render={
            <button type="button" data-project-icon="" aria-label={icon}
              className="-ml-1 flex h-7 shrink-0 cursor-pointer items-center rounded-md px-1 text-muted-foreground hover:bg-surface-hover focus-visible:ring-1 focus-visible:ring-ring">
              <ProjectIcon project={project} size={compact ? "md" : "lg"} />
            </button>
          } />
        </TooltipHint>
        <PopoverContent align="start" className="max-h-[var(--available-height)] w-auto max-w-[var(--available-width)] overflow-auto p-0">
          <EmojiPicker onSelect={(emoji) => {
            setOpen(false);
            if (emoji !== project.icon) onUpdate({ icon: emoji });
          }} />
        </PopoverContent>
      </Popover>
      <div className={cn("grid min-w-0 grid-cols-[minmax(0,1fr)]", compact ? "h-7 focus-within:min-w-22 @max-[410px]/project-header:focus-within:min-w-0 @max-[700px]/workbench:focus-within:min-w-[30cqw]" : "flex-1")}>
        {/* The header keeps its saved width during typing. Only the overview grows with the draft. */}
        <span aria-hidden="true" className={cn(
          "invisible col-start-1 row-start-1 px-1",
          compact ? "min-w-22 truncate text-label font-medium max-md:text-base" : "whitespace-pre-wrap text-title font-semibold tracking-tight [overflow-wrap:anywhere]",
        )}>{compact ? project.title : draft ?? project.title}</span>
        <Tooltip disabled={draft !== null}>
          <TooltipTrigger render={compact ? <input size={1} {...field} /> : <textarea rows={1} {...field} />} />
          <TooltipContent side="bottom">
            {compact && <>{project.title}<br /></>}
            {rename}<br />{hint}
          </TooltipContent>
        </Tooltip>
      </div>
    </div>
  );
}
