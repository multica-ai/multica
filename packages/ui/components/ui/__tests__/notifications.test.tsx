import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { ReducedMotionProvider } from "@multica/ui/lib/reduced-motion";
import {
  CornerNoticeCard,
  CornerNoticeStack,
  useCornerCardClearance,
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
    // Errors are announced in the assertive alert region.
    expect(screen.getByRole("alert")).toHaveTextContent("Sync failed");
  });

  it("morphs a loading toast into success in place via toast.promise", async () => {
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

    await act(async () => {
      resolveJob("workspace.zip");
      await job;
    });

    await waitFor(() => {
      expect(toastList().getByText("Exported workspace.zip")).toBeInTheDocument();
      expect(document.querySelector('[data-sonner-toast][data-type="success"]')).not.toBeNull();
    });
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

    // Under reduced motion, countdown hairline bar is suppressed.
    expect(document.querySelector(".mc-toast-timer")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Dismiss notification" }));

    await waitFor(() => {
      expect(toastList().queryByText("Saved locally")).not.toBeInTheDocument();
    });
    expect(onDismiss).toHaveBeenCalledTimes(1);
  });

  it("dismisses focused toast on Escape", async () => {
    render(
      <ReducedMotionProvider value={true}>
        <Toaster />
      </ReducedMotionProvider>,
    );

    act(() => {
      toast.success("Press Escape to dismiss", { duration: Number.POSITIVE_INFINITY });
    });

    await waitFor(() => {
      expect(toastList().getByText("Press Escape to dismiss")).toBeInTheDocument();
    });

    const toastEl = document.querySelector<HTMLElement>("[data-sonner-toast]")!;
    fireEvent.keyDown(toastEl, { key: "Escape" });

    await waitFor(() => {
      expect(toastList().queryByText("Press Escape to dismiss")).not.toBeInTheDocument();
    });
  });
});

describe("CornerNoticeCard, CornerNoticeStack & clearance", () => {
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

    fireEvent.click(screen.getByRole("button", { name: "Dismiss update" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("stacks notices and promotes the next card when the front card is dismissed", async () => {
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

    fireEvent.click(screen.getByRole("button", { name: "Dismiss First notice" }));
    expect(onDismiss).toHaveBeenCalledWith(notices[0]);

    await waitFor(() => {
      expect(screen.queryByText("First notice")).not.toBeInTheDocument();
    });
    const remaining = document.querySelectorAll("article");
    expect(remaining).toHaveLength(1);
    expect(remaining[0]).toHaveAttribute("data-depth", "0");
  });

  it("publishes and cleans up --mc-toast-bottom-clearance while a corner card is visible", () => {
    const originalHeight = window.innerHeight;
    Object.defineProperty(window, "innerHeight", { value: 900, configurable: true });

    function Harness({ active }: { active: boolean }) {
      const ref = useRef<HTMLDivElement>(null);
      useCornerCardClearance(ref, active);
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

    const { rerender, unmount } = render(<Harness active />);
    // 900 - 720 + 12px gap = 192px clearance
    expect(document.documentElement.style.getPropertyValue("--mc-toast-bottom-clearance")).toBe(
      "192px",
    );

    rerender(<Harness active={false} />);
    expect(document.documentElement.style.getPropertyValue("--mc-toast-bottom-clearance")).toBe("");

    unmount();
    Object.defineProperty(window, "innerHeight", { value: originalHeight, configurable: true });
  });
});
