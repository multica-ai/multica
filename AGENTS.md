# Repository Instructions

Multica is a task management platform where people and agents collaborate on issues. Architecture boundaries, icon imports, visual/radius/focus/motion/typography tokens, dependency catalogs, test cache inputs, and SQL migration safety rules (no foreign keys/cascades, `CREATE [UNIQUE] INDEX CONCURRENTLY` in single-statement files, cleanup registration, `gofmt`) are enforced by ESLint, Go tests, and CI check scripts—run the checks below rather than relying on memory.

## Engineering Restraint

- **Challenge premises before building**: If a literal constraint drives disproportionate complexity, surface the trade-off and simpler alternative before designing around it.
- **Reuse before inventing**: Prefer existing repo mechanisms and mature libraries over hand-rolled parsers, engines, or parallel/dual-written state machines.
- **Simplify instead of recursive patching**: When fixing an edge case requires another defensive layer or state machine, step back and simplify the underlying rule rather than piling on patches.
- **Match rigor to blast radius**: Be strict on migrations, persistence, auth, concurrency, and public APIs; keep UI polish and convenience features lean without speculative abstractions or unrequested internal shims.

## Scope and On-Demand References

- Before editing `apps/mobile/`, read [apps/mobile/AGENTS.md](apps/mobile/AGENTS.md).
- For naming, i18n glossary, or Chinese UI/docs copy, read [conventions.mdx](apps/docs/content/docs/developers/conventions.mdx) and [conventions.zh.mdx](apps/docs/content/docs/developers/conventions.zh.mdx).
- For layout-changing UI motion (overlays, expand/collapse, list rows, drag and drop, content switches, indicators, value feedback), read [packages/ui/docs/motion.md](packages/ui/docs/motion.md), reuse `@multica/ui` primitives + the 4-tier motion ladder (`100 / 150 / 200 / 260ms`, `ease-ui-out / ease-ui-in / ease-ui-spring`) enforced by `pnpm check:ui-motion`, and provide a GIF and `scripts/motion/capture.mjs` output for review. For internal PRs, keep both on the Multica issue.
- To draw a missing icon in `@multica/ui/icons`, follow `.agents/skills/multica-icons/SKILL.md`.
- When superseding a community PR or crediting an external contributor, add their ID-based GitHub noreply `Co-authored-by:` trailer to a branch commit via `scripts/co-author` (not only the PR description); see [CONTRIBUTING.md](CONTRIBUTING.md#crediting-co-authors).

## Package Boundaries

Dependency direction is `views -> core + ui` (`core` and `ui` stay independent); `apps/web` and `apps/desktop` own framework/Electron wiring; `apps/mobile` is independent and imports only types and pure utility subpaths from `@multica/core`. ESLint enforces the `packages/core`, `packages/ui`, `packages/views`, and `apps/mobile` import/store/storage rules.

- Extract logic shared by web and desktop into `packages/core` or `packages/views`; inject platform UI through props/slots and wire shared features into both web routes and the desktop router/overlay.
- Keep `apps/docs/content/docs/developers/conventions*.mdx` (all locales) in sync when changing package boundaries.
- Pre-workspace routes use a single word or `/{noun}/{verb}` (no hyphenated root paths). When changing reserved slugs, update `server/internal/handler/reserved_slugs.json`, run `pnpm generate:reserved-slugs`, and commit `packages/core/paths/reserved-slugs.ts`.

## Verification

Run from repo root (`make up`/`make down` manage worktree environments via `.env.worktree`; run `make sqlc` after SQL changes):

- Frontend (excluding mobile): `pnpm typecheck`, `pnpm lint`, `pnpm test`, `pnpm check:ui-tokens`, `pnpm check:ui-motion`
- `.github/` or `scripts/`: `pnpm test:scripts` (plus `bash scripts/<name>.test.sh` for edited shell scripts)
- Go backend: `make test` (or `cd server && go test ./internal/migrations ./cmd/migrate` for migrations)
- Combined: `make check`; E2E: `pnpm exec playwright test`
- Mobile: `pnpm --filter @multica/mobile typecheck && pnpm --filter @multica/mobile lint && pnpm --filter @multica/mobile test`

## Non-Enforceable Invariants

### State, Mutations & API Compatibility
- TanStack Query owns server state; Zustand owns client state (filters, drafts, modals, tab layout). Persist only durable preferences/drafts/layout, never server data or ephemeral UI state.
- Desktop tabs in a window share one Zustand store set while mounting one tab at a time: navigation provenance (source list, selection, highlight) must be per-tab, never global single-page state.
- Workspace-scoped Query keys include `wsId`; account-level keys stay account-scoped. Zustand selectors must return stable references (use shallow comparison for allocated objects/arrays).
- WebSocket events patch or invalidate Query caches, never server payloads in Zustand.
- Optimistic field patches require snapshot + rollback on failure + settle invalidation. Never optimistically create, delete, or leave entities—await the server before navigation/cleanup (known debt: workspace leave in `packages/views/settings/components/workspace-tab.tsx` clears/navigates first to avoid a `member:removed` race; do not copy this pattern).
- Unmount-safe mutations: when the caller can unmount before settle (dialogs, menus, row actions), attach toasts and follow-up work to `useMutation`'s own callbacks or `mutateAsync().then(onSuccess, onError)`, not per-call `mutate(vars, { onSuccess, onError })`, which React Query skips once unmounted.
- Installed desktop clients may talk to newer backends: parse all UI-consumed JSON through lenient Zod schemas + `parseWithFallback` (`packages/core/api/schema.ts`), never `as T`; provide defaults for optional fields and fallbacks for unknown server enums, and update malformed-response tests with endpoint changes.

### Backend, Row Lock Order & Migrations
- **Row lock order (MUL-9501)**: Task enqueue locks `agent` first, then `lock_task_owner_rows` takes `FOR KEY SHARE` on `workspace`, `issue`, and `agent_runtime`. Any path locking `agent_runtime` before `agent` must allow `FOR KEY SHARE` by using `FOR NO KEY UPDATE` (`LockAgentRuntimeForClaimDelivery`, `LockAgentRuntimeForAccessChange`); reserve `FOR UPDATE` (`LockAgentRuntime`) for runtime delete/teardown only. Ship an interleaving test (like `server/internal/handler/chat_send_claim_deadlock_test.go`) for any new reverse-order path. Explicit deletion uses `LockRuntimeTeardowns` to lock runtimes with `FOR NO KEY UPDATE`, then sessions and agents, then upgrade to `FOR UPDATE` and recheck late references with `NOWAIT`. Retirement and retention GC keep their runtime `FOR UPDATE` plus `LockRuntimeDependenciesNoWait` gate: a busy dependency returns 409 or skips that GC round; do not route them through the waiting teardown helper.
- **Handler UUIDs (`server/internal/handler/`)**: resolve UUID-or-human-readable resource params via loaders (`loadIssueForUser`, `loadSkillForUser`, `loadAgentForUser`, `requireDaemonRuntimeAccess`) and write with `entity.ID`; validate pure UUID request input with `parseUUIDOrBadRequest(w, s, fieldName)` (return immediately when `!ok`); reserve `parseUUID(s)` (panics) for trusted sqlc/fixture round-trips; outside handlers use `util.ParseUUID(s)` and check the error.
- Filter workspace-scoped queries by `workspace_id` (`X-Workspace-ID`); interpret polymorphic assignees with both `assignee_id` and `assignee_type`.
- Conditionally skipped migrations are still recorded in `schema_migrations`: later DDL touching conditional objects must be idempotent (`IF EXISTS` / `IF NOT EXISTS`). Before merging any migration PR, fetch `origin/main` and run `node scripts/check-migration-numbers.mjs --head <PR head>`; renumber on collision.

### Desktop & UI
- Pre-workspace one-shot flows (create workspace, accept invite) use `WindowOverlay` (`apps/desktop/src/renderer/src/stores/window-overlay-store.ts`), not new routes.
- Workspace route layouts own `setCurrentWorkspace(slug, uuid)` (and `(null, null)` on exit). Cross-workspace navigation must use `switchWorkspace(slug, targetPath)`.
- Full-window views outside the dashboard shell mount `<DragStrip />` (`@multica/views/platform`) as the first flex child; interactive controls in the top 48px need `WebkitAppRegion: "no-drag"`.
- Issue links must use identifiers (`paths.issueDetail(issueRouteRef(issue))`, or `useIssueRouteRef`/`cachedIssueRouteRef` from a UUID); a raw UUID URL rewrites after load and double-mounts the issue page on web.
- UI descriptions are optional and omitted by default; add help text only for non-obvious choices, constraints, or consequences.

### Testing
- **Every test must be able to catch a behavior bug.** Don't add tests that only assert static class names, CSS, or source text (jsdom has no layout; use the `check:ui-*` scripts or E2E), that removed copy, flags, or prompt sections stay gone, or the wording of a prompt. For prompts, test which section appears when, IDs and commands, and permission and safety rules.
- **Extend before adding**: cover a bug fix by adding a case to the test that already owns the behavior, preferably a table. Test a behavior once, at the lowest layer that can catch the bug.
- **Migration tests are temporary**: test a migration's data changes and rollback until it ships, then delete the test. Never edit a released migration; add a new one. Keep tests of the runner and its Go hooks, and tests that plan current queries.
- Colocate tests by layer (`core`, `views`, `apps`, `e2e/`, `server`). DOM-free `.test.ts` files start with `// @vitest-environment node` (unless it switches the code under test to an SSR path).
- DB-backed Go tests share one database across parallel packages: when code scans across workspaces (sweeps, outbox, GC), assert on your fixture's own rows/IDs, never on global totals or result length. Keep `cmd/migrate` tests in the bounded batch.
- Other packages write the same tables while your test runs: scope fault-injection triggers to your fixture's rows, never rename or drop shared tables, and don't put short wall-clock deadlines on DB-backed correctness flows (use `t.Context()`; `go test -timeout` bounds a hang) — a loaded CI runner can stall for a minute.
- Default tests must never resolve or execute user-installed agent CLIs (pass fake/missing paths; add new default CLI names to `scripts/agent-cli-command-names.txt`). Real-agent smoke tests require `-tags=agentintegration` and `MULTICA_RUN_REAL_AGENT_SMOKE=1` and explicit authorization.

### Docs Sync & Feature Flags
- When changing user-visible behavior, a setting, a default, a shortcut, or an entry point, `rg` `apps/docs/content/docs` for the feature name and old terms, and update every affected page across all locale siblings in the same PR.
- Exception (PR #11111): do **not** document features gated behind a default-off flag in `server/internal/featureflags/keys.go` (permanently enabled compat keys excluded) in `apps/docs/content/docs/` or `README*.md`; note why in the PR description, and add all-locale docs when flipping the flag default-on / GA.

## Public Repository Writing

This repository is public and history on `main` is permanent. Write PR titles/descriptions, commit messages, code comments (English only), tests, fixtures, docs, and screenshots strictly from what a reader can verify from the code and published product. Reference internal tracking issues by key (`MUL-xxx`) only; never include unpublished business details (pricing, plan limits, costs, vendor terms, customers, roadmap), production data, private repo internals, internal hosts/paths, or exploit steps for unpatched vulnerabilities (use [SECURITY.md](SECURITY.md)). Follow `.github/PULL_REQUEST_TEMPLATE.md` and the [visual evidence guidelines](CONTRIBUTING.md#screenshots-and-recordings). For internal PRs, put UI screenshots and recordings on the Multica issue. Skip GitHub uploads and never block review or merge on missing GitHub attachments. External UI PRs still require evidence on GitHub.

**Before the first upload**, inspect every screenshot and watch each GIF and recording in full to verify that only synthetic data appears, including in sidebars, notifications, and filenames.
