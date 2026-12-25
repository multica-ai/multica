import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type {
  ChangeWorkspacePlanRequest,
  CreateWorkspaceSubscriptionCheckoutRequest,
  PreviewWorkspacePlanChangeRequest,
  CreateWorkspaceAutopilotAddonCheckoutRequest,
  PreviewWorkspaceSeatPurchaseRequest,
  PurchaseWorkspaceSeatsRequest,
} from "../types";
import { invalidatePlanReads } from "./plan-reads";
import { workspaceSubscriptionKeys } from "./workspace-subscription-queries";
import { autopilotKeys } from "../autopilots/queries";

export function useCreateWorkspaceSubscriptionCheckout(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (data: CreateWorkspaceSubscriptionCheckoutRequest) =>
      api.createWorkspaceSubscriptionCheckout(data),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: workspaceSubscriptionKeys.summary(wsId),
      });
    },
  });
}

export function useReconcileWorkspaceSubscriptionSeats(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.reconcileWorkspaceSubscriptionSeats(),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: workspaceSubscriptionKeys.summary(wsId),
      });
    },
  });
}

export function usePreviewWorkspaceSeatPurchase() {
  return useMutation({
    mutationFn: (data: PreviewWorkspaceSeatPurchaseRequest) =>
      api.previewWorkspaceSeatPurchase(data),
  });
}

export function usePurchaseWorkspaceSeats(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (data: PurchaseWorkspaceSeatsRequest) =>
      api.purchaseWorkspaceSeats(data),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: workspaceSubscriptionKeys.summary(wsId),
      });
    },
  });
}

export function usePreviewWorkspacePlanChange() {
  return useMutation({
    mutationFn: (data: PreviewWorkspacePlanChangeRequest) =>
      api.previewWorkspacePlanChange(data),
  });
}

/**
 * Cloud persists the new plan before answering, so refreshing the whole
 * workspace subscription scope (summary and anything keyed under it) shows the
 * switched plan without waiting for Stripe's webhook. The paid features and
 * plan limits change with it.
 */
export function useChangeWorkspacePlan(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (data: ChangeWorkspacePlanRequest) =>
      api.changeWorkspacePlan(data),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: workspaceSubscriptionKeys.all(wsId),
      });
      invalidatePlanReads(queryClient, wsId);
    },
  });
}

/**
 * Keeps the current plan past the end of the period. A failure means the
 * scheduled change may no longer be what this client shows, so the summary is
 * read again either way.
 */
export function useCancelScheduledWorkspacePlanChange(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: () => api.cancelScheduledWorkspacePlanChange(),
    onSettled: () => {
      void queryClient.invalidateQueries({
        queryKey: workspaceSubscriptionKeys.summary(wsId),
      });
    },
  });
}

/**
 * Starting a trial changes the plan like a plan change does: the summary,
 * everything keyed under it, and the paid features all move to Business.
 * The variable names the surface the trial was started from.
 */
export function useStartWorkspaceTrial(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (triggerSource?: string) => api.startWorkspaceTrial(triggerSource),
    onSuccess: (summary) => {
      if (summary) queryClient.setQueryData(workspaceSubscriptionKeys.summary(wsId), summary);
      void queryClient.invalidateQueries({
        queryKey: workspaceSubscriptionKeys.all(wsId),
      });
      invalidatePlanReads(queryClient, wsId);
    },
    // A refusal means the summary this client offered the trial from is out
    // of date (another manager started it, the workspace paid).
    onError: () => {
      void queryClient.invalidateQueries({
        queryKey: workspaceSubscriptionKeys.summary(wsId),
      });
    },
  });
}

export function useCreateWorkspaceSubscriptionPortal(wsId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (idempotencyKey: string) =>
      api.createWorkspaceSubscriptionPortal(idempotencyKey),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: workspaceSubscriptionKeys.summary(wsId),
      });
    },
  });
}

/**
 * Refresh everything a paid add-on changes: the summary and add-on reads
 * (limit, this month's add-ons) and the autopilot usage meter.
 */
export function invalidateAfterAutopilotAddon(
  queryClient: ReturnType<typeof useQueryClient>,
  wsId: string,
) {
  void queryClient.invalidateQueries({
    queryKey: workspaceSubscriptionKeys.all(wsId),
  });
  void queryClient.invalidateQueries({
    queryKey: autopilotKeys.usage(wsId),
  });
}

/** Start paying for autopilot add-on packs on Stripe Checkout. */
export function useCreateWorkspaceAutopilotAddonCheckout() {
  return useMutation({
    mutationFn: (data: CreateWorkspaceAutopilotAddonCheckoutRequest) =>
      api.createWorkspaceAutopilotAddonCheckout(data),
  });
}
