import { create } from "zustand";

/**
 * Navigation styles under comparison (MUL-12800). `classic` is the shipped
 * classic shell and `fused` the same shell with its rail and sidebar on one
 * surface; `g` (light icons) and `b` (dark labels) are earlier candidates with
 * a rail of their own. They exist only in builds that opt in
 * (`NEXT_PUBLIC_NAV_PREVIEW` / `VITE_NAV_PREVIEW`), and the choice lasts for the
 * browser session: it is not a user preference.
 */
export type NavPreviewStyle = "classic" | "fused" | NavRailStyle;
/** The candidates that replace the rail and give the Inbox its own space. */
export type NavRailStyle = "g" | "b";

export const NAV_PREVIEW_STYLES: readonly NavPreviewStyle[] = ["classic", "fused", "g", "b"];

export const NAV_PREVIEW_PARAM = "nav";
const STORAGE_KEY = "multica_nav_preview_style";

function parseStyle(value: string | null | undefined): NavPreviewStyle | null {
  return NAV_PREVIEW_STYLES.find((style) => style === value) ?? null;
}

/** `?nav=fused` opens a style directly; otherwise the session's last one, if any. */
export function readNavPreviewStyle(): NavPreviewStyle | null {
  if (typeof window === "undefined") return null;
  try {
    const linked = parseStyle(new URLSearchParams(window.location.search).get(NAV_PREVIEW_PARAM));
    if (linked) window.sessionStorage.setItem(STORAGE_KEY, linked);
    return linked ?? parseStyle(window.sessionStorage.getItem(STORAGE_KEY));
  } catch {
    return null;
  }
}

interface NavPreviewState {
  style: NavPreviewStyle | null;
  setStyle: (style: NavPreviewStyle) => void;
}

export const useNavPreviewStore = create<NavPreviewState>()((set) => ({
  style: readNavPreviewStyle(),
  setStyle: (style) => {
    try {
      window.sessionStorage.setItem(STORAGE_KEY, style);
    } catch {
      // Session storage can be unavailable; the choice then lasts until reload.
    }
    set({ style });
  },
}));

/**
 * The style to render, or null where the build does not opt in. `setting` is the
 * build's variable: `1` offers the preview, a style name also picks the one it opens on.
 */
export function useNavPreviewStyle(setting: string | undefined): NavPreviewStyle | null {
  const chosen = useNavPreviewStore((s) => s.style);
  const initial = setting === "1" ? "fused" : parseStyle(setting);
  return initial && (chosen ?? initial);
}

export function navRailStyle(style: NavPreviewStyle | null): NavRailStyle | null {
  return style === "g" || style === "b" ? style : null;
}
