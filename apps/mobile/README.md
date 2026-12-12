# Multica for iOS

Open `Multica.xcodeproj` in Xcode 16 or newer. Choose the shared Multica scheme and an iPhone simulator running iOS 17 or newer. Run with ⌘R. This project uses only Apple SDKs.

For hardware, select your signing team in Signing & Capabilities and a bundle identifier your team owns. Enable Developer Mode on the device. Debug uses `ai.multica.mobile.dev` and Release uses `ai.multica.mobile` by default. Set the target's `MULTICA_API_HOST` build setting to your HTTPS host (without a path or scheme) for a self-hosted instance. Cloud is the default.

On first launch after upgrading from the previous client, sign in again with the email code. Server-side workspaces, issues, comments and runs remain available. The app does not import old local sessions or unsent drafts. Save unsent work before upgrading. Signing out clears the native session and its drafts for this host.

## Checks

The repository's Linux mobile job uses the dependency-free pnpm scripts here to parse all Swift sources, lint them and run the Swift package tests for the wire models. Xcode runs those tests plus the session, draft and interface tests. No JavaScript runtime or package installation is needed to build the app.

From this directory, substitute an installed simulator from `xcrun simctl list devices available`.

```sh
xcrun swift-format lint -r Multica MulticaTests MulticaUITests
python3 MulticaUITests/fixture.py -destination 'platform=iOS Simulator,name=iPhone 17 Pro' test
xcodebuild -scheme Multica -configuration Release -destination 'generic/platform=iOS' CODE_SIGNING_ALLOWED=NO build
```

The fixture runs on a random loopback port and exits with xcodebuild. Only Debug simulator builds accept the test port. XCTest uses fake identities, checks comment and run targeting, and attaches screenshots. For a recording of a successful run, start `xcrun simctl io <device-udid> recordVideo demo.mov` in another terminal and press Ctrl-C when done. Run in a disposable simulator because the tests reset the local test session.

For the optional local API integration, run `make up C=api ARGS="--ephemeral"` in the repository root on a dedicated checkout. Use its printed backend port and default development account. This test creates an issue and adds a comment in that isolated workspace.

```sh
TEST_RUNNER_MULTICA_LOCAL_PORT=<port> xcodebuild -scheme Multica -destination 'platform=iOS Simulator,name=iPhone 17 Pro' -only-testing:MulticaUITests/Flows/testLocalAPI test
```

Run `make destroy ARGS="--yes"` in the root to remove the disposable environment you created. Do not point tests at a shared service.
