"use client";

import { usePathname } from "next/navigation";
import { paths } from "@multica/core/paths";
import { isLandingPath, stripLandingLocale } from "@/lib/landing-locale-path";

export function useUserLocaleSyncEnabled(): boolean {
  const pathname = usePathname();
  if (!pathname) return false;
  const normalized = pathname.replace(/\/+$/, "") || "/";
  // Account locale synchronization can reload the page. Finish the single-use
  // OAuth callback before allowing that reload on its destination.
  if (normalized === paths.authCallback()) return false;
  // Marketing pages own their locale via URL prefix in proxy.ts, which fixes
  // x-multica-locale from the path and ignores the multica-locale cookie on
  // prefixed URLs. Running UserLocaleSync there causes an infinite reload loop
  // whenever user.language differs from the page's URL locale.
  if (isLandingPath(stripLandingLocale(normalized))) return false;
  return true;
}
