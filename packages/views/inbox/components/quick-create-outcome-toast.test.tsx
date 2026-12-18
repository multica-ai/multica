import { act, fireEvent, screen } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { Toaster, toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createQueryClient } from "@multica/core/query-client";
import { api } from "@multica/core/api";
import type { InboxItem } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import {
  QUICK_CREATE_TOAST_MS,
  QuickCreateOutcomeToasts,
  QuickCreateToast,
} from "./quick-create-outcome-toast";

const wsHandlers = vi.hoisted(() => new Map<string, (payload: unknown) => void>());
vi.mock("@multica/core/realtime", () => ({
  useWSEvent: (event: string, handler: (payload: unknown) => void) => {
    wsHandlers.set(event, handler);
  },
}));

const push = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({ api: { markInboxRead: vi.fn() } }));
const foreground = vi.hoisted(() => ({ value: true }));
vi.mock("../../common/use-app-foreground", () => ({ useAppForeground: () => foreground.value }));
vi.mock("../../navigation", () => ({ useNavigation: () => ({ push }) }));

const currentWs = vi.hoisted(() => ({ value: { id: "ws-1", slug: "acme" } as { id: string; slug: string } | null }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => currentWs.value,
}));

function item(over: Partial<InboxItem>): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "user-1",
    type: "quick_create_done",
    severity: "info",
    issue_id: "issue-1",
    issue_identifier: "MUL-7",
    title: "Fix slow inbox",
    body: null,
    read: false,
    archived: false,
    created_at: "2026-12-14T06:00:00Z",
    actor_type: "agent",
    actor_id: "agent-1",
    details: { identifier: "MUL-7", original_prompt: "fix the inbox please" },
    ...over,
  } as InboxItem;
}

let client: ReturnType<typeof createQueryClient>;

function mount(locale: "en" | "zh-Hans" = "en") {
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <QuickCreateOutcomeToasts />
      <Toaster />
    </QueryClientProvider>,
    { locale },
  );
}

async function deliver(payload: unknown) {
  await act(async () => {
    await wsHandlers.get("inbox:new")?.(payload);
  });
}

beforeEach(() => {
  client = createQueryClient();
  currentWs.value = { id: "ws-1", slug: "acme" };
  wsHandlers.clear();
  push.mockReset();
  foreground.value = true;
  vi.mocked(api.markInboxRead).mockReset().mockResolvedValue({} as never);
});

afterEach(() => {
  act(() => toast.dismiss());
  client.clear();
  vi.useRealTimers();
});

