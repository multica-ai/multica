---
name: multica-dev
description: Use before committing, pushing, opening, or updating a Multica pull request, and when reviewing whether a Multica change follows repository contribution rules. The authoritative rules live in CONTRIBUTING.md and AGENTS.md; this skill only describes how to read them and verify a change against them.
version: 1.0.0
---

# multica-dev

Multica's contribution rules change over time. Do not rely on memory or on this
skill for their content. Read the current files every time:

1. `CONTRIBUTING.md` — issue/PR requirements, PR evidence (screenshots and
   recordings), testing and verification workflow, review evidence.
2. `AGENTS.md` and any nested `AGENTS.md` for the directories being changed —
   package boundaries, verification commands, docs-sync rules, migration and
   testing invariants, public-repository writing rules.
3. `.github/PULL_REQUEST_TEMPLATE.md` — the exact PR body sections expected
   today.
4. `apps/docs/content/docs/developers/conventions.mdx` (and its locale
   siblings) when user-facing copy, naming, or docs are touched.

If the files disagree with this skill, the files win.

## Before changing code

- Read the files the task names, then the call sites that consume them. Do not
  edit code you have not read.
- Identify the smallest text tree the change belongs to (Go handler, bridge,
  core package, views, docs locale siblings) and follow the layering rules and
  verification commands that `AGENTS.md` assigns to that tree.
- Note every user-visible behavior change. `AGENTS.md` explains when docs and
  all locale siblings must be updated in the same change, and when a feature
  flag makes docs updates inappropriate.

## Check the diff

Run these from the repository root and read the output, not just the exit code:

```bash
git status --short
git diff --stat
git diff
git diff --check
```

Confirm:

- Only intended files changed; no scratch files, credentials, generated
  artifacts, or unrelated formatting hunks.
- New runtime behavior has tests at the layer the repository colocates them
  (`AGENTS.md` → Testing).
- Docs/copy changes cover every locale file that the repository keeps in sync,
  as required by `AGENTS.md`.
- Public writing rules in `AGENTS.md` are respected in code comments, commit
  messages, tests, docs and PR text.

## Run the verification the repository prescribes

Take the commands from `AGENTS.md` → Verification for the packages you changed;
do not copy a command list from this skill. Run the minimal set that covers the
diff, then the broader target when the change crosses package boundaries.
Record the exact commands and results for the PR. If a check cannot run in the
current environment, say why and what a reviewer should run instead.

## Validate the pull request

Use `gh` against the repository that owns the PR and compare the live PR with
the current contribution files:

```bash
gh pr view <number> --repo <owner>/<repo> \
  --json number,title,body,baseRefName,headRefName,state,url,files,commits
gh pr diff <number> --repo <owner>/<repo> --name-only
```

Check, using the current `CONTRIBUTING.md` and PR template rather than a list
memorized here:

- Problem, Goal and Proposal are present and understandable without project
  background; optional sections are used only when useful.
- The PR body ends with the closing issue reference in the form the repository
  requires, and references any related issues the task requires.
- UI or interaction changes include the required screenshots or recording from
  the running application, with the states required by `CONTRIBUTING.md`. A
  written "N/A" is only acceptable when the repository says it is; do not claim
  N/A for a visible UI change.
- Tests/verification are documented with commands and results.
- Head branch is not the default branch; base branch matches the task; the PR
  was not merged or force-pushed unless explicitly authorized.
- The title starts with the issue identifier when the task requires it, and the
  description references the required upstream issues.
- No secrets, production data, internal hosts, private business details, or
  unpatched exploit steps appear in the diff or PR text.

Report a compact pass/fail checklist. For anything failing, either fix it (safe,
in-scope edits) or stop and report the exact file/section and what a human must
provide. Do not merge, force-push, or rewrite published history without explicit
authorization.

## Output

End with:

- what changed and why;
- verification commands and results;
- branch name and PR URL;
- compliance checklist result and any remaining human-action gaps.
