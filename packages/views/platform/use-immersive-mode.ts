import { useEffect } from "react";

type ImmersiveCapableAPI = {
  setImmersiveMode?: (immersive: boolean) => Promise<void> | void;
};

let activeHolders = 0;

function getDesktopAPI(): ImmersiveCapableAPI | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as unknown as { desktopAPI?: ImmersiveCapableAPI }).desktopAPI;
}

/**
 * Enter "immersive" mode for the lifetime of the component that calls it.
 *
 * On macOS desktop this hides the traffic-light window controls so full-screen
 * modals (e.g. create-workspace) can place UI in the top-left corner without
 * fighting the native controls' hit-test. On Windows desktop, whose caption
 * buttons cannot be hidden, it switches their glyphs to the light color so
 * they stay visible on the dark overlays; overlays pad around them with
 * `--window-controls-inset-end`. On web this is a no-op.
 *
 * `enabled=false` skips the IPC call (and cleanup) entirely, so a caller that
 * conditionally wants traffic lights visible — like onboarding, which has no
 * UI in the top-left and benefits from native window chrome — can opt out
 * without unmounting the hook.
 */
export function useImmersiveMode(enabled: boolean = true): void {
  useEffect(() => {
    if (!enabled) return;
    const api = getDesktopAPI();
    // Overlays nest (the attachment viewer opens on top of the deliverables
    // overview), so only the first holder enters and the last one leaves.
    activeHolders += 1;
    if (activeHolders === 1) api?.setImmersiveMode?.(true);
    return () => {
      activeHolders -= 1;
      if (activeHolders === 0) api?.setImmersiveMode?.(false);
    };
  }, [enabled]);
}
