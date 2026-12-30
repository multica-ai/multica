"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import {
  channelBindingPreviewOptions,
  useRedeemChannelBinding,
} from "@multica/core/channel-binding";
import type { ChannelBindingPlatform } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { ChatPlatformIcon, useChatPlatformName } from "./chat-platform";

/** The route each platform's bot links to, which sign-in returns to. */
const BIND_PATHS: Record<ChannelBindingPlatform, string> = {
  feishu: "/lark/bind",
  slack: "/slack/bind",
  dingtalk: "/dingtalk/bind",
  telegram: "/telegram/bind",
  wecom: "/wecom/bind",
};

type RefusalReason = "missing_token" | "expired" | "already_bound" | "not_member";

/** Why the link can never work for this user, or null when trying again may help. */
function refusalReason(error: unknown): RefusalReason | null {
  if (!(error instanceof ApiError)) return null;
  switch (error.status) {
    case 410:
      return "expired";
    case 409:
      return "already_bound";
    case 403:
      return "not_member";
    default:
      return null;
  }
}

/**
 * Where a chat bot's "link your account" message leads. Opening it links
 * nothing: the page names the chat account, the workspace and the agent, and
 * only the confirm button links them to the signed-in user.
 */
export function ChannelBindPage({
  platform,
  token,
}: {
  platform: ChannelBindingPlatform;
  token: string | null;
}) {
  const { t } = useT("common");
  return (
    <div className="mx-auto flex min-h-screen max-w-md flex-col items-center justify-center p-6">
      <Card className="w-full">
        <CardContent className="space-y-4">
          <h1 className="text-title font-semibold">{t(($) => $.channel_bind.page_title)}</h1>
          {token ? (
            <BindBody platform={platform} token={token} />
          ) : (
            <Refusal reason="missing_token" />
          )}
        </CardContent>
      </Card>
    </div>
  );
}

function BindBody({ platform, token }: { platform: ChannelBindingPlatform; token: string }) {
  const { t } = useT("common");
  const platformName = useChatPlatformName();
  const user = useAuthStore((s) => s.user);
  const isAuthLoading = useAuthStore((s) => s.isLoading);
  const userId = user?.id ?? "";
  const preview = useQuery({
    ...channelBindingPreviewOptions(userId, platform, token),
    enabled: !!userId && !isAuthLoading,
  });
  const redeem = useRedeemChannelBinding(userId, platform);

  if (isAuthLoading) return <PreviewSkeleton />;

  if (!user) {
    return (
      <>
        <p className="text-body text-muted-foreground">
          {t(($) => $.channel_bind.needs_auth_description)}
        </p>
        <Button
          size="sm"
          render={
            <AppLink
              href={`/login?next=${encodeURIComponent(
                `${BIND_PATHS[platform]}?token=${encodeURIComponent(token)}`,
              )}`}
            />
          }
          nativeButton={false}
        >
          {t(($) => $.channel_bind.sign_in)}
        </Button>
      </>
    );
  }

  if (redeem.isSuccess) {
    return (
      <div role="status" className="space-y-1">
        <p className="text-body font-medium">{t(($) => $.channel_bind.done_title)}</p>
        <p className="text-caption text-pretty text-muted-foreground">
          {t(($) => $.channel_bind.done_description)}
        </p>
      </div>
    );
  }

  const refused = refusalReason(redeem.error) ?? refusalReason(preview.error);
  if (refused) return <Refusal reason={refused} />;

  if (preview.isError) {
    return (
      <>
        <p role="alert" className="text-body text-pretty text-muted-foreground">
          {t(($) => $.channel_bind.error_unknown)}
        </p>
        <Button
          size="sm"
          variant="outline"
          disabled={preview.isFetching}
          onClick={() => void preview.refetch()}
        >
          {t(($) => $.channel_bind.retry)}
        </Button>
      </>
    );
  }
  if (!preview.data) return <PreviewSkeleton />;

  const { channel_user_id, channel_user_name, workspace_name, agent_name } = preview.data;
  return (
    <>
      <dl className="divide-y divide-surface-border text-body">
        <DetailRow
          label={
            <span className="flex items-center gap-2">
              <ChatPlatformIcon channelType={platform} />
              {platformName(platform)}
            </span>
          }
        >
          {channel_user_name ? (
            <>
              <span className="block font-medium">{channel_user_name}</span>
              <span className="block text-caption break-all text-muted-foreground">
                {channel_user_id}
              </span>
            </>
          ) : (
            <span className="font-medium break-all">{channel_user_id}</span>
          )}
        </DetailRow>
        <DetailRow label={t(($) => $.channel_bind.workspace_label)}>
          <span className="font-medium">{workspace_name}</span>
        </DetailRow>
        {agent_name ? (
          <DetailRow label={t(($) => $.channel_bind.agent_label)}>
            <span className="font-medium">{agent_name}</span>
          </DetailRow>
        ) : null}
        <DetailRow label={t(($) => $.channel_bind.multica_account_label)}>
          <span className="font-medium break-all">{user.email}</span>
        </DetailRow>
      </dl>
      <p className="text-caption text-pretty text-muted-foreground">
        {t(($) => $.channel_bind.consequence)}
      </p>
      {redeem.isError ? (
        <p role="alert" className="text-caption text-pretty text-destructive">
          {t(($) => $.channel_bind.error_unknown)}
        </p>
      ) : null}
      <Button
        className="w-full"
        disabled={redeem.isPending}
        aria-busy={redeem.isPending || undefined}
        onClick={() => redeem.mutate(token)}
      >
        {redeem.isPending ? <Spinner aria-hidden="true" /> : null}
        {t(($) => $.channel_bind.confirm)}
      </Button>
    </>
  );
}

/** Names wrap instead of truncating: they are what the user is confirming. */
function DetailRow({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-6 py-2.5">
      <dt className="shrink-0 text-muted-foreground">{label}</dt>
      <dd className="min-w-0 text-right break-words">{children}</dd>
    </div>
  );
}

function PreviewSkeleton() {
  const { t } = useT("common");
  return (
    <div role="status" aria-label={t(($) => $.channel_bind.loading)} className="space-y-4">
      {Array.from({ length: 4 }, (_, row) => (
        <div key={row} className="flex items-center justify-between gap-6">
          <Skeleton className="h-5 w-24" />
          <Skeleton className="h-5 w-32" />
        </div>
      ))}
    </div>
  );
}

function Refusal({ reason }: { reason: RefusalReason }) {
  const { t } = useT("common");
  return (
    <div role="alert" className="space-y-1">
      <p className="text-body font-medium">{t(($) => $.channel_bind.error_title)}</p>
      <p className="text-caption text-pretty text-muted-foreground">
        {t(($) => $.channel_bind[`error_${reason}`])}
      </p>
    </div>
  );
}
