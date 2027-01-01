"use client";

import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { useChatStore, type ComposerFocusSurface } from "@multica/core/chat";
import { useWorkspacePaths } from "@multica/core/paths";
import { useNavigation } from "../../navigation";

/**
 * Owns the floating window's composer-focus nonce.
 *
 * `focusRequest` is handed to ChatInput, which pulls keyboard focus into the
 * editor every time the number changes; `0` is inert. Callers bump it for the
 * moments that mean "you are about to type something new" — a fresh chat, an
 * agent switch, a project-context change.
 *
 * Opening the window is one of those moments (MUL-5522): the whole point of the
 * toggle shortcut is reaching chat without a mouse, so landing in a window you
 * still have to click into would defeat it — and the same courtesy applies to
 * opening it from the FAB. So is Ask Multica (`newChatRequest`, bumped by the
 * store's `startNewChat`), which can start a new chat in a window already open.
 *
 * The refs are seeded with mount-time values so only a real closed → open
 * transition or a new bump focuses. ChatWindow stays mounted while closed and
 * `isOpen` is restored from storage, so treating mount as an open event would
 * let a persisted "open" preference steal focus from whatever page the user loaded.
 *
 * An open that comes with a pick of a chat (a bottom-bar chip or the bar's
 * history) is not an open-focus moment: the pick leaves a composer focus
 * request for the window (`useComposerFocusRequest`), which waits for the
 * picked chat's draft. Pass `openedForFocusRequest` while that request is
 * pending, so focusing on open can't land in the draft still on screen.
 */
export function useChatInputFocus(
  isOpen: boolean,
  windowRef?: RefObject<HTMLElement | null>,
  newChatRequest = 0,
  openedForFocusRequest = false,
): {
  focusRequest: number;
  requestInputFocus: () => void;
} {
  const [focusRequest, setFocusRequest] = useState(0);
  const requestInputFocus = useCallback(() => setFocusRequest((n) => n + 1), []);

  // The window stays mounted to preserve drafts and its closing animation.
  // Release its focus before the next keystroke can enter a hidden composer.
  // Do not blur a dialog or page control the user has already moved to.
  useLayoutEffect(() => {
    if (isOpen) return;
    const container = windowRef?.current;
    const active = container?.ownerDocument.activeElement;
    if (active instanceof HTMLElement && container?.contains(active)) active.blur();
  }, [isOpen, windowRef]);

  const wasOpenRef = useRef(isOpen);
  useEffect(() => {
    const wasOpen = wasOpenRef.current;
    wasOpenRef.current = isOpen;
    if (isOpen && !wasOpen && !openedForFocusRequest) requestInputFocus();
  }, [isOpen, openedForFocusRequest, requestInputFocus]);

  const seenNewChatRequestRef = useRef(newChatRequest);
  useEffect(() => {
    if (newChatRequest === seenNewChatRequestRef.current) return;
    seenNewChatRequestRef.current = newChatRequest;
    requestInputFocus();
  }, [newChatRequest, requestInputFocus]);

  return { focusRequest, requestInputFocus };
}

/**
 * True when the primary pointer is touch. There, moving focus into the
 * compose box opens the on-screen keyboard, which covers the conversation the
 * person just switched to, so a switch to an existing chat leaves focus alone
 * and the keyboard comes up when they tap the box. Starting a new chat still
 * focuses: there is no conversation to cover, and typing is the next step.
 * A narrow window with a mouse and a hardware keyboard is not touch.
 */
export function prefersTouchInput(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return false;
  return window.matchMedia("(pointer: coarse)").matches;
}

/**
 * The focus nonce to hand the composer: 0 once it has handled `summed`, so a
 * composer that remounts under the same surface doesn't replay it. Every part
 * of the sum only grows, so a handled sum never comes back.
 */
export function pendingFocusRequest(summed: number, applied: number): number {
  return summed === applied ? 0 : summed;
}

