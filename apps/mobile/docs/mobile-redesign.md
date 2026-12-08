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
| Headers | Compact native bars with a centred title and circular trailing actions | 48pt title row everywhere; large-title tab roots put actions above the title | One 56pt row on every tab root: title left, 40pt circular actions right; the chat title stays centred but is capped at 48% so trailing actions never overlap it |
| Lists | Quiet rows, section eyebrows, inset hairlines | Outline scope buttons, full-width rules, dense one-line rows | Segmented scope control, eyebrow section headers, two-line issue rows, inset separators |
| Composer | Floating card/pill input with 44pt controls | Flat chip-coloured input, 32pt toolbar targets | Collapsed pill and 24pt-radius floating card; 40pt circular tools, 44pt send/stop, keyboard-sticky |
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

- Navigation shell: bottom tab bar, single-row tab headers, More menu,
  workspace switcher and workspace surface.
- Inbox: single-row header, unread/read rows, swipe-to-archive, empty, loading,
  error, pull-to-refresh.
- My Issues and workspace Issues: segmented scopes, active-filter chips,
  status sections, rows, empty, loading, error.
- Chat: compact centred session title bar, session list sheet, agent picker,
  message bubbles, empty conversation starters, floating composer,
  attachment/mention chips, offline and runtime banners.
- Issue detail: identifier/title header, attribute chips, agent activity
  row, description, timeline activity label, comment cards, resolved
  threads, inline composer.
- Project detail: header/progress, grouped properties, resources, related
  issues, empty/error states.
- Overlays and modals: shared sheet header (title, optional action, explicit
  close), chat sessions, issue filters, workspace switch, agent picker,
  new-issue modal, issue/project edit forms, search fields.
- Shared states and primitives: `Header`, `SectionHeader`, `EmptyState`,
  `ErrorState`, `ListSkeleton`, `IssueScopeTabs`, `Button`, `IconButton`,
  `TextField`, `AutosizeTextArea`, `Skeleton`.
- Authentication entry points: login, verification and workspace picker
  typography/fields.

## Sheet layout constraint

`chat-sessions`, `issues-filter`, and `switch-workspace` are `formSheet`
routes. Render exactly two direct children: `<SheetHeader />` and one
`ScrollView` (or the sheet's single content view). Do not wrap them in a
page `View`, and do not put the header inside the scroller.

iOS 26 `RNSScreenContentWrapper` finds the scroll view as the second native
subview and sizes it from the first subview's height. A page wrapper adds a
third subview, so the scroller starts at y=0 and paints rows over the
header. `SheetHeader` sets `collapsable={false}` so Fabric keeps it as the
first subview. Metro logs `FormSheet with ScrollView expects at most 2
subviews` when this regresses; recheck a formSheet in the simulator before
moving the structure.

## Floating composer

The chat composer is an overlay, not a bottom bar. `chat.tsx` gives the
transcript the whole content box and positions the composer (plus the
offline / runtime banners) with `absolute inset-x-0 bottom-0` inside the
`KeyboardAvoidingView`, so rows scroll behind it instead of stopping on its
top edge.

- The composer reports its height through `onLayout`; `ChatMessageList`
  pads its last row by that height plus the wash, which keeps the newest
  message fully scrollable above the glass.
- `MessageComposer` takes `surface="floating"`, which drops the page-coloured
  band behind the pill and the expanded card. On iOS 26+ the pill and the
  expanded card are the glass itself (`GlassView` fills the rounded shape
  behind the content, with a white hairline rim); elsewhere they keep the
  translucent `bg-card/95` token surface, border and shadow. Chat and the
  issue detail composer share it, so a comment and a chat message look like
  the same surface.
- `ComposerFade` stacks `bg-background` bands (almost clear at the top to
  solid at the bottom) over the composer's height plus 40pt. It fades the
  transcript out before the composer's gutters without pulling in a gradient
  dependency, and it is `pointerEvents="none"` so scrolling and taps pass
  through.
- Keyboard: `KeyboardAvoidingView` keeps `behavior="padding"`, so the
  overlay rides up with the keyboard while the list shrinks with the same
  container. The issue detail also drops the home-indicator inset while the
  keyboard is up, so the composer does not float above a gap.
- Issue detail uses the same overlay: `TimelineList` owns the content box and
  pads its last row by the measured composer height plus the wash, and both
  `ChatMessageList` and `TimelineList` take a `bottomInset` prop for it.

## Localization

New copy is limited to `issues.empty.title` (“No tasks here” / “这里没有任务”
/ “這裡沒有任務”). All other screens reuse existing keys. The mobile
resource test still checks that every locale exposes the same keys.

## Verification

- Code checks: mobile `typecheck`, `lint`, and `test` pass. The test run
  covers 53 files / 440 tests and keeps the `scripts/ios-run.test.sh`
  assertions. The radius/token guard and `pnpm test:scripts` also pass.
- Widths: 375pt, 390pt, and 430pt simulators. Inbox was checked at all
  three widths; the chat title with a long agent name and session subtitle
  was checked at 375pt and 390pt; the expanded composer was checked at
  375pt and 390pt. The installed iOS 26 runtime rejects the 320pt iPhone SE
  (1st generation) device type, so 320pt was reviewed from the layout rules
  rather than exercised in the simulator.
- Themes: Inbox, My Issues, Chat, chat-sessions, workspace switch, issue
  filter, issue detail, the expanded composer, agent picker, and new-issue
  modal were captured in system light and system dark at 390pt.
- Keyboard: the expanded composer was checked with the software keyboard
  open at 375pt and 390pt. The tool row stays inside the card with no
  clipped or overflowing controls.
- Sheets: chat-sessions, issue filter, workspace switch, and the agent
  picker were exercised after the two-subview fix; their headers stay
  fixed above the list and Metro reports no formSheet layout warning.
- States: the shared empty/loading/error compositions are exercised by the
  existing component tests; the runtime sweep above covers populated lists,
  long bilingual titles, sheet presentation, and both colour schemes.
- Not re-captured in this final sweep: the OS reduced-motion switch. That
  path is unchanged in structure; the segmented thumb reads
  `useReducedMotion` and snaps instead of animating.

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

Interaction chrome:

| Surface | Light | Dark |
| --- | --- | --- |
| Composer collapsed | ![Composer collapsed light](redesign/composer-collapsed-light.png) | ![Composer collapsed dark](redesign/composer-collapsed-dark.png) |
| Composer expanded | ![Composer expanded light](redesign/composer-expanded-light.png) | ![Composer expanded dark](redesign/composer-expanded-dark.png) |
| Agent picker | ![Agent picker light](redesign/agent-picker-light.png) | ![Agent picker dark](redesign/agent-picker-dark.png) |
| New issue modal | ![New issue light](redesign/new-issue-modal-light.png) | ![New issue dark](redesign/new-issue-modal-dark.png) |
