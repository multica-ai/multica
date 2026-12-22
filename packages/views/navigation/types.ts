export interface NavigationAdapter {
  push(path: string): void;
  replace(path: string): void;
  back(): void;
  pathname: string;
  searchParams: URLSearchParams;
  /**
   * Current fragment, including its leading `#`, or `""` when the location has
   * none. Part of "where am I" alongside `pathname` / `searchParams`: shared
   * views that rebuild the current URL (copy link, feedback) must keep a deep
   * link such as `#comment-…` intact, and only the platform can report it —
   * the desktop renderer runs a MemoryRouter over a `file://` page, so its
   * `window.location.hash` is always empty. Compose the three with
   * `currentPath()` rather than concatenating them at each call site.
   */
  hash: string;
  /**
   * Desktop only: open a path in a new tab. Optional `title` overrides the
   * default tab label. `opts.activate` controls focus:
   *   - `false` / omitted → background tab (browser cmd+click semantics; what
   *     modifier-click on links and mentions should use).
   *   - `true` → foreground tab (explicit "Open in new tab" toolbar buttons,
   *     where the user is asking to move into the new context).
   * `opts.allowDuplicate` bypasses same-workspace resource deduplication so an
   * explicit "Open in new tab" action on an already-open doc creates and
   * activates a fresh tab instead of silently staying on the current one.
   * Cross-workspace paths always switch workspace, regardless of `activate`.
   */
  openInNewTab?: (
    path: string,
    title?: string,
    opts?: { activate?: boolean; allowDuplicate?: boolean },
  ) => void;
  /** Desktop only: open an issue path in its own window. */
  openIssueInNewWindow?: (path: string, title: string) => void;
  /** Desktop only: open a doc path in its own window. */
  openDocInNewWindow?: (path: string, title: string) => void;
  /** Web only: hand an issue path to the installed desktop app. */
  openInDesktop?: (path: string) => void;
  /**
   * Desktop only: show a workspace in its own window, or focus the window
   * that already shows it.
   */
  openWorkspaceInNewWindow?: (slug: string) => void;
  /** Desktop only: slugs of the workspaces other windows currently show. */
  workspacesInOtherWindows?: () => readonly string[];
  /** Return a shareable URL for a path. Web: origin + path. Desktop: public web URL of the connected environment. */
  getShareableUrl: (path: string) => string;
  /**
   * Optional: warm up route assets / RSC payload for a path. Web wires this
   * to `router.prefetch`; desktop leaves it undefined because react-router
   * already loads the whole SPA. Callers must invoke via `prefetch?.(href)`.
   */
  prefetch?: (path: string) => void;
  /**
   * Optional: is there an in-app page behind the current one, so that `back()`
   * lands somewhere inside Multica rather than stepping off the app? Only the
   * platform can answer — web reads the browser's session history, desktop the
   * active tab's virtual history. Adapters that cannot answer leave this
   * undefined and callers must treat that as `false`.
   *
   * Read it through `useBackOrReplace()` rather than calling it directly.
   */
  canGoBack?: () => boolean;
  /**
   * Optional: step forward through history, the inverse of `back()`. Web wires
   * this to `router.forward`; the desktop shell to the active tab's virtual
   * history. It is optional because not every adapter owns a forward stack: the
   * dedicated issue window steps back with `navigate(-1)` and has no forward
   * counterpart to offer. That window does not mount `<GlobalShortcuts>`, so
   * today the history chords never reach it — the optionality keeps the adapter
   * contract honest rather than serving a live no-op. Callers must still invoke
   * it via `forward?.()`.
   */
  forward?: () => void;
  /** Push a same-page URL with a return path tied to the new history entry. */
  pushWithReturnPath?: (path: string) => void;
  /** Consume the previous entry only if the current entry was pushed from this path. */
  backToReturnPath?: (path: string) => boolean;
  /**
   * Path and query of the current entry when it was pushed from `from`, else
   * null. Tells a list from a same-URL draft pushed over it.
   */
  returnEntryPath?: (from: string) => string | null;
  /** Replace the current URL keeping its return path; false when it has none. */
  replaceReturnEntry?: (path: string) => boolean;
  /**
   * Put `from` in history under the current entry and mark the entry as
   * pushed from it, so a detail opened directly steps back to its list. No-op
   * on an entry that already has a return path or was reached by Back/Forward.
   * Without the user's activation the write waits for their first tap, click
   * or key on the same entry (browsers skip entries pushed without one);
   * returns a function that drops a write still waiting.
   */
  seedReturnPath?: (from: string) => () => void;
  /** Mark the current entry as pushed from `from` (same no-op rules as seeding). */
  markReturnPath?: (from: string) => void;
}
