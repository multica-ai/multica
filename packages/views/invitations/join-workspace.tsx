"use client";

import { useState } from "react";
import { useAuthStore } from "@multica/core/auth";
import type { Invitation } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { useLogout } from "../auth";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import {
  SetupError,
  SetupHint,
  SetupPanel,
  SetupRow,
  SetupRows,
  SetupStage,
  SetupSubmit,
} from "../onboarding/setup/setup-card";
import { WorkspaceAvatar } from "../workspace/workspace-avatar";
import type { LinkedNotice } from "./invitations-page";

/**
 * Answering an invitation in Multica 1.0 (MUL-11767): one card that says who
 * invites you where and, the first time, asks what to call you.
 */
export function JoinWorkspace({
  invitations,
  notice,
  joining,
  busy,
  error,
  onJoin,
  onDecline,
  onBack,
  leaveTo,
}: {
  invitations: Invitation[];
  /** Why the link that led here cannot be used. */
  notice: LinkedNotice | null;
  joining: string | null;
  busy: boolean;
  error: string | null;
  onJoin: (invitation: Invitation, name?: string) => void;
  onDecline: (invitation: Invitation) => void;
  onBack?: () => void;
  leaveTo: string;
}) {
  const { t } = useT("invite");
  const logout = useLogout();
  const user = useAuthStore((s) => s.user);
  // As of arrival: joining itself ends "first time" while the card is still up.
  const [firstTime] = useState(user?.onboarded_at == null);
  const [name, setName] = useState(user?.name ?? "");
  const trimmed = name.trim();
  const ready = !firstTime || trimmed !== "";

  const workspaceName = (inv: Invitation) => inv.workspace_name || t(($) => $.list.workspace_fallback);
  const inviter = (inv: Invitation) => inv.inviter_name || inv.inviter_email || t(($) => $.list.inviter_fallback);
  const join = (inv: Invitation) => {
    if (ready && !busy) onJoin(inv, firstTime ? trimmed : undefined);
  };
  // Leaving answers nothing: the invitations stay. Someone who already has a
  // workspace has no use for a new one here, but may want to decline.
  const leave = firstTime && (
    <Button
      variant="ghost"
      className="-ml-3 text-muted-foreground"
      disabled={busy}
      nativeButton={false}
      render={<AppLink href={leaveTo} />}
    >
      {t(($) => $.v1.own_workspace)}
    </Button>
  );
  const nameField = firstTime && (
    <div className="space-y-2">
      <Label htmlFor="join-name">{t(($) => $.v1.name)}</Label>
      <Input
        id="join-name"
        autoFocus
        value={name}
        maxLength={80}
        disabled={busy}
        onChange={(event) => setName(event.target.value)}
      />
    </div>
  );
  const [only] = invitations;

  let card;
  if (!only) {
    const specific = notice !== null && notice !== "not_found";
    card = (
      <SetupPanel
        title={specific ? t(($) => $.linked[notice]) : t(($) => $.v1.unusable_title)}
        description={specific ? undefined : t(($) => $.v1.unusable_description)}
        onSubmit={logout}
        footer={
          <>
            {leave || (
              <Button variant="ghost" className="-ml-3 text-muted-foreground" nativeButton={false} render={<AppLink href={leaveTo} />}>
                {t(($) => $.empty.go_to_dashboard)}
              </Button>
            )}
            <SetupSubmit>{t(($) => $.v1.switch_account)}</SetupSubmit>
          </>
        }
      >
        <div className="rounded-xl border border-border p-4">
          <div className="text-caption text-muted-foreground">{t(($) => $.v1.signed_in_as)}</div>
          <div className="mt-0.5 truncate text-body font-medium">{user?.email}</div>
        </div>
        {!specific && <SetupHint>{t(($) => $.v1.ask_again)}</SetupHint>}
      </SetupPanel>
    );
  } else if (invitations.length === 1) {
    card = (
      <SetupPanel
        title={t(($) => $.v1.title, { inviter: inviter(only) })}
        description={notice ? t(($) => $.linked[notice]) : undefined}
        onSubmit={() => join(only)}
        footer={
          <>
            {leave || (
              <Button
                type="button"
                variant="ghost"
                className="-ml-3 text-muted-foreground"
                disabled={busy}
                onClick={() => onDecline(only)}
              >
                {t(($) => $.list.decline)}
              </Button>
            )}
            <SetupSubmit pending={joining === only.id} disabled={busy || !ready} autoFocus={!firstTime}>
              {t(($) => $.list.accept)}
            </SetupSubmit>
          </>
        }
      >
        <div className="flex items-center gap-3 rounded-xl border border-border p-4">
          <WorkspaceAvatar name={workspaceName(only)} size="lg" radius="md" />
          <div className="min-w-0">
            <div className="truncate text-body font-medium">{workspaceName(only)}</div>
            <div className="text-caption text-muted-foreground">
              {only.role === "admin"
                ? t(($) => $.v1.as_admin)
                : only.role === "guest"
                  ? t(($) => $.v1.as_guest)
                  : t(($) => $.v1.as_member)}
            </div>
          </div>
        </div>
        {nameField && <div className="mt-6">{nameField}</div>}
        <SetupError>{error}</SetupError>
      </SetupPanel>
    );
  } else {
    card = (
      <SetupPanel
        title={t(($) => $.v1.many_title, { count: invitations.length })}
        description={notice ? t(($) => $.linked[notice]) : t(($) => $.v1.many_description)}
        footer={leave}
      >
        {nameField && <div className="mb-6">{nameField}</div>}
        <SetupRows>
          {invitations.map((inv) => (
            <SetupRow
              key={inv.id}
              icon={<WorkspaceAvatar name={workspaceName(inv)} size="sm" radius="md" />}
              name={workspaceName(inv)}
              detail={
                inv.role === "admin"
                  ? t(($) => $.list.invited_admin, { inviter: inviter(inv) })
                  : inv.role === "guest"
                    ? t(($) => $.list.invited_guest, { inviter: inviter(inv) })
                    : t(($) => $.list.invited_member, { inviter: inviter(inv) })
              }
              action={
                <>
                  {!firstTime && (
                    <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => onDecline(inv)}>
                      {t(($) => $.list.decline)}
                    </Button>
                  )}
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={busy || !ready}
                    aria-busy={joining === inv.id}
                    onClick={() => join(inv)}
                  >
                    {t(($) => $.list.accept)}
                  </Button>
                </>
              }
            />
          ))}
        </SetupRows>
        <SetupError>{error}</SetupError>
      </SetupPanel>
    );
  }
  return <SetupStage onClose={onBack}>{card}</SetupStage>;
}
