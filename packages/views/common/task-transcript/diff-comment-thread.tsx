"use client";

import { useRef, useState, type ReactNode, type RefObject } from "react";
import { MoreHorizontal } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { ActorAvatar } from "@multica/ui/components/common/actor-avatar";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import { createShortcutChord } from "@multica/core/shortcuts";
import { useActorName } from "@multica/core/workspace/hooks";
import { MAX_REPLY_ANNOTATIONS, type DiffAnnotationAnchor, type ReplyAnnotation } from "@multica/core/drafts/reply-annotation";
import { ContentEditor, ReadonlyContent, type ContentEditorRef } from "../../editor";
import { EditorOverlayOwnerContext } from "../../editor/overlay-owner";
import { ShortcutKeycaps } from "../shortcut-keycaps";
import type { AnnotationSendControls } from "../../issues/components/annotation-composer";
import { useT } from "../../i18n";
import type { DiffLayout, DiffLineSide } from "../split-diff/diff-line-selection";

const ENTER = createShortcutChord("Enter");
const SEND = createShortcutChord("Enter", { primary: true });

/** `+12`, `−3`: a line as a diff names it, after or before the change. */
function signed(side: DiffLineSide, line: number): string {
  return `${side === "after" ? "+" : "−"}${line}`;
}

/** First and last line of a range in diff notation, or one line when they match. */
export function diffRangeEnds(anchor: Pick<DiffAnnotationAnchor, "before" | "after">): { start: string; end: string } {
  const start = anchor.before ? signed("before", anchor.before[0]) : signed("after", anchor.after![0]);
  const end = anchor.after ? signed("after", anchor.after[1]) : signed("before", anchor.before![1]);
  return { start, end };
}

/** "line +12" / "lines +9 to +11" for a card header. */
export function useDiffLineRef() {
  const { t } = useT("issues");
  return (anchor: Pick<DiffAnnotationAnchor, "before" | "after">, heading = false) => {
    const { start, end } = diffRangeEnds(anchor);
    if (start === end) {
      return heading
        ? t(($) => $.reply.annotations.comment_on_line, { line: start })
        : t(($) => $.reply.annotations.card_line, { line: start });
    }
    return heading
      ? t(($) => $.reply.annotations.comment_on_lines, { start, end })
      : t(($) => $.reply.annotations.card_lines, { start, end });
  };
}

/**
 * A thread row under a range's last line, GitHub-style: in split view the
 * card sits in the commented side's column and the other column stays empty;
 * in unified view it spans the code column, after the line-number gutter.
 */
export function DiffThreadRow({ layout, side, children }: { layout: DiffLayout; side: DiffLineSide; children: ReactNode }) {
  if (layout === "split") {
    const card = <div className="min-w-0 p-2">{children}</div>;
    const empty = <div aria-hidden className="bg-muted/30" />;
    return (
      <div data-diff-thread-row="" className="grid grid-cols-2 border-b">
        {side === "before" ? <>{card}{empty}</> : <>{empty}<div className="min-w-0 border-l p-2">{children}</div></>}
      </div>
    );
  }
  return (
    <div data-diff-thread-row="" className="border-b py-2 pr-2 pl-12">
      {children}
    </div>
  );
}

/** Header of a saved note: avatar · You · Pending · #n · lines, with an optional menu. */
function PendingHeader({ viewerId, number, lines, menu }: { viewerId?: string; number: number; lines: string; menu?: ReactNode }) {
  const { t } = useT("issues");
  const { getActorName, getActorInitials, getActorAvatarUrl } = useActorName();
  const name = viewerId ? getActorName("member", viewerId) : t(($) => $.reply.annotations.you);
  return (
    <div className="flex min-h-9 items-center gap-2 border-b bg-muted/50 px-3 py-1.5">
      <ActorAvatar
        size="sm"
        name={name}
        initials={viewerId ? getActorInitials("member", viewerId) : name.slice(0, 1)}
        avatarUrl={viewerId ? getActorAvatarUrl("member", viewerId) : null}
      />
      <span className="text-caption font-medium">{t(($) => $.reply.annotations.you)}</span>
      <span className="rounded-full border border-warning/60 px-1.5 text-micro text-warning">
        {t(($) => $.reply.annotations.pending)}
      </span>
      <span className="text-micro text-muted-foreground tabular-nums">#{number}</span>
      <span className="min-w-0 truncate font-mono text-micro text-muted-foreground">{lines}</span>
      {menu ? <div className="ml-auto">{menu}</div> : null}
    </div>
  );
}

