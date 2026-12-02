# Local workspace skills

Use the local workspace copy. Read its current revision before editing:

```sh
multica skill list --output json
multica skill get <skill-id> --with-content --output json
multica skill files list <skill-id>
multica skill update <skill-id> --content-file ./SKILL.md --base-revision <revision>
multica skill files upsert <skill-id> --path notes.md --content-file ./notes.md --base-revision <revision>
```

Each write increments the revision. On a revision conflict, read the current
contents and merge instead of forcing the write. Local versions and agent
assignments are independent of any original source URL: do not download from
that URL to change the workspace copy. For a skill already installed on this
machine, use the local runtime's skill picker.
