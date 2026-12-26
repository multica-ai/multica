Views CI runs five isolated Vitest shards using the `vmThreads` pool.
`balanced-sequencer.ts` assigns files by estimated total cost (environment,
setup, imports, tests and hooks), placing the longest files on the lightest
shard first. Each shard still uses Vitest's default ordering within its
assigned files.

All runners use the same committed `shard-timings.json`, never a runner's local
result cache. Discovery order and checkout paths do not affect assignment.
New or renamed files are included using a file-size estimate; removed files in
the snapshot are ignored. The snapshot affects scheduling only, not coverage.

To refresh the snapshot after substantial test changes, run the whole suite
from the repository root on an otherwise idle machine:

```sh
pnpm --filter @multica/views exec vitest run --maxWorkers=4 --no-cache --reporter=default --reporter=./test/timing-reporter.ts
```

The reporter only writes a snapshot after a successful, unsharded run. Review
and commit it with the change. Ordinary test runs and CI do not rewrite it.
Absolute times vary across machines; these values are weights, not a CI
performance promise.

## Authoring Guardrails (Keep Views Tests Fast)

- **Avoid micro-split test files**: Colocate closely related cases in the
  component's main test file when they share module mocks. Every extra file
  pays its own jsdom + module-graph startup cost.
- **Skip jsdom for DOM-free logic**: Put `// @vitest-environment node` at the
  top of pure `.test.ts` files.
- **No real timer or retry backoff sleeps**: Use `vi.useFakeTimers()` for
  autosave/debounce windows, and disable retries (`retry: false`) or set
  `retryDelay: 0` on test `QueryClient` instances (including those created via
  `createQueryClient()`).
- **Load only needed locales**: Use `renderWithI18n` / `getTestResources` from
  `test/i18n.tsx` (or direct namespace JSON imports) instead of importing all
  locales from `../locales`.
- **Don't assert CSS layout classes in jsdom**: jsdom has no layout engine;
  assert behavior here and reserve overflow/truncation layout checks for
  Playwright E2E tests.
- **Don't redefine `window.location`**: Under `vmThreads`, jsdom enforces the
  HTML spec's unforgeable `window.location`. Observe navigation through an
  explicit helper or spy instead.
