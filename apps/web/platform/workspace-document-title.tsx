"use client";

import { useEffect, useMemo, useRef } from "react";
import { usePathname, useSearchParams } from "next/navigation";
import { parseTabSubject } from "@multica/core/paths";
import { useTabPresentation } from "@multica/views/layout";
import { SITE_TITLE, formatDocumentTitle } from "./document-title";

/**
 * Names the browser tab after whatever the workspace route has open, e.g.
 * `MUL-123: Fix login | Multica` (MUL-6222). Without it every open dashboard
 * tab renders the root metadata title, so several issues side by side are
 * indistinguishable until you click into each one.
 *
 * The URL → title resolution is not ours: it is the same pure subject parser
 * plus cache-backed presentation hook that names desktop's tabs, so a browser
 * tab and a desktop tab for one URL always read identically, in the user's
 * locale, and a renamed project or a changed issue title re-titles the tab
 * live. Every query behind it is cache-only, so this costs no extra request.
 *
 * Mounted once per dashboard layout — one writer for the whole tree. A page
 * that wants a different title should teach `resolveTabPresentation` about its
 * subject rather than setting `document.title` behind this component's back.
 */
/** The last title we wrote, and what the browser reported back for it. */
type AppliedTitle = { intended: string; readBack: string };

/**
 * Write `intended` unless the tab already shows it.
 *
 * "Already shows it" cannot be `document.title === intended`: browsers
 * canonicalize the title on read, and not identically — Chromium also folds
 * control characters such as U+0006 into spaces, which the spec does not ask
 * for. Comparing against our own prediction of that canonical form means any
 * character the prediction misses makes every write look like it failed, and
 * the observer rewrites the title forever, freezing the tab (#9538, #13050).
 * So we remember what the browser actually read back after our last write and
 * treat that as "ours"; anything else is an outside write to undo.
 */
function applyDocumentTitle(
  intended: string,
  applied: { current: AppliedTitle | null },
) {
  const current = document.title;
  if (current === intended) return;
  const last = applied.current;
  if (last && last.intended === intended && last.readBack === current) return;

  document.title = intended;
  applied.current = { intended, readBack: document.title };
}

export function WorkspaceDocumentTitle() {
  const pathname = usePathname();
  const searchParams = useSearchParams();

  // Inbox and Chat carry their selection in the query string, and the subject
  // parser reads it, so the title has to be recomputed from the full URL.
  const search = searchParams.toString();
  const url = search ? `${pathname}?${search}` : pathname;

  const subject = useMemo(() => parseTabSubject(url), [url]);
  const { title } = useTabPresentation(url);

  // An unrecognized URL gets the site title, never the "Unknown page" label a
  // tab strip needs: a browser tab has no other place to show the product name.
  const documentTitle =
    subject.kind === "unknown" ? SITE_TITLE : formatDocumentTitle(title);
  const documentTitleRef = useRef(documentTitle);
  documentTitleRef.current = documentTitle;

  // Keep one observer for the dashboard lifetime and have it read the latest
  // intended title from a ref. Recreating an observer per route leaves a window
  // where a queued callback from the previous issue can restore its stale title.
  const appliedRef = useRef<AppliedTitle | null>(null);

  useEffect(() => {
    const observer = new MutationObserver(() =>
      applyDocumentTitle(documentTitleRef.current, appliedRef),
    );
    observer.observe(document.head, { childList: true, subtree: true });

    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    applyDocumentTitle(documentTitle, appliedRef);
  }, [documentTitle, url]);

  // Leaving the dashboard entirely (logout, workspace switcher, landing) drops
  // back to the site title so the stale issue name never outlives its page.
  useEffect(() => {
    return () => {
      document.title = SITE_TITLE;
    };
  }, []);

  return null;
}
