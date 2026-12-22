import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useRef, useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { ReducedMotionProvider } from "@multica/ui/lib/reduced-motion";
import {
  CornerNoticeCard,
  CornerNoticeStack,
  useCornerCardClearance,
  useCornerNoticeStackSlot,
  type CornerNoticeItem,
} from "../corner-notice";
import { Toaster } from "../sonner";

function toastList() {
  return within(document.querySelector('[data-mc="toaster"] ol') as HTMLElement);
}

describe("Toaster", () => {
  afterEach(() => {
    toast.dismiss();
    document.documentElement.style.removeProperty("--mc-toast-bottom-clearance");
  });

  it("renders semantic toast variants with theming contract attributes", async () => {
    render(<Toaster />);

    act(() => {
      toast("Link copied");
      toast.success("Archived 3 items", {
        description: "Press Z to undo",
        action: { label: "Undo", onClick: vi.fn() },
      });
      toast.warning("2 issues skipped");
      toast.error("Sync failed", { description: "Connection timed out" });
    });

    await waitFor(() => {
      const list = toastList();
      expect(list.getByText("Link copied")).toBeInTheDocument();
      expect(list.getByText("Archived 3 items")).toBeInTheDocument();
      expect(list.getByText("2 issues skipped")).toBeInTheDocument();
      expect(list.getByText("Sync failed")).toBeInTheDocument();
    });

    const region = document.querySelector('[data-mc="toaster"]');
    expect(region).not.toBeNull();
    expect(document.querySelector('[data-sonner-toast][data-type="default"]')).not.toBeNull();
    expect(document.querySelector('[data-sonner-toast][data-type="success"]')).not.toBeNull();
    expect(document.querySelector('[data-sonner-toast][data-type="warning"]')).not.toBeNull();
    expect(document.querySelector('[data-sonner-toast][data-type="error"]')).not.toBeNull();
    expect(screen.getByRole("alert")).toHaveTextContent("Sync failed");
  });

  it("morphs a loading toast into success in place without remounting the SVG ring", async () => {
    render(<Toaster />);

    let resolveJob!: (value: string) => void;
    const job = new Promise<string>((resolve) => {
      resolveJob = resolve;
    });

    act(() => {
      toast.promise(job, {
        loading: "Exporting docs...",
        success: (name) => `Exported ${name}`,
        error: "Export failed",
      });
    });

    await waitFor(() => {
      expect(toastList().getByText("Exporting docs...")).toBeInTheDocument();
      expect(document.querySelector('[data-sonner-toast][data-type="loading"]')).not.toBeNull();
    });

    const svgBefore = document.querySelector('[data-sonner-toast] .mc-toast-svg');
    const ringBefore = document.querySelector('[data-sonner-toast] .mc-toast-ring');
    expect(svgBefore).not.toBeNull();
    expect(ringBefore).not.toBeNull();

    await act(async () => {
      resolveJob("workspace.zip");
      await job;
    });

    await waitFor(() => {
      expect(toastList().getByText("Exported workspace.zip")).toBeInTheDocument();
      expect(document.querySelector('[data-sonner-toast][data-type="success"]')).not.toBeNull();
    });

    // Exact same SVG and ring elements stay mounted so stroke-dasharray transitions continuously.
    expect(document.querySelector('[data-sonner-toast] .mc-toast-svg')).toBe(svgBefore);
    expect(document.querySelector('[data-sonner-toast] .mc-toast-ring')).toBe(ringBefore);
  });

  it("unmounts nodes and fires onDismiss exactly once after sequential programmatic toast.dismiss(id)", async () => {
    const onDismissA = vi.fn();
    const onDismissB = vi.fn();
    render(<Toaster />);

    let idA!: string | number;
    let idB!: string | number;
    act(() => {
      idA = toast.success("First toast", { duration: Number.POSITIVE_INFINITY, onDismiss: onDismissA });
      idB = toast.info("Second toast", { duration: Number.POSITIVE_INFINITY, onDismiss: onDismissB });
    });

    await waitFor(() => {
      expect(toastList().getByText("First toast")).toBeInTheDocument();
      expect(toastList().getByText("Second toast")).toBeInTheDocument();
    });

    act(() => {
      toast.dismiss(idA);
      toast.dismiss(idB);
      flushRaf();
    });

    await waitFor(() => {
      expect(document.querySelectorAll("[data-sonner-toast]")).toHaveLength(0);
    });

    expect(onDismissA).toHaveBeenCalledTimes(1);
    expect(onDismissB).toHaveBeenCalledTimes(1);
  });

  it("renders static visible status marks for success, error, and warning under reduced motion", async () => {
    render(
      <ReducedMotionProvider value={true}>
        <Toaster />
      </ReducedMotionProvider>,
    );

    act(() => {
      toast.success("Done", { duration: Number.POSITIVE_INFINITY });
      toast.error("Failed", { duration: Number.POSITIVE_INFINITY });
      toast.warning("Careful", { duration: Number.POSITIVE_INFINITY });
    });

    await waitFor(() => {
      expect(toastList().getByText("Done")).toBeInTheDocument();
      expect(toastList().getByText("Failed")).toBeInTheDocument();
      expect(toastList().getByText("Careful")).toBeInTheDocument();
    });

    expect(
      document.querySelectorAll('[data-type="success"] .mc-toast-mark-visible'),
    ).toHaveLength(1);
    expect(
      document.querySelectorAll('[data-type="error"] .mc-toast-mark-visible'),
    ).toHaveLength(2);
    expect(
      document.querySelectorAll('[data-type="warning"] .mc-toast-mark-visible'),
    ).toHaveLength(2);
    expect(document.querySelector(".mc-toast-timer")).toBeNull();
  });

  it("renders dual actions cleanly and invokes callbacks on click", async () => {
    const onPrimary = vi.fn();
    const onSecondary = vi.fn();
    render(<Toaster />);

    act(() => {
      toast.warning("Issue created (paused in Backlog)", {
        description: "MUL-11932 · Waiting for manual start",
        action: { label: "Move to Todo & start", onClick: onPrimary },
        cancel: { label: "View issue", onClick: onSecondary },
      });
    });

    const primaryBtn = await screen.findByRole("button", { name: "Move to Todo & start" });
    const secondaryBtn = screen.getByRole("button", { name: "View issue" });
    expect(primaryBtn).toBeInTheDocument();
    expect(secondaryBtn).toBeInTheDocument();

    fireEvent.click(primaryBtn);
    expect(onPrimary).toHaveBeenCalledTimes(1);
  });

  it("supports both legacy Alt+T and F8 to focus, expand stack, and dismiss toast-by-toast with Escape", async () => {
    render(
      <ReducedMotionProvider value={true}>
        <button type="button">Outside trigger</button>
        <Toaster />
      </ReducedMotionProvider>,
    );

    const outside = screen.getByRole("button", { name: "Outside trigger" });
    outside.focus();

    act(() => {
      toast.info("Older toast", { duration: Number.POSITIVE_INFINITY });
      toast.success("Newest toast", { duration: Number.POSITIVE_INFINITY });
    });

    await waitFor(() => {
      expect(toastList().getByText("Older toast")).toBeInTheDocument();
      expect(toastList().getByText("Newest toast")).toBeInTheDocument();
    });

    // Legacy Alt+T focuses newest toast and fans stack out.
    fireEvent.keyDown(window, { key: "t", code: "KeyT", altKey: true });

    const region = document.querySelector('[data-mc="toaster"]') as HTMLElement;
    expect(region).toHaveAttribute("data-expanded", "true");
    const newestEl = document.querySelector<HTMLElement>('[data-sonner-toast][data-type="success"]')!;
    expect(document.activeElement).toBe(newestEl);

    // Escape dismisses newest toast and moves focus to the older toast.
    fireEvent.keyDown(newestEl, { key: "Escape" });
    await waitFor(() => {
      expect(toastList().queryByText("Newest toast")).not.toBeInTheDocument();
    });

    const olderEl = document.querySelector<HTMLElement>('[data-sonner-toast][data-type="info"]')!;
    expect(document.activeElement).toBe(olderEl);

    // Escape dismisses the last toast and returns focus to the prior trigger.
    fireEvent.keyDown(olderEl, { key: "Escape" });
    await waitFor(() => {
      expect(toastList().queryByText("Older toast")).not.toBeInTheDocument();
    });
    expect(document.activeElement).toBe(outside);
  });

  it("dismisses immediately on close button under reduced motion and fires onDismiss", async () => {
    const onDismiss = vi.fn();
    render(
      <ReducedMotionProvider value={true}>
        <Toaster />
      </ReducedMotionProvider>,
    );

    act(() => {
      toast.info("Saved locally", { duration: Number.POSITIVE_INFINITY, onDismiss });
    });

    await waitFor(() => {
      expect(toastList().getByText("Saved locally")).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "Dismiss notification" }));

    await waitFor(() => {
      expect(toastList().queryByText("Saved locally")).not.toBeInTheDocument();
    });
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });
});

