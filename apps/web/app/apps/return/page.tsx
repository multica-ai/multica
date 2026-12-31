"use client";

import { Suspense, useEffect, useMemo, useRef } from "react";
import { useSearchParams } from "next/navigation";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "@multica/views/i18n";
import {
  confirmDesktopInstallation,
  isDesktopOS,
} from "@multica/core/desktop-handoff";
import { detectWebOS } from "@/platform/client-os";
import {
  buildDesktopAppConnectCallbackUrl,
  buildGitHubConfirmDeepLink,
  buildGitHubConfirmPath,
  OPEN_DESKTOP_FALLBACK_URL,
} from "./desktop-handoff";

/**
 * `/apps/return` — browser landing page after an app OAuth or GitHub flow
 * started from Desktop finishes. Automatically hands control back via a
 * `multica://` link without requiring a web session, and keeps a manual button
 * if the browser blocks or dismisses the automatic protocol prompt. A GitHub
 * connection can also be confirmed in the browser instead.
 */
function AppConnectReturnContent() {
  const { t } = useT("auth");
  const searchParams = useSearchParams();
  const githubConfirmPath = useMemo(
    () => buildGitHubConfirmPath(searchParams),
    [searchParams],
  );
  const deepLink = useMemo(
    () =>
      githubConfirmPath
        ? buildGitHubConfirmDeepLink(githubConfirmPath)
        : buildDesktopAppConnectCallbackUrl(searchParams),
    [githubConfirmPath, searchParams],
  );
  const launchedRef = useRef<string | null>(null);

  useEffect(() => {
    if (!deepLink || launchedRef.current === deepLink) return;
    launchedRef.current = deepLink;
    const os = detectWebOS();
    if (isDesktopOS(os)) {
      confirmDesktopInstallation({ os, source: "desktop_login" });
    }
    window.location.href = deepLink;
  }, [deepLink]);

  return (
    <div className="flex min-h-screen items-center justify-center p-4">
      <Card className="w-full max-w-sm">
        <CardHeader className="text-center">
          <CardTitle className="text-display-sm">
            {t(($) => $.web.desktop_handoff.opening_title)}
          </CardTitle>
          <CardDescription>
            {t(($) => $.web.desktop_handoff.opening_description)}
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-wrap justify-center gap-2">
          <Button
            variant="outline"
            onClick={() => {
              window.location.href = deepLink ?? OPEN_DESKTOP_FALLBACK_URL;
            }}
          >
            {t(($) => $.web.desktop_handoff.open_button)}
          </Button>
          {githubConfirmPath ? (
            <Button
              variant="ghost"
              onClick={() => {
                window.location.href = githubConfirmPath;
              }}
            >
              {t(($) => $.web.desktop_handoff.continue_in_browser)}
            </Button>
          ) : null}
        </CardContent>
      </Card>
    </div>
  );
}

export default function AppConnectReturnPage() {
  return (
    <Suspense fallback={null}>
      <AppConnectReturnContent />
    </Suspense>
  );
}
