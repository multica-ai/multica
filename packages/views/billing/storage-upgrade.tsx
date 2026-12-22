"use client";

import { useEffect, useRef, useState } from "react";
import { formatStorageBytes, storageUsageProgress } from "@multica/core/billing";
import type { StorageUsage, WorkspaceSubscriptionPaidPlan, WorkspaceSubscriptionSummary } from "@multica/core/types";
import { CircleAlert, CircleCheck } from "@multica/ui/icons";
import { useLocale, useT } from "../i18n";

type Plan = WorkspaceSubscriptionPaidPlan;
type Projection = NonNullable<WorkspaceSubscriptionSummary["storageUpgrade"]>;

export interface StorageUpload {
  workspaceId: string;
  plan: Plan;
  filename: string;
  bytes: number;
  changePlan: boolean;
}

// Only an opaque reference crosses the settings route. Keep no File, filename
// in browser history, or persistent upload state. A stale link opens plans only.
let pending: { token: string; upload: StorageUpload } | undefined;

export function storageUpgradeHref(href: string, upload: StorageUpload) {
  const token = crypto.randomUUID();
  pending = { token, upload };
  return `${href}&storage_upload=${token}`;
}

export function readStorageUpload(token: string, workspaceId: string, plan: string) {
  if (pending?.token !== token) return null;
  const { upload } = pending;
  return upload.workspaceId === workspaceId && upload.plan === plan ? upload : null;
}

export function StorageComparison({ limits, required }: { limits: Projection; required: number }) {
  const { t } = useT("billing");
  const locale = useLocale();
  const rows: { plan: Plan; bytes: number; flat: boolean }[] = [
    { plan: "pro", bytes: limits.proBytes, flat: false },
    { plan: "business", bytes: limits.businessBytes, flat: false },
    ...(limits.scaleBytes != null
      ? [{ plan: "scale" as const, bytes: limits.scaleBytes, flat: true }]
      : []),
  ];
  return (
    <div className="mt-2 grid grid-cols-[1fr_auto] items-center gap-x-2 gap-y-1.5 border-t pt-2 text-label tabular-nums">
      {rows.map(({ plan, bytes, flat }) => (
        <div key={plan} className="contents">
          <div className="flex flex-wrap items-center gap-x-2">
            <span className="min-w-32 font-medium">
              {t(($) => $.workspace.plan[plan])}{" "}
              <span className="font-normal text-muted-foreground">
                ·{" "}
                {flat
                  ? t(($) => $.storage_limit.flat_plan)
                  : t(($) => $.workspace.seats.seat_count, { count: limits.seats })}
              </span>
            </span>
            <span>{formatStorageBytes(bytes, locale)}</span>
          </div>
          {bytes >= required ? (
            <span className="flex items-center justify-end gap-1 text-success">
              <CircleCheck className="size-3.5" />
              {t(($) => $.storage_limit.fits)}
            </span>
          ) : (
            <span className="text-right text-muted-foreground">
              {t(($) => $.storage_limit.short, { size: formatStorageBytes(required - bytes, locale, 3) })}
            </span>
          )}
        </div>
      ))}
    </div>
  );
}

type Read<T> = () => Promise<{ data?: T | null; isError: boolean }>;
type Review = { upload: StorageUpload; used: number; limit: number; seats: number; pending: number; fits: boolean; changed: boolean };

