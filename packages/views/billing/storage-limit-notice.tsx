"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { Paperclip, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useAuthStore } from "@multica/core/auth";
import type { WorkspaceSubscriptionSummary } from "@multica/core/types";
import { memberListOptions, workspaceListOptions } from "@multica/core/workspace/queries";
import { paths, useCurrentWorkspace, useWorkspaceSlug } from "@multica/core/paths";
import {
  capturePaywallSeen,
  formatStorageBytes,
  storageLimitReachedFromError,
  workspaceSubscriptionSummaryOptions,
  type StorageLimitReached,
} from "@multica/core/billing";
import { useOptionalNavigation } from "../navigation";
import { useT } from "../i18n";
import { StorageCleanupDialog } from "./storage-cleanup-dialog";

/** An upload the storage limit refused, as the notice shows it. */
export interface StorageLimitRefusal extends StorageLimitReached {
  filename: string;
  /** "copy" when a sub-issue's copy of its source attachments was refused. */
  kind?: "upload" | "copy";
}

/** The refusal behind error, or null when error is any other failure. */
export function storageLimitRefusal(error: unknown, filename: string): StorageLimitRefusal | null {
  const reached = storageLimitReachedFromError(error);
  return reached ? { ...reached, filename } : null;
}

type UpgradeAction =
  | { kind: "upgrade_pro" | "manage" | "view_plans"; href: string }
  // Pro's per-seat storage, when the caller could add seats instead.
  | { kind: "upgrade_business"; href: string; bytesPerSeat: number | null }
  | { kind: "add_seats"; href: string; bytesPerSeat: number };

/**
 * What an admin can do about a full workspace (MUL-9489). Storage grows with
 * seats, so a Business workspace adds seats in billing; Pro upgrades, and is
 * also told what a seat adds; Free upgrades. Members, and anyone outside a
 * workspace, get no action: they ask an admin.
 */
function storageLimitAction(
  workspaceSlug: string | null,
  role: string | null,
  summary: WorkspaceSubscriptionSummary | null | undefined,
): UpgradeAction | null {
  if (!workspaceSlug || (role !== "owner" && role !== "admin")) return null;
  const billing = `${paths.workspace(workspaceSlug).settings()}?tab=billing`;
  switch (summary?.entitlement.plan) {
    case "free":
      return { kind: "upgrade_pro", href: `${billing}&upgrade=pro` };
    case "pro":
      return {
        kind: "upgrade_business",
        href: `${billing}&upgrade=business`,
        bytesPerSeat: purchasableBytesPerSeat(summary),
      };
    case "business": {
      // Trial workspaces also report Business; they have no purchased seats.
      const bytesPerSeat = purchasableBytesPerSeat(summary);
      if (bytesPerSeat !== null) {
        return { kind: "add_seats", href: `${billing}&upgrade=seats`, bytesPerSeat };
      }
      return { kind: "manage", href: billing };
    }
    default:
      return { kind: "view_plans", href: billing };
  }
}

/**
 * Billing with the storage cleanup open (MUL-11338), for an admin who cannot
 * open it in place: the billing tab consumes `cleanup=storage`.
 */
function storageCleanupHref(workspaceSlug: string): string {
  return `${paths.workspace(workspaceSlug).settings()}?tab=billing&cleanup=storage`;
}

/**
 * The storage one more seat adds, when the caller may add seats now. Only
 * purchased seats scale paid storage, so the limit divides by them.
 */
function purchasableBytesPerSeat(summary: WorkspaceSubscriptionSummary): number | null {
  const seats = summary.seatCapacity?.purchased ?? 0;
  const limit = summary.entitlement.limits.storageBytes?.limit;
  if (!summary.availableActions.purchaseSeats || seats <= 0 || limit == null || limit <= 0) return null;
  return limit / seats;
}

function useStorageLimitCopy() {
  const { t, i18n } = useT("billing");
  const locale = i18n.language;
  return useCallback(
    (refusal: StorageLimitRefusal, action: UpgradeAction | null) => {
      const title =
        refusal.kind === "copy"
          ? t(($) => $.storage_limit.copy_title)
          : t(($) => $.storage_limit.title, { filename: refusal.filename });
      let body: string;
      if (!action) {
        body = t(($) => $.storage_limit.member_body);
      } else if (refusal.usedBytes !== null && refusal.limitBytes !== null) {
        body = t(($) => $.storage_limit.admin_body, {
          used: formatStorageBytes(refusal.usedBytes, locale),
          limit: formatStorageBytes(refusal.limitBytes, locale),
        });
      } else {
        body = t(($) => $.storage_limit.admin_body_no_figures);
      }
      if (action?.kind === "add_seats") {
        body += " " + t(($) => $.storage_limit.business_seats, {
          storage: formatStorageBytes(action.bytesPerSeat, locale),
        });
      } else if (action?.kind === "upgrade_business" && action.bytesPerSeat !== null) {
        body += " " + t(($) => $.storage_limit.pro_seats, {
          storage: formatStorageBytes(action.bytesPerSeat, locale),
        });
      }
      const label = action
        ? {
            upgrade_pro: t(($) => $.workspace.actions.upgrade_to, { plan: t(($) => $.workspace.plan.pro) }),
            upgrade_business: t(($) => $.workspace.actions.upgrade_to, { plan: t(($) => $.workspace.plan.business) }),
            add_seats: t(($) => $.workspace.actions.add_seats),
            manage: t(($) => $.workspace.actions.manage),
            view_plans: t(($) => $.paid_feature.view_plans),
          }[action.kind]
        : null;
      // Admins can also free space, by deleting old attachments of closed
      // issues, instead of buying more (MUL-11338).
      const cleanupLabel = action ? t(($) => $.storage_cleanup.action) : null;
      return { title, body, label, cleanupLabel };
    },
    [locale, t],
  );
}

