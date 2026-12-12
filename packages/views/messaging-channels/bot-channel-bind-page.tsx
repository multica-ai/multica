"use client";

import { useEffect, useRef, useState } from "react";
import { api, ApiError } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import type { BotChannelProvider } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";

type BindingError =
  | "error_missing_token"
  | "error_expired"
  | "error_already_bound"
  | "error_not_member"
  | "error_unknown";

function bindingError(error: unknown): BindingError {
  if (error instanceof ApiError) {
    switch (error.status) {
      case 400:
      case 410:
        return "error_expired";
      case 403:
        return "error_not_member";
      case 409:
        return "error_already_bound";
    }
  }
  return "error_unknown";
}

export function BotChannelBindPage({
  provider,
  token,
}: {
  provider: BotChannelProvider;
  token: string | null;
}) {
  const { t } = useT("common");
  const userId = useAuthStore((state) => state.user?.id);
  const isAuthLoading = useAuthStore((state) => state.isLoading);
  const navigation = useNavigation();
  const redemption = useRef<Promise<void> | null>(null);
  const [result, setResult] = useState<"bound" | BindingError>();
  const platform = provider === "max" ? "MAX" : "eXpress";

  useEffect(() => {
    if (!token || isAuthLoading || !userId) return;
    // StrictMode replays mount effects. Reuse the request so a one-time link
    // is redeemed just once, then attach UI updates to the current effect.
    redemption.current ??= api.redeemChannelBindingToken(provider, token).then((response) => {
      if (response.status !== "bound" || !response.workspace_id || !response.installation_id) {
        throw new Error("Invalid binding response");
      }
    });
    let active = true;
    void redemption.current.then(
      () => { if (active) setResult("bound"); },
      (error: unknown) => { if (active) setResult(bindingError(error)); },
    );
    return () => { active = false; };
  }, [isAuthLoading, provider, token, userId]);

  const display = !token ? "error_missing_token" : result;
  return (
    <div className="mx-auto flex min-h-screen max-w-md flex-col items-center justify-center p-6">
      <Card className="w-full">
        <CardContent className="space-y-4">
          <h1 className="text-title font-semibold">
            {t(($) => $.bot_channel_bind.page_title, { platform })}
          </h1>
          {display === "bound" ? (
            <div role="status" className="space-y-2">
              <p className="text-body font-medium">{t(($) => $.bot_channel_bind.done_title)}</p>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.bot_channel_bind.done_description, { platform })}
              </p>
            </div>
          ) : display ? (
            <div role="alert" className="space-y-2">
              <p className="text-body font-medium">{t(($) => $.bot_channel_bind.error_title)}</p>
              <p className="text-caption text-muted-foreground">
                {t(($) => $.bot_channel_bind[display], { platform })}
              </p>
            </div>
          ) : !isAuthLoading && !userId ? (
            <>
              <p className="text-body text-muted-foreground">
                {t(($) => $.bot_channel_bind.needs_auth_description, { platform })}
              </p>
              <Button size="sm" onClick={() => {
                const next = `/${provider}/bind?token=${encodeURIComponent(token ?? "")}`;
                navigation.push(`/login?next=${encodeURIComponent(next)}`);
              }}>
                {t(($) => $.bot_channel_bind.sign_in)}
              </Button>
            </>
          ) : (
            <p role="status" className="text-body text-muted-foreground">
              {t(($) => $.bot_channel_bind.redeeming)}
            </p>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
