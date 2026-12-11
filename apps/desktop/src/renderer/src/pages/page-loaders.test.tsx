import { render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const loaded = vi.hoisted(() => new Set<string>());

vi.mock("./issue-detail-page", () => {
  loaded.add("issue-detail");
  return { IssueDetailPage: () => null };
});
vi.mock("@multica/views/inbox", () => {
  loaded.add("inbox");
  return { InboxPage: () => null };
});
vi.mock("@multica/views/my-issues", () => {
  loaded.add("my-issues");
  return { MyIssuesPage: () => null };
});
vi.mock("@multica/views/chat", () => {
  loaded.add("chat");
  return { ChatPage: () => null };
});

describe("WarmCommonPages", () => {
  beforeEach(() => {
    vi.resetModules();
    loaded.clear();
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("loads the common pages once the renderer is idle", async () => {
    const { WarmCommonPages } = await import("./page-loaders");
    render(<WarmCommonPages />);
    await vi.dynamicImportSettled();
    expect(loaded.size).toBe(0);

    vi.advanceTimersByTime(1500);
    await vi.dynamicImportSettled();
    expect([...loaded].sort()).toEqual(["chat", "inbox", "issue-detail", "my-issues"]);
  });

  it("does not load anything when unmounted before idle", async () => {
    const { WarmCommonPages } = await import("./page-loaders");
    const { unmount } = render(<WarmCommonPages />);
    unmount();

    vi.advanceTimersByTime(1500);
    await vi.dynamicImportSettled();
    expect(loaded.size).toBe(0);
  });
});
