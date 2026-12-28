"use client";

import { useState, type ComponentType, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { twoFactorStatusOptions } from "@multica/core/two-factor";
import type { TwoFactorMethod, TwoFactorPasskey } from "@multica/core/types";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { MoreHorizontal, Pencil, ShieldOff, Trash2, TriangleAlert } from "@multica/ui/icons";
import { TWO_FACTOR_METHOD_ICONS } from "../../auth/two-factor-code-entry";
import { usePasskeysUsable } from "../../auth/two-factor-proof";
import { useLocale, useT } from "../../i18n";
import { SettingsCard, SettingsSection } from "./settings-layout";
import {
  TwoFactorConfirmDialog,
  TwoFactorSetupDialog,
  type TwoFactorConfirmAction,
} from "./two-factor-dialogs";
import {
  TwoFactorPasskeyDialog,
  TwoFactorPasskeyRenameDialog,
} from "./two-factor-passkey-dialogs";

/** At or below this many unused recovery codes, the row asks for a new set. */
const LOW_RECOVERY_CODES = 2;

type DialogTarget =
  | { kind: "setup_totp" }
  | { kind: "add_passkey" }
  | { kind: "rename_passkey"; passkey: TwoFactorPasskey }
  | { kind: "confirm"; action: TwoFactorConfirmAction };

interface DialogState {
  target: DialogTarget;
  open: boolean;
  /** A fresh dialog instance per opening, so no code survives a close. */
  session: number;
  // The account as it was on opening. A flow changes the status under
  // itself (adding a passkey turns two-step verification on) and must not
  // change course when it does.
  enabled: boolean;
  proofMethods: readonly TwoFactorMethod[];
}

/**
 * One sign-in method, or the group of passkeys: its icon, its name, what is
 * known about it, and the one thing to do with it. The icon hangs in the
 * margin, so the name, the description and the action share one left edge.
 */
function MethodRow({
  icon: Icon,
  label,
  description,
  children,
}: {
  icon: ComponentType<{ className?: string }>;
  label: ReactNode;
  description?: ReactNode;
  children?: ReactNode;
}) {
  return (
    // The text keeps a width it can be read at. An action that does not fit
    // beside it (a long label, a narrow window) wraps underneath.
    <div className="flex min-h-14 flex-wrap items-center gap-x-4 gap-y-2 py-3 pr-4 pl-12">
      <div className="min-w-36 flex-1">
        <div className="relative text-label font-medium leading-5 text-foreground">
          <span
            aria-hidden="true"
            className="absolute -left-8 flex size-5 items-center justify-center text-muted-foreground"
          >
            <Icon className="size-4" />
          </span>
          {label}
        </div>
        {description ? (
          <div className="mt-0.5 text-caption leading-4 text-pretty text-muted-foreground">
            {description}
          </div>
        ) : null}
      </div>
      {children ? <div className="shrink-0">{children}</div> : null}
    </div>
  );
}

/** The rare and destructive actions, behind one button. */
function ActionsMenu({ label, children }: { label: string; children: ReactNode }) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger render={<IconButton variant="ghost" size="icon-sm" label={label} />}>
        <MoreHorizontal />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * Two-step verification for the signed-in account (MUL-11964): turn it on
 * with a passkey or an authenticator app, add and remove methods, replace
 * the recovery codes, turn it off.
 *
 * Renders nothing until the server says the feature is available, which
 * covers a server that can offer no method and one that does not know it at all.
 */
export function TwoFactorSection() {
  const { t } = useT("settings");
  const { t: tc } = useT("common");
  const locale = useLocale();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const { data: status } = useQuery({ ...twoFactorStatusOptions(userId), enabled: !!userId });
  const passkeysHere = usePasskeysUsable();
  const [dialog, setDialog] = useState<DialogState>({
    target: { kind: "setup_totp" },
    open: false,
    session: 0,
    enabled: false,
    proofMethods: [],
  });
  const setDialogOpen = (open: boolean) => setDialog((d) => ({ ...d, open }));

  // An open dialog outlives a status that stops being readable: it may be
  // showing recovery codes that exist nowhere else.
  if (!status?.available && !dialog.open) return null;

  const enabled = status?.enabled ?? false;
  const passkeys = status?.passkeys ?? [];
  const passkeysAvailable = status?.passkeys_available ?? false;
  const totpAvailable = status?.totp_available ?? false;
  const totpEnabled = status?.totp_enabled ?? false;
  // An authenticator app set up on a server that can no longer check its
  // codes stays listed, and can be removed, but it proves nothing: it is not
  // offered as a way to confirm a change, and it is not what lets the last
  // passkey go. The server decides the same way.
  const totpUsable = totpEnabled && totpAvailable;
  const remaining = status?.recovery_codes_remaining ?? 0;
  const low = enabled && remaining <= LOW_RECOVERY_CODES;

  const openDialog = (target: DialogTarget) =>
    setDialog((d) => ({
      target,
      open: true,
      session: d.session + 1,
      enabled,
      proofMethods: [
        ...(passkeysHere && passkeysAvailable && passkeys.length > 0 ? (["passkey"] as const) : []),
        ...(totpUsable ? (["totp"] as const) : []),
        "recovery_code",
      ],
    }));
  const confirm = (action: TwoFactorConfirmAction) => openDialog({ kind: "confirm", action });

  const formatDate = (value: string | null) => {
    if (!value) return null;
    const date = new Date(value);
    return Number.isNaN(date.getTime())
      ? null
      : new Intl.DateTimeFormat(locale, { dateStyle: "medium" }).format(date);
  };
  const onSince = (value: string | null) => {
    const date = formatDate(value);
    return date
      ? t(($) => $.account.two_factor.on_since, { date })
      : t(($) => $.account.two_factor.on);
  };

  const addPasskeyButton = (
    <Button size="sm" variant={enabled ? "outline" : "default"} onClick={() => openDialog({ kind: "add_passkey" })}>
      {t(($) => $.account.two_factor.add_passkey)}
    </Button>
  );
  // A passkey is created on the page it will sign in to, so a window that
  // cannot use one says where to go instead of offering the button.
  const canAddPasskey = passkeysAvailable && passkeysHere;
  // The last method that works cannot be removed; turning two-step
  // verification off is the way to drop it.
  const canRemovePasskey = totpUsable || passkeys.length > 1;
  const canRemoveTotp = passkeys.length > 0;
  const authenticatorLabel = t(($) => $.account.two_factor.authenticator_label);

  return (
    <>
      {status?.available ? (
        <SettingsSection
          anchor="two-step-verification"
          title={t(($) => $.account.two_factor.title)}
          // What is on, and the way to turn it off, in the corner a switch
          // would be in. Turning it off is rare, so it waits in the menu.
          action={
            enabled ? (
              <div className="flex items-center gap-2">
                <Badge variant="success" dot>
                  {t(($) => $.account.two_factor.on)}
                </Badge>
                <ActionsMenu label={tc(($) => $.more_actions)}>
                  <DropdownMenuItem variant="destructive" onClick={() => confirm({ kind: "disable" })}>
                    <ShieldOff />
                    {t(($) => $.account.two_factor.confirm.disable_title)}
                  </DropdownMenuItem>
                </ActionsMenu>
              </div>
            ) : undefined
          }
        >
          <SettingsCard>
            {enabled ? (
              <>
                {passkeysAvailable || passkeys.length > 0 ? (
                  // One block, so no rule is drawn between the group and
                  // the passkeys in it.
                  <div>
                    <MethodRow
                      icon={TWO_FACTOR_METHOD_ICONS.passkey}
                      label={t(($) => $.account.two_factor.passkeys_label)}
                      description={
                        !passkeysHere
                          ? t(($) => $.account.two_factor.passkey_browser_only)
                          : passkeys.length === 0
                            ? t(($) => $.account.two_factor.passkey_description)
                            : undefined
                      }
                    >
                      {canAddPasskey ? addPasskeyButton : null}
                    </MethodRow>
                    {passkeys.length > 0 ? (
                      <ul className="pb-2">
                        {passkeys.map((passkey) => {
                          const added = formatDate(passkey.created_at);
                          const lastUsed = formatDate(passkey.last_used_at);
                          return (
                            // Indented to the group's name: 16px edge, 20px icon, 12px gap.
                            <li key={passkey.id} className="flex items-center gap-4 py-1.5 pr-4 pl-12">
                              <div className="min-w-0 flex-1">
                                <TruncatedTooltip content={passkey.name} focusable>
                                  <p className="truncate text-label font-medium leading-5 text-foreground">
                                    {passkey.name}
                                  </p>
                                </TruncatedTooltip>
                                <p className="mt-0.5 text-caption leading-4 text-muted-foreground">
                                  {added ? (
                                    <>
                                      {t(($) => $.account.two_factor.passkey_added_on, { date: added })}
                                      {" · "}
                                    </>
                                  ) : null}
                                  {lastUsed
                                    ? t(($) => $.account.two_factor.passkey_last_used, { date: lastUsed })
                                    : t(($) => $.account.two_factor.passkey_never_used)}
                                </p>
                              </div>
                              <ActionsMenu
                                label={t(($) => $.account.two_factor.actions_for, { name: passkey.name })}
                              >
                                <DropdownMenuItem
                                  onClick={() => openDialog({ kind: "rename_passkey", passkey })}
                                >
                                  <Pencil />
                                  {t(($) => $.account.two_factor.rename)}
                                </DropdownMenuItem>
                                {canRemovePasskey ? (
                                  <DropdownMenuItem
                                    variant="destructive"
                                    onClick={() => confirm({ kind: "remove_passkey", passkey })}
                                  >
                                    <Trash2 />
                                    {t(($) => $.account.two_factor.remove)}
                                  </DropdownMenuItem>
                                ) : null}
                              </ActionsMenu>
                            </li>
                          );
                        })}
                      </ul>
                    ) : null}
                  </div>
                ) : null}

                {totpEnabled ? (
                  <MethodRow
                    icon={TWO_FACTOR_METHOD_ICONS.totp}
                    label={authenticatorLabel}
                    description={
                      totpUsable
                        ? onSince(status?.totp_enabled_at ?? null)
                        : t(($) => $.account.two_factor.authenticator_unavailable)
                    }
                  >
                    {canRemoveTotp ? (
                      <ActionsMenu
                        label={t(($) => $.account.two_factor.actions_for, { name: authenticatorLabel })}
                      >
                        <DropdownMenuItem
                          variant="destructive"
                          onClick={() => confirm({ kind: "remove_totp" })}
                        >
                          <Trash2 />
                          {t(($) => $.account.two_factor.remove)}
                        </DropdownMenuItem>
                      </ActionsMenu>
                    ) : null}
                  </MethodRow>
                ) : totpAvailable ? (
                  <MethodRow
                    icon={TWO_FACTOR_METHOD_ICONS.totp}
                    label={authenticatorLabel}
                    description={t(($) => $.account.two_factor.not_set_up)}
                  >
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => openDialog({ kind: "setup_totp" })}
                    >
                      {t(($) => $.account.two_factor.set_up)}
                    </Button>
                  </MethodRow>
                ) : null}

                <MethodRow
                  icon={TWO_FACTOR_METHOD_ICONS.recovery_code}
                  label={t(($) => $.account.two_factor.recovery_label)}
                  description={
                    <>
                      <span className="tabular-nums">
                        {t(($) => $.account.two_factor.recovery_remaining, { count: remaining })}
                      </span>
                      {low ? (
                        <span className="mt-0.5 flex items-center gap-1 text-warning" role="status">
                          <TriangleAlert className="size-3.5 shrink-0" aria-hidden="true" />
                          {t(($) => $.account.two_factor.recovery_low)}
                        </span>
                      ) : null}
                    </>
                  }
                >
                  <Button
                    variant={low ? "default" : "outline"}
                    size="sm"
                    onClick={() => confirm({ kind: "regenerate" })}
                  >
                    {t(($) => $.account.two_factor.regenerate)}
                  </Button>
                </MethodRow>
              </>
            ) : (
              <>
                {passkeysAvailable ? (
                  <MethodRow
                    icon={TWO_FACTOR_METHOD_ICONS.passkey}
                    label={t(($) => $.account.two_factor.passkey_label)}
                    description={
                      passkeysHere
                        ? t(($) => $.account.two_factor.passkey_description)
                        : t(($) => $.account.two_factor.passkey_browser_only)
                    }
                  >
                    {canAddPasskey ? addPasskeyButton : null}
                  </MethodRow>
                ) : null}

                {totpAvailable ? (
                  <MethodRow
                    icon={TWO_FACTOR_METHOD_ICONS.totp}
                    label={authenticatorLabel}
                    description={t(($) => $.account.two_factor.off_description)}
                  >
                    <Button
                      size="sm"
                      variant={canAddPasskey ? "outline" : "default"}
                      onClick={() => openDialog({ kind: "setup_totp" })}
                    >
                      {t(($) => $.account.two_factor.turn_on)}
                    </Button>
                  </MethodRow>
                ) : null}
              </>
            )}
          </SettingsCard>
        </SettingsSection>
      ) : null}

      {dialog.target.kind === "setup_totp" ? (
        <TwoFactorSetupDialog
          key={dialog.session}
          enabled={dialog.enabled}
          proofMethods={dialog.proofMethods}
          open={dialog.open}
          onOpenChange={setDialogOpen}
        />
      ) : dialog.target.kind === "add_passkey" ? (
        <TwoFactorPasskeyDialog
          key={dialog.session}
          enabled={dialog.enabled}
          proofMethods={dialog.proofMethods}
          open={dialog.open}
          onOpenChange={setDialogOpen}
        />
      ) : dialog.target.kind === "rename_passkey" ? (
        <TwoFactorPasskeyRenameDialog
          key={dialog.session}
          passkey={dialog.target.passkey}
          open={dialog.open}
          onOpenChange={setDialogOpen}
        />
      ) : (
        <TwoFactorConfirmDialog
          key={dialog.session}
          action={dialog.target.action}
          proofMethods={dialog.proofMethods}
          open={dialog.open}
          onOpenChange={setDialogOpen}
        />
      )}
    </>
  );
}