describe("CornerNoticeCard, CornerNoticeStack, stack slots & clearance", () => {
  afterEach(() => {
    document.documentElement.style.removeProperty("--mc-toast-bottom-clearance");
  });

  it("renders a unified notice card with badge, subtle pattern, and close callback", () => {
    const onClose = vi.fn();
    render(
      <CornerNoticeCard
        badge="Updates"
        badgeTone="success"
        pattern="orbit"
        title="Update ready"
        body="v0.9.4 will apply on restart."
        closeLabel="Dismiss update"
        onClose={onClose}
      />,
    );

    expect(screen.getByText("Updates")).toBeInTheDocument();
    expect(screen.getByText("Update ready")).toBeInTheDocument();
    expect(document.querySelector(".mc-notice-pattern")).not.toBeNull();
    expect(document.querySelector(".mc-notice-body")).not.toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Dismiss update" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("stacks notices, keeps back card frame visible, and promotes the next card on dismiss", async () => {
    const onDismiss = vi.fn();
    const notices: CornerNoticeItem[] = [
      { id: "n1", badge: "Updates", title: "First notice", text: "First body", pattern: "orbit" },
      { id: "n2", badge: "Trial", title: "Second notice", text: "Second body", pattern: "grid" },
    ];

    render(
      <ReducedMotionProvider value={true}>
        <CornerNoticeStack notices={notices} onDismiss={onDismiss} />
      </ReducedMotionProvider>,
    );

    const cards = document.querySelectorAll("article");
    expect(cards).toHaveLength(2);
    expect(cards[0]).toHaveAttribute("data-depth", "0");
    expect(cards[1]).toHaveAttribute("data-depth", "1");
    // Back card retains its .mc-notice-card frame element so its peeking edge remains visible.
    expect(cards[1]!.querySelector(".mc-notice-card")).not.toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Dismiss First notice" }));
    expect(onDismiss).toHaveBeenCalledWith(notices[0]);

    await waitFor(() => {
      expect(screen.queryByText("First notice")).not.toBeInTheDocument();
    });
    const remaining = document.querySelectorAll("article");
    expect(remaining).toHaveLength(1);
    expect(remaining[0]).toHaveAttribute("data-depth", "0");
  });

  it("stacks sibling production notice slots by priority, promotes on dismiss, and reports top peek clearance", () => {
    const originalHeight = window.innerHeight;
    Object.defineProperty(window, "innerHeight", { value: 900, configurable: true });

    function SlotCard({
      id,
      priority,
      title,
      onClose,
    }: {
      id: string;
      priority: number;
      title: string;
      onClose: () => void;
    }) {
      const ref = useRef<HTMLElement>(null);
      const slot = useCornerNoticeStackSlot(id, priority, ref, true);
      return (
        <section
          ref={(node) => {
            ref.current = node;
            if (node) {
              node.getBoundingClientRect = () =>
                ({
                  top: 720,
                  bottom: 892,
                  left: 1060,
                  right: 1416,
                  width: 356,
                  height: 172,
                  x: 1060,
                  y: 720,
                  toJSON: () => {},
                }) as DOMRect;
            }
          }}
          data-testid={`slot-${id}`}
          data-depth={slot.depth}
          inert={!slot.isFront ? true : undefined}
          style={slot.style}
        >
          <CornerNoticeCard title={title} closeLabel={`Close ${id}`} onClose={onClose} />
        </section>
      );
    }

    function DualHarness() {
      const [showUpdate, setShowUpdate] = useState(true);
      const [showTrial, setShowTrial] = useState(true);
      return (
        <>
          {showTrial && (
            <SlotCard id="trial" priority={1} title="Trial" onClose={() => setShowTrial(false)} />
          )}
          {showUpdate && (
            <SlotCard id="update" priority={0} title="Update" onClose={() => setShowUpdate(false)} />
          )}
        </>
      );
    }

    const { unmount } = render(<DualHarness />);

    const updateEl = screen.getByTestId("slot-update");
    const trialEl = screen.getByTestId("slot-trial");
    expect(updateEl).toHaveAttribute("data-depth", "0");
    expect(trialEl).toHaveAttribute("data-depth", "1");
    expect(trialEl).toHaveAttribute("inert");
    // 2 stacked cards => 10px upward peek above front card top (720 - 10 = 710) + 12px gap => 202px clearance
    expect(document.documentElement.style.getPropertyValue("--mc-toast-bottom-clearance")).toBe(
      "202px",
    );

    // Dismissing front card promotes trial to depth 0 and shrinks clearance back to 192px (12px above 720).
    fireEvent.click(screen.getByRole("button", { name: "Close update" }));
    expect(screen.queryByTestId("slot-update")).toBeNull();
    expect(screen.getByTestId("slot-trial")).toHaveAttribute("data-depth", "0");
    expect(screen.getByTestId("slot-trial")).not.toHaveAttribute("inert");
    expect(document.documentElement.style.getPropertyValue("--mc-toast-bottom-clearance")).toBe(
      "192px",
    );

    unmount();
    Object.defineProperty(window, "innerHeight", { value: originalHeight, configurable: true });
  });

  it("publishes clearance including extraTopPx (e.g. What's New back-card peek) and cleans up on hide", () => {
    const originalHeight = window.innerHeight;
    Object.defineProperty(window, "innerHeight", { value: 900, configurable: true });

    function Harness({ active, extraTopPx }: { active: boolean; extraTopPx: number }) {
      const ref = useRef<HTMLDivElement>(null);
      useCornerCardClearance(ref, active, extraTopPx);
      return (
        <div
          ref={(node) => {
            ref.current = node;
            if (node) {
              node.getBoundingClientRect = () =>
                ({
                  top: 720,
                  bottom: 892,
                  left: 1060,
                  right: 1416,
                  width: 356,
                  height: 172,
                  x: 1060,
                  y: 720,
                  toJSON: () => {},
                }) as DOMRect;
            }
          }}
        />
      );
    }

    const { rerender, unmount } = render(<Harness active extraTopPx={20} />);
    // 900 - (720 - 20) + 12px gap = 212px clearance
    expect(document.documentElement.style.getPropertyValue("--mc-toast-bottom-clearance")).toBe(
      "212px",
    );

    rerender(<Harness active={false} extraTopPx={0} />);
    expect(document.documentElement.style.getPropertyValue("--mc-toast-bottom-clearance")).toBe("");

    unmount();
    Object.defineProperty(window, "innerHeight", { value: originalHeight, configurable: true });
  });
});
