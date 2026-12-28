// @vitest-environment jsdom

import { describe, expect, it, vi } from "vitest";
import { render } from "@testing-library/react";
import type { ChatSession } from "@multica/core/types";
import { ScrollRestorationProvider } from "../../platform";
import { SessionHistoryList } from "./session-history-list";

const at = "2026-01-01T00:00:00Z";
const sessions = Array.from({ length: 5 }, (_, i) => ({
  id: `session-${i}`,
  title: `Session ${i}`,
  updated_at: at,
  created_at: at,
})) as unknown as ChatSession[];

function renderList(scrollRestoration?: boolean) {
  const get = vi.fn((key: string) => (key === "list" ? { top: 240, height: 900 } : undefined));
  const { container } = render(
    <ScrollRestorationProvider adapter={{ get }}>
      <SessionHistoryList
        sessions={sessions}
        renderRow={(session) => <div>{session.title}</div>}
        animateExit
        scrollRestoration={scrollRestoration}
      />
    </ScrollRestorationProvider>,
  );
  return container.querySelector<HTMLElement>("[data-chat-session-scroller]")!;
}

describe("SessionHistoryList scroll restoration", () => {
  it("restores the route's saved position and marks its scroller for capture", () => {
    const el = renderList(true);

    expect(el.scrollTop).toBe(240);
    expect(el).toHaveAttribute("data-tab-scroll-root", "list");
  });

  it("leaves the route's saved position alone unless asked", () => {
    const el = renderList();

    expect(el.scrollTop).toBe(0);
    expect(el).not.toHaveAttribute("data-tab-scroll-root");
  });
});
