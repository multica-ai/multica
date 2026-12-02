# Local runtimes

The daemon registers installed provider CLIs with the local API. Inspect what
this Mac reports without contacting a release service:

```sh
multica runtime list --output json
multica runtime activity <runtime-id> --output json
multica runtime usage <runtime-id> --output json
```

Assign an issue to an agent bound to an online runtime. The daemon claims the
task, prepares the task's local working directory and launches that agent's CLI.
To hand off, use the same issue and preserve the comments and execution record.
If the runtime is offline, check the local installation and daemon before
changing the assignment. Do not replace binaries, change repository state or
delete a runtime to test whether it works. Upgrade the bundled daemon by
updating the native application; provider CLI installations are separate.
