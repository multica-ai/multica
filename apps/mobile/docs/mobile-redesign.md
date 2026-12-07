# Mobile redesign: Cindy reference notes

MULT-4 redesigned the Multica mobile surfaces against the Cindy mobile app.
This note records the reference revision, the principles we kept, the
deliberate divergences, and the surfaces covered so the next change can
extend the same foundation instead of adding another local style.

## Reference

- Repository: `/Users/simon/Documents/Dev/cindy` (read-only; not modified)
- Revision: `7fabff1a0db6afe66f271de9cb38c640f619d3e7`
- Files studied:
  - `docs/design-rules/DESIGN.md` — visual theme, colour roles, type
    hierarchy, radius scale, shadow policy, motion tokens.
  - `docs/design-rules/cindy-design-system.md` — document index and the
    mobile-specific decisions it points to.
  - `apps/mobile/docs/mobile-design-guide.md` — the authoritative mobile
    rules: ivory light / neutral dark palette, five text tiers, 11-step type
    scale, four radius tiers, section and row conventions.
- Reference surfaces: the mobile task home/list, conversation surface,
  composer, task detail, project detail, settings groups, and their empty,
  loading, error, and confirmation states.

## What Multica looked like before

The mobile app was still on the shadcn/RNR defaults: pure white and pure
black surfaces, a five-tier surface ladder designed for web cards, eight
radius values (`3/4/6/8/12/16/20/24`), and ad-hoc 12/14/16/18/24px type
choices. Scope selectors were outline buttons, section labels were
letter-spaced 12px text with full-width rules, and buttons carried small
shadows. Functionality was complete; the hierarchy and surface rhythm were
not yet a designed mobile system.

## Gaps identified

| Area | Cindy reference | Multica before | Change in this pass |
| --- | --- | --- | --- |
| Page background | Warm ivory light, warm-neutral near-black dark | Pure white / near-black | Warm neutral `background`, `card`, `secondary`, `surface-sunken` |
| Surface layering | Three roles: surface, card, board hairline; no page-level card stack | Five web elevation tiers, shadows on controls | Page stays flat; cards use `card` + 1px border; buttons have no shadow |
| Text hierarchy | Five ordered tiers, lighter tiers never bold | Foreground / muted-foreground only | `foreground` → `muted-foreground` → `text-tertiary` → `text-placeholder` |
| Type scale | Role-named scale, every style paired with a line height | Tailwind defaults mixed with arbitrary sizes | Added `text-micro` … `text-display` role pairs |
| Radius | Four roles: micro, control, container, pill | Eight values, cards at 16 | Use 4 for micro marks, 8 for controls, 12 for containers, pill for actions |
| Headers | Large-title roots, compact bars on conversation screens | 48pt title row everywhere | Large-title tab roots; compact 56pt bar when a screen supplies its own centre control |
| Lists | Quiet rows, section eyebrows, inset hairlines | Outline scope buttons, full-width rules, dense one-line rows | Segmented scope control, eyebrow section headers, two-line issue rows, inset separators |
| Composer | Card-coloured input on a flat page, 44pt controls | Chip-coloured input, 32pt toolbar targets | Card-coloured composer shell, 36pt visual / 40pt hit targets, theme-aware placeholder |
| States | One empty-state composition with a quiet glyph disc | Per-screen text-only empty states and centred spinners | Shared `EmptyState`, `ErrorState`, `ListSkeleton` |

## Principles adopted

1. **One flat page surface, hairlines for structure.** Page structure never
   shifts background colour; cards and rows lift with `card` plus a 1px
   `border`. Shadows are reserved for floating menus and native sheets.
2. **Role-named typography.** Screens pick a role (`text-title`,
   `text-body-sm`, `text-footnote`, `text-micro`) instead of a visual size.
   Every role carries its line height.
3. **Quiet rows, loud group labels.** Section eyebrows carry the grouping
   signal, so rows stay neutral. Counts are plain tabular numerals.
4. **Pill actions, 44pt targets.** Buttons are pills; icon actions keep a
   40pt visual box with extra hit slop. Destructive actions still require a
   second, explicit tap.
5. **State is semantic, not decorative.** Brand blue is reserved for
   selection, unread, and primary links. Success, warning, and destructive
   keep their Multica meanings; no Cindy status palette was imported.
6. **Motion follows the platform.** The segmented-control thumb uses a
   200ms ease-out slide and snaps under reduced motion. Existing swipe
   haptics, native sheets, and confirmation alerts are unchanged.

## Deliberate divergences from Cindy

- **Brand:** Multica keeps its blue (`225 71% 58%`) instead of Cindy's red
  and teal. A separate `brand-text` value keeps small blue text at 4.5:1 on
  both themes while the fill colour stays white-on-blue for badges.
