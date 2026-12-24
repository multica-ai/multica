"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { twoFactorStatusOptions } from "@multica/core/two-factor";
import type { TwoFactorMethod, TwoFactorPasskey } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { KeyRound, TriangleAlert } from "@multica/ui/icons";
import { usePasskeysUsable } from "../../auth/two-factor-proof";
import { useLocale, useT } from "../../i18n";
import { SettingsCard, SettingsRow, SettingsSection } from "./settings-layout";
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
 * Two-step verification for the signed-in account (MUL-11964): turn it on
 * with a passkey or an authenticator app, add and remove methods, replace
 * the recovery codes, turn it off.
 *
 * Renders nothing until the server says the feature is available, which
 * covers a server that has it off and one that does not know it at all.
 */
export function TwoFactorSection() {
  const { t } = useT("settings");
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

  return (
    <>
      {status?.available ? (
        <SettingsSection
          anchor="two-step-verification"
          title={t(($) => $.account.two_factor.title)}
        >
          <SettingsCard>
            {enabled ? (
              <>
                {passkeysAvailable || passkeys.length > 0 ? (
                  <SettingsRow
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
                  </SettingsRow>
                ) : null}

                {passkeys.map((passkey) => {
                  const added = formatDate(passkey.created_at);
                  const lastUsed = formatDate(passkey.last_used_at);
                  return (
                    <SettingsRow
                      key={passkey.id}
                      label={
                        <span className="flex min-w-0 items-center gap-2">
                          <KeyRound
                            className="size-3.5 shrink-0 text-muted-foreground"
                            aria-hidden="true"
                          />
                          <span className="truncate">{passkey.name}</span>
                        </span>
                      }
                      description={
                        <>
                          {added ? (
                            <>
                              {t(($) => $.account.two_factor.passkey_added_on, { date: added })}
                              {" · "}
                            </>
                          ) : null}
                          {lastUsed
                            ? t(($) => $.account.two_factor.passkey_last_used, { date: lastUsed })
                            : t(($) => $.account.two_factor.passkey_never_used)}
                        </>
                      }
                    >
                      <div className="flex items-center gap-2">
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label={t(($) => $.account.two_factor.rename_passkey, {
                            name: passkey.name,
                          })}
                          onClick={() => openDialog({ kind: "rename_passkey", passkey })}
                        >
                          {t(($) => $.account.two_factor.rename)}
                        </Button>
                        {canRemovePasskey ? (
                          <Button
                            variant="outline"
                            size="sm"
                            aria-label={t(($) => $.account.two_factor.remove_passkey, {
                              name: passkey.name,
                            })}
                            onClick={() => confirm({ kind: "remove_passkey", passkey })}
                          >
                            {t(($) => $.account.two_factor.remove)}
                          </Button>
                        ) : null}
                      </div>
                    </SettingsRow>
                  );
                })}

                {totpEnabled ? (
                  <SettingsRow
                    label={t(($) => $.account.two_factor.authenticator_label)}
                    description={
                      totpUsable
                        ? onSince(status?.totp_enabled_at ?? null)
                        : t(($) => $.account.two_factor.authenticator_unavailable)
                    }
                  >
                    {canRemoveTotp ? (
                      <Button
                        variant="outline"
                        size="sm"
                        aria-label={t(($) => $.account.two_factor.confirm.remove_totp_title)}
                        onClick={() => confirm({ kind: "remove_totp" })}
                      >
                        {t(($) => $.account.two_factor.remove)}
                      </Button>
                    ) : null}
                  </SettingsRow>
                ) : totpAvailable ? (
                  <SettingsRow
                    label={t(($) => $.account.two_factor.authenticator_label)}
                    description={t(($) => $.account.two_factor.not_set_up)}
                  >
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => openDialog({ kind: "setup_totp" })}
                    >
                      {t(($) => $.account.two_factor.set_up)}
                    </Button>
                  </SettingsRow>
                ) : null}

                <SettingsRow
                  label={t(($) => $.account.two_factor.recovery_label)}
                  description={
                    <>
                      {t(($) => $.account.two_factor.recovery_remaining, { count: remaining })}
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
                </SettingsRow>

                <SettingsRow
                  label={t(($) => $.account.two_factor.title)}
                  description={onSince(status?.enabled_at ?? null)}
                >
                  <Button variant="outline" size="sm" onClick={() => confirm({ kind: "disable" })}>
                    {t(($) => $.account.two_factor.turn_off)}
                  </Button>
                </SettingsRow>
              </>
            ) : (
              <>
                {passkeysAvailable ? (
                  <SettingsRow
                    label={t(($) => $.account.two_factor.passkey_label)}
                    description={
                      passkeysHere
                        ? t(($) => $.account.two_factor.passkey_description)
                        : t(($) => $.account.two_factor.passkey_browser_only)
                    }
                  >
                    {canAddPasskey ? addPasskeyButton : null}
                  </SettingsRow>
                ) : null}

                {totpAvailable ? (
                  <SettingsRow
                    label={t(($) => $.account.two_factor.authenticator_label)}
                    description={t(($) => $.account.two_factor.off_description)}
                  >
                    <Button
                      size="sm"
                      variant={canAddPasskey ? "outline" : "default"}
                      onClick={() => openDialog({ kind: "setup_totp" })}
                    >
                      {t(($) => $.account.two_factor.turn_on)}
                    </Button>
                  </SettingsRow>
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
