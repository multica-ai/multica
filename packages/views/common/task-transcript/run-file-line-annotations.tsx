"use client";

import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { toast } from "sonner";
import { isImeComposing } from "@multica/core/utils";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import {
  MAX_ANNOTATION_QUOTE_LENGTH,
  MAX_REPLY_ANNOTATIONS,
  sameAnnotationSource,
  type ReplyAnnotation,
} from "@multica/core/drafts/reply-annotation";
import type { RunFileChange } from "@multica/core/agents/file-changes";
import { useT } from "../../i18n";
import type { ContentEditorRef } from "../../editor";
import { DiffCommentForm, DiffThreadRow, PendingCommentCard, useDiffLineRef } from "./diff-comment-thread";
import type { DiffLineSelection, DiffLineDecoration } from "../split-diff/github-split-diff";
import {
  diffLineSlots,
  diffRangeAnchor,
  findDiffRange,
  resolveDiffRange,
  type DiffLayout,
  type DiffLineRange,
  type DiffLineSlot,
} from "../split-diff/diff-line-selection";
import type { DiffViewItem } from "../split-diff/split-diff-model";
import { useRunAnnotations, type RunAnnotationsValue } from "./run-diff-annotations";

/** The draft's notes on this file of this run's collection. */
export function fileAnnotationsOf(
  value: RunAnnotationsValue | null,
  collectionId: string | null,
  fileId: string,
): ReplyAnnotation[] {
  if (!value || !collectionId) return [];
  return value.annotations.filter((annotation) =>
    annotation.diff?.taskId === value.target.taskId &&
    annotation.diff.collectionId === collectionId &&
    annotation.diff.fileId === fileId,
  ) as ReplyAnnotation[];
}

/**
 * Whether a note's lines can still be shown: the same file in the same
 * collection, with the capture-time digest it was written against.
 */
export function diffSourceUnchanged(annotation: ReplyAnnotation, file: RunFileChange | undefined, collectionId: string | null): boolean {
  const anchor = annotation.diff;
  return !!anchor && !!file && anchor.collectionId === collectionId && anchor.fileId === file.id &&
    anchor.bodySha256 === (file.bodySha256 ?? "");
}

interface Placed {
  annotation: ReplyAnnotation;
  number: number;
  lines: DiffLineSlot[];
}

interface ComposerState {
  annotation: ReplyAnnotation;
  existing: boolean;
  lines: DiffLineSlot[];
}

/**
 * Line annotations for one file's mounted diff. Returns undefined when the
 * file cannot take notes, which leaves the renderer exactly as it was.
 */
