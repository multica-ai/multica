# Importing and editing skills

Use this when the user already provided a skill URL, slug, or a clear intent to
import a specific skill into the current Multica workspace, or when you are
changing the content of a skill that is already there. It does not help you
decide WHICH skill the user needs — if they only described a capability and no
URL is known, external search may produce candidates, but importing starts only
once a URL or concrete target exists.

- [The invariant](#the-invariant)
- [Supported URL source families](#supported-url-source-families)
- [Local archive or directory import](#local-archive-or-directory-import)
- [Importing a list of URLs](#importing-a-list-of-urls)
- [Direct URL flow](#direct-url-flow)
- [Additive add vs replace-all set](#additive-add-vs-replace-all-set)
- [Reserved SKILL.md supporting file](#reserved-skillmd-supporting-file)
- [Same-name conflicts: --on-conflict](#same-name-conflicts---on-conflict)
- [Updating an already-imported skill](#updating-an-already-imported-skill)
- [Editing a skill's content](#editing-a-skills-content)
- [Reading a skill back](#reading-a-skill-back)
- [Incorrect to correct](#incorrect-to-correct)

## The invariant

A skill is installed for Multica only when it exists in the current workspace's
skill database. The single supported path that puts it there is the workspace
import endpoint. It accepts either a hosted URL or an uploaded local archive
(`.skill` / `.zip`), driven by this CLI:

```bash
multica skill import --url <url> --output json                # hosted source
multica skill import --file <path-to.skill> --output json     # local archive
multica skill import --dir <path-to-skill-dir> --output json  # local directory, packed by the CLI
multica skill import --manifest skills.json --output json     # one request per URL
```

The CLI defaults to `--on-conflict fail`. A URL import sends:

```text
POST /api/skills/import
Content-Type: application/json
body: { "url": "<url>", "on_conflict": "fail" }
```

A `--file` or `--dir` import hits the same route as `multipart/form-data` with
a `file` part (the archive bytes) and an `on_conflict` field.
Pass exactly one of `--url`, `--file`, `--dir`, or `--manifest`.

Do not finish with `npx skills add`. That installs into an external/local skill
environment, not the Multica workspace DB, so Multica cannot manage or bind it.

## Supported URL source families

The import endpoint accepts these hosts (and `www.` variants). Pass any of these
forms to `multica skill import --url <url> --output json`:

```bash
multica skill import --url clawhub.ai/owner/skill --output json
multica skill import --url skills.sh/owner/repo/skill --output json
multica skill import --url github.com/owner/repo --output json
multica skill import --url github.com/owner/repo/tree/main/path/to/skill --output json
multica skill import --url github.com/owner/repo/blob/main/path/to/SKILL.md --output json
```

- `clawhub.ai`, `skills.sh`, `github.com` are the recognized hosts.
- A GitHub URL may be a bare `owner/repo`, a `/tree/{ref}/...` directory, or a
  `/blob/{ref}/.../SKILL.md` file.
- A bare ClawHub slug (no host) is accepted and routed to ClawHub.
- Any other host is rejected with a 400 naming the supported sources.

URL imports and refreshes require every directory listing and eligible
supporting-file download to succeed before saving the bundle. A failed refresh
leaves the existing content, supporting files, and agent-skill bindings unchanged;
a failed listing is not treated as an empty directory.

## Local archive or directory import

`multica skill import --file <path> --output json` imports a skill from a local
archive instead of a hosted URL. A `.skill` file is a standard zip — the format
Anthropic's skill-creator `package_skill` produces — and a plain `.zip` of a
skill folder works too. The server:

- accepts the upload as `multipart/form-data` (a `file` part plus an optional
  `on_conflict` field) on the same `POST /api/skills/import` route;
- decompresses it and roots on the shallowest `SKILL.md`, so both a root-level
  `SKILL.md` and the nested `my-skill/SKILL.md` wrapper layout are accepted;
- takes the name/description from `SKILL.md` frontmatter, falling back to the
  wrapper directory name and then the uploaded filename;
- carries the supporting files — dropping any `SKILL.md`, dotfiles, `__MACOSX`,
  license files, and binary assets — under the same per-file (2 MiB;
  `SKILL.md` itself 1 MiB), per-bundle (8 MiB), and file-count (512) caps as URL
  imports, and rejects path traversal (zip-slip);
- returns the same structured result envelope and honors the same
  `--on-conflict` strategies as URL imports.

The upload itself is capped at 16 MiB (compressed).

`multica skill import --dir <path> --output json` imports a local skill
directory: one with `SKILL.md` at its top level. The CLI packs it into a
`<dir-name>.skill` archive and uploads it the same way, so everything above
applies. While packing it skips `.git`, `node_modules`, `__MACOSX`,
`.DS_Store`, `._*` files, symlinks, and binary or non-UTF-8 files, and it fails
when `SKILL.md` is missing or the directory has more than 512 supporting files.

## Importing a list of URLs

For several hosted skills, use a local UTF-8 JSON file (up to 1 MiB, 1–100
entries). Each entry takes exactly `source` and `url`. For example, save this
as `skills.json` after substituting trusted URLs.

```json
{
  "skills": [
    { "source": "github", "url": "https://github.com/acme/tools/tree/main/skills/review" },
    { "source": "skills_sh", "url": "https://skills.sh/acme/tools/notes" },
    { "source": "clawhub", "url": "https://clawhub.ai/acme/check" }
  ]
}
```

Use the matching HTTPS host shown above (optional `www.`). GitHub also accepts
repository and `blob` links to `SKILL.md`. ClawHub accepts `/slug` or
`/owner/slug`. Skills.sh requires three segments. Use only ASCII letters,
digits and `._~-` within path segments. Omit credentials, ports, queries and
fragments. The manifest cannot specify local files or per-entry policies.

```bash
multica skill import --manifest skills.json --on-conflict skip --output json
```

The CLI validates the whole list before writing, then sends each URL once in
order. Read the single JSON report's `results` array even on a nonzero exit.
Match rows by 1-based `index`. Rows include `source`, `status` and available
`skill` or `existing_skill` identities. A `skipped` row continues the batch.
A `conflict` (default policy `fail`) or `failed` row stops it with a nonzero
exit and leaves later rows `not_attempted`. Earlier writes stand. After an
interruption, check the workspace before retrying. Repeating `rename` can
create another copy and `overwrite` can replace later changes.

## Direct URL flow

1. When the request contains a concrete URL, the import endpoint can be called
directly; search is not required by the API:

```bash
multica skill import --url <url> --output json
```

2. Treat the response as the source of truth. Current CLI imports use the
structured import result envelope:

```json
{
  "status": "created|updated|conflict|skipped|failed",
  "reason": "...",
  "skill": { "...": "the workspace skill, with its files, when created/updated" },
  "existing_skill": { "id": "...", "name": "...", "can_overwrite": true }
}
```

For `created` / `updated`, `skill` is the workspace skill record plus a `files`
array of its supporting files. Report the relevant fields:

- `status` and `reason` when present.
- `skill.id` / `skill.name` / `skill.description`.
- `skill.config.origin` (provenance: which source the skill was imported from —
  set only when the source supplied an origin, so treat it as possibly absent).
- `skill.files` / files count.
- `skill.created_at` / `skill.updated_at`.
- `existing_skill.id` / `existing_skill.name` when status is `conflict`,
  `skipped`, or `failed` due to an existing skill.

Because the response is structured, read these returned fields instead of guessing
whether the import succeeded.

3. Agent-skill binding is a separate mutable operation. `add` preserves existing
assignments and appends the new id:

```bash
multica agent skills add <agent-id> --skill-ids <skill-id> --output json
multica agent skills list <agent-id> --output json
```

After the final `multica agent skills list <agent-id> --output json`, verify the
target skill id is present before claiming the skill is available to that agent.

## Additive add vs replace-all set

`multica agent skills add` is additive: the server inserts the assignments
without clearing existing ones.

`multica agent skills set` is replace-all: the server clears every current
assignment, then re-adds exactly the ids you pass. `set` is the replacement
path. Passing only one id to `set` leaves the agent with only that one skill and
drops every previous assignment.

## Reserved SKILL.md supporting file

A skill's primary content is its `SKILL.md`. That filename is reserved: the
daemon writes the primary content to `SKILL.md` itself when preparing the
execution environment, so a *supporting* file may not also be named `SKILL.md`.
The check cleans the path and is case-insensitive, so `./SKILL.md` and
`sub/../SKILL.md` are caught too.

Practical effect when importing or creating a skill: if the manifest lists a
supporting file named `SKILL.md`, the server silently drops it — the import still
succeeds, but that entry will be absent from the returned `files`. So if a
supporting file you expected is missing, check whether it was named `SKILL.md`;
rename it to a non-reserved path. (The hard `400` rejection — "SKILL.md is reserved
for the primary skill content" — only fires on the dedicated single-file endpoint
`PUT /api/skills/{id}/files`, not on import.)

## Same-name conflicts: --on-conflict

Default behavior is safe: `multica skill import --url <url>` is equivalent to
`--on-conflict fail`. If the imported skill name already exists, the command
prints a structured `conflict` result and exits non-zero; no skill is created or
updated.

Choose an explicit strategy only when the user asked for it or the intent is
clear:

- `--on-conflict fail` (default): do nothing on conflict; report `status:
  conflict` with a reason that suggests overwrite or rename.
- `--on-conflict overwrite`: update the existing same-name skill in place, but
  only if the current user is the skill's original creator. This preserves the
  skill ID, `created_by`, `created_at`, and agent-skill bindings; it replaces
  description, content, provenance config, and supporting files. Non-creators get
  `status: failed`.
- `--on-conflict rename`: create a new skill with an automatic suffix such as
  `-2` / `-3`; the existing skill is untouched.
- `--on-conflict skip`: leave the existing skill untouched and report `status:
  skipped`.

Concrete examples:

```bash
# Safe default. Fails with status=conflict if review-helper already exists.
multica skill import --url https://skills.sh/acme/repo/review-helper --output json

# Replace the existing same-name skill, preserving its ID and agent bindings.
multica skill import --url https://skills.sh/acme/repo/review-helper --on-conflict overwrite --output json

# Keep the existing skill and import a copy such as review-helper-2.
multica skill import --url https://skills.sh/acme/repo/review-helper --on-conflict rename --output json

# Batch-friendly behavior: leave the existing skill alone and mark it skipped.
multica skill import --url https://skills.sh/acme/repo/review-helper --on-conflict skip --output json
```

Legacy compatibility: clients that do not send `on_conflict` keep the old
contract. A duplicate import returns `409` and the body carries the existing
workspace skill identity:

```json
{
  "error": "a skill with this name already exists",
  "existing_skill": {
    "id": "<skill-id>",
    "name": "<skill-name>"
  }
}
```

Current CLI normalizes that legacy shape into `status: conflict` and exits
non-zero for the default `fail` strategy. Treat `existing_skill.id` and
`existing_skill.name` as the source of truth, then fetch details if needed:

```bash
multica skill get <skill-id> --output json
```

Older servers may return a `409` whose body is only a string like `a skill with
this name already exists`, with no `existing_skill` key. Recover by finding the
existing workspace skill yourself:

```bash
multica skill list --output json
multica skill get <skill-id> --output json
```

Then report that the skill already exists and include its `id` / `name`. Do not
retry in a loop, and do not create a second skill under a different name just to
dodge the conflict.

## Updating an already-imported skill

When the goal is to pull the latest version of a skill that is already in the
workspace, prefer `refresh` over re-typing the import URL:

```bash
multica skill refresh <skill-id> --output json
```

It sends `POST /api/skills/{id}/refresh` (empty body). The server re-downloads
the bundle from the provenance stored in the skill's `config.origin`
(`github`, `skills_sh`, or `clawhub` with its `source_url`) and overwrites the
skill in place:

- Preserved: skill ID, `created_by`, `created_at`, agent-skill bindings, and
  labels — agents keep the skill without re-adding it.
- Replaced: name (an upstream rename is adopted), description, `SKILL.md`
  content, provenance config, and the full supporting-file set.
- Permission: the skill's creator or a workspace `owner`/`admin` — broader than
  `import --on-conflict overwrite`, which stays creator-only.

The success response is the plain skill-with-files shape (same as
`multica skill get --with-content`), not the import result envelope. Failure
modes to report instead of retrying in a loop:

- `422`: the skill has no refreshable provenance (created manually, imported
  from a local archive or directory, or copied from a local runtime).
  Re-import instead.
- `409`: the upstream renamed the skill and another workspace skill already
  uses that name; nothing was changed.
- `403`: caller is neither the creator nor a workspace admin.
- `502` / `503` / `504` / `413`: upstream fetch failed (gone, unavailable,
  timed out, or now exceeds import caps); the skill is left untouched.

## Editing a skill's content

`multica skill update --content-file` and `multica skill files upsert` replace
the whole SKILL.md body or the whole file. Workspace skills are shared, and
another agent may be editing the same one: an update based on what you read a
minute ago silently erases whatever they saved in between. Always edit from a
revision:

```bash
multica skill get <skill-id> --with-content --output json   # note "revision"
# edit the content you just read, then:
multica skill update <skill-id> --content-file ./SKILL.md --base-revision <revision> --output json
multica skill files upsert <skill-id> --path notes.md --content-file ./notes.md --base-revision <revision> --output json
multica skill files delete <skill-id> <file-id> --base-revision <revision>
```

Every successful write to the skill or any of its files moves `revision` up by
exactly one, so when you make several writes in a row, pass your previous
`--base-revision` plus one to the next. If someone else saved in between, that
next write conflicts, as it should. When the skill changed since `--base-revision`, the server
answers `409` with `"code": "revision_conflict"` and the current
`actual_revision`, and nothing is written. Run `multica skill get --with-content`
again, merge your change into the latest content, and retry with the new
revision. Do not drop `--base-revision` to force the write through: that is the
overwrite the check exists to stop.

Without `--base-revision` the commands keep their old last-write-wins behavior,
for scripts written before skill revisions existed.

## Reading a skill back

`multica skill get` and `multica skill files list` return **metadata only** —
path, byte size and content hash per file, plus the size and hash of the
SKILL.md body. That is what the conflict and verification steps above need, and
it is what keeps a large skill inspectable at all: inlining every body made a
~600KB skill impossible to fetch over a slow link.

```bash
multica skill get <skill-id> --output json                  # metadata
multica skill get <skill-id> --with-content --output json   # bodies inlined
multica skill files list <skill-id>                         # paths and sizes
```

Reach for `--with-content` only when you are going to read the content. To find
out why a skill is large, the default output already answers it: the `size`
column names the file.

## Incorrect to correct

Incorrect (bypasses Multica):

```bash
npx skills add https://skills.sh/owner/repo/skill
```

The skill may exist locally, but Multica cannot manage it as a workspace skill.

Incorrect agent binding for a normal add (replaces every existing assignment):
using `set` with only the new skill id wipes the agent's other skills. For an
add, use `add`.

Correct import:

```bash
multica skill import --url https://skills.sh/owner/repo/skill --output json
```

Agent binding after import, when the caller intentionally wants to mutate that
agent's skill assignments:

```bash
multica agent skills add <agent-id> --skill-ids <skill-id> --output json
multica agent skills list <agent-id> --output json
```
