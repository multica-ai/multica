"use client";

import { useEffect, useRef } from "react";
import { usePathname } from "next/navigation";
import { captureEvent } from "@multica/core/analytics";
import { safeReferrerOrigin } from "@multica/core/analytics/signup-source";
import { sanitizeAnalyticsUrl } from "@/config/google-analytics";
import type { SupportedLocale } from "@multica/core/i18n";

/**
 * Emits anonymous `$pageview` events to PostHog exclusively for public
 * marketing routes mounted under `app/(landing)`. Workspace app routes keep
 * `capture_pageview: false` so private titles/URLs and high-volume in-app
 * navigation never hit PostHog.
 *
 * Because `packages/core/analytics` initializes PostHog with
 * `person_profiles: "identified_only"`, anonymous marketing pageviews do not
 * create billed person profiles until the visitor signs up and identifies.
 */
export function LandingPageviewTracker({ locale }: { locale: SupportedLocale }) {
  const pathname = usePathname();
  const lastTrackedUrlRef = useRef<string | null>(null);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const sanitizedUrl = sanitizeAnalyticsUrl(window.location.href);
    const trackingKey = sanitizedUrl || pathname;
    if (!trackingKey || lastTrackedUrlRef.current === trackingKey) return;
    lastTrackedUrlRef.current = trackingKey;

    const props: Record<string, unknown> = {
      $pathname: pathname,
      page_group: "marketing",
      locale,
    };
    if (sanitizedUrl) {
      props.$current_url = sanitizedUrl;
    }
    const refOrigin = safeReferrerOrigin(document.referrer);
    if (refOrigin) {
      props.$referrer = refOrigin;
    }
    captureEvent("$pageview", props);
  }, [pathname, locale]);

  return null;
}
