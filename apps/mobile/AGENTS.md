# Mobile App Instructions

Applies to `apps/mobile/` in addition to [root AGENTS.md](../../AGENTS.md). Paths are relative to `apps/mobile/`.

## Boundaries & Build
- Mobile owns its UI, state, hooks, providers, API client, QueryClient, i18n, and release workflow (pin Expo/RN versions locally; install native packages with `pnpm exec expo install <pkg>`).
- Runtime imports from `@multica/core` are limited to pure utilities and schemas via narrow subpaths (enforced by `eslint.config.js`). Add missing subpaths to `packages/core/package.json`.
- Route iOS runs through `scripts/ios-run.sh` (preserves `APP_ENV` and config plugins). Check new source paths with `git check-ignore -v <path>`.

## Behavioral Parity
- Before implementing a feature, inspect its web/desktop behavior in `packages/views/` and `packages/core/` (endpoints, permissions, state transitions, cross-cache side effects). Match product semantics; adapt layout to phone.
- Reuse `lib/inbox-display.ts` and server unread summary (`lib/unread-counts.ts`, `data/queries/inbox.ts`); never derive badge counts from the downloaded list. Inbox writes/events refresh both list and unread summary via `data/realtime/inbox-ws-updaters.ts`.

## UI, Theming & Navigation
- Prefer native iOS/RN APIs (`Alert.prompt`, `Alert.alert`, `ActionSheetIOS`, native pickers, `Share.share`, `expo-haptics`), then RNR (`npx @react-native-reusables/cli@latest add <name>`), then inline composition. A new generic primitive in `components/ui/` requires ≥3 callers.
- Keep `global.css`, `tailwind.config.js`, and `lib/theme.ts` (`NAV_THEME`) in sync; never import web/desktop CSS. Read [docs/markdown-rendering-adr.md](docs/markdown-rendering-adr.md) before changing Markdown rendering.
- Containers: alerts/prompts for confirmations, native action sheets for short menus, `presentation: "formSheet"` for pickers/forms/search (all pickers in one attribute row use `formSheet` and share `SHEET_OPTIONS` in `app/(app)/[workspace]/_layout.tsx`), `presentation: "modal"` for multi-screen flows.
- Destructive swipes reveal an action requiring a tap (never auto-execute); reuse `components/inbox/swipeable-inbox-row.tsx`.

## Data & Realtime
- Use `fetchValidated` / `fetchValidatedWith` (`data/api.ts`) with Zod schemas + fallbacks (`data/schemas.ts`, `lib/parse-response.ts`); forward query `signal`; preserve timeout/abort and idempotent 401 cleanup in `app/_layout.tsx` (bearer auth, no cookies/CSRF).
- Exception to root optimistic-update rule: inbox mark-read may patch synchronously before navigation with rollback capture and settle refresh.
- Keep listing subscriptions mounted in `RealtimeSubscriptions` (`app/(app)/[workspace]/_layout.tsx`); record subscriptions live on the owning screen and clean up on unmount/ID change. Each feature refreshes its own caches on reconnect. Accept authoritative WS updates over local optimistic state.

## Verification
Run from repo root: `pnpm --filter @multica/mobile typecheck && pnpm --filter @multica/mobile lint && pnpm --filter @multica/mobile test`. Report unavailable simulator/native or cross-client checks honestly.