/** The current user's admin action, from live queries. */
function useStorageLimitAction(): UpgradeAction | null {
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const userId = useAuthStore((state) => state.user?.id ?? null);
  const members = useQuery({ ...memberListOptions(wsId), enabled: wsId.length > 0 });
  const role = members.data?.find((m) => m.user_id === userId)?.role ?? null;
  const isAdmin = role === "owner" || role === "admin";
  const summary = useQuery({ ...workspaceSubscriptionSummaryOptions(wsId), enabled: isAdmin });
  return storageLimitAction(workspace?.slug ?? null, role, summary.data);
}

/**
 * The card a composer shows under its editor when the storage limit refused
 * a file. The file was not uploaded; everything already attached stays.
 */
export function StorageLimitNotice({
  refusal,
  onDismiss,
  className,
}: {
  refusal: StorageLimitRefusal;
  onDismiss: () => void;
  className?: string;
}) {
  const { t } = useT("billing");
  const workspace = useCurrentWorkspace();
  const navigation = useOptionalNavigation();
  const describe = useStorageLimitCopy();
  const action = useStorageLimitAction();
  const { title, body, label, cleanupLabel } = describe(refusal, action);
  const trackedRef = useRef<StorageLimitRefusal | null>(null);
  const [cleanupOpen, setCleanupOpen] = useState(false);

  useEffect(() => {
    if (trackedRef.current === refusal) return;
    trackedRef.current = refusal;
    capturePaywallSeen({
      workspaceId: workspace?.id,
      gate: "storage_bytes",
      mode: "enforce",
      state: "reached",
      triggerSource: "storage_limit",
    });
  }, [refusal, workspace?.id]);
  return (
    <div
      role="alert"
      className={cn(
        "flex items-start gap-3 rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2",
        className,
      )}
    >
      <Paperclip className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
      <div className="min-w-0 flex-1">
        <p className="truncate text-body font-medium text-foreground">{title}</p>
        <p className="text-caption text-muted-foreground">{body}</p>
        {/* Actions sit under the copy so a narrow composer keeps it readable. */}
        {(cleanupLabel && workspace) || (action && label && navigation) ? (
          <div className="mt-2 flex flex-wrap gap-2">
            {action && label && navigation ? (
              <Button type="button" size="sm" onClick={() => navigation.push(action.href)}>
                {label}
              </Button>
            ) : null}
            {cleanupLabel && workspace ? (
              <Button type="button" size="sm" variant="outline" onClick={() => setCleanupOpen(true)}>
                {cleanupLabel}
              </Button>
            ) : null}
          </div>
        ) : null}
      </div>
      <Button
        type="button"
        size="icon-xs"
        variant="ghost"
        aria-label={t(($) => $.storage_limit.dismiss)}
        className="text-muted-foreground"
        onClick={onDismiss}
      >
        <X />
      </Button>
      {cleanupOpen && workspace ? (
        <StorageCleanupDialog wsId={workspace.id} open={cleanupOpen} onOpenChange={setCleanupOpen} />
      ) : null}
    </div>
  );
}

/**
 * For uploads outside an editor (avatars, feedback, docs): returns a handler
 * that toasts the same notice and reports true for a storage refusal, false
 * for anything else so the caller shows its usual failure.
 *
 * It subscribes to no query, so a host pays nothing until a refusal happens;
 * the caller's role and plan are looked up then, from the cache when it has
 * them.
 */
export function useStorageLimitToast() {
  const client = useQueryClient();
  const slug = useWorkspaceSlug();
  const navigation = useOptionalNavigation();
  const describe = useStorageLimitCopy();
  return useCallback(
    (error: unknown, filename: string): boolean => {
      const refusal = storageLimitRefusal(error, filename);
      if (!refusal) return false;
      capturePaywallSeen({
        gate: "storage_bytes",
        mode: "enforce",
        state: "reached",
        triggerSource: "storage_limit",
      });
      void resolveAction(client, slug).then((action) => {
        const { title, body, label, cleanupLabel } = describe(refusal, action);
        toast.error(title, {
          description: body,
          action:
            action && label && navigation
              ? { label, onClick: () => navigation.push(action.href) }
              : undefined,
          cancel:
            cleanupLabel && slug && navigation
              ? { label: cleanupLabel, onClick: () => navigation.push(storageCleanupHref(slug)) }
              : undefined,
        });
      });
      return true;
    },
    [client, describe, navigation, slug],
  );
}

async function resolveAction(client: QueryClient, slug: string | null): Promise<UpgradeAction | null> {
  if (!slug) return null;
  try {
    const workspace = client
      .getQueryData(workspaceListOptions().queryKey)
      ?.find((w) => w.slug === slug);
    const userId = useAuthStore.getState?.()?.user?.id ?? null;
    if (!workspace || !userId) return null;
    const members = await client.ensureQueryData(memberListOptions(workspace.id));
    const role = members.find((m) => m.user_id === userId)?.role ?? null;
    if (role !== "owner" && role !== "admin") return null;
    const summary = await client
      .ensureQueryData(workspaceSubscriptionSummaryOptions(workspace.id))
      .catch(() => undefined);
    return storageLimitAction(slug, role, summary);
  } catch {
    return null;
  }
}
