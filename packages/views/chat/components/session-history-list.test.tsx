// @vitest-environment jsdom

import { describe, expect, it } from "vitest";
import { fireEvent, render } from "@testing-library/react";
import type { ChatSession } from "@multica/core/types";
import { SessionHistoryList } from "./session-history-list";

const at = "2026-01-01T00:00:00Z";
const sessions = Array.from({ length: 5 }, (_, i) => ({
  id: `session-${i}`,
  title: `Session ${i}`,
  updated_at: at,
  created_at: at,
})) as unknown as ChatSession[];

function renderList(scrollMemory: { current: number }) {
  return render(
    <SessionHistoryList
      sessions={sessions}
      renderRow={(session) => <div>{session.title}</div>}
      animateExit
      scrollMemory={scrollMemory}
    />,
  );
}

const scroller = (container: HTMLElement) =>
  container.querySelector<HTMLElement>("[data-chat-session-scroller]")!;

describe("SessionHistoryList scroll memory", () => {
  it("keeps the offset the user scrolled to and restores it on the next mount", () => {
    const memory = { current: 0 };
    const first = renderList(memory);
    const el = scroller(first.container);
    el.scrollTop = 240;
    fireEvent.scroll(el);
    expect(memory.current).toBe(240);

    // Whatever happens to the box as the list leaves, the stored offset stays.
    el.scrollTop = 190;
    first.unmount();
    expect(memory.current).toBe(240);

    const second = renderList(memory);
    expect(scroller(second.container).scrollTop).toBe(240);
  });

  it("leaves a fresh list at the top", () => {
    const view = renderList({ current: 0 });

    expect(scroller(view.container).scrollTop).toBe(0);
  });
});
