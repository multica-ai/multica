"use client";

import { useEffect } from "react";
import { NAV_PREVIEW_PARAM, useNavPreviewStore, type NavPreviewStyle } from "@multica/core/navigation";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";

const STYLES: readonly NavPreviewStyle[] = ["g", "b"];

/**
 * Switches between the navigation styles under comparison (MUL-12800). It is a
 * strip of its own under the app rather than an overlay, so it never covers
 * the interface being judged. Rendered only in builds that opt in.
 */
export function NavPreviewSwitcher() {
  const { t } = useT("layout");
  const { pathname, searchParams, replace } = useNavigation();
  const style = useNavPreviewStore((s) => s.style);
  const setStyle = useNavPreviewStore((s) => s.setStyle);

  // The link's style is already applied; left in the URL it would override a
  // later switch on refresh.
  const linked = searchParams.has(NAV_PREVIEW_PARAM);
  useEffect(() => {
    if (!linked) return;
    const rest = new URLSearchParams(searchParams);
    rest.delete(NAV_PREVIEW_PARAM);
    const query = rest.toString();
    replace(query ? `${pathname}?${query}` : pathname);
  }, [linked, pathname, replace, searchParams]);

  return (
    <div
      role="group"
      aria-label={t(($) => $.nav_preview.label)}
      data-slot="nav-preview-switcher"
      className="flex h-9 shrink-0 items-center justify-center gap-3 border-t bg-page-canvas text-caption text-muted-foreground"
    >
      <span className="max-sm:hidden">{t(($) => $.nav_preview.label)}</span>
      <div className="flex gap-0.5 rounded-lg bg-muted p-0.5">
        {STYLES.map((value) => (
          <button
            key={value}
            type="button"
            aria-pressed={style === value}
            onClick={() => setStyle(value)}
            className={cn(
              "h-6 rounded-md px-2.5 whitespace-nowrap outline-none transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
              style === value && "bg-surface-raised text-foreground shadow-surface",
            )}
          >
            {t(($) => $.nav_preview[value])}
          </button>
        ))}
      </div>
    </div>
  );
}
