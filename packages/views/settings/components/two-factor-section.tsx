"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { twoFactorStatusOptions } from "@multica/core/two-factor";
import { Button } from "@multica/ui/components/ui/button";
import { TriangleAlert } from "@multica/ui/icons";
import { useLocale, useT } from "../../i18n";
import { SettingsCard, SettingsRow, SettingsSection } from "./settings-layout";
import {
  TwoFactorConfirmDialog,
  TwoFactorSetupDialog,
  type TwoFactorConfirmAction,
} from "./two-factor-dialogs";

/** At or below this many unused recovery codes, the row asks for a new set. */
const LOW_RECOVERY_CODES = 2;

type DialogKind = "setup" | TwoFactorConfirmAction;

/**
 * Two-step verification for the signed-in account (MUL-11964): turn it on
 * with an authenticator app, replace the recovery codes, turn it off.
 *
 * Renders nothing until the server says the feature is available, which
 * covers a server that has it off and one that does not know it at all.
 */
export function TwoFactorSection() {
  const { t } = useT("settings");
  const locale = useLocale();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const { data: status } = useQuery({ ...twoFactorStatusOptions(userId), enabled: !!userId });
  // A fresh dialog instance per opening, so no code survives a close.
  const [dialog, setDialog] = useState<{ kind: DialogKind; open: boolean; session: number }>({
    kind: "setup",
    open: false,
    session: 0,
  });
  const openDialog = (kind: DialogKind) =>
    setDialog((d) => ({ kind, open: true, session: d.session + 1 }));
  const setDialogOpen = (open: boolean) => setDialog((d) => ({ ...d, open }));

  // An open dialog outlives a status that stops being readable: it may be
  // showing recovery codes that exist nowhere else.
  if (!status?.available && !dialog.open) return null;

  const enabled = status?.enabled ?? false;
  const remaining = status?.recovery_codes_remaining ?? 0;
  const low = enabled && remaining <= LOW_RECOVERY_CODES;
  const enabledAt = status?.enabled_at ? new Date(status.enabled_at) : null;
  const enabledSince =
    enabledAt && !Number.isNaN(enabledAt.getTime())
      ? t(($) => $.account.two_factor.on_since, {
          date: new Intl.DateTimeFormat(locale, { dateStyle: "medium" }).format(enabledAt),
        })
      : t(($) => $.account.two_factor.on);

  return (
    <>
      {status?.available ? (
        <SettingsSection title={t(($) => $.account.two_factor.title)}>
          <SettingsCard>
            <SettingsRow
              anchor="two-step-verification"
              label={t(($) => $.account.two_factor.authenticator_label)}
              description={enabled ? enabledSince : t(($) => $.account.two_factor.off_description)}
            >
              {enabled ? (
                <Button variant="outline" size="sm" onClick={() => openDialog("disable")}>
                  {t(($) => $.account.two_factor.turn_off)}
                </Button>
              ) : (
                <Button size="sm" onClick={() => openDialog("setup")}>
                  {t(($) => $.account.two_factor.turn_on)}
                </Button>
              )}
            </SettingsRow>

            {enabled ? (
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
                  onClick={() => openDialog("regenerate")}
                >
                  {t(($) => $.account.two_factor.regenerate)}
                </Button>
              </SettingsRow>
            ) : null}
          </SettingsCard>
        </SettingsSection>
      ) : null}

      {dialog.kind === "setup" ? (
        <TwoFactorSetupDialog key={dialog.session} open={dialog.open} onOpenChange={setDialogOpen} />
      ) : (
        <TwoFactorConfirmDialog
          key={dialog.session}
          action={dialog.kind}
          open={dialog.open}
          onOpenChange={setDialogOpen}
        />
      )}
    </>
  );
}
