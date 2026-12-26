"use client";

import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  workspaceSubscriptionPricesOptions,
  workspaceSubscriptionSummaryOptions,
} from "@multica/core/billing";
import { pendingChatTaskOptions } from "@multica/core/chat/queries";
import { useModalStore } from "@multica/core/modals";
import { isWorkspaceMulticaV1Enabled } from "@multica/core/navigation";
import { guidedProjectOptions } from "@multica/core/onboarding";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { WorkspaceSubscriptionInterval } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";
import { BillingIntervalToggle, BillingPlanCards } from "../settings/components/billing-plan-cards";

/**
 * Where a manager is with the guided project of a new workspace (MUL-11767).
 * `none` also covers a server or workspace that has no such project, so the
 * trial's other notices behave there as they always did.
 */
export function useFirstResult(enabled: boolean): "loading" | "none" | "working" | "accepted" {
  const workspace = useCurrentWorkspace();
  const active = enabled && isWorkspaceMulticaV1Enabled(workspace);
  const { data, isPending } = useQuery({ ...guidedProjectOptions(workspace?.id ?? ""), enabled: active });
  const project = data ?? null;
  // Marking the project done is followed by the words that say so.
  const pending = useQuery({
    ...pendingChatTaskOptions(project?.chat_session_id ?? ""),
    enabled: project?.status === "completed" && !!project.chat_session_id,
  });
  if (!active) return "none";
  if (isPending) return "loading";
  if (!project || project.status === "cancelled" || project.archived_at) return "none";
  if (project.status !== "completed" || (pending.isEnabled && (pending.isPending || !!pending.data?.task_id))) {
    return "working";
  }
  return "accepted";
}

/** Shown once, after the first result has been accepted: go on with the trial, or pick a plan. */
export function FirstResultDialog({ wsId }: { wsId: string }) {
  const { t } = useT("billing");
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const surveyPending = useSessionPromptStore((s) => s.surveyPending);
  const sessionDialogOpen = useSessionPromptStore((s) => s.activeDialogs.length > 0);
  const modalOpen = useModalStore((s) => s.modal !== null);
  const visible = !surveyPending && !sessionDialogOpen && !modalOpen;
  const [interval, setInterval] = useState<WorkspaceSubscriptionInterval>("year");
  const prices = useQuery(workspaceSubscriptionPricesOptions(wsId));
  const summary = useQuery(workspaceSubscriptionSummaryOptions(wsId));

  // Opens with its prices in place; a failed read opens it all the same.
  const ready = !prices.isPending && !summary.isPending;
  const [opened, setOpened] = useState(false);
  const attempted = useRef(false);
  const keepTrialRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!visible || !ready || attempted.current) return;
    // Give the member time to read the closing reply. A background window
    // should never consume the only opportunity to see the plans.
    let timer: ReturnType<typeof setTimeout>;
    const schedule = () => {
      clearTimeout(timer);
      if (document.hidden || attempted.current) return;
      timer = setTimeout(() => {
        attempted.current = true;
        void api.claimFirstResultNotice(wsId).then(setOpened).catch(() => setOpened(false));
      }, 5000);
    };
    schedule();
    document.addEventListener("visibilitychange", schedule);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", schedule);
    };
  }, [visible, ready, wsId]);
  if (!visible || !opened) return null;

  const markSeen = () => setOpened(false);
  const launchDiscount = prices.data?.launchDiscount ?? null;
  const discount = launchDiscount && Date.parse(launchDiscount.endsAt) > Date.now() ? launchDiscount : null;

  return (
    <Dialog open onOpenChange={(open) => (open ? undefined : markSeen())}>
      <DialogContent
        data-slot="first-result"
        initialFocus={keepTrialRef}
        className="flex max-h-[calc(100%-2rem)] flex-col gap-5 sm:max-w-[680px]"
      >
        <DialogHeader>
          <DialogTitle>{t(($) => $.trial.first_result.title)}</DialogTitle>
          <DialogDescription>
            {discount ? t(($) => $.trial.first_result.body_discount) : t(($) => $.trial.first_result.body)}
          </DialogDescription>
        </DialogHeader>
        <div className="flex justify-center">
          <BillingIntervalToggle interval={interval} onChange={setInterval} launchDiscount={discount} />
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto">
          <BillingPlanCards
            mode="checkout"
            currentPlan="free"
            availablePlanChange={null}
            memberCount={summary.data?.humanMembers ?? 0}
            interval={interval}
            prices={prices.data ? { ...prices.data, scale: null } : prices.data}
            pricesLoading={prices.isPending}
            pricesFetching={prices.isFetching}
            launchDiscount={discount}
            isMutating={false}
            onSelectCheckout={(plan) => {
              markSeen();
              navigation.push(`${paths.settings()}?tab=billing&upgrade=${plan}&interval=${interval}`);
            }}
            onRetryPrices={() => void prices.refetch()}
            showCheckoutFootnote={false}
          />
        </div>
        <Button ref={keepTrialRef} variant="ghost" className="self-center text-muted-foreground" onClick={markSeen}>
          {t(($) => $.trial.first_result.keep_trial)}
        </Button>
      </DialogContent>
    </Dialog>
  );
}
