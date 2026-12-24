"use client";

import { useEffect, type RefObject } from "react";
import {
  isEditableShortcutTarget,
  isPortalLayerShortcutTarget,
  isShortcutRecorderTarget,
} from "@multica/core/shortcuts";
import { useModalStore } from "@multica/core/modals";
import { useSearchStore } from "@multica/core/command-bar";
import { isImeComposing } from "@multica/core/utils";
import { hasFullscreenPreview } from "../../editor/preview-dock";
import type { ChatInputHandle } from "./chat-input";

const INTERACTIVE_SELECTOR =
  'button, a[href], input, textarea, select, summary, [role="button"], [role="link"], [role="menuitem"], [role="option"], [role="tab"], [role="textbox"], [role="combobox"], [role="switch"], [role="checkbox"], [role="radio"], [contenteditable="true"]';

function isInteractiveControl(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false;
  return target.closest(INTERACTIVE_SELECTOR) !== null;
}

function hasOpenOverlay(): boolean {
  if (useModalStore.getState().modal) return true;
  if (useSearchStore.getState().open) return true;
  if (hasFullscreenPreview()) return true;
  if (typeof document === "undefined") return false;
  return Boolean(
    document.querySelector(
      '[role="dialog"][data-open], [role="alertdialog"][data-open], [role="menu"][data-open], [data-slot="popover-content"][data-open], [data-slot="context-menu-content"][data-open]',
    ),
  );
}

function hasOpenQuotationOverlay(): boolean {
  if (typeof document === "undefined") return false;
  return Boolean(document.querySelector('[data-reply-annotation-role="composer"]'));
}

export interface UseChatFocusRedirectOptions {
  /** Whether this chat surface is currently visible on screen. */
  active: boolean;
  /** Whether typing into the composer is currently allowed. */
  canType: boolean;
  /** Whether the surface can hijack keys when focus sits on document.body (true for full-page Chat, false for Space where a sibling Issues pane owns body shortcuts). */
  allowBodyTarget: boolean;
  /** Root container of this chat stage. */
  containerRef: RefObject<HTMLElement | null>;
  /** Imperative composer handle for focus + text/file forwarding. */
  inputRef: RefObject<ChatInputHandle | null>;
  /** Whether an agent turn is currently running / stoppable. */
  canStop: boolean;
  /** Triggered on single Escape when stopping is safe. */
  onStop?: () => void;
  /** Triggered on Alt+ArrowUp when queued messages exist. */
  onEditLatestQueued?: () => void;
}

/**
 * Chat ergonomics hook (A5):
 * - Type-anywhere: printable non-space keystrokes redirect focus straight into
 *   the composer and insert the character without losing the first keystroke.
 * - Paste-anywhere: pasting text or files while reading the thread routes into
 *   the composer automatically.
 * - Single Esc stop: stops an active run when no modal/menu/picker is open and
 *   the user is not editing an unrelated control (or the composer is empty).
 * - Alt+ArrowUp: opens in-place editing on the latest queued follow-up without
 *   disturbing any active draft in the main composer.
 */
export function useChatFocusRedirect({
  active,
  canType,
  allowBodyTarget,
  containerRef,
  inputRef,
  canStop,
  onStop,
  onEditLatestQueued,
}: UseChatFocusRedirectOptions) {
  useEffect(() => {
    if (!active) return;

    const isOwnedTarget = (target: EventTarget | null): boolean => {
      const container = containerRef.current;
      if (target instanceof Node && container?.contains(target)) return true;
      if (
        allowBodyTarget &&
        (target === null ||
          target === document ||
          target === window ||
          target === document.body ||
          target === document.documentElement)
      ) {
        return true;
      }
      return false;
    };

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || isImeComposing(event)) return;
      if (isShortcutRecorderTarget(event.target) || isPortalLayerShortcutTarget(event.target)) return;
      if (hasOpenOverlay()) return;

      const target = event.target;
      const insideComposer =
        target instanceof Node && Boolean(inputRef.current?.containsNode(target));

      // Alt+ArrowUp: edit latest queued message in place without disturbing
      // any active draft in the main composer. Ignore non-composer editable
      // targets (e.g. an open inline queue textarea or header rename input).
      if (
        event.altKey &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.shiftKey &&
        event.key === "ArrowUp" &&
        onEditLatestQueued &&
        (insideComposer || (!isEditableShortcutTarget(target) && isOwnedTarget(target)))
      ) {
        event.preventDefault();
        onEditLatestQueued();
        return;
      }

      // Single Esc stop: stops active turn when no overlay/popup is open and
      // either focus is outside editable controls (inside chat/body) or inside
      // an empty composer with no suggestion menu open.
      if (
        event.key === "Escape" &&
        !event.repeat &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey &&
        !event.shiftKey &&
        canStop &&
        onStop
      ) {
        if (hasOpenQuotationOverlay()) return;
        if (insideComposer) {
          if (!inputRef.current?.hasDraft()) {
            event.preventDefault();
            onStop();
          }
          return;
        }
        if (!isEditableShortcutTarget(target) && isOwnedTarget(target)) {
          event.preventDefault();
          onStop();
          return;
        }
      }

      // Type-anywhere focus redirect: printable non-space single characters.
      if (!canType) return;
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (event.key.length !== 1 || event.key === " ") return;
      if (isEditableShortcutTarget(target) || isInteractiveControl(target)) return;
      if (!isOwnedTarget(target)) return;

      // Don't hijack while the reader has an active non-collapsed text
      // selection (e.g. about to press copy or interact with annotation popup).
      const selection = typeof window !== "undefined" ? window.getSelection() : null;
      if (selection && !selection.isCollapsed) return;

      event.preventDefault();
      event.stopImmediatePropagation();
      inputRef.current?.focusAndInsertText(event.key);
    };

    const handlePaste = (event: ClipboardEvent) => {
      if (!canType || event.defaultPrevented) return;
      if (hasOpenOverlay()) return;
      const target = event.target;
      if (
        isEditableShortcutTarget(target) ||
        isPortalLayerShortcutTarget(target) ||
        isInteractiveControl(target)
      ) {
        return;
      }
      if (!isOwnedTarget(target)) return;

      const files = Array.from(event.clipboardData?.files ?? []);
      const text = event.clipboardData?.getData("text/plain") ?? "";
      if (files.length === 0 && !text) return;

      event.preventDefault();
      if (files.length > 0) {
        inputRef.current?.uploadFiles(files);
        inputRef.current?.focus();
      } else if (text) {
        inputRef.current?.focusAndInsertText(text);
      }
    };

    // Capture phase on keydown so type-anywhere inside an active full-page
    // Chat wins ahead of unrelated single-key workspace shortcuts (like `c` or
    // `g`), while all modifier chords (Cmd+K, Cmd+J, etc.) pass straight through.
    window.addEventListener("keydown", handleKeyDown, true);
    window.addEventListener("paste", handlePaste);
    return () => {
      window.removeEventListener("keydown", handleKeyDown, true);
      window.removeEventListener("paste", handlePaste);
    };
  }, [active, allowBodyTarget, canStop, canType, containerRef, inputRef, onEditLatestQueued, onStop]);
}
