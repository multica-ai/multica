# Native iOS client

Read the root AGENTS.md as well. The Xcode project owns the app, unit tests and UI tests. Add new files to the appropriate build target. Use SwiftUI, SF Symbols, semantic colors and system navigation. Keep English and Simplified Chinese copy together. Respect Dynamic Type, VoiceOver and reduced motion.

- Inspect the corresponding Go handler and web client before changing request shapes, permissions, inbox grouping or status transitions.
- Scope every authenticated operation to a session and workspace. Keep credentials in Keychain. Ignore stale responses after logout, account changes or revocation. Never include credentials in logs, screenshots or attachments.
- Preserve exact comment parents and run IDs. Keep pending writes and their receipts separate from editable drafts. Never replay a non-idempotent write automatically.
- Run the native checks in README.md. Exercise both appearance modes, scrolling, long text, the keyboard and network failures on a simulator. Capture native interaction recordings from XCTest or simctl.
