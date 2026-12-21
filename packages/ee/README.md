## packages/ee

Client features that a later release may put behind a license key. Files here
are covered by [LICENSE](./LICENSE), not by the Multica License. Under the
current terms they are free to use and modify, including in self-hosted
deployments, and hosting or embedding them for others needs a commercial
license, as for the rest of Multica. The server half lives in `server/ee`.

- **Dependency direction.** This package may import `@multica/core`, `@multica/ui`
  and `@multica/views`; those never import `@multica/ee`.
- **Attaching.** `packages/views/extensions` defines the slots open-source screens
  render. `registerEE()` fills them; the web and desktop apps call it once at
  startup. Without that call every screen renders as the open-source app.
- **Copy** lives in each feature's `locales/` and is added to the app's i18n
  instance at runtime.

| Feature |
| --- |
| `project-folders` |
| `secret-scanning` (MUL-10283) |
