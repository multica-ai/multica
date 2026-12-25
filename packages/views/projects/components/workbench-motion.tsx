import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";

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
