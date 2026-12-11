"use client";

import { Suspense, useEffect } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { useQueryClient } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { paths } from "@multica/core/paths";
import { clearClientSessionData } from "@multica/core/platform";
import { McpOAuthAuthorizePage } from "@multica/views/auth";
import { Loader2 } from "@multica/ui/icons";

function McpOAuthAuthorizeRouteContent() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const queryClient = useQueryClient();
  const user = useAuthStore((s) => s.user);
  const isLoading = useAuthStore((s) => s.isLoading);
  const authLogout = useAuthStore((s) => s.logout);

  const queryString = searchParams.toString();
  const returnPath = queryString
    ? `/oauth/authorize?${queryString}`
    : "/oauth/authorize";

  useEffect(() => {
    if (!isLoading && !user) {
      router.replace(`${paths.login()}?next=${encodeURIComponent(returnPath)}`);
    }
  }, [isLoading, user, router, returnPath]);

  if (isLoading || !user) {
    return (
      <div className="flex h-full items-center justify-center bg-background">
        <Loader2 className="size-6 animate-spin text-muted-foreground motion-reduce:animate-none" />
      </div>
    );
  }

  return (
    <div className="h-full overflow-y-auto bg-background">
      <McpOAuthAuthorizePage
        email={user.email}
        params={{
          clientId: searchParams.get("client_id") ?? "",
          redirectUri: searchParams.get("redirect_uri") ?? "",
          responseType: searchParams.get("response_type") ?? "",
          codeChallenge: searchParams.get("code_challenge") ?? "",
          codeChallengeMethod: searchParams.get("code_challenge_method") ?? "",
          state: searchParams.get("state") ?? "",
          scope: searchParams.get("scope") ?? "",
          resource: searchParams.get("resource") ?? "",
        }}
        onSwitchAccount={() => {
          clearClientSessionData(queryClient);
          authLogout();
          router.replace(
            `${paths.login()}?next=${encodeURIComponent(returnPath)}`,
          );
        }}
        onRedirect={(url) => {
          window.location.assign(url);
        }}
      />
    </div>
  );
}

export default function McpOAuthAuthorizeRoutePage() {
  return (
    <Suspense fallback={null}>
      <McpOAuthAuthorizeRouteContent />
    </Suspense>
  );
}