/** A saved note, as a GitHub "Pending" review comment. */
export function PendingCommentCard({
  annotation,
  number,
  lines,
  viewerId,
  onEdit,
  onDelete,
}: {
  annotation: ReplyAnnotation;
  number: number;
  lines: string;
  viewerId?: string;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const { t } = useT("issues");
  return (
    <div data-testid="run-diff-annotation-card" className="overflow-hidden rounded-lg border bg-surface">
      <PendingHeader
        viewerId={viewerId}
        number={number}
        lines={lines}
        menu={
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <IconButton
                  variant="ghost"
                  size="icon-sm"
                  label={t(($) => $.reply.annotations.menu_label, { number })}
                  className="text-muted-foreground"
                />
              }
            >
              <MoreHorizontal className="size-3.5" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-36">
              <DropdownMenuItem onClick={onEdit}>{t(($) => $.reply.annotations.edit_short)}</DropdownMenuItem>
              <DropdownMenuItem variant="destructive" onClick={onDelete}>
                {t(($) => $.reply.annotations.delete)}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        }
      />
      <ReadonlyContent className="px-3 py-2 text-body" content={annotation.note} />
    </div>
  );
}

/**
 * The comment form under a range: a bordered card with a header naming the
 * lines (and the reply's recipients), a full-width editor, and text buttons.
 * Editing a saved note swaps the header for the note's own and the footer
 * for Delete · Cancel · Save.
 */
