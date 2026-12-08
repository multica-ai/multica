"use client";

import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { useT } from "../i18n";

/**
 * Inner canvas skeleton (SpacePanel + 48px PageHeader + list body).
 * Reused both by full-page `AppShellSkeleton` (Web cold start / workspace
 * switch) and Desktop's `WorkspaceLoadingCurtain` (which sits inside
 * `MainCanvas` beside the live `AppRail`).
 */
export function AppShellCanvasSkeleton() {
  return (
    <div
      data-slot="app-shell-canvas-skeleton"
      className="flex min-h-0 min-w-0 flex-1 flex-row overflow-hidden bg-page-canvas"
    >
      <div className="hidden w-60 shrink-0 flex-col gap-3 border-r p-3 md:flex">
        <Skeleton className="h-5 w-28" />
        <div className="space-y-1.5 pt-1">
          {["w-32", "w-24", "w-28", "w-20", "w-24"].map((w, i) => (
            <div key={i} className="flex h-7 items-center gap-2 px-1">
              <Skeleton className="size-4 shrink-0 rounded-sm" />
              <Skeleton className={`h-3.5 ${w}`} />
            </div>
          ))}
        </div>
        <div className="space-y-1.5 pt-3">
          <Skeleton className="h-3 w-16" />
          {["w-36", "w-28", "w-32"].map((w, i) => (
            <div key={i} className="flex h-7 items-center gap-2 px-1">
              <Skeleton className="size-4 shrink-0 rounded-sm" />
              <Skeleton className={`h-3.5 ${w}`} />
            </div>
          ))}
        </div>
      </div>
      <div className="flex min-w-0 flex-1 flex-col overflow-hidden">
        <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-4">
          <div className="flex items-center gap-2">
            <Skeleton className="h-4 w-24" />
            <Skeleton className="h-6 w-32 rounded-md" />
          </div>
          <div className="flex items-center gap-2">
            <Skeleton className="h-7 w-16 rounded-md" />
            <Skeleton className="h-7 w-20 rounded-md" />
          </div>
        </div>
        <div className="flex-1 space-y-2 overflow-hidden p-3">
          <div className="flex h-10 items-center gap-2 rounded-lg bg-muted/60 px-3">
            <Skeleton className="size-3.5 rounded-full" />
            <Skeleton className="h-3.5 w-20" />
          </div>
          {["w-72", "w-56", "w-80", "w-64", "w-60"].map((w, i) => (
            <div
              key={i}
              className="flex h-[var(--issue-row-height)] items-center gap-3 px-4"
            >
              <Skeleton className="size-4 shrink-0 rounded-full" />
              <Skeleton className="h-3 w-14 shrink-0" />
              <Skeleton className={`h-3.5 ${w} max-w-full`} />
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

/**
 * Full-viewport App Shell skeleton matching `DashboardLayout` geometry
 * (`56px AppRail` + rounded `AppShellCard` with `SpacePanel` + `48px PageHeader`),
 * avoiding a blank centered-spinner flash during cold load or workspace switch.
 */
export function AppShellSkeleton({
  label,
}: {
  label?: string;
} = {}) {
  return (
    <div
      data-slot="app-shell-skeleton"
      className="flex h-svh w-full bg-page-canvas pt-[env(safe-area-inset-top)] pr-[env(safe-area-inset-right)] pb-[env(safe-area-inset-bottom)] pl-[env(safe-area-inset-left)] md:bg-app-shell"
      aria-label={label}
      aria-live="polite"
      role="status"
    >
      <div className="hidden h-full w-14 shrink-0 flex-col items-center gap-3 pt-[15px] pb-2.5 md:flex">
        <Skeleton className="size-8 rounded-lg" />
        <div className="mt-2 flex flex-col items-center gap-2">
          {[0, 1, 2, 3].map((i) => (
            <Skeleton key={i} className="size-9 rounded-xl" />
          ))}
        </div>
      </div>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        <div className="flex min-h-0 min-w-0 flex-1 flex-row overflow-hidden bg-page-canvas md:mt-2 md:mr-2 md:mb-2 md:rounded-page md:shadow-[var(--page-shadow,var(--surface-shadow))] md:ring-1 md:ring-page-border">
          <AppShellCanvasSkeleton />
        </div>
      </div>
      {label ? <span className="sr-only">{label}</span> : null}
    </div>
  );
}

/**
 * Full-screen workspace loader. Renders IN PLACE OF the dashboard during:
 *  - initial dashboard mount (workspace resolving from URL slug + list cache)
 *  - workspace switch (refetching core workspace data with the new header)
 *
 * Keeps the App Shell silhouette so switching workspaces does not collapse
 * into an empty screen with a centered spinner.
 */
export function WorkspaceLoader({ name }: { name?: string | null }) {
  const { t } = useT("layout");
  const label = name
    ? `${t(($) => $.workspace_loader.loading_named_prefix)} ${name}`
    : t(($) => $.workspace_loader.loading_workspace);
  return <AppShellSkeleton label={label} />;
}