- **Status colours:** task status, priority, and agent state keep the
  Multica catalog. Cindy's Heart Orange / teal meanings were not copied.
- **Radius tokens:** the shared web/mobile radius contract is unchanged.
  The mobile UI now uses a four-role subset of the existing ladder rather
  than redefining the cross-platform tokens.
- **Information architecture:** routes, tabs, sheets, permissions, data
  flow, and copy keys are unchanged. This pass is a visual and interaction
  foundation, not a navigation rewrite.

## Covered surfaces

- Navigation shell: bottom tab bar, large-title tab headers, More menu,
  workspace switcher and workspace surface.
- Inbox: large title, unread/read rows, swipe-to-archive, empty, loading,
  error, pull-to-refresh.
- My Issues and workspace Issues: segmented scopes, active-filter chips,
  status sections, rows, empty, loading, error.
- Chat: compact session header, session list sheet, message bubbles,
  empty conversation starters, composer, attachment/mention chips, offline
  and runtime banners.
- Issue detail: identifier/title header, attribute chips, agent activity
  row, description, timeline activity label, comment cards, resolved
  threads, inline composer.
- Project detail: header/progress, grouped properties, resources, related
  issues, empty/error states.
- Shared states and primitives: `Header`, `SectionHeader`, `EmptyState`,
  `ErrorState`, `ListSkeleton`, `IssueScopeTabs`, `Button`, `IconButton`,
  `TextField`, `AutosizeTextArea`, `Skeleton`.
- Authentication entry points: login, verification and workspace picker
  typography/fields.

## Sheet layout constraint

`chat-sessions` and `switch-workspace` are `formSheet` routes. Their root
must stay a plain `flex-1` `View`: do not add a page background class, and
keep the sheet's own header outside the `ScrollView`. Putting the header
inside the scroller produced a blank or overlapping sheet in the native
iOS 26 `formSheet`; the current structure renders correctly in light and
dark and should be rechecked in the simulator before either is moved.

## Localization

New copy is limited to `issues.empty.title` (“No tasks here” / “这里没有任务”
/ “這裡沒有任務”). All other screens reuse existing keys. The mobile
resource test still checks that every locale exposes the same keys.

## Verification

- Code checks: mobile `typecheck`, `lint`, and `test` pass. The test run
  covers 53 files / 440 tests and keeps the `scripts/ios-run.test.sh`
  assertions. The radius/token guard and `pnpm test:scripts` also pass.
- Widths: iPhone SE (3rd generation) at 375pt, iPhone 16e at 390pt, and
  iPhone 16 Plus at 430pt. The installed iOS 26 runtime rejects the
  320pt iPhone SE (1st generation) device type, so 320pt was reviewed from
  the layout rules rather than exercised in the simulator.
- Themes: the same Inbox, My Issues, Chat, chat-sessions, workspace
  switch, issue filter, issue detail, and project detail surfaces were
  captured in system light and system dark at 390pt. Inbox, My Issues, issue
  detail, and project detail were also checked at 375pt and 430pt.
- States: the shared empty/loading/error compositions are exercised by the
  existing component tests; the runtime sweep above covers populated lists,
  long bilingual titles, sheet presentation, and both colour schemes.
- Not re-captured in this final sweep: software-keyboard open state and the
  OS reduced-motion switch. Those paths are unchanged in structure; the
  segmented thumb reads `useReducedMotion` and snaps instead of animating.

## Screenshots

Captured on iPhone 16e (390pt, iOS 26.0), system light and dark.

| Surface | Light | Dark |
| --- | --- | --- |
| Inbox | ![Inbox light](redesign/inbox-light.png) | ![Inbox dark](redesign/inbox-dark.png) |
| My Issues | ![My Issues light](redesign/my-issues-light.png) | ![My Issues dark](redesign/my-issues-dark.png) |
| Chat | ![Chat light](redesign/chat-light.png) | ![Chat dark](redesign/chat-dark.png) |
| Issue detail | ![Issue detail light](redesign/issue-light.png) | ![Issue detail dark](redesign/issue-dark.png) |
| Project detail | ![Project detail light](redesign/project-light.png) | ![Project detail dark](redesign/project-dark.png) |
| Chat sessions sheet | ![Chat sessions light](redesign/chat-sessions-light.png) | ![Chat sessions dark](redesign/chat-sessions-dark.png) |
| Issue filter sheet | ![Issue filter light](redesign/filter-light.png) | ![Issue filter dark](redesign/filter-dark.png) |
| Workspace switch sheet | ![Workspace switch light](redesign/switch-workspace-light.png) | ![Workspace switch dark](redesign/switch-workspace-dark.png) |
