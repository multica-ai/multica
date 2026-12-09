# Mobile App Instructions

These rules apply only to `apps/mobile/`, in addition to the [root instructions](../../AGENTS.md). Paths below are relative to `apps/mobile/` unless prefixed with `packages/` or `.github/`.

## Sharing and Dependencies

- Mobile owns its UI, state, hooks, providers, API client, QueryClient, i18n, and build/release workflow, and pins Expo/React Native dependencies locally. Runtime imports from `@multica/core` are limited to pure utilities and platform-independent schemas through each module's own subpath (enforced by `eslint.config.js`); add missing subpaths to `packages/core/package.json`.
- Install SDK-aligned native packages with `pnpm exec expo install <package>` from `apps/mobile/`. Keep iOS runs routed through `scripts/ios-run.sh` (preserves `APP_ENV` and config plugins; avoid clean prebuilds in normal edit loops). Check new source paths with `git check-ignore -v <path>` against root ignore rules (`data/`, `build/`, `bin/`).

## Behavioral Parity

- Before implementing a feature, inspect its web/desktop implementation in `packages/views/` and `packages/core/` (endpoints, permissions, state transitions, display transforms, cross-cache side effects). Match product semantics while adapting UI/navigation to the phone; mirror behavior with mobile-owned caches/helpers preserving pagination, grouping, and visibility.
- Reuse `lib/inbox-display.ts` for inbox list display. Badge counts come from the server unread summary (`lib/unread-counts.ts`, `data/queries/inbox.ts`)—never derive them from the downloaded list. Inbox writes/events refresh both list and unread summary via `data/realtime/inbox-ws-updaters.ts`.

## UI Components

- Inspect existing rows, pickers, forms, and domain visuals before adding components; prefer native iOS/RN APIs (`Alert.prompt`, `Alert.alert`, `ActionSheetIOS`, native date/media/document pickers, `Share.share`, `expo-haptics`), then RNR (`npx @react-native-reusables/cli@latest add <name>`), then inline composition. A new generic primitive in `components/ui/` requires ≥3 callers and no suitable native/RNR alternative.
- Screens have titles, tab bars have icons, secondary labels use type-aware helpers, and multiple trailing row elements stack vertically. Check long text, keyboard, safe areas, scrolling, and both themes.

### Theming model

- `global.css` defines mobile color variables, `tailwind.config.js` maps classes, and `lib/theme.ts` supplies native style/navigation values (`THEME`, `NAV_THEME`). Update all three together when changing tokens.
- Preserve class-based light/dark/system switching via `lib/use-color-scheme.ts` and secure-store persistence. Keep mobile tokens local (never import web/desktop CSS). Read [docs/markdown-rendering-adr.md](docs/markdown-rendering-adr.md) before changing Markdown rendering or its native styling.

### Sheets and navigation

- Import navigation hooks, theme providers, and theme values from `expo-router` (direct `@react-navigation/*` imports are lint errors).
- Containers: native alert/prompt for confirmations/text prompts; native action sheet for short menus; Expo Router `presentation: "formSheet"` for long lists, search, forms, keyboard interactions, and all pickers in one attribute row (register under owning context in `app/(app)/[workspace]/_layout.tsx` reusing `SHEET_OPTIONS`); `presentation: "modal"` for multi-screen modal flows.
- Sheet bodies own their lookup/mutation and return with `router.back()`, check return destination when opened from another modal, and handle deep links without assuming cached records.
- Destructive swipes reveal an action requiring a tap (never auto-execute on full swipe); reuse `components/inbox/swipeable-inbox-row.tsx` with its one-shot haptic feedback.

## Data Layer & Realtime

- Use `fetchValidated` (GET) and `fetchValidatedWith` (writes with consumed responses) in `data/api.ts` with schemas/fallbacks (`data/schemas.ts`, `lib/parse-response.ts`); reserve raw `fetch` for writes with unused bodies. Forward each query's `signal`, preserve timeout/abort forwarding, request IDs/logging, and idempotent 401 cleanup in `app/_layout.tsx` (bearer auth, no browser cookie/CSRF plumbing).
- **Optimistic-update exception**: inbox mark-read may patch synchronously before navigation to prevent an unread row in the iOS transition snapshot; keep rollback capture and settle refresh inside the mutation (do not generalize to create/delete/leave).
- Keep listing subscriptions mounted in `RealtimeSubscriptions` (`app/(app)/[workspace]/_layout.tsx`); record subscriptions live on the owning screen and clean up on unmount/ID change. Use `useWSSubscriptions` and typed `ws.on` (update both `WSEventType` and `WSEventPayloadMap` in `packages/core/types/events.ts` for new protocol events).
- Updaters belong to the feature whose cache they change; patch when determinate, invalidate when uncertain. Each feature refreshes its affected caches on reconnect (including account-level projections); accept authoritative WS updates over local optimistic state without ad-hoc timestamp gates.

## Verification

From the repository root: `pnpm --filter @multica/mobile typecheck && pnpm --filter @multica/mobile lint && pnpm --filter @multica/mobile test` (root frontend checks exclude mobile). Preserve `scripts/ios-run.test.sh` coverage when editing the native build wrapper, and report unavailable simulator/device or cross-client checks honestly.
