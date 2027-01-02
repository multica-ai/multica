/**
 * Deny the renderer session any `file://` request that points outside the
 * packaged application — the root defense for CVE-2026-161556.
 *
 * The renderer runs with `webSecurity: false` on an opaque `file://` origin
 * (see renderer-web-preferences.ts for why that flag stays off until the
 * renderer can move onto a privileged custom protocol). Under that flag a
 * sandboxed `allow-scripts` HTML preview iframe — used for untrusted attachment
 * HTML and ```html blocks — can issue `file://` fetch/XHR and read arbitrary
 * local files (e.g. `~/.multica/config.json`, which stores the CLI token in
 * plaintext, or the renderer's persisted `multica_token`), then exfiltrate them
 * over the network. The iframe sandbox alone does not stop this: an opaque
 * origin still reaches `file://` when the host renderer disables web security.
 *
 * The only `file://` traffic the app itself needs is loading its own packaged
 * renderer bundle and shipped resources; everything the renderer reads at
 * runtime (API data, attachments, theme files) arrives over https or through
 * the main process via IPC, never a renderer-side `file://` fetch. So we allow
 * `file://` requests under the application's own directories and cancel the
 * rest. This holds regardless of resource type, so it covers every file-read
 * primitive (fetch, XHR, `<img>`, `<script>`, `<iframe>`, `<object>`), not just
 * the one an advisory happens to describe.
 *
 * Installed on the shared renderer session (not per window) like the
 * will-download handler beside it in main-app.ts.
 */

import { fileURLToPath } from "node:url";
import { sep } from "node:path";

/** The slice of Electron's Session this module needs — keeps it unit-testable. */
export interface FileGuardSession {
  webRequest: {
    onBeforeRequest(
      filter: { urls: string[] },
      listener: (
        details: { url: string },
        callback: (response: { cancel: boolean }) => void,
      ) => void,
    ): void;
  };
}

/** The webRequest URL filter that matches every `file://` request. */
export const FILE_REQUEST_FILTER = { urls: ["file://*", "file://*/*"] };

/**
 * Whether a `file://` request may proceed: true only when it resolves to a path
 * inside one of `allowedRoots` (the app's own directories).
 *
 * `fileURLToPath` rejects non-file URLs and decodes percent-encoding, and the
 * WHATWG URL parser has already collapsed `..` segments, so neither
 * `file:///%2e%2e/` nor a `../` traversal escapes the prefix check. A UNC path
 * (`file://host/share`) resolves to a `\\host\share` path that matches no local
 * root and is therefore denied. On case-insensitive filesystems (macOS,
 * Windows) the comparison is case-folded so a re-cased path cannot slip a legit
 * asset past the allow-list; the attacker gains nothing from casing since it
 * only ever widens what counts as "inside the app".
 */
export function isAllowedFileRequest(
  url: string,
  allowedRoots: string[],
  caseSensitive: boolean = process.platform === "linux",
): boolean {
  let path: string;
  try {
    path = fileURLToPath(url);
  } catch {
    return false;
  }
  const fold = (value: string) => (caseSensitive ? value : value.toLowerCase());
  const target = fold(path);
  return allowedRoots.some((root) => {
    if (!root) return false;
    const base = fold(root.endsWith(sep) ? root : root + sep);
    const exact = fold(root.endsWith(sep) ? root.slice(0, -sep.length) : root);
    return target === exact || target.startsWith(base);
  });
}

/**
 * Cancel every renderer `file://` request that escapes `allowedRoots`. Pass the
 * application's own directories (`app.getAppPath()` and `process.resourcesPath`)
 * — reading those shipped files is not a vulnerability; reading anything else on
 * disk is. Call once per session before the first window loads.
 */
export function installFileAccessGuard(
  session: FileGuardSession,
  allowedRoots: string[],
): void {
  const roots = allowedRoots.filter(Boolean);
  session.webRequest.onBeforeRequest(FILE_REQUEST_FILTER, (details, callback) => {
    if (isAllowedFileRequest(details.url, roots)) {
      callback({ cancel: false });
      return;
    }
    console.warn("[security] blocked file:// request outside the app bundle");
    callback({ cancel: true });
  });
}
