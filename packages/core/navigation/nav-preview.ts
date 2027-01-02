import { create } from "zustand";

/**
 * Two candidate navigation styles under comparison (MUL-12800): `g` is the
 * light icon rail, `b` the dark labelled rail. They exist only in builds that
 * opt in (`NEXT_PUBLIC_NAV_PREVIEW` / `VITE_NAV_PREVIEW`), and the choice lasts
 * for the browser session: it is not a user preference.
 */
export type NavPreviewStyle = "g" | "b";

export const NAV_PREVIEW_PARAM = "nav";
const STORAGE_KEY = "multica_nav_preview_style";

function parseStyle(value: string | null): NavPreviewStyle | null {
  return value === "g" || value === "b" ? value : null;
}

/** `?nav=g` / `?nav=b` opens a style directly; otherwise the session's last one. */
export function readNavPreviewStyle(): NavPreviewStyle {
  if (typeof window === "undefined") return "g";
  try {
    const linked = parseStyle(new URLSearchParams(window.location.search).get(NAV_PREVIEW_PARAM));
    if (linked) window.sessionStorage.setItem(STORAGE_KEY, linked);
    return linked ?? parseStyle(window.sessionStorage.getItem(STORAGE_KEY)) ?? "g";
  } catch {
    return "g";
  }
}

interface NavPreviewState {
  style: NavPreviewStyle;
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

/** The style to render, or null where the build does not opt in. */
export function useNavPreviewStyle(enabled: boolean): NavPreviewStyle | null {
  const style = useNavPreviewStore((s) => s.style);
  return enabled ? style : null;
}