export function useFileLineAnnotations({
  enabled: allowed,
  visible = true,
  file,
  collectionId,
  rootLabel,
  items,
  mode,
}: {
  enabled: boolean;
  visible?: boolean;
  file: RunFileChange;
  collectionId: string | null;
  rootLabel: string;
  items: DiffViewItem[];
  mode: DiffLayout;
}): DiffLineSelection | undefined {
  const value = useRunAnnotations();
  const { t } = useT("issues");
  const lineRef = useDiffLineRef();
  const editorRef = useRef<ContentEditorRef>(null);
  const composerRef = useRef<HTMLDivElement>(null);
  const closeRef = useRef<() => void>(() => {});
  const [range, setRange] = useState<DiffLineRange | null>(null);
  const [composer, setComposer] = useState<ComposerState | null>(null);
  const [focusRequest, setFocusRequest] = useState<{ key: string; seq: number } | null>(null);
  const slots = useMemo(() => diffLineSlots(items, mode), [items, mode]);
  const enabled = allowed && !!value && !!collectionId;

  const placed = useMemo<Placed[]>(() => {
    if (!value) return [];
    return fileAnnotationsOf(value, collectionId, file.id).flatMap((annotation) => {
      if (!diffSourceUnchanged(annotation, file, collectionId)) return [];
      const lines = findDiffRange(slots, annotation.diff!);
      return lines ? [{ annotation, lines, number: value.annotations.indexOf(annotation) + 1 }] : [];
    });
  }, [value, collectionId, file, slots]);

  const returnFocus = (lines: readonly DiffLineSlot[]) => {
    const first = lines[0];
    if (first) setFocusRequest((current) => ({ key: first.key, seq: (current?.seq ?? 0) + 1 }));
  };
  const close = () => {
    const lines = composer?.lines ?? [];
    setComposer(null);
    setRange(null);
    returnFocus(lines);
  };
  closeRef.current = close;
  const openExisting = (entry: Placed) => {
    setRange(null);
    setComposer({ annotation: entry.annotation, existing: true, lines: entry.lines });
  };

  // A saved note that leaves the draft was sent (from this form, the bar, or a
  // toast's Retry) or removed elsewhere: its open form has nothing left to edit.
  const draftAnnotations = value?.annotations;
  useEffect(() => {
    if (!composer?.existing || !draftAnnotations) return;
    if (!draftAnnotations.some((a) => a.id === composer.annotation.id)) closeRef.current();
  }, [draftAnnotations, composer]);

  // The bar's list asks for a note by id: open it here when it is this file's.
  const editRequest = value?.editRequest;
  const handledEditSeqRef = useRef<number | null>(null);
  useEffect(() => {
    if (!visible || !editRequest || handledEditSeqRef.current === editRequest.seq) return;
    const entry = placed.find((candidate) => candidate.annotation.id === editRequest.id);
    if (!entry) return;
    handledEditSeqRef.current = editRequest.seq;
    setComposer({ annotation: entry.annotation, existing: true, lines: entry.lines });
  }, [editRequest, placed, visible]);
  const annotationFocusRequest = value?.focusRequest;
  const handledFocusSeqRef = useRef<number | null>(null);
  useEffect(() => {
    if (!visible || !annotationFocusRequest || handledFocusSeqRef.current === annotationFocusRequest.seq) return;
    const entry = placed.find((candidate) => candidate.annotation.id === annotationFocusRequest.id);
    if (!entry) return;
    handledFocusSeqRef.current = annotationFocusRequest.seq;
    returnFocus(entry.lines);
  }, [annotationFocusRequest, placed, visible]);
  // Let the recipient preview see the note being written, as the reply box does.
  const setPendingNote = value?.setPendingNote;
  const pendingNote = composer && !composer.existing ? composer.annotation : null;
  useEffect(() => {
    if (!setPendingNote) return;
    setPendingNote(pendingNote);
    return () => setPendingNote(null);
  }, [setPendingNote, pendingNote]);
  const composerId = composer?.annotation.id;
  useEffect(() => {
    if (!composerId) return;
    composerRef.current?.scrollIntoView?.({ block: "nearest" });
    editorRef.current?.focus();
  }, [composerId]);
  // Esc in the composer cancels the note, never the dialog around it: the
  // dialog dismisses from a document listener, so take the key first.
  const composerOpen = !!composer;
  const registerComposerDismiss = value?.registerComposerDismiss;
  useEffect(() => {
    if (!composerOpen || !registerComposerDismiss) return;
    return registerComposerDismiss(() => closeRef.current());
  }, [composerOpen, registerComposerDismiss]);
  useEffect(() => {
    if (!composerOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || isImeComposing(event)) return;
      // Focus may sit in the note, or still on the line or marker that opened it.
      const card = composerRef.current?.closest("article") ?? composerRef.current;
      if (!(event.target instanceof Node) || !card?.contains(event.target)) return;
      event.stopPropagation();
      event.preventDefault();
      closeRef.current();
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [composerOpen]);

  if (!enabled || !value) return undefined;
  const { target } = value;

  // Annotated lines keep only the brand edge; the note itself is a card below.
  const decorations = new Map<string, DiffLineDecoration>();
  for (const entry of placed) {
    for (const line of entry.lines) decorations.set(line.key, { annotated: true });
  }

  const commit = (next: DiffLineRange) => {
    const lines = resolveDiffRange(slots, mode, next);
    const anchor = diffRangeAnchor(lines);
    if (!anchor) return;
    if (anchor.quote.length > MAX_ANNOTATION_QUOTE_LENGTH) {
      toast.error(t(($) => $.reply.annotations.quote_limit, { count: MAX_ANNOTATION_QUOTE_LENGTH }));
      return;
    }
    const annotation: ReplyAnnotation = {
      id: crypto.randomUUID(),
      sourceCommentId: target.replyCommentId ?? `run:${target.taskId}`,
      sourceActorName: target.agentName,
      quote: anchor.quote,
      note: "",
      start: anchor.start.line,
      prefix: "",
      suffix: "",
      diff: {
        taskId: target.taskId,
        collectionId: collectionId!,
        fileId: file.id,
        path: file.path,
        ...(value.multiRoot ? { rootLabel } : {}),
        start: anchor.start,
        end: anchor.end,
        ...(anchor.before ? { before: anchor.before } : {}),
        ...(anchor.after ? { after: anchor.after } : {}),
        bodySha256: file.bodySha256 ?? "",
      },
    };
    const existing = placed.find((entry) => sameAnnotationSource(entry.annotation, annotation));
    if (existing) {
      openExisting(existing);
      return;
    }
    setComposer({ annotation, existing: false, lines });
  };

  const lastLine = composer?.lines[composer.lines.length - 1];
  const numberOf = (id: string) => value.annotations.findIndex((a) => a.id === id) + 1;
  const deleteNote = (entry: { annotation: ReplyAnnotation; lines: readonly DiffLineSlot[] }) => {
    useCommentDraftStore.getState().removeAnnotation(target.draftKey, entry.annotation.id);
    returnFocus(entry.lines);
  };
  const renderAfterItem = (itemIndex: number): ReactNode => {
    const cards = placed.filter((entry) =>
      entry.lines[entry.lines.length - 1]?.itemIndex === itemIndex && entry.annotation.id !== composer?.annotation.id);
    const showComposer = composer && lastLine?.itemIndex === itemIndex;
    if (!cards.length && !showComposer) return null;
    return (
      <>
        {cards.map((entry) => (
          <DiffThreadRow key={entry.annotation.id} layout={mode} side={entry.lines[entry.lines.length - 1]!.side}>
            <PendingCommentCard
              annotation={entry.annotation}
              number={entry.number}
              lines={lineRef(entry.annotation.diff!)}
              viewerId={target.viewerId}
              onEdit={() => openExisting(entry)}
              onDelete={() => deleteNote(entry)}
            />
          </DiffThreadRow>
        ))}
        {showComposer ? (
          <DiffThreadRow layout={mode} side={lastLine!.side}>
            <div ref={composerRef}>
              <DiffCommentForm
                key={composer.annotation.id}
                issueId={target.issueId}
                owner={target.draftKey}
                annotation={composer.annotation}
                existing={composer.existing}
                number={composer.existing ? numberOf(composer.annotation.id) : value.annotations.length + 1}
                heading={lineRef(composer.annotation.diff!, true)}
                lines={lineRef(composer.annotation.diff!)}
                viewerId={target.viewerId}
                editorRef={editorRef}
                controls={value.send.controls}
                canSave={composer.existing || value.annotations.length < MAX_REPLY_ANNOTATIONS}
                onChange={(note) => setComposer((current) => current && { ...current, annotation: { ...current.annotation, note } })}
                onSave={(note, dismiss) => {
                  const store = useCommentDraftStore.getState();
                  const id = composer.existing
                    ? composer.annotation.id
                    : store.addAnnotation(target.draftKey, { ...composer.annotation, note });
                  if (!id) return false;
                  store.updateAnnotation(target.draftKey, id, note);
                  if (dismiss) close();
                  else setComposer((current) => current && { ...current, existing: true, annotation: { ...current.annotation, id, note } });
                  return true;
                }}
                onDelete={() => {
                  useCommentDraftStore.getState().removeAnnotation(target.draftKey, composer.annotation.id);
                  close();
                }}
                onCancel={close}
              />
            </div>
          </DiffThreadRow>
        ) : null}
      </>
    );
  };

  return {
    textSelection: !composer,
    range,
    onRangeChange: setRange,
    onCommit: commit,
    onCancel: () => {
      if (composer) close();
    },
    lineLabel: (side, line) => side === "after"
      ? t(($) => $.reply.annotations.line_label_after, { line })
      : t(($) => $.reply.annotations.line_label_before, { line }),
    disabledReason: value.atLimit
      ? t(($) => $.reply.annotations.count_limit, { count: MAX_REPLY_ANNOTATIONS })
      : undefined,
    decorations,
    renderAfterItem,
    focusRequest,
  };
}
