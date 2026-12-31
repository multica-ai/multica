# Geometry: Radii, Concentric Nesting & 4px Grid

Multica's surface geometry follows four restrained rules shared across Web and Desktop.

## 1. Rectangular Radius Ladder (at default `--radius: 0.5rem` = 8px)

| Tier | Token / Value | Surfaces |
| --- | --- | --- |
| **Outer frame** | `rounded-dialog` / `rounded-board-column` / `rounded-2xl` (16px) | Dialogs, AlertDialogs, Board columns, Chat composer, Settings cards with nested blocks |
| **Surface / Overlay** | `rounded-page` / `rounded-card` / `rounded-menu` / `rounded-popover` / `rounded-xl` (12px) | Page canvas, Cards, Dropdown / Context / Select menus, Popovers & Property pickers, Toasts & Corner notices |
| **Control / Row** | `rounded-button` / `rounded-input` / `rounded-menu-item` / `rounded-board-card` / `rounded-nav-item` / `rounded-lg` (8px) | Buttons, Inputs, Menu & picker items, Board cards, Sidebar rows, Segmented control tracks |
| **Compact / Micro** | `rounded-button-sm` / `rounded-md` (6px), `rounded-sm` (4px) | Segmented control thumbs (`8 - 2 = 6px`), small buttons, chips, inline badges, chip close buttons |
| **Full circle** | `rounded-full` / `rounded-avatar` | Avatars, status dots, round composer submit buttons |

Avoid orphan multipliers (such as `calc(var(--radius) * 1.25)` = 10px) or arbitrary fixed pixel radii (`rounded-[10px]`).

## 2. Concentric Nesting Rule

- **Corner-hugging nesting (`padding < r_outer`)**: enforce `r_inner = max(min(4px, r_outer), r_outer - padding)` so rounded themes keep at least a `4px` inner floor while explicit square themes (`--radius: 0`) remain `0px` and explicit overrides still win.
  - Menus & Popovers: `12px` outer − `4px` (`p-1`) = `8px` item (`--menu-item-radius`).
  - Board columns: `16px` column − `8px` (`p-2`) = `8px` board card.
  - Chat composer: `16px` outer − `8px` (`px-2 pb-2`) = `8px` toolbar buttons.
  - Dialog close button: `16px` outer − `8px` (`top-2 right-2`) = `8px` close button.
  - Settings card nested banner: `16px` card − `8px` (`mx-2 mb-2`) = `8px` inset block.
  - Segmented controls / Tabs: `8px` track − `2px` (`p-0.5`) = `6px` active thumb.
- **Spacious nesting (`padding >= r_outer`)**: once an inner control sits well inside a spacious container (e.g. a dialog body with `16px+` padding), do not subtract down to `0px`; use the control's own semantic radius (`rounded-button` / `rounded-input`).

## 3. 4px Nested Spacing Grid

Container padding, section gaps, and card insets stick to the 4px rhythm: `4px` (`1`), `8px` (`2`), `12px` (`3`), `16px` (`4`), `20px` (`5`). Avoid half-grid container steps (`p-2.5`, `py-2.5`, `pt-2.5`, `pb-2.5`, `mt-2.5`, `mb-2.5`, `gap-2.5`, `gap-3.5`, `p-3.5`, `*-3.5`, `p-[3px]`) and asymmetric vertical/horizontal padding on symmetrical cards or overlays. Compact inline-control horizontal padding (`px-2.5` = 10px, matching `--button-padding-default`) and `2px` (`0.5`) segmented-track micro gaps are the intentional micro-control exceptions.

## 4. Progressive Continuous Corners (Squircle)

Rectangular rounded product surfaces (Web + Desktop) — including CSS-only editor/media containers via `corner-shape: var(--surface-corner-shape, round)` — default to `corner-shape: superellipse(1.5)` inside `@supports (corner-shape: superellipse(1.5))` in `packages/ui/styles/base.css`.

- Matches Multica's custom squircle icon geometry and macOS window curvature without overly boxy `squircle` (`n=2`) compression.
- Renders natively in Chromium 139+ (including Multica Desktop) with zero JS/SVG overhead, and falls back seamlessly to standard `border-radius` on browsers without `corner-shape`.
- Covers `::before` and `::after` of the same surfaces. `corner-shape` does not inherit, and `rounded-[inherit]` copies only the radius, so a hairline, highlight, or focus ring drawn as an overlay would otherwise keep a circular arc and split from its host at the corners. Overlays need no `corner-shape` of their own.
- Explicitly excludes `.rounded-full`, `.rounded-avatar`, and `.rounded-label` so avatars, pills, status dots, and circular send buttons remain true circles, along with the overlays drawn on them.
- Also excludes `rounded-page`, the frame that clips the whole page on Web and Desktop, along with its overlays. Chromium draws a superellipse clip through extra canvas-sized passes on every frame, which makes typing and window switches flicker or lag on high-resolution displays. The frame keeps its radius with a circular arc; the composer, cards, and other nested surfaces keep the superellipse.
