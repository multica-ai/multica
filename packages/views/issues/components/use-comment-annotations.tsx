"use client";

import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { AnimatePresence } from "motion/react";
import { MessageSquarePlus } from "@multica/ui/icons";
import { toast } from "sonner";
import { createSafeId, isImeComposing } from "@multica/core/utils";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { useCommentDraftStore, type CommentDraftKey } from "@multica/core/issues/stores";
import { MAX_ANNOTATION_QUOTE_LENGTH, MAX_REPLY_ANNOTATIONS, type ReplyAnnotation } from "@multica/core/drafts/reply-annotation";
import { useT } from "../../i18n";
import { annotationRange, captureCommentSelection, findAnnotationSource } from "./comment-annotation-selection";
import { CommentSelectionBubble } from "./comment-selection-bubble";
import { AnnotationComposer, type AnnotationSendControls } from "./annotation-composer";
import type { ContentEditorRef } from "../../editor/content-editor";

type CapturedSelection = NonNullable<ReturnType<typeof captureCommentSelection>>;
type SourceAnchor = { id: string; range: Range; root: HTMLElement };

function sameRange(a: Range, b: Range): boolean {
  return a.startContainer === b.startContainer &&
    a.startOffset === b.startOffset &&
    a.endContainer === b.endContainer &&
    a.endOffset === b.endOffset;
}

function nodeTouchesTrackedSource(node: Node, trackedIds: ReadonlySet<string>): boolean {
  if (!(node instanceof Element)) return false;
  if (node instanceof HTMLElement && node.dataset.commentContent && trackedIds.has(node.dataset.commentContent)) {
    return true;
  }
  for (const el of node.querySelectorAll<HTMLElement>("[data-comment-content]")) {
    if (el.dataset.commentContent && trackedIds.has(el.dataset.commentContent)) return true;
  }
  return false;
}

