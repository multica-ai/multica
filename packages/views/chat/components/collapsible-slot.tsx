"use client";

import type { ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { usePresenceClip } from "@multica/ui/hooks/use-presence-clip";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";

const SLOT_INITIAL = { opacity: 0, height: 0 };
const SLOT_OPEN = {
  opacity: 1,
  height: "auto",
  transition: { duration: UI_MOTION_DURATION.standard, ease: UI_EASE_OUT },
};
const SLOT_EXIT = {
  opacity: 0,
  height: 0,
  transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
};

function CollapsibleSlotInner({
  slotKey,
  children,
}: {
  slotKey: string;
  children: ReactNode;
}) {
  const { isPresent, clipping, markSettled } = usePresenceClip();
  return (
    <motion.div
      data-slot={slotKey}
      inert={!isPresent}
      initial={SLOT_INITIAL}
      animate={SLOT_OPEN}
      exit={SLOT_EXIT}
      onAnimationComplete={(definition) => {
        if (definition === SLOT_OPEN) markSettled();
      }}
      className={cn(
        "flow-root shrink-0",
        clipping && "overflow-hidden",
        !isPresent && "pointer-events-none",
      )}
    >
      {children}
    </motion.div>
  );
}

export function CollapsibleSlot({
  slotKey,
  visible,
  children,
}: {
  slotKey: string;
  visible: boolean;
  children: ReactNode;
}) {
  const reduceMotion = useReducedMotion();

  if (reduceMotion) {
    return visible ? (
      <div data-slot={slotKey} className="flow-root shrink-0">
        {children}
      </div>
    ) : null;
  }

  return (
    <AnimatePresence initial={false}>
      {visible && (
        <CollapsibleSlotInner key={slotKey} slotKey={slotKey}>
          {children}
        </CollapsibleSlotInner>
      )}
    </AnimatePresence>
  );
}