describe("QuickCreateOutcomeToasts", () => {
  it("shows the created issue and opens it when the toast body is clicked", async () => {
    mount();
    await deliver({ item: item({}) });

    const el = await screen.findByTestId("quick-create-toast");
    expect(el.textContent).toContain("Created MUL-7: Fix slow inbox");
    expect(el.textContent).toContain("Open issue");

    fireEvent.click(el);
    expect(push).toHaveBeenCalledWith("/acme/issues/MUL-7");
    expect(api.markInboxRead).toHaveBeenCalledWith("inbox-1");
  });

  it("keeps the Open issue button and navigates once from it", async () => {
    mount();
    await deliver({ item: item({}) });
    fireEvent.click(await screen.findByRole("button", { name: "Open issue" }));
    expect(push).toHaveBeenCalledTimes(1);
    expect(push).toHaveBeenCalledWith("/acme/issues/MUL-7");
  });

  it("closes from the dismiss button without navigating", async () => {
    mount();
    await deliver({ item: item({}) });
    fireEvent.click(await screen.findByRole("button", { name: "Dismiss" }));
    expect(push).not.toHaveBeenCalled();
    expect(api.markInboxRead).not.toHaveBeenCalled();
  });

  it("points a failure at its inbox row", async () => {
    mount();
    await deliver({
      item: item({ id: "inbox-9", type: "quick_create_failed", issue_id: null, issue_identifier: null, title: "Failed" }),
    });
    const el = await screen.findByTestId("quick-create-toast");
    expect(el.textContent).toContain("Couldn't create the issue");
    expect(el.textContent).toContain("fix the inbox please");
    fireEvent.click(screen.getByRole("button", { name: "See why" }));
    expect(push).toHaveBeenCalledWith("/acme/inbox?issue=inbox-9");
  });

  it("closes from the keyboard on the dismiss button without navigating", async () => {
    mount();
    await deliver({ item: item({}) });
    const btn = await screen.findByRole("button", { name: "Dismiss" });
    fireEvent.keyDown(btn, { key: "Enter" });
    fireEvent.keyDown(btn, { key: " " });
    expect(push).not.toHaveBeenCalled();
    expect(api.markInboxRead).not.toHaveBeenCalled();
  });

  it("opens from the keyboard when the toast itself is focused", async () => {
    mount();
    await deliver({ item: item({}) });
    fireEvent.keyDown(await screen.findByTestId("quick-create-toast"), { key: "Enter" });
    expect(push).toHaveBeenCalledWith("/acme/issues/MUL-7");
  });

  it("holds the clock of toasts sonner keeps off screen", async () => {
    mount();
    for (const n of [1, 2, 3, 4]) {
      await deliver({ item: item({ id: `i${n}`, issue_identifier: `MUL-${n}`, title: `T${n}` }) });
    }
    await act(async () => new Promise((r) => setTimeout(r, 50)));
    const els = screen.getAllByTestId("quick-create-toast");
    expect(els).toHaveLength(4);
    const state = els.map((e) => [e.closest("[data-sonner-toast]")?.getAttribute("data-visible"), e.dataset.paused]);
    // The oldest one is past sonner's 3 visible slots: hidden and paused.
    expect(state.filter(([v]) => v === "false")).toHaveLength(1);
    for (const [visible, paused] of state) expect(paused).toBe(visible === "false" ? "true" : "false");

    // When a slot frees up sonner flips data-visible back (jsdom never
    // finishes sonner's exit animation, so flip it the same way here).
    const oldest = els.find((e) => e.closest("[data-sonner-toast]")?.getAttribute("data-visible") === "false")!;
    await act(async () => {
      oldest.closest("[data-sonner-toast]")!.setAttribute("data-visible", "true");
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(oldest.dataset.paused).toBe("false");
  });

  it("ignores other notifications", async () => {
    mount();
    await deliver({ item: item({ type: "mentioned" }) });
    await deliver({ item: item({ type: "status_changed" }) });
    expect(screen.queryByTestId("quick-create-toast")).toBeNull();
  });

  it("asks for a check on an unconfirmed result", async () => {
    mount();
    await deliver({ item: item({ id: "inbox-5", type: "quick_create_unconfirmed", issue_id: null, issue_identifier: null }) });
    const el = await screen.findByTestId("quick-create-toast");
    expect(el.textContent).toContain("Check whether the issue was created");
    fireEvent.click(el);
    expect(push).toHaveBeenCalledWith("/acme/inbox?issue=inbox-5");
  });

  it("stays quiet for another workspace's result", async () => {
    mount();
    await deliver({ item: item({ workspace_id: "ws-2" }) });
    expect(screen.queryByTestId("quick-create-toast")).toBeNull();
  });

  it("leaves a backgrounded window to the system notification", async () => {
    foreground.value = false;
    mount();
    await deliver({ item: item({}) });
    expect(screen.queryByTestId("quick-create-toast")).toBeNull();
  });

  it("stacks several results instead of replacing one", async () => {
    mount();
    await deliver({ item: item({ id: "a", issue_identifier: "MUL-1", title: "One" }) });
    await deliver({ item: item({ id: "b", issue_identifier: "MUL-2", title: "Two" }) });
    await act(async () => new Promise((r) => setTimeout(r, 50)));
    expect(screen.getAllByTestId("quick-create-toast")).toHaveLength(2);
  });

  it("uses the reader's language", async () => {
    mount("zh-Hans");
    await deliver({ item: item({}) });
    const el = await screen.findByTestId("quick-create-toast");
    expect(el.textContent).toContain("已创建 MUL-7：Fix slow inbox");
    expect(el.textContent).toContain("打开任务");
  });

  it("leaves after 15 seconds", async () => {
    expect(QUICK_CREATE_TOAST_MS).toBe(15_000);
    vi.useFakeTimers({ shouldAdvanceTime: true });
    mount();
    await deliver({ item: item({}) });
    await screen.findByTestId("quick-create-toast");
    act(() => vi.advanceTimersByTime(QUICK_CREATE_TOAST_MS - 1000));
    expect(screen.queryByTestId("quick-create-toast")).not.toBeNull();
    act(() => vi.advanceTimersByTime(2000));
    // sonner animates the exit before unmounting.
    await act(async () => vi.advanceTimersByTime(1000));
    expect(screen.queryByTestId("quick-create-toast")).toBeNull();
  });
});

describe("QuickCreateToast countdown", () => {
  it("drains the border over 15s, pauses on hover, and closes when it ends", () => {
    const anim = {
      pause: vi.fn(),
      play: vi.fn(),
      cancel: vi.fn(),
      playState: "running" as AnimationPlayState,
      onfinish: null as null | (() => void),
    };
    anim.pause.mockImplementation(() => { anim.playState = "paused"; });
    anim.play.mockImplementation(() => { anim.playState = "running"; });
    const animate = vi.fn(() => anim);
    const original = (SVGElement.prototype as { animate?: unknown }).animate;
    (SVGElement.prototype as { animate?: unknown }).animate = animate;
    try {
      const onDismiss = vi.fn();
      renderWithI18n(
        <QuickCreateToast
          tone="done"
          heading="Created MUL-7"
          subject="Fix slow inbox"
          actionLabel="Open issue"
          dismissLabel="Dismiss"
          onOpen={vi.fn()}
          onDismiss={onDismiss}
        />,
      );
      expect(animate).toHaveBeenCalledTimes(1);
      expect((animate.mock.calls[0] as unknown[])[1]).toMatchObject({ duration: QUICK_CREATE_TOAST_MS });

      const el = screen.getByTestId("quick-create-toast");
      fireEvent.mouseEnter(el);
      expect(anim.pause).toHaveBeenCalled();
      expect(el.dataset.paused).toBe("true");
      fireEvent.mouseLeave(el);
      expect(anim.play).toHaveBeenCalled();

      act(() => anim.onfinish?.());
      expect(onDismiss).toHaveBeenCalledTimes(1);
    } finally {
      (SVGElement.prototype as { animate?: unknown }).animate = original;
    }
  });
});