export function useCommentAnnotations({ issueId, draftKey, sources, enabled, onAdded, onOpen, onRevealCollapsed, editable = false, markerZIndex, questionId }: {
  issueId?: string;
  draftKey: CommentDraftKey;
  sources: { id: string; name: string; revision?: number }[];
  enabled: boolean;
  onAdded?: () => void;
  /** Editable descriptions use their existing toolbar to call addSelection. */
  editable?: boolean;
  onOpen?: () => void;
  /** Called before scrolling to an annotation inside a folded comment body. */
  onRevealCollapsed?: (sourceCommentId: string) => void;
  /** Markers must stack above a floating host such as the chat window. */
  markerZIndex?: number;
  /** The open question whose card holds these annotations and sends them with the answer. */
  questionId?: string;
}) {
  const { t } = useT("issues");
  const cardRef = useRef<HTMLDivElement | null>(null);
  // The source container may mount after this hook (chat lists render behind
  // a skeleton), so anchoring must re-run when it appears.
  const [card, setCard] = useState<HTMLDivElement | null>(null);
  const setCardRef = useCallback((node: HTMLDivElement | null) => {
    cardRef.current = node;
    setCard(node);
  }, []);
  const inputRef = useRef<ContentEditorRef>(null);
  const submittingRef = useRef<string | null>(null);
  const pendingFocusId = useRef<string | null>(null);
  const actionRef = useRef<HTMLButtonElement>(null);
  const [selection, setSelection] = useState<CapturedSelection | null>(null);
  const selectionRef = useRef(selection);
  selectionRef.current = selection;
  const [editor, setEditor] = useState<{ annotation: ReplyAnnotation; existing: boolean } | null>(null);
  const editorRef = useRef(editor);
  editorRef.current = editor;
  const editing = editor?.annotation;
  const editingExisting = editor?.existing === true;
  const editingRef = useRef(editing);
  editingRef.current = editing;
  const editingId = editing?.id;
  // Distinguishes an explicit dismiss/commit from an unexpected unmount
  // (Virtuoso scroll-out, tab switch), so an unmount flush from ContentEditor
  // never resurrects a dismissed note while still rescuing typed bytes.
  const dismissedRef = useRef(false);
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => { mountedRef.current = false; };
  }, []);
  const [error, setError] = useState(false);
  const [anchors, setAnchors] = useState<SourceAnchor[]>([]);
  const markerRanges = useMemo(() => {
    const groups = new Map<HTMLElement, Range[]>();
    for (const anchor of anchors) {
      const group = groups.get(anchor.root) ?? [];
      group.push(anchor.range); groups.set(anchor.root, group);
    }
    return groups;
  }, [anchors]);
  const annotations = useCommentDraftStore((s) => s.getAnnotations(draftKey));
  const pendingSourceCommentId = useCommentDraftStore((s) => s.drafts[draftKey]?.pendingAnnotation?.annotation.sourceCommentId ?? null);
  const annotationsRef = useRef(annotations);
  annotationsRef.current = annotations;
  const sourcesRef = useRef(sources);
  sourcesRef.current = sources;
  const onOpenRef = useRef(onOpen);
  onOpenRef.current = onOpen;
  const onRevealCollapsedRef = useRef(onRevealCollapsed);
  onRevealCollapsedRef.current = onRevealCollapsed;
  const onAddedRef = useRef(onAdded);
  onAddedRef.current = onAdded;
  const anchorKey = annotations.map((a) => a.id).join(",");
  const highlightName = `reply-annotation-${useId().replace(/[^a-zA-Z0-9-]/g, "")}`;

  const dismiss = useCallback((clearStored = true) => {
    dismissedRef.current = true;
    if (clearStored) useCommentDraftStore.getState().clearPendingAnnotation(draftKey);
    setSelection(null); setEditor(null); setError(false);
  }, [draftKey]);

  const close = (restoreFocus = false) => {
    if (submittingRef.current) return;
    if (restoreFocus && selection?.root.isConnected) {
      const target = editable ? selection.root.querySelector<HTMLElement>("[contenteditable=true]") ?? selection.root : selection.root;
      target.focus({ preventScroll: true });
    }
    dismiss();
  };
  // The note being written belongs to the card's answer, so using the card is
  // not a click outside that cancels it.
  const inQuestionCard = useCallback((target: EventTarget | null) => !!questionId && target instanceof Element &&
    target.closest("[data-open-question-id]")?.getAttribute("data-open-question-id") === questionId, [questionId]);
  /** Save the note being written, or close the popup when there is none. */
  const saveTypedNote = () => {
    if (submittingRef.current) return;
    const note = inputRef.current?.getMarkdown() ?? "";
    inputRef.current?.flushPendingUpdate?.();
    if (!note.trim() || confirmNote(note, false)) dismiss();
  };
  const saveTypedNoteRef = useRef(saveTypedNote);
  saveTypedNoteRef.current = saveTypedNote;
  const readSelection = useCallback(() => {
    if (!enabled || submittingRef.current || !cardRef.current) return null;
    const captured = captureCommentSelection(cardRef.current, window.getSelection(), editable);
    return captured && sourcesRef.current.some((source) => source.id === captured.sourceCommentId) ? captured : null;
  }, [enabled, editable]);
  const capture = (target?: Element) => {
    const captured = readSelection();
    if (!captured) return;
    // A drag through the last character can end on the padding around the source.
    if (target && !captured.root.contains(target) && !target.contains(captured.root)) return;
    if (editing && target && inQuestionCard(target)) saveTypedNote();
    dismissedRef.current = true;
    useCommentDraftStore.getState().clearPendingAnnotation(draftKey);
    setSelection(captured); setEditor(null); setError(false);
  };

  // A native text selection can finish outside the card. Listen only for
  // that gesture and let the card handle releases inside it as usual.
  const selectionDrag = useRef<AbortController | null>(null);
  useEffect(() => () => selectionDrag.current?.abort(), [card, draftKey, editable, enabled]);
  const trackSelectionDrag = (event: React.PointerEvent) => {
    if (editable || !enabled || event.button !== 0 || !(event.target instanceof Element) ||
      event.target.closest("button, [contenteditable=true]")) return;
    const source = event.target.closest("[data-comment-content]");
    const { currentTarget, pointerId } = event;
    if (!source || source.closest("[data-annotation-thread]") !== currentTarget) return;
    selectionDrag.current?.abort();
    const controller = new AbortController();
    selectionDrag.current = controller;
    const finish = (end: PointerEvent) => {
      if (end.pointerId !== pointerId) return;
      controller.abort();
      selectionDrag.current = null;
      if (end.type === "pointerup" && !end.composedPath().includes(currentTarget)) capture(source);
    };
    window.addEventListener("pointerup", finish, { capture: true, signal: controller.signal });
    window.addEventListener("pointercancel", finish, { capture: true, signal: controller.signal });
  };

  // Reset local popup state when switching targets or disabling, without
  // wiping persisted pending drafts so returning to the previous key can
  // recover them.
  const prevContextRef = useRef({ draftKey, enabled });
  useEffect(() => {
    const prev = prevContextRef.current;
    prevContextRef.current = { draftKey, enabled };
    if (prev.draftKey === draftKey && prev.enabled === enabled) return;
    setSelection(null); setEditor(null); setError(false); submittingRef.current = null;
  }, [draftKey, enabled]);

  // Dismiss on the next press, never on the click completing the opening drag.
  useEffect(() => {
    if (!selection) return;
    let active = true;
    const onPointerDown = (event: PointerEvent) => {
      if (submittingRef.current) return;
      if (event.target instanceof Element &&
        event.target.closest("[data-editor-overlay-owner]")?.getAttribute("data-editor-overlay-owner") === draftKey) return;
      if (editingRef.current && inQuestionCard(event.target)) return;
      dismiss();
    };
    // Save on click, not on press: the saved quote adds a row to the card, and
    // that must not move the button out from under the pointer.
    const onClick = (event: MouseEvent) => {
      if (editingRef.current && inQuestionCard(event.target)) saveTypedNoteRef.current();
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || isImeComposing(event) || submittingRef.current) return;
      // A nested menu owns its first Escape; its portal is outside this DOM tree.
      if (event.target instanceof Element &&
        event.target.closest("[data-editor-overlay-owner]")?.getAttribute("data-editor-overlay-owner") === draftKey &&
        !event.target.closest("[data-reply-annotation-overlay]")) return;
      if (selection.root.isConnected) {
        const target = editable ? selection.root.querySelector<HTMLElement>("[contenteditable=true]") ?? selection.root : selection.root;
        target.focus({ preventScroll: true });
      }
      dismiss();
    };
    const onFocusIn = (event: FocusEvent) => {
      if (submittingRef.current || (editingRef.current && inQuestionCard(event.target))) return;
      if (!(event.target instanceof Element) || selection.root.contains(event.target) ||
        event.target.closest("[data-editor-overlay-owner]")?.getAttribute("data-editor-overlay-owner") === draftKey) return;
      // Clipboard fallback briefly focuses a hidden textarea, then restores
      // the owned control synchronously. Only dismiss if focus stays outside.
      queueMicrotask(() => {
        if (!active || !mountedRef.current) return;
        const target = document.activeElement;
        if (submittingRef.current || selection.root.contains(target) ||
          target?.closest("[data-editor-overlay-owner]")?.getAttribute("data-editor-overlay-owner") === draftKey) return;
        dismiss();
      });
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("click", onClick, true);
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("focusin", onFocusIn);
    return () => {
      active = false;
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("click", onClick, true);
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("focusin", onFocusIn);
    };
  }, [selection, draftKey, editable, dismiss, inQuestionCard]);

  const focusNote = useCallback(() => {
    if (!editingId || pendingFocusId.current !== editingId) return;
    pendingFocusId.current = null;
    if (window.matchMedia("(pointer: fine)").matches) inputRef.current?.focus();
  }, [editingId]);

  useEffect(() => {
    if ((!anchorKey && !editingId && !pendingSourceCommentId) || !enabled) {
      setAnchors((current) => current.length ? [] : current);
      return;
    }
    if (!card) return;
    const canHighlight = typeof Highlight !== "undefined" && typeof CSS !== "undefined" && !!CSS.highlights;
    const update = () => {
      const next = annotationsRef.current.flatMap((a) => {
        const root = findAnnotationSource(card, a.sourceCommentId);
        const range = root && annotationRange(root, a, editable);
        return root && range ? [{ id: a.id, range, root }] : [];
      });
      setAnchors((current) => {
        if (!current.length && !next.length) return current;
        if (current.length === next.length && current.every((item, i) =>
          item.id === next[i]!.id && item.root === next[i]!.root && sameRange(item.range, next[i]!.range))) {
          return current;
        }
        return next;
      });
      // Restore an in-progress note that survived Virtuoso scroll-out or tab
      // switch without stealing focus or scrolling the page.
      if (!editingRef.current && !selectionRef.current) {
        const pending = useCommentDraftStore.getState().getPendingAnnotation(draftKey);
        if (pending) {
          if (pending.existing && !annotationsRef.current.some((a) => a.id === pending.annotation.id)) {
            useCommentDraftStore.getState().clearPendingAnnotation(draftKey);
          } else {
            const root = findAnnotationSource(card, pending.annotation.sourceCommentId);
            const range = root && annotationRange(root, pending.annotation, editable);
            if (root && range) {
              dismissedRef.current = false;
              setSelection({ ...pending.annotation, range, root });
              setEditor({ annotation: pending.annotation, existing: pending.existing });
              setError(false);
            }
          }
        }
      }
      // Expanding a resolved thread may remount the selected comment's body.
      // Keep the note editor attached to its saved quote, never a detached Range.
      setSelection((current) => {
        if (!current) return current;
        const reuseIfSame = (root: HTMLElement, range: Range) =>
          current.root === root && sameRange(current.range, range) ? current : { ...current, root, range };
        const saved = annotationsRef.current.find((a) => a.sourceCommentId === current.sourceCommentId &&
          a.start === current.start && a.quote === current.quote);
        const anchor = saved && next.find((a) => a.id === saved.id);
        if (anchor) return reuseIfSame(anchor.root, anchor.range);
        const pending = editingRef.current;
        if (!saved && pending?.sourceCommentId === current.sourceCommentId) {
          const root = findAnnotationSource(card, pending.sourceCommentId);
          const range = root && annotationRange(root, pending, editable);
          return root && range ? reuseIfSame(root, range) : current;
        }
        if (saved) return editingRef.current?.id === saved.id ? current : null;
        return current.root.isConnected && current.range.startContainer.isConnected ? current : null;
      });
      if (canHighlight) CSS.highlights.set(highlightName, new Highlight(...next.map((a) => a.range)));
    };
    update();
    const observer = new MutationObserver((records) => {
      // Ignore unrelated sibling messages/comments arriving in the feed (e.g. a
      // new agent answer landing while the reader is quoting an earlier turn)
      // so we neither re-index nor churn the open quotation popup.
      const trackedIds = new Set<string>();
      for (const a of annotationsRef.current) trackedIds.add(a.sourceCommentId);
      if (editingRef.current) trackedIds.add(editingRef.current.sourceCommentId);
      if (selectionRef.current) trackedIds.add(selectionRef.current.sourceCommentId);
      const pending = useCommentDraftStore.getState().getPendingAnnotation(draftKey);
      if (pending) trackedIds.add(pending.annotation.sourceCommentId);
      if (trackedIds.size === 0) return;
      if (records.some((record) => {
        const target = record.target instanceof Element ? record.target : record.target.parentElement;
        const source = target?.closest<HTMLElement>("[data-comment-content]");
        if (source?.dataset.commentContent && trackedIds.has(source.dataset.commentContent)) return true;
        return [...record.addedNodes, ...record.removedNodes].some((node) =>
          nodeTouchesTrackedSource(node, trackedIds));
      })) update();
    });
    observer.observe(card, { childList: true, subtree: true, characterData: true });
    return () => { observer.disconnect(); if (canHighlight) CSS.highlights.delete(highlightName); };
  }, [anchorKey, highlightName, draftKey, editable, enabled, editingId, pendingSourceCommentId, card]);

  useEffect(() => {
    if (!selection || (editor?.existing && !annotations.some((a) => a.id === editingId))) {
      if (editor?.existing) {
        dismissedRef.current = true;
        useCommentDraftStore.getState().clearPendingAnnotation(draftKey);
      }
      setSelection(null); setEditor(null);
    }
  }, [annotations, editor?.existing, editingId, selection, draftKey]);

  const editAnnotation = (id: string, scrollToSource = false): boolean => {
    if (submittingRef.current) return false;
    const annotation = annotationsRef.current.find((a) => a.id === id);
    const root = cardRef.current && annotation && findAnnotationSource(cardRef.current, annotation.sourceCommentId);
    const range = root && annotation && annotationRange(root, annotation, editable);
    if (!root || !range || !annotation) return false;
    const openTarget = () => {
      if (scrollToSource) {
        const element = range.startContainer instanceof Element ? range.startContainer : range.startContainer.parentElement;
        element?.scrollIntoView({ block: "center", behavior: "instant" });
      }
      onOpenRef.current?.();
      dismissedRef.current = false;
      useCommentDraftStore.getState().clearPendingAnnotation(draftKey);
      pendingFocusId.current = id;
      setSelection({ ...annotation, range, root }); setEditor({ annotation, existing: true }); setError(false);
    };
    // If the quote lives inside a folded long comment body, expand that body
    // first so we never scroll into an overflow-hidden clipped region.
    const collapsedBody = root.closest<HTMLElement>("[data-comment-body-collapsed]");
    if (collapsedBody && onRevealCollapsedRef.current) {
      onRevealCollapsedRef.current(annotation.sourceCommentId);
      requestAnimationFrame(openTarget);
      return true;
    }
    openTarget();
    return true;
  };

  const add = useCallback((captured: CapturedSelection | null) => {
    if (submittingRef.current) return false;
    const source = captured && sourcesRef.current.find((e) => e.id === captured.sourceCommentId);
    if (!captured || !source) {
      toast.error(t(($) => $.reply.annotations.selection_failed));
      return false;
    }
    const { quote, start, prefix, suffix, sourceCommentId } = captured;
    const duplicate = annotationsRef.current.find((a) => a.sourceCommentId === sourceCommentId &&
      a.start === start && a.quote === quote && a.prefix === prefix && a.suffix === suffix);
    if (quote.length > MAX_ANNOTATION_QUOTE_LENGTH) {
      setError(true);
      toast.error(t(($) => $.reply.annotations.quote_limit, { count: MAX_ANNOTATION_QUOTE_LENGTH }));
      return false;
    }
    onOpenRef.current?.();
    dismissedRef.current = false;
    useCommentDraftStore.getState().clearPendingAnnotation(draftKey);
    setSelection(captured);
    const next = duplicate ?? {
      // randomUUID is absent over plain HTTP. Self-hosted pages opened by IP
      // hit that, and the selection action threw before a note could be written.
      id: createSafeId(), sourceCommentId, sourceActorName: source.name,
      sourceRevision: source.revision, quote, start, prefix, suffix, note: "",
    };
    pendingFocusId.current = next.id;
    setEditor({ annotation: next, existing: !!duplicate });
    setError(false);
    window.getSelection()?.removeAllRanges();
    return true;
  }, [t, draftKey]);
  const addSelection = useCallback(() => add(readSelection()), [add, readSelection]);

  const confirmNote = (note: string, dismissAfter: boolean): boolean => {
    if (!editing || !note.trim()) return false;
    const store = useCommentDraftStore.getState();
    const id = editingExisting ? editing.id : store.addAnnotation(draftKey, { ...editing, note });
    if (!id) { setError(true); return false; }
    store.updateAnnotation(draftKey, id, note);
    store.clearPendingAnnotation(draftKey);
    if (dismissAfter) close(true);
    else setEditor({ annotation: { ...editing, id, note }, existing: true });
    if (!editingExisting) onAddedRef.current?.();
    return true;
  };

  // Keep the pending quote identifiable without counting it as an annotation.
  useEffect(() => {
    if (!enabled || !selection || !editingId || typeof Highlight === "undefined" ||
      typeof CSS === "undefined" || !CSS.highlights) return;
    const name = `${highlightName}-selection`;
    CSS.highlights.set(name, new Highlight(selection.range));
    return () => { CSS.highlights.delete(name); };
  }, [enabled, selection, editingId, highlightName]);

  const renderComposer = (controls?: AnnotationSendControls) => {
    return (
      <AnimatePresence initial={false}>
        {enabled && selection ? <CommentSelectionBubble key="selection-bubble" range={selection.range} source={selection.root} owner={draftKey} onPositioned={focusNote} keepVisibleWhenDetached={!!editing}>
          <div className="bubble-menu max-w-[calc(100vw-16px)] focus-within:outline-1 focus-within:outline-ring">
            {editing ? <AnnotationComposer key={`${draftKey}:${editing.id}`} issueId={issueId} owner={draftKey}
              annotation={editing} existing={editingExisting} forAnswer={!!questionId}
              number={annotations.findIndex((a) => a.id === editing.id) + 1}
              editorRef={inputRef} controls={controls}
              sourceMissing={!sources.some((source) => source.id === editing.sourceCommentId)}
              sourceChanged={sources.some((source) => source.id === editing.sourceCommentId &&
                source.revision !== undefined && editing.sourceRevision !== undefined && source.revision !== editing.sourceRevision)}
              canSave={editingExisting || annotations.length < MAX_REPLY_ANNOTATIONS}
              onChange={(note) => {
                if (dismissedRef.current || submittingRef.current) return;
                const nextAnnotation = { ...editing, note };
                const store = useCommentDraftStore.getState();
                if (note.trim()) store.setPendingAnnotation(draftKey, { annotation: nextAnnotation, existing: editingExisting });
                else store.clearPendingAnnotation(draftKey);
                if (mountedRef.current) {
                  setEditor({ annotation: nextAnnotation, existing: editingExisting });
                  setError(false);
                }
              }}
              onSave={confirmNote} onBusyChange={(busy) => {
                if (busy && editingRef.current?.id === editing.id) submittingRef.current = editing.id;
                else if (!busy && submittingRef.current === editing.id) submittingRef.current = null;
              }}
              onRemove={editingExisting ? () => {
                useCommentDraftStore.getState().removeAnnotation(draftKey, editing.id);
                close(true);
              } : undefined} /> : <Button ref={actionRef} variant="ghost" size="sm"
                onMouseDown={(event) => event.preventDefault()} onClick={() => add(selection)}>
                <MessageSquarePlus />{t(($) => draftKey.startsWith("new:") ? $.reply.annotations.add_comment
                  : questionId ? $.reply.annotations.add_answer : $.reply.annotations.add)}
              </Button>}
          </div>
          {error && <p role="alert" className="mt-1 max-w-72 rounded-lg bg-popover p-2 text-caption text-destructive shadow-menu">
            {selection.quote.length > MAX_ANNOTATION_QUOTE_LENGTH
              ? t(($) => $.reply.annotations.quote_limit, { count: MAX_ANNOTATION_QUOTE_LENGTH })
              : t(($) => $.reply.annotations.count_limit, { count: MAX_REPLY_ANNOTATIONS })}
          </p>}
        </CommentSelectionBubble> : null}
      </AnimatePresence>
    );
  };

  return {
    cardRef: setCardRef,
    editAnnotation,
    addSelection,
    /** Whether the popup is sending the annotations as a comment right now. */
    isSending: () => submittingRef.current !== null,
    isQuoting: Boolean(selection || editing),
    activeSourceCommentId: editing?.sourceCommentId ?? pendingSourceCommentId,
    composer: editing ? { pending: editing, render: renderComposer } : undefined,
    captureProps: {
      "data-annotation-thread": draftKey,
      onPointerDown: trackSelectionDrag,
      onPointerUp: (event: React.PointerEvent) => {
        if (!editable && event.target instanceof Element &&
          !event.target.closest("button, [contenteditable=true]")) capture(event.target);
      },
      onKeyUp: (event: React.KeyboardEvent) => {
        if (!editable && event.shiftKey && event.key.startsWith("Arrow")) capture();
      },
      onKeyDown: (event: React.KeyboardEvent) => {
        if (event.key === "Tab" && !event.shiftKey && selection && !editingId &&
          event.target instanceof Element && event.target.closest("[data-comment-content]")) {
          event.preventDefault(); actionRef.current?.focus();
        }
      },
    },
    popup: <>
      {(annotations.length > 0 || editing) && <style>{`::highlight(${highlightName}), ::highlight(${highlightName}-selection) { background: color-mix(in srgb, var(--brand) 20%, transparent); }`}</style>}
      <AnimatePresence initial={false}>
        {enabled && anchors.map((anchor) => {
          const index = annotations.findIndex((a) => a.id === anchor.id);
          if (index < 0) return null;
          return <CommentSelectionBubble key={anchor.id} range={anchor.range} source={anchor.root} owner={draftKey}
            markerRanges={markerRanges.get(anchor.root)} markerZIndex={markerZIndex}>
            <IconButton variant="brandSubtle" size="icon-sm" className="size-6 text-caption tabular-nums aria-expanded:ring-2 aria-expanded:ring-brand"
              aria-expanded={editingId === anchor.id}
              label={t(($) => $.reply.annotations.edit, { number: index + 1 })}
              onClick={() => editAnnotation(anchor.id)}>{index + 1}</IconButton>
          </CommentSelectionBubble>;
        })}
      </AnimatePresence>
      {!editing && renderComposer()}
    </>,
  };
}
