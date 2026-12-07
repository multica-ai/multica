import { useEffect } from "react";

/**
 * Windows draws its min/max/close buttons over the client area, so the top row
 * of each window has to keep clear of them, and the strip behind the buttons
 * has to be repainted whenever the theme changes. Both halves are Windows-only
 * and both are no-ops elsewhere, including where the overlay API is absent.
 */

/** Room the caption buttons take at the end of the top row, in px. */
export function captionInset(
  rect: { x: number; width: number } | null,
  innerWidth: number,
): number {
  if (!rect) return 0;
  return Math.max(0, Math.round(innerWidth - (rect.x + rect.width)));
}

/** sRGB bytes as `#rrggbb`. Null for a read that painted nothing at all. */
export function hexFromRgba(r: number, g: number, b: number, a: number): string | null {
  if (a === 0) return null;
  const channel = (value: number) => (value & 0xff).toString(16).padStart(2, "0");
  return `#${channel(r)}${channel(g)}${channel(b)}`;
}

/**
 * Any CSS color to `#rrggbb`. Goes through a 1x1 canvas because Chromium
 * serializes the app's `oklch()` tokens as `oklch(...)`, which a hex parser
 * cannot read; the canvas rasterizes them into sRGB bytes. Windows takes no
 * alpha for the overlay, so a translucent token lands on the canvas's black.
 */
export function toSrgbHex(color: string): string | null {
  if (!color) return null;
  const canvas = document.createElement("canvas");
  canvas.width = 1;
  canvas.height = 1;
  const context = canvas.getContext("2d");
  if (!context) return null;
  context.fillStyle = color;
  context.fillRect(0, 0, 1, 1);
  const [r, g, b, a] = context.getImageData(0, 0, 1, 1).data;
  return hexFromRgba(r, g, b, a);
}

/** The color a theme token resolves to, or null when no theme defines it. */
function resolveColorToken(name: string): string | null {
  const root = getComputedStyle(document.documentElement);
  if (!root.getPropertyValue(name).trim()) return null;
  // A probe element rather than the raw token, so a theme that points one
  // token at another resolves the chain.
  const probe = document.createElement("span");
  probe.style.color = `var(${name})`;
  probe.style.position = "absolute";
  probe.style.visibility = "hidden";
  document.body.appendChild(probe);
  try {
    return toSrgbHex(getComputedStyle(probe).color);
  } finally {
    probe.remove();
  }
}

export function useWindowsTitleBar(): void {
  useEffect(() => {
    if (window.desktopAPI.appInfo.os !== "windows") return;

    const root = document.documentElement;
    const overlay = (
      navigator as Navigator & {
        windowControlsOverlay?: {
          getTitlebarAreaRect: () => { x: number; width: number };
          addEventListener: (type: string, listener: () => void) => void;
          removeEventListener: (type: string, listener: () => void) => void;
        };
      }
    ).windowControlsOverlay;

    const syncInset = () => {
      root.style.setProperty(
        "--win-caption-inset",
        `${captionInset(overlay?.getTitlebarAreaRect() ?? null, window.innerWidth)}px`,
      );
    };

    let sent: string | null = null;
    let scheduled = false;
    const syncColors = () => {
      const color = resolveColorToken("--app-shell");
      const symbolColor = resolveColorToken("--foreground");
      if (!color || !symbolColor) return;
      const next = `${color} ${symbolColor}`;
      if (next === sent) return;
      sent = next;
      window.desktopAPI.setTitleBarOverlay(color, symbolColor);
    };
    // AppearanceSync rewrites <html> attributes and its theme stylesheets in
    // <head>, so one observer over both covers mode and theme changes. A
    // rewrite is several mutations; collapse them into a single send.
    const schedule = () => {
      if (scheduled) return;
      scheduled = true;
      const run = () => {
        scheduled = false;
        syncColors();
      };
      if (typeof requestAnimationFrame === "function") requestAnimationFrame(run);
      else setTimeout(run, 0);
    };
    const observer = new MutationObserver(schedule);
    observer.observe(root, { attributes: true });
    observer.observe(document.head, { childList: true, subtree: true, characterData: true });

    syncInset();
    syncColors();
    overlay?.addEventListener("geometrychange", syncInset);
    window.addEventListener("resize", syncInset);
    return () => {
      observer.disconnect();
      overlay?.removeEventListener("geometrychange", syncInset);
      window.removeEventListener("resize", syncInset);
      root.style.removeProperty("--win-caption-inset");
    };
  }, []);
}
