# Multica Local for Apple Silicon

Build from the repository root on an arm64 Mac with Xcode command-line tools,
Python 3.9+, an arm64 Node.js distribution with npm and its `LICENSE` file,
and Docker with BuildKit:

```sh
python3 apps/macos-local/build.py
```

The last line is the path to a new, ad-hoc signed `Multica Local.app`. The build
does not install it, use a running deployment, read instance credentials, or
require an existing app. Docker and npm are build-time dependencies only.

The builder exports the committed server and web inputs at `HEAD` into a
temporary directory. `api.patch` adds the local owner session, daemon credential,
loopback binding, and personal-only routes and services. `web.patch` consumes
the login ticket and builds the personal, offline Next.js frontend. The patches
are applied only in that directory; normal web, Electron and server builds
are unchanged. When updating shared source, port affected hunks rather than
skipping a failed patch or disabling the signed-bundle audit.

## Check the window shortcuts

In a logged-in graphical session, pass the exact bundle path printed by the
build (not an installed copy). If packaging via `macos-local/build.py`, check
its output bundle too; both entrypoints compile the same AppKit launcher:

```sh
python3 apps/macos-local/tests/windows.py "/path/to/Multica Local.app"
```

The test uses a temporary database and requires free loopback ports
39263-39265. It waits for the board in WebKit, sends Command-M and restores
the minimized window, then sends Command-W. With the last window closed,
the app and services must stay alive. Opening the same bundle through Launch
Services (the Dock reopen path) must restore the board window. The test closes
it again and sends Command-Q: the app must exit successfully and release all
three ports. The event driver runs only in the test process; the bundle on
disk is not modified.
