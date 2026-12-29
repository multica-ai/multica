import { afterEach, describe, expect, it } from "vitest";
import { act, cleanup, render } from "@testing-library/react";
import { AnimatePresence, motion } from "motion/react";
import { cn } from "../lib/utils";
import { usePresenceClip } from "./use-presence-clip";

const ENTER_INITIAL = { opacity: 0, height: 0 };
const ENTER_OPEN = {
  opacity: 1,
  height: "auto",
  transition: { duration: 0.02 },
};
const ENTER_EXIT = {
  opacity: 0,
  height: 0,
  transition: { duration: 0.02 },
};

/** Advance Motion's rAF loop in `packages/ui`'s manual-rAF test environment. */
async function settleFrames(predicate: () => boolean, maxSteps = 40) {
  for (let i = 0; i < maxSteps; i += 1) {
    await act(async () => {
      flushRaf();
      await new Promise((r) => setTimeout(r, 5));
    });
    if (predicate()) return;
  }
}

function PresenceSlot({ reduceMotion = false }: { reduceMotion?: boolean }) {
  const { isPresent, clipping, markSettled } = usePresenceClip(reduceMotion);
  return (
    <motion.div
      data-testid="presence-slot"
      inert={!isPresent}
      initial={reduceMotion ? false : ENTER_INITIAL}
      animate={reduceMotion ? { opacity: 1, height: "auto", transition: { duration: 0 } } : ENTER_OPEN}
      exit={reduceMotion ? { opacity: 0, transition: { duration: 0 } } : ENTER_EXIT}
      onAnimationComplete={(definition) => {
        if (definition === ENTER_OPEN) markSettled();
      }}
      className={cn("flow-root", clipping && "overflow-hidden", !isPresent && "pointer-events-none")}
    >
      <span>Body</span>
    </motion.div>
  );
}

afterEach(() => {
  cleanup();
});

describe("usePresenceClip", () => {
  it("starts unclipped when already visible on AnimatePresence initial={false} mount", () => {
    const { getByTestId } = render(
      <AnimatePresence initial={false}>
        <PresenceSlot key="item" />
      </AnimatePresence>,
    );

    const slot = getByTestId("presence-slot");
    expect(slot).not.toHaveClass("overflow-hidden");
    expect(slot.style.overflow).toBe("");
  });

  it("clips while animating in and out, then clears overflow-hidden with no inline overflow", async () => {
    const { rerender, queryByTestId, getByTestId } = render(
      <AnimatePresence initial={false}>{null}</AnimatePresence>,
    );
    expect(queryByTestId("presence-slot")).toBeNull();

    rerender(
      <AnimatePresence initial={false}>
        <PresenceSlot key="item" />
      </AnimatePresence>,
    );

    expect(getByTestId("presence-slot")).toHaveClass("overflow-hidden");
    await settleFrames(() => !getByTestId("presence-slot").classList.contains("overflow-hidden"));
    expect(getByTestId("presence-slot")).not.toHaveClass("overflow-hidden");
    expect(getByTestId("presence-slot").style.overflow).toBe("");

    rerender(<AnimatePresence initial={false}>{null}</AnimatePresence>);
    const exiting = queryByTestId("presence-slot");
    if (exiting) {
      expect(exiting).toHaveClass("overflow-hidden");
      expect(exiting).toHaveAttribute("inert");
    }
    await settleFrames(() => queryByTestId("presence-slot") === null);
    expect(queryByTestId("presence-slot")).toBeNull();
  });

  it("clears overflow-hidden once settled when reopened mid-exit", async () => {
    const { rerender, getByTestId } = render(
      <AnimatePresence initial={false}>
        <PresenceSlot key="item" />
      </AnimatePresence>,
    );
    expect(getByTestId("presence-slot")).not.toHaveClass("overflow-hidden");

    rerender(<AnimatePresence initial={false}>{null}</AnimatePresence>);
    expect(getByTestId("presence-slot")).toHaveClass("overflow-hidden");

    rerender(
      <AnimatePresence initial={false}>
        <PresenceSlot key="item" />
      </AnimatePresence>,
    );
    expect(getByTestId("presence-slot")).toHaveClass("overflow-hidden");
    await settleFrames(() => !getByTestId("presence-slot").classList.contains("overflow-hidden"));
    expect(getByTestId("presence-slot")).not.toHaveClass("overflow-hidden");
    expect(getByTestId("presence-slot").style.overflow).toBe("");
  });

  it("never clips under reduced motion", () => {
    const { rerender, getByTestId } = render(
      <AnimatePresence initial={false}>{null}</AnimatePresence>,
    );

    rerender(
      <AnimatePresence initial={false}>
        <PresenceSlot key="item" reduceMotion />
      </AnimatePresence>,
    );

    const slot = getByTestId("presence-slot");
    expect(slot).not.toHaveClass("overflow-hidden");
    expect(slot.style.overflow).toBe("");
  });
});