export function DiffCommentForm({
  issueId,
  owner,
  annotation,
  existing,
  number,
  heading,
  lines,
  viewerId,
  editorRef,
  controls,
  canSave,
  onChange,
  onSave,
  onDelete,
  onCancel,
}: {
  issueId: string;
  owner: string;
  annotation: ReplyAnnotation;
  existing: boolean;
  number: number;
  /** "Comment on lines +9 to +11" */
  heading: string;
  /** "lines +9 to +11", for the saved note's header while editing */
  lines: string;
  viewerId?: string;
  editorRef: RefObject<ContentEditorRef | null>;
  controls: AnnotationSendControls;
  canSave: boolean;
  onChange: (note: string) => void;
  onSave: (note: string, close: boolean) => boolean;
  onDelete: () => void;
  onCancel: () => void;
}) {
  const { t } = useT("issues");
  const [initialNote] = useState(annotation.note);
  const [sending, setSending] = useState(false);
  const inFlight = useRef(false);
  const busy = sending || controls.submitting;
  const hasNote = !!annotation.note.trim();
  const others = controls.annotations.filter((a) => a.id !== annotation.id && a.note.trim()).length;
  const sendAll = others > 0 || !!controls.draftContent.trim();
  const readNote = () => {
    // Cancel an armed debounce so a late update cannot rewrite the note after it is saved.
    editorRef.current?.flushPendingUpdate?.();
    return editorRef.current?.getMarkdown() ?? "";
  };
  const save = () => {
    if (busy || !canSave) return;
    const note = readNote();
    if (note.trim()) onSave(note, true);
  };
  const send = async () => {
    if (busy || inFlight.current || !canSave || controls.targetMissing) return;
    const note = readNote();
    if (!note.trim()) return;
    inFlight.current = true;
    setSending(true);
    try {
      // Save first: the send path's failure and retry keep the note in the draft.
      if (onSave(note, false)) await controls.submit();
    } finally {
      inFlight.current = false;
      setSending(false);
    }
  };
  const withShortcut = (button: ReactNode, label: string, chord: typeof ENTER) => (
    <Tooltip>
      <TooltipTrigger render={button as React.ReactElement} />
      <TooltipContent className="flex items-center gap-1.5">
        {label}
        <ShortcutKeycaps shortcut={chord} decorative />
      </TooltipContent>
    </Tooltip>
  );

  return (
    <EditorOverlayOwnerContext.Provider value={owner}>
      <div data-testid="run-diff-annotation-composer" className="overflow-hidden rounded-lg border bg-surface" aria-busy={busy || undefined}>
        {existing ? (
          <PendingHeader viewerId={viewerId} number={number} lines={lines} />
        ) : (
          <div className="flex min-h-9 items-center gap-2 border-b bg-muted/50 px-3 py-1.5">
            <span className="shrink-0 text-caption font-medium">{heading}</span>
            <div className="ml-auto min-w-0 overflow-hidden">{controls.recipients}</div>
          </div>
        )}
        <div className="p-2">
          <div
            className={cn(
              "rounded-md border bg-background transition-colors focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/40",
              busy && "pointer-events-none opacity-60",
            )}
            inert={busy || undefined}
          >
            <ContentEditor
              ref={editorRef}
              defaultValue={initialNote}
              ariaLabel={t(($) => $.reply.annotations.note_label)}
              placeholder={t(($) => $.reply.annotations.leave_comment)}
              className="max-h-60 min-h-[5.5rem] overflow-y-auto px-2.5 py-2"
              currentIssueId={issueId}
              showBubbleMenu={false}
              debounceMs={100}
              flushPendingOnUnmount
              onUpdate={onChange}
              onEnter={save}
              onSubmit={existing ? save : send}
            />
          </div>
          {!canSave ? (
            <p className="px-1 pt-1.5 text-caption text-muted-foreground">
              {t(($) => $.reply.annotations.count_limit, { count: MAX_REPLY_ANNOTATIONS })}
            </p>
          ) : null}
          {controls.targetMissing ? (
            <p role="alert" className="px-1 pt-1.5 text-caption text-destructive">
              {t(($) => $.reply.annotations.target_deleted)}
            </p>
          ) : null}
          <div className="flex flex-wrap items-center justify-end gap-1.5 pt-2">
            {existing ? (
              <Button variant="ghost" size="sm" className="mr-auto text-destructive hover:text-destructive" disabled={busy} onClick={onDelete}>
                {t(($) => $.reply.annotations.delete)}
              </Button>
            ) : null}
            <Button variant="ghost" size="sm" disabled={busy} onClick={onCancel}>
              {t(($) => $.reply.annotations.cancel)}
            </Button>
            {existing ? (
              withShortcut(
                <Button size="sm" disabled={!hasNote || busy} onClick={save}>
                  {t(($) => $.reply.annotations.save_short)}
                </Button>,
                t(($) => $.reply.annotations.save),
                ENTER,
              )
            ) : (
              <>
                {withShortcut(
                  <Button
                    size="sm"
                    variant={controls.restart ? "destructive" : "outline"}
                    disabled={!hasNote || !canSave || busy || controls.uploading || !!controls.targetMissing}
                    aria-busy={busy || undefined}
                    onClick={() => void send()}
                  >
                    {controls.restart
                      ? t(($) => $.comment.restart_send)
                      : sendAll
                        ? t(($) => $.reply.annotations.send_all_count, { count: others + 1 })
                        : t(($) => $.reply.annotations.send)}
                  </Button>,
                  controls.restart
                    ? t(($) => $.comment.restart_send)
                    : t(($) => $.reply.annotations.send_all),
                  SEND,
                )}
                {withShortcut(
                  <Button size="sm" disabled={!hasNote || !canSave || busy} onClick={save}>
                    {t(($) => $.reply.annotations.confirm_add)}
                  </Button>,
                  t(($) => $.reply.annotations.confirm_add),
                  ENTER,
                )}
              </>
            )}
          </div>
        </div>
      </div>
    </EditorOverlayOwnerContext.Provider>
  );
}
