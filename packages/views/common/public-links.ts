"use client";

import {
  OFFICIAL_FEEDBACK_URL,
  OFFICIAL_SUPPORT_EMAIL,
  resolveDocsBaseUrl,
  useConfigStore,
  type PublicLinks,
} from "@multica/core/config";
import { useAppOrigin } from "../navigation/use-app-origin";
import { isDesktopShell } from "../platform/local-directory";

export function usePublicLinks(): PublicLinks {
  return useConfigStore((s) => s.publicLinks);
}

/**
 * Docs root for in-app help links: the official docs unless the deployment
 * configured its own. A same-origin path ("/docs") stays relative on web so
 * the server render and hydration agree; the desktop renderer has no web
 * origin, so it resolves the path against the connected app URL.
 */
export function useDocsBaseUrl(): string {
  const docsUrl = useConfigStore((s) => s.publicLinks.docsUrl);
  const appOrigin = useAppOrigin();
  const desktop = isDesktopShell();
  if (docsUrl.startsWith("/") && !desktop) return docsUrl;
  return resolveDocsBaseUrl(docsUrl, appOrigin);
}

/**
 * Docs root as an absolute URL, for text that outlives the page (issue
 * bodies): a same-origin path resolves against the app origin.
 */
export function useAbsoluteDocsBaseUrl(): string {
  const docsUrl = useConfigStore((s) => s.publicLinks.docsUrl);
  const appOrigin = useAppOrigin();
  return resolveDocsBaseUrl(docsUrl, appOrigin);
}

export function useSupportEmail(): string {
  return useConfigStore((s) => s.publicLinks.supportEmail) || OFFICIAL_SUPPORT_EMAIL;
}

export function useFeedbackUrl(): string {
  return useConfigStore((s) => s.publicLinks.feedbackUrl) || OFFICIAL_FEEDBACK_URL;
}

export function useOfficialLinksHidden(): boolean {
  return useConfigStore((s) => s.publicLinks.officialLinksHidden);
}

export function useFeedbackDisabled(): boolean {
  return useConfigStore((s) => s.publicLinks.feedbackDisabled);
}
