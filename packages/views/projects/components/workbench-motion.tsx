import { useLayoutEffect, useRef, useState, type ReactNode, type Ref } from "react";
import { motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";

export function WorkbenchDetail({ children }: { children: ReactNode }) {
  const present = useIsPresent();
  const reduced = useReducedMotion();
  const hidden = { opacity: 0, x: 8 };
  return (
    <motion.div
      data-testid="project-workbench-issue-detail"
      className="absolute inset-0 z-20 flex min-h-0 min-w-0 flex-col bg-page-canvas"
      inert={!present}
      initial={reduced ? false : hidden}
      animate={{ opacity: 1, x: 0, transition: { duration: reduced ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT } }}
      exit={{ ...hidden, transition: { duration: reduced ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }}
    >
      {children}
    </motion.div>
  );
}

export function WorkbenchActivityOverlay({
  children,
  label,
}: {
  children: ReactNode;
  label: string;
}) {
  const present = useIsPresent();
  const reduced = useReducedMotion();
  const hidden = { opacity: 0, x: 8 };
  return (
    <motion.div
      role="region"
      aria-label={label}
      data-testid="project-workbench-activity-overlay"
      className="absolute inset-0 z-10 flex min-h-0 min-w-0 flex-col bg-page-canvas"
      inert={!present}
      initial={reduced ? false : hidden}
      animate={{ opacity: 1, x: 0, transition: { duration: reduced ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT } }}
      exit={{ ...hidden, transition: { duration: reduced ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }}
    >
      {children}
    </motion.div>
  );
}

export function WorkbenchDrawer({
  children,
  compact,
  label,
  panelRef,
}: {
  children: ReactNode;
  compact: boolean;
  label: string;
  panelRef?: Ref<HTMLElement>;
}) {
  const present = useIsPresent();
  const reduced = useReducedMotion();
  const enter = { opacity: 0, x: 24 };
  const exit = { opacity: 0, x: 16 };
  return (
    <motion.aside
      ref={panelRef}
      tabIndex={-1}
      aria-label={label}
      data-testid="project-workbench-drawer"
      className={cn(
        "absolute inset-y-0 right-0 z-30 flex min-h-0 flex-col overflow-hidden bg-page-canvas outline-none",
        compact
          ? "inset-x-0 w-full"
          : "w-[424px] max-w-full border-l border-border shadow-floating",
      )}
      inert={!present}
      initial={reduced ? false : enter}
      animate={{ opacity: 1, x: 0, transition: { duration: reduced ? 0 : UI_MOTION_DURATION.standard, ease: UI_EASE_OUT } }}
      exit={{ ...exit, transition: { duration: reduced ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_IN } }}
    >
      {children}
    </motion.aside>
  );
}

export const CHAT_MIN = 360;
export const PROJECT_MIN = 320;

export function useWorkbenchWidth() {
  const frame = useRef<HTMLDivElement>(null);
  const [narrow, setNarrow] = useState(false);
  useLayoutEffect(() => {
    const node = frame.current;
    if (!node) return;
    const update = () => setNarrow(node.clientWidth < CHAT_MIN + PROJECT_MIN);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  return { frame, narrow };
}
