"use client";

import { createContext, useContext, useLayoutEffect } from "react";

/** Only lazy rich-content previews have an outer height reservation. */
export const PreviewReadyContext = createContext<(() => void) | null>(null);

export function usePreviewReady(ready: boolean) {
  const release = useContext(PreviewReadyContext);
  useLayoutEffect(() => {
    if (ready) release?.();
  }, [ready, release]);
}
