import { clsx, type ClassValue } from "clsx"
import { extendTailwindMerge } from "tailwind-merge"

/**
 * The type scale's steps are role-named (`text-body`, `text-caption`), so
 * tailwind-merge cannot tell them apart from a colour utility: `text-<x>` is
 * ambiguous, and its built-in table only lists Tailwind's default sizes. Left
 * unconfigured it files every role step under text-colour, and then drops
 * whichever of `text-body` / `text-muted-foreground` came first as a conflict —
 * silently, so an element renders at the inherited 16px or in the wrong colour
 * with nothing in the source to explain it.
 *
 * Registering the steps as font-size restores the real conflict groups: size
 * beats size, colour beats colour, and the two coexist. Keep this list in sync
 * with the `--text-*` steps in `packages/ui/styles/tokens.css` and the
 * marketing-site `--text-site-*` steps in `apps/web/app/landing.css`.
 */
const twMerge = extendTailwindMerge({
  extend: {
    // Component radii from packages/ui/styles/theme-variables.css.
    theme: {
      radius: [
        "page",
        "card",
        "menu",
        "menu-item",
        "popover",
        "dialog",
        "tooltip",
        "input",
        "button",
        "button-sm",
        "avatar",
        "nav-item",
        "rail-item",
        "label",
        "issue-group-header",
        "board-column",
        "board-card",
      ],
      // Elevation shadows & motion curves from tokens.css / theme-variables.css.
      shadow: [
        "surface",
        "menu",
        "floating",
        "tooltip",
        "page",
        "board-card",
      ],
      ease: [
        "ui-out",
        "ui-in",
      ],
    },
    classGroups: {
      // Custom `@utility ring-hairline` in packages/ui/styles/base.css sets
      // ring width (`--tw-ring-shadow`), not colour. Without registering it
      // here, tailwind-merge files it under `ring-color` and drops it whenever
      // a colour utility (`ring-page-border`, `ring-surface-border`) follows.
      "ring-w": [
        {
          ring: ["hairline"],
        },
      ],
      z: [
        {
          z: ["sticky", "chrome", "overlay", "popover", "devtools"],
        },
      ],
      "font-size": [
        {
          text: [
            "micro",
            "caption",
            "label",
            "body",
            "body-lg",
            "title-sm",
            "title",
            "title-lg",
            "display-sm",
            "display",
            "site-display",
            "site-heading",
            "site-title",
            "site-card",
            "site-body",
            "site-small",
            "site-label",
          ],
        },
      ],
    },
  },
})

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}
