# Repository Instructions

Multica is a monorepo with a Go backend (`server/`), shared TypeScript packages (`packages/core/`, `packages/ui/`, `packages/views/`), and apps (`apps/web/`, `apps/desktop/`, `apps/mobile/`, `apps/docs/`).

Architecture boundaries, icon imports, visual/radius/focus/motion/typography tokens, dependency catalogs, test cache inputs, and SQL migration safety rules (no foreign keys/cascades, `CREATE [UNIQUE] INDEX CONCURRENTLY` in single-statement files, retry cleanup registration) are enforced by ESLint, Go tests, and CI check scripts. Run the relevant checks and fix any failures rather than relying on memory.

## Verification

Run from repo root (`make up` / `make down` manage worktree environments; `make sqlc` regenerates SQL queries):

- Frontend (excluding mobile): `pnpm typecheck`, `pnpm lint`, `pnpm test`, `pnpm check:ui-tokens`
- `.github/` or `scripts/`: `pnpm test:scripts`
- Go backend: `make test` (or `cd server && go test ./internal/migrations ./cmd/migrate` for migrations; run `node scripts/check-migration-numbers.mjs --head <head>` before merging)
- Combined: `make check`
- Mobile: `pnpm --filter @multica/mobile typecheck && pnpm --filter @multica/mobile lint && pnpm --filter @multica/mobile test`

## On-Demand References

- Mobile (`apps/mobile/`): [apps/mobile/AGENTS.md](apps/mobile/AGENTS.md)
- Layout-changing UI motion: [packages/ui/docs/motion.md](packages/ui/docs/motion.md)
- Drawing a missing icon in `@multica/ui/icons`: `.agents/skills/multica-icons/SKILL.md`
- Naming, i18n glossary, and Chinese UI/docs copy: [conventions.mdx](apps/docs/content/docs/developers/conventions.mdx)

## Public Repository Writing

This repository is public and history on `main` is permanent. Write PR titles/descriptions, commits, code comments (English), tests, and docs strictly from code and published product behavior. Reference internal tracking issues by key (`MUL-xxx`) only; never include unpublished business/pricing/customer/roadmap details, production data, internal hosts/paths, or vulnerability exploit steps (use [SECURITY.md](SECURITY.md)). Follow `.github/PULL_REQUEST_TEMPLATE.md` and attach screenshots/recordings for UI changes.
