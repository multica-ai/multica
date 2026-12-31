import { afterEach, describe, expect, it } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useChatInputFocus } from "./use-chat-input-focus";

describe("useChatInputFocus", () => {
  const roots: HTMLElement[] = [];
  afterEach(() => {
    for (const root of roots.splice(0)) root.remove();
  });

  function makeWindow() {
    const root = document.createElement("div");
    const editor = document.createElement("div");
    editor.contentEditable = "true";
    editor.tabIndex = 0;
    root.append(editor);
    document.body.append(root);
    roots.push(root);
    return { root, editor };
  }

  it("stays inert on mount, whether the window starts closed or open", () => {
    expect(renderHook(() => useChatInputFocus(false)).result.current.focusRequest).toBe(0);
    // A persisted "open" preference must not steal focus from the page the user
    // just loaded — ChatWindow is mounted (hidden) even while closed.
    expect(renderHook(() => useChatInputFocus(true)).result.current.focusRequest).toBe(0);
  });

  it("requests focus on every closed → open transition", () => {
    const { result, rerender } = renderHook(
      ({ isOpen }: { isOpen: boolean }) => useChatInputFocus(isOpen),
      { initialProps: { isOpen: false } },
    );

    rerender({ isOpen: true });
    expect(result.current.focusRequest).toBe(1);

    // Re-renders that don't change `isOpen` must not re-focus: the user may
    // have clicked into the message list or the agent picker since.
    rerender({ isOpen: true });
    expect(result.current.focusRequest).toBe(1);

    rerender({ isOpen: false });
    expect(result.current.focusRequest).toBe(1);

    rerender({ isOpen: true });
    expect(result.current.focusRequest).toBe(2);
  });

  it("leaves focus to a chat pick's own request when the open comes with one", () => {
    const { result, rerender } = renderHook(
      ({ isOpen, pick }: { isOpen: boolean; pick: boolean }) =>
        useChatInputFocus(isOpen, undefined, 0, pick),
      { initialProps: { isOpen: false, pick: false } },
    );

    // A chip opens the window together with its chat's focus request.
    rerender({ isOpen: true, pick: true });
    expect(result.current.focusRequest).toBe(0);
    // The request is taken (or dropped) later: that isn't an open.
    rerender({ isOpen: true, pick: false });
    expect(result.current.focusRequest).toBe(0);

    // A later plain open still focuses.
    rerender({ isOpen: false, pick: false });
    rerender({ isOpen: true, pick: false });
    expect(result.current.focusRequest).toBe(1);
  });

  it("lets callers bump the nonce for new chats and agent switches", () => {
    const { result } = renderHook(() => useChatInputFocus(true));

    act(() => result.current.requestInputFocus());
    expect(result.current.focusRequest).toBe(1);
    act(() => result.current.requestInputFocus());
    expect(result.current.focusRequest).toBe(2);
  });

  it("requests focus for each new Ask Multica chat, even in a window already open", () => {
    // Mounting with an earlier bump must not count as a new one.
    const { result, rerender } = renderHook(
      ({ request }: { request: number }) => useChatInputFocus(true, undefined, request),
      { initialProps: { request: 3 } },
    );
    expect(result.current.focusRequest).toBe(0);

    rerender({ request: 4 });
    expect(result.current.focusRequest).toBe(1);

    rerender({ request: 4 });
    expect(result.current.focusRequest).toBe(1);
  });

  it("releases the hidden composer's focus when the window closes", () => {
    const { root, editor } = makeWindow();
    const windowRef = { current: root };
    const { result, rerender } = renderHook(
      ({ isOpen }: { isOpen: boolean }) => useChatInputFocus(isOpen, windowRef),
      { initialProps: { isOpen: true } },
    );
    editor.focus();
    expect(document.activeElement).toBe(editor);

    rerender({ isOpen: false });
    expect(document.activeElement).toBe(document.body);

    rerender({ isOpen: true });
    expect(result.current.focusRequest).toBe(1);
  });

  it("does not steal focus from a control outside the closing window", () => {
    const { root } = makeWindow();
    const outside = document.createElement("input");
    document.body.append(outside);
    roots.push(outside);
    const windowRef = { current: root };
    const { rerender } = renderHook(
      ({ isOpen }: { isOpen: boolean }) => useChatInputFocus(isOpen, windowRef),
      { initialProps: { isOpen: true } },
    );
    outside.focus();
    rerender({ isOpen: false });
    expect(document.activeElement).toBe(outside);
  });
});
