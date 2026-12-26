"use client";

import { useEffect, useState } from "react";
import { UI_MOTION_DURATION } from "@multica/ui/lib/motion";

import { useIsNavigating } from "../navigation";

// 2px top-of-content progress bar shown while a transition-wrapped
// push/replace is mid-flight. Indeterminate by design — we don't know
// when the next route will commit, just that it's coming.
//
// The container stays mounted so it can fade out over 200ms instead of
// vanishing in one frame. The inner sweep is mounted only while navigating
// (plus the fade-out tail); leaving its `infinite` keyframe animation
// running while hidden would burn paints on every dashboard view.
//
// The tail is timed rather than tied to `transitionend`: a navigation that
// settles before the fade-in gets going never transitions opacity, so no
// `transitionend` fires and the sweep would keep running behind opacity 0.
// One duration drives both the CSS fade and the unmount timer.
const FADE_MS = UI_MOTION_DURATION.standard * 1000;

export function NavigationProgress() {
  const isNavigating = useIsNavigating();
  const [renderSweep, setRenderSweep] = useState(false);

  useEffect(() => {
    if (isNavigating) {
      setRenderSweep(true);
      return;
    }
    const timer = setTimeout(() => setRenderSweep(false), FADE_MS);
    return () => clearTimeout(timer);
  }, [isNavigating]);

  return (
    <div
      aria-hidden
      data-visible={isNavigating ? "true" : "false"}
      className="pointer-events-none absolute inset-x-0 top-0 z-50 h-0.5 overflow-hidden opacity-0 transition-opacity data-[visible=true]:opacity-100"
      style={{ transitionDuration: `${FADE_MS}ms` }}
    >
      {renderSweep && (
        <div
          className="h-full w-1/3 animate-nav-progress-sweep bg-brand"
          style={{
            boxShadow:
              "0 0 8px color-mix(in oklab, var(--brand) 60%, transparent), 0 0 2px color-mix(in oklab, var(--brand) 80%, transparent)",
          }}
        />
      )}
    </div>
  );
}
