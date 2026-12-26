"use client";

import { Suspense, useEffect } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { useQueryClient } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { paths } from "@multica/core/paths";
import { clearClientSessionData } from "@multica/core/platform";
import { CliRemoteAuthorizePage } from "@multica/views/auth";
import { Loader2 } from "@multica/ui/icons";

// Opened from the URL `multica login --remote` prints (MUL-11130).
function CliAuthorizeRouteContent() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const queryClient = useQueryClient();
  const user = useAuthStore((s) => s.user);
  const isLoading = useAuthStore((s) => s.isLoading);
  const authLogout = useAuthStore((s) => s.logout);

  const queryString = searchParams.toString();
  const returnPath = queryString
    ? `/cli/authorize?${queryString}`
    : "/cli/authorize";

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
      <CliRemoteAuthorizePage
        email={user.email}
        codeChallenge={searchParams.get("code_challenge") ?? ""}
        onSwitchAccount={() => {
          clearClientSessionData(queryClient);
          authLogout();
          router.replace(
            `${paths.login()}?next=${encodeURIComponent(returnPath)}`,
          );
        }}
      />
    </div>
  );
}

export default function CliAuthorizeRoutePage() {
  return (
    <Suspense fallback={null}>
      <CliAuthorizeRouteContent />
    </Suspense>
  );
}
