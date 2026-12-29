# QA Suite

An example `plugins_v1` package that demonstrates the extension capabilities on
top of the v1 manifest: a workspace **`page` surface**, two **host-managed
structured entities**, a **plugin-owned agent**, and a **skill resource**.

## What it demonstrates

| Contribution | What it shows |
| --- | --- |
| `main` (`page` surface) | A dedicated workspace route with a sidebar entry, mounted on web and desktop. `ui/main.js` is one classic script with no module graph and no `net:` scope. |
| `test_case` entity | Typed fields (`string`, `reference` to `member` / `issue`), `required` and `index` flags, and host-managed `id` / `created_at` / `updated_at` columns. |
| `bug` entity | Severity/status indexing plus `member`, `issue`, and `task` references validated by the host on write. |
| `triage` agent | A workspace-scoped agent with identity `plugin:ai.multica.qa-suite:triage`, `public_to` permission mode, and default model/tools. |
| `qa-triage` skill | A `SKILL.md` resource installed into the workspace skill table and removed on uninstall. |
| Bridge calls | `multica.context.get`, `multica.data.list/get/create/update/delete`, `multica.tasks.list/create`, `multica.agents.list`, `multica.members.list` — inlined over the `__multicaPluginBridgePortV2` MessagePort protocol (paths `/data/test_case`, `/data/bug`, `/tasks`, `/agents`, `/members` relative to `/api/plugin-bridge/v1`). |

The surface renders two tabs (**Test Cases** and **Bugs**) with creation forms,
status/severity filters, inline status edits and deletes, and a **Create task**
button on each bug that posts `{ issue_id, agent_id }` to `/tasks` using the
bug's `issue_id` (or the context issue). It also displays workspace agents,
members, and recent tasks. Theme tokens pushed by the host (`--foreground`,
`--surface`, `--border`, `--radius-card`, `--text-body`, `--muted-foreground`,
and friends) style the iframe without shipping a stylesheet.

Every call goes through the host bridge on the signed-in user's own session:
scopes in the manifest and the user's own permissions both apply. The manifest
declares no `net:` scope, so the surface can make no network requests of its
own.

## Package layout

```text
qa-suite/
├── multica.plugin.json
├── ui/main.js
├── skills/qa-triage/SKILL.md
└── README.md
```

`multica.plugin.json` names every bundled file; the validator refuses a publish
if any entry is missing, if a surface entry has top-level `import` / `export` /
`await` / `import.meta`, or if a field name collides with a host-managed column
(`id`, `workspace_id`, `created_by`, `created_at`, `updated_at`). That is why
`created_at` is not declared in either entity.

## Zip, publish, install

From this directory, build an archive with the manifest at the root:

```bash
cd examples/plugins/qa-suite
zip -r ../qa-suite.zip multica.plugin.json ui skills README.md
```

Then upload `examples/plugins/qa-suite.zip` in **Settings → Plugins → Publish**,
and install the version that appears. Review the consent screen — it lists the
seven scopes above along with the page surface, entities, agent, and skill that
this version contributes. Published versions are immutable; installing binds a
workspace to one version, and a later publish does not change existing
installations until an admin upgrades.

For local iteration, skip the zip step:

```bash
export MULTICA_PLUGIN_DIR=examples/plugins
```

Then publish the local source named `qa-suite` from **Settings → Plugins**.
Publishing from disk still produces an ordinary version (`1.0.0+dev.N`), so
the surface always runs code somebody consented to.

## Notes

- `ui/main.js` inlines a small bridge client instead of importing
  `@multica/plugin-sdk`: the host serves the entry inside one generated document
  with no module graph, so dependencies must be bundled into the single file.
- Filters are sent as exact-match query filters on the declared indexed fields
  (`status`, `severity`); the host only permits filtering on indexed fields.
- Reference fields are optional on write; leave them empty rather than passing
  a placeholder UUID, because the host checks referenced IDs in the workspace.
