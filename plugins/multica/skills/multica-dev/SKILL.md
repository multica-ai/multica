---
name: multica-dev
description: "Use when contributing to the Multica monorepo: choosing the right package, running make targets, regenerating sqlc, verifying frontend/Go/mobile changes, respecting package boundaries, and following Multica's state, migration, and delivery rules."
---

# Developing Multica

This skill is for agents working **in this repository**. For operating a Multica
workspace through the installed CLI, use the `multica-cli` skill instead.

## Before changing code

1. Read `AGENTS.md` at the repo root. Nested platforms add their own file:
   before changing `apps/mobile/`, also read `apps/mobile/AGENTS.md`.
2. For naming, translations, or Chinese UI/docs copy, read
   `apps/docs/content/docs/developers/conventions.mdx` and
   `apps/docs/content/docs/developers/conventions.zh.mdx`.
3. Keep changes scoped. Reuse existing patterns. Do not add compatibility shims
   or dual writes unless asked.

## Package boundaries

| Location | Owns |
| --- | --- |
| `server/` | Go backend (Chi, sqlc, WebSocket) |
| `packages/core/` | Headless logic, API client, Query hooks, shared Zustand stores. No UI libraries, `react-dom`, `next/*`, or `process.env`. |
| `packages/ui/` | UI primitives and shared styles. No business logic or `@multica/core` imports. |
| `packages/views/` | Shared web/desktop pages and business components. No store definitions, `next/*`, or `react-router-dom`. |
| `apps/web/` | Next.js routes/layouts and web-only UI |
| `apps/desktop/` | Electron and desktop-only UI/state |
| `apps/mobile/` | Independent Expo/React Native client |
| `apps/docs/` | Fumadocs documentation site |

Dependency direction is `views -> core + ui`. Core and ui stay independent.
Extract shared web/desktop logic into the right package; keep framework and
Electron APIs in the app layer.

## Local environment

Use the checkout's managed environment, not an assumed global Postgres:

```bash
make up          # start this checkout's services
make status      # prove what is running
make down        # stop processes; keeps data
make destroy     # remove the environment and its data
make dev         # bootstrap end-to-end: env, deps, DB, migrate, start
```

Worktrees share PostgreSQL but get isolated databases and ports via
`.env.worktree`. Do not copy the main checkout's `.env`.

Useful single-service targets: `make api-dev`, `make web-dev`,
`make collab-dev`, `make desktop-dev`, `make daemon`, `make cli`.

After SQL changes:

```bash
make sqlc
```

## Verification

Run the narrowest useful checks while iterating, then broaden.

From the repository root:

| Scope | Checks |
| --- | --- |
| Frontend excluding mobile | `pnpm typecheck`, `pnpm lint`, `pnpm test` |
| `.github/` or `scripts/` | `pnpm test:scripts`, plus `bash scripts/<name>.test.sh` for a shell script you changed |
| Go backend | `make test` |
| End-to-end | `pnpm exec playwright test` |
| Combined web/backend | `make check` |
| Mobile | commands in `apps/mobile/AGENTS.md` |

Docs-only changes can use link/reference checks and `git diff --check`; say when
code tests were not run.

## State and API rules (web/desktop)

- TanStack Query owns API/server data. Zustand owns client state (filters,
  drafts, modals, tab layout). Persist only durable preferences/drafts/layout.
- Shared stores live in `packages/core/`. Do not define stores in
  `packages/views/`.
- Among stores, only auth/workspace stores may call `api.*` directly; other
  server interactions belong in queries/mutations.
- Workspace-scoped query keys include `wsId`.
- UI-consumed JSON passes through a zod schema and `parseWithFallback` in
  `packages/core/api/schema.ts` — not an `as T` cast.
- Create/delete/leave and confirmation flows await the server before navigation
  or cleanup; do not optimistically delete entities.

## Database and migrations

- Do not add foreign keys, cascading deletes, or cascading updates. Clean up
  dependents in application code, using a transaction when the operation must
  be atomic.
- Every migration-created index uses `CREATE [UNIQUE] INDEX CONCURRENTLY`, each
  in its own single-statement migration file, and is registered in
  `server/cmd/migrate/main.go`.
- Before pushing a migration, rebase onto the latest `origin/main`, number it as
  the current highest prefix plus one, and run
  `go test ./cmd/migrate ./internal/migrations` from `server/`.

## UI notes

- Prefer existing shadcn/Base UI primitives. Add components with
  `pnpm ui:add <component>`.
- Import icons from `@multica/ui/icons`. If a glyph is missing, use the
  `multica-icons` skill — never an icon library, inline SVG, or emoji.
- Descriptions are optional and omitted by default; do not restate titles or
  button labels.
- For Button/Dialog and motion-affecting interactions, read
  `packages/ui/docs/button.md`, `packages/ui/docs/dialog.md`, and
  `packages/ui/docs/motion.md`.

## Docs and delivery

When a change alters user-visible behavior, a setting, a default, a shortcut, or
an entry point, search `apps/docs/content/docs` and update every affected page
and its locale siblings in the same change. Do not document features gated
behind a default-off flag in `server/internal/featureflags/keys.go`.

Public repository writing (PR titles, commits, comments, fixtures) must stay
verifiable from the code and published product — no unpublished business detail
or production data. Refer to tracking issues only by key (`MUL-xxx`).