// Re-read at both boundaries. Cancellation, switching workspace or closing
// settings while a refresh is pending must never submit the old purchase.
export function useStorageReview(
  wsId: string,
  readSummary: Read<WorkspaceSubscriptionSummary>,
  readUsage: Read<StorageUsage>,
) {
  const [upload, setUpload] = useState<StorageUpload | null>(null);
  const [review, setReview] = useState<Review | null>(null);
  const [checking, setChecking] = useState(false);
  const active = useRef<symbol | null>(null);
  useEffect(() => {
    setUpload(null);
    setReview(null);
    setChecking(false);
    return () => { active.current = null; };
  }, [wsId]);

  const refresh = async (item: StorageUpload) => {
    const id = Symbol();
    active.current = id;
    setChecking(true);
    let next: Review | null = null;
    try {
      const [summary, usage] = await Promise.all([readSummary(), readUsage()]);
      const data = summary.data;
      const limits = data?.storageUpgrade;
      const used = usage.data?.usedBytes;
      const allowed = item.changePlan ? data?.availableActions.changePlan : data?.availableActions.checkout;
      const validChangePlan =
        !item.changePlan ||
        (data?.entitlement.plan === "pro" &&
          (item.plan === "business" || item.plan === "scale")) ||
        (data?.entitlement.plan === "business" && item.plan === "scale");
      const limit =
        item.plan === "pro"
          ? limits?.proBytes
          : item.plan === "business"
            ? limits?.businessBytes
            : limits?.scaleBytes;
      if (
        id !== active.current || summary.isError || usage.isError || !allowed || !limits ||
        data?.entitlement.workspaceId !== item.workspaceId || used == null ||
        !validChangePlan || limit == null
      ) return null;
      next = {
        upload: item,
        used,
        limit,
        seats: limits.seats,
        pending: item.changePlan || item.plan === "scale" ? 0 : Math.max(0, limits.seats - data.humanMembers),
        fits: item.bytes <= limit - used,
        changed:
          review?.upload === item &&
          (review.limit !== limit ||
            (item.plan !== "scale" && review.seats !== limits.seats)),
      };
      return next;
    } catch {
      return null;
    } finally {
      if (id === active.current) {
        setReview(next);
        setChecking(false);
      }
    }
  };

  const open = (item: StorageUpload | null) => {
    active.current = null;
    setUpload(item);
    setReview(null);
    setChecking(false);
    if (item) void refresh(item);
  };

  const verify = async () => {
    if (!upload || !review?.fits || checking) return false;
    const latest = await refresh(upload);
    return !!latest?.fits && !latest.changed;
  };

  return { open, upload, review, checking, verify, blocked: !!upload && (checking || !review?.fits) };
}

export function StorageReviewPanel({ review, checking }: Pick<ReturnType<typeof useStorageReview>, "review" | "checking">) {
  const { t } = useT("billing");
  const locale = useLocale();
  if (!review) {
    return <p role="status" className="text-label text-muted-foreground">
      {checking ? t(($) => $.workspace.plan_change.preview_loading) : t(($) => $.storage_limit.unverified)}
    </p>;
  }
  const { limit, used, fits, upload } = review;
  const size = (bytes: number) => formatStorageBytes(bytes, locale, 3);
  return (
    <div role="status" className="rounded-md border p-3 text-label tabular-nums">
      <div className="flex justify-between gap-2 font-medium">
        <span>{t(($) => $.storage_limit.after_upgrade)}</span>
        <span>{size(limit)}</span>
      </div>
      <div className="my-2 h-1.5 rounded-full bg-muted">
        <div className="h-full rounded-full bg-foreground" style={{ width: `${storageUsageProgress(used, limit)}%` }} />
      </div>
      <div className="flex justify-between gap-2 text-caption text-muted-foreground">
        <span>{t(($) => $.storage_limit.used, { size: size(used) })}</span>
        <span>{t(($) => $.storage_limit.available, { size: size(limit - used) })}</span>
      </div>
      <div className="mt-3 flex items-center gap-1.5 border-t pt-2.5 wrap-anywhere">
        {fits ? <CircleCheck className="size-4 shrink-0 text-success" /> : <CircleAlert className="size-4 shrink-0 text-destructive" />}
        {fits
          ? upload.filename
            ? t(($) => $.storage_limit.confirm_fit, { filename: upload.filename, size: size(upload.bytes) })
            : t(($) => $.storage_limit.fits)
          : t(($) => $.storage_limit.insufficient, { size: size(used + upload.bytes - limit) })}
      </div>
      {fits && review.changed && (
        <p className="mt-2">{t(($) => $.workspace.seat_purchase.quote_changed)}</p>
      )}
    </div>
  );
}
