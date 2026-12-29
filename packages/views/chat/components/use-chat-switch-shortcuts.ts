"use client";

import { useEffect, useRef, type RefObject } from "react";
import { useModalStore } from "@multica/core/modals";
import {
  getShortcut,
  isEditableShortcutTarget,
  isPortalLayerShortcutTarget,
  isShortcutRecorderTarget,
  shortcutMatchesEvent,
  type ShortcutActionId,
} from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";

export type ChatStep = "previous" | "next";

/** The chat surfaces that take Previous / Next chat. */
export type ChatSwitchScope = "page" | "window" | "peek";

/**
 * Marks the root of the floating window and of the sidebar's Chat peek. A key
 * pressed inside one belongs to that surface; the Chat page takes the rest of
 * its page.
 */
export const CHAT_SWITCH_SCOPE_ATTR = "data-chat-switch-scope";

/**
 * The chat `step` lands on, counted from `currentId` in the order the list
 * shows. It stops at either end rather than wrapping. With no chat open (a new
 * chat), or one the list doesn't show (an archived chat), Next starts at the
 * top and Previous at the bottom, as the list cursor does.
 */
export function stepChat(
  orderedIds: readonly string[],
  currentId: string | null,
  step: ChatStep,
): string | null {
  if (orderedIds.length === 0) return null;
  const index = currentId === null ? -1 : orderedIds.indexOf(currentId);
  if (index === -1) {
    return step === "next" ? orderedIds[0]! : orderedIds[orderedIds.length - 1]!;
  }
  return orderedIds[index + (step === "next" ? 1 : -1)] ?? null;
}

/** The actions a surface steps with: [previous, next]. */
export type ChatStepActions = readonly [ShortcutActionId, ShortcutActionId];

export const CHAT_STEP_ACTIONS: ChatStepActions = ["previousChat", "nextChat"];
export const TOPIC_STEP_ACTIONS: ChatStepActions = ["previousTopic", "nextTopic"];

/** Which way a key event steps, by the bindings in Settings › Shortcuts. */
export function chatStepFromEvent(
  event: KeyboardEvent,
  [previous, next]: ChatStepActions = CHAT_STEP_ACTIONS,
): ChatStep | null {
  if (shortcutMatchesEvent(getShortcut(previous), event)) return "previous";
  if (shortcutMatchesEvent(getShortcut(next), event)) return "next";
  return null;
}

/** The chat compose box: the one editable control the chat keys work from. */
function isChatComposer(target: EventTarget | null): boolean {
  return target instanceof Element && target.closest('[data-mc="chat-input"]') !== null;
}

/**
 * Whether `scope` owns a key pressed on `target`. The window and the peek own
 * what happens inside their root; the Chat page owns the rest of its page,
 * the body included, so the keys still work after a click on empty space.
 */
export function isChatSwitchTarget(
  target: EventTarget | null,
  scope: ChatSwitchScope,
  root: Element | null,
): boolean {
  const element =
    target instanceof Element ? target : typeof document === "undefined" ? null : document.body;
  if (!element) return false;
  const owner = element.closest(`[${CHAT_SWITCH_SCOPE_ATTR}]`);
  if (scope === "page") return owner === null;
  return root !== null && owner === root;
}

/**
 * Previous / Next chat (⌘[ / ⌘] by default, Ctrl on Windows and Linux), or
 * with `TOPIC_STEP_ACTIONS` Previous / Next topic, on one chat surface. Listens on the window in the capture phase so it runs before
 * the app-wide Go back / Go forward, which share the keys outside a chat.
 *
 * A key is left alone when it belongs to something else: an input other than
 * the chat composer (renaming a chat, a search box), an open menu, dialog or
 * list popup, the shortcut recorder, or an IME composition. Held keys don't
 * repeat the step, but their repeats are still claimed, so the browser never
 * reads a held ⌘[ as its own Back.
 */
export function useChatSwitchShortcuts({
  scope,
  enabled,
  rootRef,
  actions = CHAT_STEP_ACTIONS,
  onStep,
}: {
  scope: ChatSwitchScope;
  enabled: boolean;
  /** Previous / Next chat by default; the Chat page passes the topic pair too. */
  actions?: ChatStepActions;
  /** The surface's root, marked with `CHAT_SWITCH_SCOPE_ATTR`; unused by the page. */
  rootRef?: RefObject<Element | null>;
  onStep: (step: ChatStep) => void;
}): void {
  const onStepRef = useRef(onStep);
  onStepRef.current = onStep;

  useEffect(() => {
    if (!enabled) return;
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || isImeComposing(event)) return;
      const step = chatStepFromEvent(event, actions);
      if (!step) return;
      const { target } = event;
      if (!isChatSwitchTarget(target, scope, rootRef?.current ?? null)) return;
      if (
        isShortcutRecorderTarget(target) ||
        isPortalLayerShortcutTarget(target) ||
        useModalStore.getState().modal ||
        (isEditableShortcutTarget(target) && !isChatComposer(target))
      ) {
        return;
      }
      event.preventDefault();
      if (event.repeat) return;
      onStepRef.current(step);
    };
    window.addEventListener("keydown", handleKeyDown, true);
    return () => window.removeEventListener("keydown", handleKeyDown, true);
  }, [enabled, scope, rootRef, actions]);
}
