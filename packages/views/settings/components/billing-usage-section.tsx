"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ChevronRight,
  Loader2,
  Plus,
  RefreshCw,
  Trash2,
} from "@multica/ui/icons";
import {
  formatStorageBytes,
  storageUsageProgress,
  type AppCallRow,
  type StorageRow,
} from "@multica/core/billing";
import type {
  WorkspaceAutopilotAddonPrice,
  WorkspaceAutopilotAddonSummary,
  WorkspaceEntitlementLimit,
} from "@multica/core/types";
import { memberListOptions } from "@multica/core/workspace/queries";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { Progress } from "@multica/ui/components/ui/progress";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../../i18n";
import { PanelDisclosure } from "../../layout/panel-nav";
import { formatStripeMinorAmount } from "./billing-format";
import { flowToken, LocalizedFlowText } from "./billing-number-flow";
import type { AutopilotUsageView } from "./billing-state";
import { SettingsCard, SettingsSection } from "./settings-layout";

function formatShortDate(value: string | null, locale: string): string | null {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return new Intl.DateTimeFormat(locale, { dateStyle: "medium" }).format(date);
}

function formatDateTime(value: string | null, locale: string): string | null {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return null;
  return new Intl.DateTimeFormat(locale, {
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

export function BillingUsageSection({
  wsId,
  quotaUsage,
  quotaPending,
  quotaFetching,
  autopilotLimit,
  autopilotAddon,
  canBuyAutopilotAddon,
  autopilotAddonPrice,
  storageRow,
  storageFetching,
  appCallRow,
  appCallFetching,
  onRetryAutopilots,
  onRetryStorage,
  onRetryAppCalls,
  onOpenAutopilotAddon,
  onOpenStorageCleanup,
}: {
  wsId: string;
  quotaUsage: AutopilotUsageView;
  quotaPending: boolean;
  quotaFetching: boolean;
  autopilotLimit: WorkspaceEntitlementLimit;
  autopilotAddon: WorkspaceAutopilotAddonSummary | null;
  canBuyAutopilotAddon: boolean;
  autopilotAddonPrice: WorkspaceAutopilotAddonPrice | null;
  storageRow: StorageRow | null;
  storageFetching: boolean;
  appCallRow: AppCallRow | null;
  appCallFetching: boolean;
  onRetryAutopilots: () => void;
  onRetryStorage: () => void;
  onRetryAppCalls: () => void;
  onOpenAutopilotAddon: () => void;
  /** Set only for workspace owners and admins, who may free storage. */
  onOpenStorageCleanup?: () => void;
}) {
  const { t } = useT("billing");
  const locale = useLocale();
  const numberFormatter = new Intl.NumberFormat(locale);
  const [appCallsExpanded, setAppCallsExpanded] = useState(false);

  const appCallMembers =
    appCallRow?.kind === "metered" ? appCallRow.members : [];
  const memberQuery = useQuery({
    ...memberListOptions(wsId),
    enabled: appCallsExpanded && appCallMembers.length > 0,
  });
  const memberNameOf = (userId: string | null) => {
    if (userId === null) return t(($) => $.workspace.limits.app_calls_no_person);
    return (
      memberQuery.data?.find((m) => m.user_id === userId)?.name ??
      t(($) => $.workspace.limits.app_calls_former_member)
    );
  };

  const quotaResetAt =
    quotaUsage.kind === "metered"
      ? formatDateTime(quotaUsage.resetAt, locale)
      : null;
  const appCallResetAt =
    appCallRow?.kind === "metered"
      ? formatShortDate(appCallRow.resetAt, locale)
      : null;

  const formattedAddonPrice = autopilotAddonPrice
    ? formatStripeMinorAmount(
        autopilotAddonPrice.unitAmount,
        autopilotAddonPrice.currency,
        locale,
      )
    : null;

  const cellCount = 1 + (appCallRow ? 1 : 0) + (storageRow ? 1 : 0);
  const gridColsClass =
    cellCount === 3
      ? "md:grid-cols-3"
      : cellCount === 2
        ? "md:grid-cols-2"
        : "md:grid-cols-1";

  const showAutopilotBuy =
    autopilotAddon !== null && canBuyAutopilotAddon;

  return (
    <SettingsSection title={t(($) => $.workspace.limits.title)}>
      <SettingsCard>
        <div
          className={cn(
            "grid grid-cols-1 divide-y divide-surface-border md:divide-x md:divide-y-0",
            gridColsClass,
          )}
          data-slot="billing-usage-grid"
        >
          {/* Cell 1: Autopilot runs */}
          <div className="flex min-w-0 flex-col gap-2.5 p-4 sm:p-5">
            <div className="flex min-h-6 items-center justify-between gap-2">
              <span className="text-label font-medium text-muted-foreground">
                {t(($) => $.workspace.limits.autopilots)}
              </span>
              {showAutopilotBuy ? (
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  aria-label={
                    autopilotAddonPrice && formattedAddonPrice
                      ? t(($) => $.workspace.limits.addon_buy, {
                          price: formattedAddonPrice,
                          runs: numberFormatter.format(
                            autopilotAddonPrice.runsPerPack,
                          ),
                        })
                      : t(($) => $.workspace.limits.addon_buy_fallback)
                  }
                  onClick={onOpenAutopilotAddon}
                >
                  <Plus />
                  {formattedAddonPrice
                    ? t(($) => $.workspace.limits.addon_buy_compact, {
                        price: formattedAddonPrice,
                      })
                    : t(($) => $.workspace.limits.addon_buy_fallback)}
                </Button>
              ) : null}
            </div>

            {quotaUsage.kind === "unlimited" ? (
              <p className="text-title font-semibold tabular-nums">
                {t(($) => $.workspace.limits.unlimited)}
              </p>
            ) : quotaPending ? (
              <div
                className="space-y-2 motion-reduce:[&_[data-slot=skeleton]]:animate-none"
                role="status"
                aria-label={t(($) => $.workspace.limits.usage_loading)}
              >
                <Skeleton className="h-6 w-28" />
                <Skeleton className="h-1 w-full" />
                <Skeleton className="h-3.5 w-2/3" />
              </div>
            ) : quotaUsage.kind === "metered" ? (
              <>
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <span className="text-title font-semibold tabular-nums">
                    <LocalizedFlowText
                      text={t(($) => $.workspace.limits.usage_total, {
                        total: flowToken("total"),
                        limit: flowToken("limit"),
                      })}
                      slots={{
                        total: (
                          <NumberFlow
                            value={quotaUsage.total}
                            locales={locale}
                            format={{ maximumFractionDigits: 0 }}
                          />
                        ),
                        limit: (
                          <NumberFlow
                            value={quotaUsage.limit}
                            locales={locale}
                            format={{ maximumFractionDigits: 0 }}
                          />
                        ),
                      }}
                    />
                  </span>
                  {quotaUsage.reached ? (
                    <Badge variant="destructive">
                      {t(($) => $.workspace.limits.reached)}
                    </Badge>
                  ) : null}
                </div>
                <Progress
                  value={quotaUsage.progress}
                  aria-label={t(($) => $.workspace.limits.usage_label)}
                />
                <div className="space-y-0.5 text-caption text-muted-foreground tabular-nums">
                  {quotaUsage.reserved > 0 ? (
                    <p>
                      {t(($) => $.workspace.limits.usage_breakdown, {
                        used: numberFormatter.format(quotaUsage.used),
                        reserved: numberFormatter.format(quotaUsage.reserved),
                      })}
                    </p>
                  ) : null}
                  {autopilotAddon && autopilotAddon.purchasedRuns > 0 ? (
                    <p>
                      {t(($) => $.workspace.limits.addon_included, {
                        runs: numberFormatter.format(
                          autopilotAddon.purchasedRuns,
                        ),
                      })}
                    </p>
                  ) : null}
                  {quotaResetAt ? (
                    <p>
                      {t(($) => $.workspace.limits.resets_at, {
                        date: quotaResetAt,
                      })}
                    </p>
                  ) : null}
                </div>
              </>
            ) : (
              <div className="space-y-2">
                {autopilotLimit.mode === "limited" &&
                autopilotLimit.limit !== null ? (
                  <p className="text-body font-semibold tabular-nums">
                    {t(($) => $.workspace.limits.per_month, {
                      count: autopilotLimit.limit,
                    })}
                  </p>
                ) : null}
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.workspace.limits.usage_unavailable)}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  aria-label={t(($) => $.workspace.actions.retry_autopilots)}
                  aria-busy={quotaFetching}
                  disabled={quotaFetching}
                  onClick={onRetryAutopilots}
                >
                  {quotaFetching ? (
                    <Loader2 className="animate-spin motion-reduce:animate-none" />
                  ) : (
                    <RefreshCw />
                  )}
                  {t(($) => $.workspace.actions.retry)}
                </Button>
              </div>
            )}
          </div>

          {/* Cell 2: App calls */}
          {appCallRow ? (
            <div className="flex min-w-0 flex-col gap-2.5 p-4 sm:p-5">
              <div className="flex min-h-6 items-center justify-between gap-2">
                <span className="text-label font-medium text-muted-foreground">
                  {t(($) => $.workspace.limits.app_calls)}
                </span>
                {appCallMembers.length > 0 ? (
                  <button
                    type="button"
                    aria-expanded={appCallsExpanded}
                    className="inline-flex cursor-pointer items-center gap-1 rounded-md px-1.5 py-0.5 text-caption font-medium text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring tabular-nums"
                    onClick={() => setAppCallsExpanded((open) => !open)}
                  >
                    <ChevronRight
                      aria-hidden="true"
                      className={cn(
                        "size-3.5 shrink-0 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                        appCallsExpanded && "rotate-90",
                      )}
                    />
                    <span>
                      {t(($) => $.workspace.limits.app_calls_by_member_toggle, {
                        count: appCallMembers.length,
                      })}
                    </span>
                  </button>
                ) : null}
              </div>

              {appCallRow.kind === "metered" ? (
                <>
                  <div className="flex flex-wrap items-baseline justify-between gap-2">
                    <span className="text-title font-semibold tabular-nums">
                      <LocalizedFlowText
                        text={t(($) => $.workspace.limits.usage_total, {
                          total: flowToken("total"),
                          limit: flowToken("limit"),
                        })}
                        slots={{
                          total: (
                            <NumberFlow
                              value={appCallRow.used}
                              locales={locale}
                              format={{ maximumFractionDigits: 0 }}
                            />
                          ),
                          limit: (
                            <NumberFlow
                              value={appCallRow.limit}
                              locales={locale}
                              format={{ maximumFractionDigits: 0 }}
                            />
                          ),
                        }}
                      />
                    </span>
                    {appCallRow.reached ? (
                      <Badge variant="destructive">
                        {t(($) => $.workspace.limits.reached)}
                      </Badge>
                    ) : null}
                  </div>
                  <Progress
                    value={
                      appCallRow.limit <= 0
                        ? 100
                        : Math.min(100, (appCallRow.used / appCallRow.limit) * 100)
                    }
                    aria-label={t(($) => $.workspace.limits.app_calls_label)}
                  />
                  <div className="space-y-0.5 text-caption text-muted-foreground tabular-nums">
                    {appCallResetAt ? (
                      <p>
                        {t(($) => $.workspace.limits.resets_at, {
                          date: appCallResetAt,
                        })}
                      </p>
                    ) : null}
                    <p>{t(($) => $.workspace.limits.app_calls_description)}</p>
                  </div>
                </>
              ) : (
                <div className="space-y-2">
                  {appCallRow.limit !== null ? (
                    <p className="text-body font-semibold tabular-nums">
                      {t(($) => $.workspace.limits.per_month, {
                        count: appCallRow.limit,
                      })}
                    </p>
                  ) : null}
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.workspace.limits.usage_unavailable)}
                  </p>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t(($) => $.workspace.actions.retry_app_calls)}
                    aria-busy={appCallFetching}
                    disabled={appCallFetching}
                    onClick={onRetryAppCalls}
                  >
                    {appCallFetching ? (
                      <Loader2 className="animate-spin motion-reduce:animate-none" />
                    ) : (
                      <RefreshCw />
                    )}
                    {t(($) => $.workspace.actions.retry)}
                  </Button>
                </div>
              )}
            </div>
          ) : null}

          {/* Cell 3: Attachment storage */}
          {storageRow ? (
            <div className="flex min-w-0 flex-col gap-2.5 p-4 sm:p-5">
              <div className="flex min-h-6 items-center justify-between gap-2">
                <span className="text-label font-medium text-muted-foreground">
                  {t(($) => $.workspace.limits.storage)}
                </span>
                {onOpenStorageCleanup ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    onClick={onOpenStorageCleanup}
                  >
                    <Trash2 />
                    {t(($) => $.storage_cleanup.action)}
                  </Button>
                ) : null}
              </div>

              {storageRow.kind === "metered" ? (
                <>
                  <div className="flex flex-wrap items-baseline justify-between gap-2">
                    <span className="text-title font-semibold tabular-nums">
                      {t(($) => $.workspace.limits.usage_total, {
                        total: formatStorageBytes(storageRow.usedBytes, locale),
                        limit: formatStorageBytes(storageRow.limitBytes, locale),
                      })}
                    </span>
                    {storageRow.reached ? (
                      <Badge variant="destructive">
                        {t(($) => $.workspace.limits.reached)}
                      </Badge>
                    ) : null}
                  </div>
                  <Progress
                    value={storageUsageProgress(
                      storageRow.usedBytes,
                      storageRow.limitBytes,
                    )}
                    aria-label={t(($) => $.workspace.limits.storage_label)}
                  />
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.workspace.limits.storage_description)}
                  </p>
                </>
              ) : (
                <div className="space-y-2">
                  {storageRow.limitBytes !== null ? (
                    <p className="text-body font-semibold tabular-nums">
                      {formatStorageBytes(storageRow.limitBytes, locale)}
                    </p>
                  ) : null}
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.workspace.limits.usage_unavailable)}
                  </p>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    aria-label={t(($) => $.workspace.actions.retry_storage)}
                    aria-busy={storageFetching}
                    disabled={storageFetching}
                    onClick={onRetryStorage}
                  >
                    {storageFetching ? (
                      <Loader2 className="animate-spin motion-reduce:animate-none" />
                    ) : (
                      <RefreshCw />
                    )}
                    {t(($) => $.workspace.actions.retry)}
                  </Button>
                </div>
              )}
            </div>
          ) : null}
        </div>

        {/* Full-width expandable per-member app calls tray */}
        <PanelDisclosure
          open={Boolean(
            appCallsExpanded &&
              appCallRow?.kind === "metered" &&
              appCallMembers.length > 0,
          )}
        >
          {appCallRow?.kind === "metered" && appCallMembers.length > 0 ? (
            <div
              className="space-y-2.5 border-t border-surface-border bg-muted/35 px-4 py-3.5 sm:px-5"
              data-slot="billing-app-calls-breakdown"
            >
              <div className="flex items-center justify-between gap-2 text-caption font-medium text-muted-foreground tabular-nums">
                <span>{t(($) => $.workspace.limits.app_calls_by_member)}</span>
                <span>
                  <LocalizedFlowText
                    text={t(($) => $.workspace.limits.app_calls_total, {
                      total: flowToken("total"),
                    })}
                    slots={{
                      total: (
                        <NumberFlow
                          value={appCallRow.used}
                          locales={locale}
                          format={{ maximumFractionDigits: 0 }}
                        />
                      ),
                    }}
                  />
                </span>
              </div>
              <ul
                className="grid gap-x-8 gap-y-1.5 text-label sm:grid-cols-2"
                aria-label={t(($) => $.workspace.limits.app_calls_by_member)}
              >
                {appCallMembers.map((member) => (
                  <li
                    key={member.userId ?? "none"}
                    className="flex items-center justify-between gap-3 py-0.5"
                  >
                    <span className="truncate text-foreground">
                      {memberNameOf(member.userId)}
                    </span>
                    <span className="shrink-0 text-muted-foreground tabular-nums">
                      <NumberFlow
                        value={member.calls}
                        locales={locale}
                        format={{ maximumFractionDigits: 0 }}
                      />
                    </span>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </PanelDisclosure>
      </SettingsCard>

      {quotaUsage.kind !== "unlimited" ? (
        <p className="px-0.5 text-caption leading-5 text-muted-foreground">
          {t(($) => $.workspace.limits.metering)}
        </p>
      ) : null}
    </SettingsSection>
  );
}
