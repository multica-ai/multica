"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { myChannelBindingsOptions, useUnlinkChannelBinding } from "@multica/core/channel-binding";
import type { MyChannelBinding } from "@multica/core/types";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { ChatPlatformIcon, useChatPlatformName } from "../../channel-binding/chat-platform";
import { useLocale, useT } from "../../i18n";
import { SettingsCard, SettingsLoadError, SettingsSection } from "./settings-layout";

/** The chat accounts that act as the signed-in user, in every workspace. */
export function LinkedChatAccountsSection() {
  const { t } = useT("settings");
  const locale = useLocale();
  const platformName = useChatPlatformName();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const { data, error, isFetching, refetch } = useQuery({
    ...myChannelBindingsOptions(userId),
    enabled: !!userId,
  });
  const unlink = useUnlinkChannelBinding(userId);
  // The target outlives `open` so the dialog keeps its text while it closes.
  const [dialog, setDialog] = useState<{ open: boolean; target: MyChannelBinding | null }>({
    open: false,
    target: null,
  });

  // A server that predates the list has nothing to manage here.
  if (!data && error instanceof ApiError && error.status === 404) return null;

  const confirmUnlink = () => {
    if (!dialog.target || unlink.isPending) return;
    unlink.mutateAsync(dialog.target.id).then(
      () => {
        setDialog((d) => ({ ...d, open: false }));
        toast.success(t(($) => $.account.linked_chats.toast_unlinked));
      },
      () => toast.error(t(($) => $.account.linked_chats.toast_failed)),
    );
  };

  return (
    <SettingsSection
      anchor="linked-chat-accounts"
      title={t(($) => $.account.linked_chats.title)}
      description={t(($) => $.account.linked_chats.description)}
    >
      {data ? (
        <SettingsCard>
          {data.bindings.length === 0 ? (
            <p className="flex min-h-14 items-center px-4 py-3 text-body text-muted-foreground">
              {t(($) => $.account.linked_chats.empty)}
            </p>
          ) : (
            data.bindings.map((binding) => (
              <LinkedAccountRow
                key={binding.id}
                binding={binding}
                platform={platformName(binding.channel_type)}
                locale={locale}
                onUnlink={() => setDialog({ open: true, target: binding })}
              />
            ))
          )}
        </SettingsCard>
      ) : error ? (
        <SettingsLoadError
          message={t(($) => $.account.linked_chats.load_failed)}
          retryLabel={t(($) => $.account.linked_chats.retry)}
          retrying={isFetching}
          onRetry={() => void refetch()}
        />
      ) : (
        <SettingsCard>
          <div className="flex min-h-14 items-center gap-3 px-4 py-3">
            <Skeleton className="size-5" />
            <div className="space-y-1.5">
              <Skeleton className="h-4 w-32" />
              <Skeleton className="h-3 w-48" />
            </div>
          </div>
        </SettingsCard>
      )}

      <AlertDialog
        open={dialog.open}
        onOpenChange={(open) => {
          if (!open && !unlink.isPending) setDialog((d) => ({ ...d, open: false }));
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.account.linked_chats.dialog_title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {dialog.target
                ? t(($) => $.account.linked_chats.dialog_description, {
                    account: accountName(dialog.target),
                    workspace: dialog.target.workspace_name,
                  })
                : null}
              {dialog.target?.channel_type === "slack"
                ? ` ${t(($) => $.account.linked_chats.dialog_slack)}`
                : null}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={unlink.isPending}>
              {t(($) => $.account.linked_chats.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={unlink.isPending}
              aria-busy={unlink.isPending || undefined}
              onClick={confirmUnlink}
            >
              {t(($) => $.account.linked_chats.unlink)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsSection>
  );
}

function accountName(binding: MyChannelBinding) {
  return binding.channel_user_name || binding.channel_user_id;
}

function LinkedAccountRow({
  binding,
  platform,
  locale,
  onUnlink,
}: {
  binding: MyChannelBinding;
  platform: string;
  locale: string;
  onUnlink: () => void;
}) {
  const { t } = useT("settings");
  const boundAt = new Date(binding.bound_at);
  const details = [
    binding.workspace_name,
    binding.agent_name,
    Number.isNaN(boundAt.getTime())
      ? ""
      : t(($) => $.account.linked_chats.linked_at, { date: boundAt.toLocaleDateString(locale) }),
  ].filter(Boolean);
  // Without a name the id is already the row's title.
  const id = binding.channel_user_name ? binding.channel_user_id : "";

  return (
    <div className="flex min-h-14 items-center gap-3 px-4 py-3">
      <ChatPlatformIcon channelType={binding.channel_type} />
      <div className="min-w-0 flex-1">
        <div className="text-label font-medium break-words text-foreground">
          {accountName(binding)}
        </div>
        <div className="mt-0.5 text-caption break-words text-muted-foreground">
          {[platform, id].filter(Boolean).join(" · ")}
        </div>
        <div className="text-caption break-words text-muted-foreground">{details.join(" · ")}</div>
      </div>
      <Button
        variant="outline"
        size="sm"
        className="shrink-0"
        aria-label={t(($) => $.account.linked_chats.unlink_aria, { name: accountName(binding) })}
        onClick={onUnlink}
      >
        {t(($) => $.account.linked_chats.unlink)}
      </Button>
    </div>
  );
}
