"use client";

import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { twoFactorStatusOptions } from "@multica/core/two-factor";
import type { TwoFactorVerification } from "@multica/core/types";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import {
  usePasskeysUsable,
  useTwoFactorProofEntry,
  verificationMethods,
  type TwoFactorProofEntry,
} from "../auth/two-factor-proof";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { ProofFields, useBeginPasskeyProof } from "../settings/components/two-factor-dialog-parts";

export interface SecondFactor {
  /** Whether the account can answer here, once that is known. */
  state: "loading" | "failed" | "not_set_up" | "not_usable_here" | "ready";
  retry: () => void;
  entry: TwoFactorProofEntry;
}

/** One question for the account's second step, with the methods that work here. */
export function useSecondFactor(onProof: (proof: TwoFactorVerification) => Promise<void>): SecondFactor {
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const { data: status, isError, refetch } = useQuery({
    ...twoFactorStatusOptions(userId),
    enabled: !!userId,
  });
  const methods = verificationMethods(status, usePasskeysUsable());
  const beginPasskey = useBeginPasskeyProof();
  const entry = useTwoFactorProofEntry({ methods, beginPasskey, onProof });
  return {
    state: !status
      ? isError
        ? "failed"
        : "loading"
      : !status.enabled
        ? "not_set_up"
        : methods.length === 0
          ? "not_usable_here"
          : "ready",
    retry: () => void refetch(),
    entry,
  };
}

/** The body of a dialog that asks: the question, or what to do before it can be asked. */
export function SecondFactorFields({
  factor,
  onLeave,
  instruction,
  showMethodSwitch,
}: {
  factor: SecondFactor;
  onLeave: () => void;
  /** See `ProofFields`. */
  instruction?: boolean;
  /** See `ProofFields`. */
  showMethodSwitch?: boolean;
}) {
  const { t } = useT("auth");
  const paths = useWorkspacePaths();
  switch (factor.state) {
    case "loading":
      return <Skeleton className="h-9 w-full" />;
    case "failed":
      return (
        <div role="alert" className="flex flex-col items-center gap-3 text-body text-muted-foreground">
          {t(($) => $.second_factor.load_failed)}
          <Button type="button" variant="outline" size="sm" onClick={factor.retry}>
            {t(($) => $.second_factor.retry)}
          </Button>
        </div>
      );
    case "ready":
      return (
        <ProofFields
          entry={factor.entry}
          instruction={instruction}
          showMethodSwitch={showMethodSwitch}
        />
      );
    default:
      return (
        <div className="flex flex-col items-center gap-3 text-center text-body text-pretty text-muted-foreground">
          {factor.state === "not_set_up"
            ? t(($) => $.second_factor.setup)
            : t(($) => $.two_factor.passkey_unavailable)}
          <Button
            variant="outline"
            size="sm"
            nativeButton={false}
            render={<AppLink href={paths.settings()} onClick={onLeave} />}
          >
            {t(($) => $.second_factor.open_settings)}
          </Button>
        </div>
      );
  }
}
