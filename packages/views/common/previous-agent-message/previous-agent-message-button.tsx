"use client";

import { motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { ArrowUp } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { PREVIOUS_AGENT_MESSAGE_ATTR } from "./use-previous-agent-message";

/** The upward counterpart of "Jump to latest"; `className` carries the surface's floating style. */
export function PreviousAgentMessageButton({
  label,
  onClick,
  className,
}: {
  label: string;
  onClick: () => void;
  className: string;
}) {
  const reduceMotion = useReducedMotion();
  const isPresent = useIsPresent();
  return (
    <motion.div
      {...{ [PREVIOUS_AGENT_MESSAGE_ATTR]: "" }}
      inert={!isPresent || undefined}
      initial={reduceMotion ? false : { opacity: 0, y: 8, scale: 0.92 }}
      animate={{
        opacity: 1,
        y: 0,
        scale: 1,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
      exit={
        reduceMotion
          ? { opacity: 0, transition: { duration: 0 } }
          : {
              opacity: 0,
              y: 6,
              scale: 0.92,
              transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
            }
      }
      className="pointer-events-none"
    >
      <TooltipHint label={label}>
        <Button
          type="button"
          variant="outline"
          size="sm"
          aria-label={label}
          // Keep focus in the composer when clicking the floating button.
          onPointerDown={(e) => e.preventDefault()}
          onClick={onClick}
          className={cn(className, "pointer-events-auto size-8 px-0")}
        >
          <ArrowUp className="shrink-0" />
        </Button>
      </TooltipHint>
    </motion.div>
  );
}