/**
 * Takes the store's composer focus request (`requestComposerFocus`) for one
 * chat surface and turns it into a focus nonce for that surface's composer.
 *
 * The request is held here, above the composer, so it survives the composer
 * unmounting and is applied at most once:
 *  - It waits while the surface still shows the previous chat mid-switch,
 *    until the target chat's row and agent have resolved, and while the
 *    editor still holds the previous chat's draft (an upload in flight pins
 *    it): focusing then would file what the person types under the chat they
 *    just left. ChatInput reports the draft it holds through `onDraftLoaded`.
 *  - Once the target is shown with its draft loaded it is taken: the composer
 *    focuses, except on a touch screen (see `prefersTouchInput`) unless the
 *    switch came from a keyboard shortcut.
 *  - A disabled composer (archived chat, revoked access, no runtime) can't
 *    send, so the request is dropped there without focusing.
 *  - The store drops it when the selection moves anywhere else, a newer
 *    request replaces it, or the window it is for closes;
 *    `useDropComposerFocusOnNavigation` drops it when the navigation that
 *    should have brought its chat is superseded.
 *
 * It also remembers which nonce the composer has handled
 * (`appliedFocusRequest` / `onFocusRequestApplied`), so a composer that
 * remounts under the same surface (the Chat page's empty list, its
 * list/conversation toggle when narrow, the breakpoint) never replays an old
 * one into whichever chat it opens next.
 */
export function useComposerFocusRequest({
  surface,
  isActive,
  sessionId,
  ready,
  disabled,
}: {
  surface: ComposerFocusSurface;
  /** The surface is the one the person is looking at (the page's route, the open window). */
  isActive: boolean;
  /** The chat the surface shows. */
  sessionId: string | null;
  /** That chat's row and agent have resolved, so `disabled` is settled. */
  ready: boolean;
  /** The composer can't send in that chat. */
  disabled: boolean;
}): {
  focusRequest: number;
  appliedFocusRequest: number;
  onFocusRequestApplied: (request: number) => void;
  onDraftLoaded: (draftKey: string | null) => void;
} {
  const request = useChatStore((s) => s.composerFocusRequest);
  const [loadedDraftKey, setLoadedDraftKey] = useState<string | null>(null);
  const [focusRequest, setFocusRequest] = useState(0);
  const [appliedFocusRequest, setAppliedFocusRequest] = useState(0);

  useEffect(() => {
    if (!request || request.surface !== surface || !isActive) return;
    if (sessionId !== request.sessionId || !ready) return;
    const { dropComposerFocusRequest } = useChatStore.getState();
    if (disabled) {
      dropComposerFocusRequest(request.id);
      return;
    }
    if (loadedDraftKey !== request.sessionId) return;
    dropComposerFocusRequest(request.id);
    if (request.fromKeyboard || !prefersTouchInput()) setFocusRequest((n) => n + 1);
  }, [request, surface, isActive, sessionId, ready, disabled, loadedDraftKey]);

  return {
    focusRequest,
    appliedFocusRequest,
    onFocusRequestApplied: setAppliedFocusRequest,
    onDraftLoaded: setLoadedDraftKey,
  };
}

/**
 * Drops a composer focus request whose navigation was interrupted or
 * superseded. Every navigation counts, a change of the query alone included
 * (another Inbox notification's `?issue=`, a filter on the same page).
 * A pick that opens a chat on the Chat page leaves its request just before
 * navigating there, so a request for the page survives only a navigation to
 * that chat on the Chat page; any other location means the person went
 * somewhere else, and the request must not fire when they open the chat
 * later from a link. Until the navigation commits, the location hasn't
 * changed and the request waits. A window request is for the window as it
 * is, so any navigation drops it. Mounted once in the dashboard shell
 * (`GlobalShortcuts`).
 */
export function useDropComposerFocusOnNavigation(): void {
  const { pathname, searchParams } = useNavigation();
  const search = searchParams.toString();
  const chatPath = useWorkspacePaths().chat();
  useEffect(() => {
    const { composerFocusRequest: request, dropComposerFocusRequest } = useChatStore.getState();
    if (!request) return;
    const urlSession = new URLSearchParams(search).get("session") || null;
    if (request.surface === "page" && pathname === chatPath && urlSession === request.sessionId) return;
    dropComposerFocusRequest(request.id);
  }, [pathname, search, chatPath]);
}
