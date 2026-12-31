## server/ee

Server features that a later release may put behind a license key. Files here
are covered by [LICENSE](./LICENSE), not by the Multica License. Under the
current terms they are free to use and modify, including in self-hosted
deployments, and hosting or embedding them for others needs a commercial
license, as for the rest of Multica.

- **Dependency direction.** Code here may import open-source packages. Open-source
  code never imports `server/ee`; `internal/extension` checks this in
  `TestOpenSourceCodeDoesNotImportEE`.
- **Attaching.** A package registers its routes with `extension.RegisterWorkspaceRoutes`
  from `init`, and is listed in `ee.go`. `cmd/server/ee.go` links this directory into
  the server; `go build -tags oss ./cmd/...` builds the open-source server without it.
- **Handlers** use the exported surface in `internal/handler/extension_api.go` for
  request context, realtime events and visibility.
- **Schema** stays in the shared `migrations/` sequence. Queries live next to the
  package and generate into its own sqlc package (`sqlc.yaml`).

| Package | Feature |
| --- | --- |
| `projectfolder` | Project folders |
| `secretscan` | Comment secret scanning (MUL-10283) |
