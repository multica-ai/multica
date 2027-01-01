"use client";

import { useT } from "../../i18n";
import { HeldRunVerifyButton } from "../../run-verification/held-run";

/**
 * Runs without an issue (a chat, a doc, an autopilot) wait for the viewer's
 * two-step verification. One notice stands for all of them, so its button opens
 * the whole list.
 */
export function RunVerificationNotice() {
  const { t } = useT("agents");
  return (
    <>
      <div className="mt-4 text-body leading-relaxed text-foreground">{t(($) => $.held_runs.expiry)}</div>
      <HeldRunVerifyButton size="sm" className="mt-4" />
    </>
  );
}
