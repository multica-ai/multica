# Multica Local for Apple Silicon

Build from the repository root on an arm64 Mac with Xcode command-line tools,
Python 3.9+, Go, an arm64 Node.js distribution with npm and its `LICENSE`
file, and Docker with BuildKit for a frontend rebuild:

```sh
python3 -m venv .multica/sqlite-tools
.multica/sqlite-tools/bin/pip install -r apps/macos-local/sqlite/requirements.txt
.multica/sqlite-tools/bin/python apps/macos-local/build.py
```

The last line is the path to a new, ad-hoc signed `Multica Local.app`. The build
does not install it, use a running deployment, read instance credentials, or
require an existing app. Docker and npm are build-time dependencies only.

The builder stages the personal server from the checkout, compiles its SQLite
query plans and schema, and builds both the API and daemon for arm64. The web
build copies the checkout's tracked web inputs and selects the personal edition
in `Dockerfile.web`. For a backend-only
update, `--web-from "/Applications/Multica Local.app"` reuses just the web
assets of a signed personal app; the signed-bundle audit still runs. The
normal hosted server and Compose deployment continue using PostgreSQL.

In the running app, open **Settings → This device → About Multica Local**
to see the application version and build number from the bundle, the
standalone edition, and its SQLite database engine. These identify the
native app, not the bundled CLI or the hosted web service.

## Storage And Upgrade

The standalone app stores its database in `workspace.sqlite` in its existing
Application Support directory. The service no longer starts PostgreSQL.
Keep `instance.json`, `uploads/` and the native daemon profile. Quit the app
normally before taking a filesystem backup of the full data directory.

For upgrades from a legacy standalone app, quit it first. While the old
bundle is still present, run the one-time converter against its **offline**
data directory and a new staging directory on a private volume:

```sh
python3 apps/macos-local/sqlite/migrate.py "$HOME/Library/Application Support/Multica Local" "$STAGE"
python3 apps/macos-local/sqlite/verify_migrated.py "$NEW_APP" "$STAGE"
```

The converter starts only a private-socket server over a temporary copy,
reads a repeatable snapshot, verifies the multiset of row hashes in each
SQLite table, checks database integrity, and compares the attachment tree
and instance identity. The second command starts and restarts the packaged
services on a disposable clone and checks issue and download content. Staging
contains private workspace data; never distribute it with the app.

Cut over only with the old app still stopped and the source unchanged. Copy
only the verified `workspace.sqlite` and `legacy-manifest.sha256` into the
original data directory, without overwriting existing files. Leave the old
`database/`, uploads and identity in place. Replace the application bundle
as a unit. If a legacy cluster exists without a migrated database and marker,
startup refuses to open a new empty board.

For isolated functional checks use `sqlite/smoke.py --api "$NEW_APP/Contents/Resources/api"`
and `sqlite/verify_execution.py "$NEW_APP"`. They exercise dispatch, handoff,
wakeup, restart and daemon execution without calling a model provider.

## Qwen relay build

Pass `--qwen-relay` to build a separate **Multica Local Qwen.app** for the
currently selected custom Anthropic model in Qwen Code. This build uses a
separate workspace and does not replace Multica Local. Build it only for the
local account that configured the model. The bundle pins the model and HTTPS
endpoint, not the API key; it reads the key from Qwen's existing settings at
launch. Rebuild if you change the model or endpoint.

In the separate app, create a Qwen Code agent and explicitly select the pinned
model. Model inference goes through a loopback relay; Qwen and its tools cannot
connect directly to the model service. This build is for standalone Chat, not
shared workspaces or tasks that need access to projects outside the app.

Run `node --test apps/macos-local/qwen-relay.test.mjs` for the relay contract.
With the local Qwen CLI installed and authorized for fixture-only verification,
run `MULTICA_RUN_REAL_AGENT_SMOKE=1 node --test apps/macos-local/tests/qwen-isolation.mjs`.
This uses only synthetic credentials and loopback services.

For an in-place candidate, use `--qwen-upgrade <verified-pin.json>`
with `--web-from` pointing to the previous signed Multica Local bundle.
The candidate keeps the original bundle identity, data directory, ports, and
daemon profile. Built-in Qwen runs standalone Chat and text-only Issue
assignments and mentions through the same pinned model. Issue responses are
posted by Multica on the assigned Issue, under the trigger for mentions.
Projects with an in-place directory bound to this daemon are supported for
text responses, but the worker cannot read or modify that directory or start
its services. GitHub resources, worktree mode, attachments, MCP and skill
execution, external channels, and scheduled or squad-coordination runs are not
supported by this Issue path. Workers have a fresh private temporary home,
working directory, and no Multica API token. Stored Chat history is retained;
Qwen does not resume private CLI transcripts.

Rehearse on a synthetic workspace before installing:

```sh
MULTICA_RUN_REAL_AGENT_SMOKE=1 python3 apps/macos-local/tests/qwen-upgrade.py \
  "$OLD_APP" "$CANDIDATE_APP" "$QWEN_EXECUTABLE"
```

The rehearsal runs each bundle's services sequentially on the same disposable
database and confirms that the old bundle can read the new reply after
rollback. It uses the local CLI with a fixture HTTPS endpoint and synthetic
credentials; it does not open the installed app's data.

## Check the window shortcuts

In an unlocked graphical session, pass the exact bundle path printed by the
build (not an installed copy). If packaging via `macos-local/build.py`, check
its output bundle too; both entrypoints compile the same AppKit launcher:

```sh
python3 apps/macos-local/tests/windows.py "/path/to/Multica Local.app"
python3 apps/macos-local/tests/windows.py "/path/to/Multica Local.app" --quit-visible
```

The test uses a temporary database and requires free loopback ports
39263-39264. It waits for the board in WebKit, sends Command-M and restores
the minimized window, then sends Command-W. With the last window closed,
the app and services must stay alive. Opening the same bundle through Launch
Services (the Dock reopen path) must restore the board window. The test closes
it again and sends Command-Q: the app must exit successfully and release
both ports. The event driver runs only in the test process; the bundle on
disk is not modified. The visible-window case sends Command-Q with the board
open and times both its disappearance and process exit. Quit hides the window
and unloads the page while the daemon, web server and SQLite API shut down.
Command-W still closes the window without stopping services.
