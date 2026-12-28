import { useState, useEffect, useCallback, useMemo, useRef } from "react";
import {
  AlertCircle,
  AlertTriangle,
  CircleDot,
  FolderGit2,
  FolderOpen,
  Info,
  MessageSquare,
  RefreshCw,
  Trash2,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import {
  SettingsCard,
  SettingsSection,
  SettingsSkeleton,
  SettingsSkeletonControl,
  SettingsSkeletonRow,
  SettingsTab,
  SettingsViewTabs,
} from "@multica/views/settings";
import { useT } from "@multica/views/i18n";
import {
  formatStorageBytes,
  type StorageCleanResponse,
  type StorageErrorCode,
  type StorageGitState,
  type StorageReport,
  type StorageTaskItem,
} from "../../../shared/daemon-types";

type ListFilter = "all" | "cleanable";

type StorageError = { error: string; code?: StorageErrorCode };

type ScanProgress = { scanned: number; total: number };

const STORAGE_POLL_INTERVAL_MS = 800;
const STORAGE_MAX_POLL_DURATION_MS = 5 * 60_000;

function isLegacyDaemonReport(report: StorageReport): boolean {
  return (
    report.scanning === undefined &&
    report.has_snapshot === undefined &&
    report.with_git === undefined
  );
}

function shouldPreserveFullReport(prev: StorageReport | null, next: StorageReport): boolean {
  return (
    prev !== null &&
    prev.with_git === true &&
    next.with_git === false &&
    prev.workspaces_root === next.workspaces_root
  );
}

const SCAN_TIMEOUT_ERROR_RE = /context deadline exceeded|timed out/i;

function storageErrorFromReport(report: StorageReport): StorageError | null {
  if (!report.scan_error) return null;
  const code =
    report.scan_error_code ??
    (SCAN_TIMEOUT_ERROR_RE.test(report.scan_error) ? "scan_timeout" : undefined);
  return code ? { code, error: report.scan_error } : { error: report.scan_error };
}

function updateScanProgressFromReport(report: StorageReport): ScanProgress | null {
  const total = report.total_tasks ?? 0;
  if (total <= 0) return null;
  const scanned = Math.min(total, Math.max(0, report.scanned_tasks ?? 0));
  return { scanned, total };
}

function formatAge(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 60) return "<1m";
  const mins = Math.floor(seconds / 60);
  if (mins < 60) return `${mins}m`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `${hours}h`;
  const days = Math.floor(hours / 24);
  return `${days}d`;
}

function isDirtyState(state?: StorageGitState): boolean {
  return state === "dirty" || state === "unpushed";
}

function KindIcon({ item }: { item: StorageTaskItem }) {
  if (item.local_directory) {
    return <FolderGit2 className="size-3.5" />;
  }
  if (item.kind === "chat") {
    return <MessageSquare className="size-3.5" />;
  }
  return <CircleDot className="size-3.5" />;
}

export function StorageSettingsTab() {
  const { t } = useT("settings");
  const [report, setReport] = useState<StorageReport | null>(null);
  const [source, setSource] = useState<"daemon" | "cli" | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [scanProgress, setScanProgress] = useState<ScanProgress | null>(null);
  const [error, setError] = useState<StorageError | null>(null);

  const [filter, setFilter] = useState<ListFilter>("all");
  const [cleaning, setCleaning] = useState(false);

  const [cleanupDialogOpen, setCleanupDialogOpen] = useState(false);
  const [cleanupPreviewLoading, setCleanupPreviewLoading] = useState(false);
  const [cleanupPreview, setCleanupPreview] = useState<StorageCleanResponse | null>(null);

  const [deleteTarget, setDeleteTarget] = useState<StorageTaskItem | null>(null);

  const mountedRef = useRef(true);
  const loadGenRef = useRef(0);
  const pollTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const reportRef = useRef<StorageReport | null>(null);
  reportRef.current = report;

  const setScanProgressIfChanged = useCallback((next: ScanProgress | null) => {
    setScanProgress((prev) => {
      if (prev === null && next === null) return prev;
      if (prev && next && prev.scanned === next.scanned && prev.total === next.total) return prev;
      return next;
    });
  }, []);

  const clearPollTimer = useCallback(() => {
    if (pollTimerRef.current !== null) {
      clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      loadGenRef.current += 1;
      clearPollTimer();
    };
  }, [clearPollTimer]);

  const loadStorage = useCallback(async (opts?: { refresh?: boolean; progressive?: boolean }) => {
    clearPollTimer();
    const gen = ++loadGenRef.current;
    const isCurrent = () => mountedRef.current && loadGenRef.current === gen;

    const isRefresh = opts?.refresh === true;
    const hasExistingReport = reportRef.current !== null;
    if (isRefresh && hasExistingReport) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }
    setError(null);
    setScanProgress(null);

    const applyReportSnapshot = (nextReport: StorageReport) => {
      if (!shouldPreserveFullReport(reportRef.current, nextReport)) {
        reportRef.current = nextReport;
        setReport(nextReport);
      }
    };

    const pollAsyncScan = async (startedAt: number) => {
      if (!isCurrent()) return;
      if (Date.now() - startedAt >= STORAGE_MAX_POLL_DURATION_MS) {
        setError({ code: "scan_timeout", error: "Storage scan timed out." });
        setLoading(false);
        setRefreshing(false);
        setScanProgress(null);
        return;
      }
      try {
        const nextRes = await window.daemonAPI.getStorage({
          includeGit: true,
          refresh: false,
          async: true,
        });
        if (!isCurrent()) return;
        if (!nextRes.ok) {
          setError(nextRes);
          setLoading(false);
          setRefreshing(false);
          setScanProgress(null);
          return;
        }
        const nextReport = nextRes.report;
        setSource(nextRes.source);
        const hasSnapshot = nextReport.has_snapshot !== false;
        if (hasSnapshot) {
          applyReportSnapshot(nextReport);
          setLoading(false);
        }
        if (nextReport.scanning === true) {
          setRefreshing(true);
          setScanProgressIfChanged(
            hasSnapshot || reportRef.current !== null
              ? null
              : updateScanProgressFromReport(nextReport),
          );
          pollTimerRef.current = setTimeout(() => {
            void pollAsyncScan(startedAt);
          }, STORAGE_POLL_INTERVAL_MS);
          return;
        }
        const reportErr = storageErrorFromReport(nextReport);
        if (reportErr) {
          setError(reportErr);
        }
        setLoading(false);
        setRefreshing(false);
        setScanProgressIfChanged(null);
      } catch (err) {
        if (!isCurrent()) return;
        setError({ error: err instanceof Error ? err.message : String(err) });
        setLoading(false);
        setRefreshing(false);
        setScanProgress(null);
      }
    };

    try {
      const firstRes = await window.daemonAPI.getStorage({
        includeGit: opts?.progressive ? false : true,
        refresh: isRefresh,
        async: true,
      });
      if (!isCurrent()) return;

      // Fail fast on the first request instead of chaining a heavier full scan.
      if (!firstRes.ok) {
        setError(firstRes);
        setLoading(false);
        setRefreshing(false);
        return;
      }

      const firstReport = firstRes.report;
      setSource(firstRes.source);

      if (firstRes.source === "cli") {
        setReport(firstReport);
        setLoading(false);
        setRefreshing(false);
        return;
      }

      if (firstReport.scanning === true) {
        const hasSnapshot = firstReport.has_snapshot !== false;
        if (hasSnapshot) {
          applyReportSnapshot(firstReport);
          setLoading(false);
        }
        setRefreshing(true);
        setScanProgressIfChanged(
          hasSnapshot || reportRef.current !== null
            ? null
            : updateScanProgressFromReport(firstReport),
        );
        pollTimerRef.current = setTimeout(() => {
          void pollAsyncScan(Date.now());
        }, STORAGE_POLL_INTERVAL_MS);
        return;
      }

      applyReportSnapshot(firstReport);
      setLoading(false);
      setScanProgressIfChanged(null);
      const firstReportErr = storageErrorFromReport(firstReport);
      if (firstReportErr) {
        setError(firstReportErr);
        setRefreshing(false);
        return;
      }

      if (firstReport.with_git === true) {
        setRefreshing(false);
        return;
      }

      // Compatibility path for older daemons that ignore ?async=true.
      if (opts?.progressive && isLegacyDaemonReport(firstReport)) {
        const fullRes = await window.daemonAPI.getStorage({
          includeGit: true,
          refresh: isRefresh,
        });
        if (!isCurrent()) return;
        if (fullRes.ok) {
          setReport(fullRes.report);
          setSource(fullRes.source);
        } else {
          setError(fullRes);
        }
      }

      setRefreshing(false);
    } catch (err) {
      if (!isCurrent()) return;
      setError({ error: err instanceof Error ? err.message : String(err) });
      setLoading(false);
      setRefreshing(false);
      setScanProgressIfChanged(null);
    }
  }, [clearPollTimer, setScanProgressIfChanged]);

  useEffect(() => {
    void loadStorage({ progressive: true });
  }, [loadStorage]);

  const tasks = useMemo(() => report?.tasks ?? [], [report?.tasks]);

  const sortedTasks = useMemo(
    () =>
      [...tasks].sort((a, b) => {
        const diff = (b.reclaimable_bytes || 0) - (a.reclaimable_bytes || 0);
        return diff !== 0 ? diff : (b.size_bytes || 0) - (a.size_bytes || 0);
      }),
    [tasks],
  );

  const cleanableCount = useMemo(
    () => sortedTasks.filter((item) => item.safe_to_delete === true && !item.is_active).length,
    [sortedTasks],
  );

  const visibleTasks = useMemo(() => {
    if (filter === "cleanable") {
      return sortedTasks.filter((item) => item.safe_to_delete === true && !item.is_active);
    }
    return sortedTasks;
  }, [sortedTasks, filter]);

  // Expected failures arrive with a code and get localized copy; anything else
  // (daemon, CLI, OS errors) keeps its raw detail under a translated title.
  const describeError = useCallback(
    (err: StorageError): string => {
      switch (err.code) {
        case "daemon_unavailable":
          return t(($) => $.desktop.storage.error_daemon_unavailable);
        case "daemon_stopped":
          return t(($) => $.desktop.storage.offline_notice);
        case "reveal_rejected":
          return t(($) => $.desktop.storage.error_reveal_failed);
        case "scan_timeout":
          return t(($) => $.desktop.storage.error_scan_timeout);
        default:
          return err.error;
      }
    },
    [t],
  );

  const reportCleanOutcome = useCallback(
    (result: StorageCleanResponse) => {
      const errs = result.errors ?? [];
      if (errs.length > 0) {
        if (result.total_items === 0) {
          toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: errs[0]! }));
          return;
        }
        toast.warning(
          t(($) => $.desktop.storage.toast_cleaned_partial, {
            count: result.total_items,
            size: formatStorageBytes(result.total_bytes_reclaimed),
            failed: errs.length,
            error: errs[0]!,
          }),
        );
        return;
      }
      toast.success(
        t(($) => $.desktop.storage.toast_cleaned, {
          count: result.total_items,
          size: formatStorageBytes(result.total_bytes_reclaimed),
        }),
      );
    },
    [t],
  );

  const handleOpenCleanupDialog = useCallback(async () => {
    setCleanupDialogOpen(true);
    setCleanupPreviewLoading(true);
    setCleanupPreview(null);
    const res = await window.daemonAPI.cleanStorage({ mode: "safe_gc", dry_run: true });
    setCleanupPreviewLoading(false);
    if (res.ok) {
      setCleanupPreview(res.result);
    } else {
      setCleanupDialogOpen(false);
      toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: describeError(res) }));
    }
  }, [describeError, t]);

  const handleConfirmCleanup = useCallback(async () => {
    setCleaning(true);
    const res = await window.daemonAPI.cleanStorage({ mode: "safe_gc", dry_run: false });
    setCleaning(false);
    setCleanupDialogOpen(false);
    if (res.ok) {
      reportCleanOutcome(res.result);
      void loadStorage({ refresh: true });
    } else {
      toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: describeError(res) }));
    }
  }, [describeError, loadStorage, reportCleanOutcome, t]);

  const handleConfirmDelete = useCallback(async () => {
    if (!deleteTarget) return;
    setCleaning(true);
    const res = await window.daemonAPI.cleanStorage({
      mode: "delete",
      target_paths: [deleteTarget.path],
      force: !deleteTarget.safe_to_delete,
    });
    setCleaning(false);
    setDeleteTarget(null);
    if (res.ok) {
      reportCleanOutcome(res.result);
      void loadStorage({ refresh: true });
    } else {
      toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: describeError(res) }));
    }
  }, [deleteTarget, describeError, loadStorage, reportCleanOutcome, t]);

  const handleRevealPath = useCallback(async (targetPath: string) => {
    const res = await window.daemonAPI.revealStoragePath(targetPath);
    if (!res.ok) {
      toast.error(describeError(res));
    }
  }, [describeError]);

  const taskBytes = report?.total_reclaimable_bytes ?? 0;
  const repoBytes = report?.repo_cache_physical_bytes ?? report?.repo_cache_size_bytes ?? 0;
  const trashAndOrphanBytes = (report?.trash_size_bytes ?? 0) + (report?.orphan_session_bytes ?? 0);
  const totalOccupied = taskBytes + repoBytes + trashAndOrphanBytes;
  const safeReclaimable = Math.min(totalOccupied, report?.safe_reclaimable_bytes ?? 0);
  const activeAndCacheBytes = Math.max(0, totalOccupied - safeReclaimable);
  const quotaBytes = report?.max_bytes ?? 0;
  const barBase = Math.max(quotaBytes, totalOccupied, 1);

  const isDaemonOffline = source === "cli";
  const gitStatePending = report?.with_git === false;
  const deleteTargetRisky = deleteTarget !== null && !deleteTarget.safe_to_delete;

  return (
    <SettingsTab
      title={t(($) => $.desktop.storage.title)}
      description={
        quotaBytes > 0
          ? t(($) => $.desktop.storage.description_with_quota, {
              quota: formatStorageBytes(quotaBytes),
            })
          : t(($) => $.desktop.storage.description)
      }
      scope="device"
      actions={
        <Button
          variant="outline"
          size="icon-sm"
          aria-label={t(($) => $.desktop.storage.refresh)}
          title={t(($) => $.desktop.storage.refresh)}
          onClick={() => void loadStorage({ refresh: true })}
          disabled={refreshing || loading || cleaning}
        >
          <RefreshCw
            className={cn(
              "size-3.5",
              refreshing && "animate-spin motion-reduce:animate-none",
            )}
          />
        </Button>
      }
    >
      {isDaemonOffline && (
        <div className="flex items-start gap-3 rounded-lg border bg-muted/30 px-4 py-3">
          <Info className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          <p className="text-body text-muted-foreground">
            {t(($) => $.desktop.storage.offline_notice)}
          </p>
        </div>
      )}

      {error && (
        <div className="flex items-start gap-3 rounded-lg border border-destructive/40 bg-destructive/5 px-4 py-3">
          <AlertCircle className="mt-0.5 size-4 shrink-0 text-destructive" />
          <div className="min-w-0 flex-1">
            <p className="text-body font-medium text-destructive">
              {t(($) => $.desktop.storage.load_failed)}
            </p>
            <p className="mt-0.5 text-caption text-muted-foreground">
              {describeError(error)}
            </p>
          </div>
          <Button
            size="sm"
            variant="outline"
            onClick={() =>
              void loadStorage(
                report ? { refresh: true } : { progressive: true, refresh: true },
              )
            }
          >
            {t(($) => $.desktop.storage.retry)}
          </Button>
        </div>
      )}

      {loading && !report ? (
        <SettingsSkeleton
          label={
            scanProgress
              ? t(($) => $.desktop.storage.scanning_progress, scanProgress)
              : t(($) => $.desktop.storage.loading)
          }
        >
          <div className="space-y-3.5 px-5 py-4.5">
            {scanProgress && (
              <p className="text-caption text-muted-foreground tabular-nums">
                {t(($) => $.desktop.storage.scanning_progress, scanProgress)}
              </p>
            )}
            <div className="flex items-center justify-between gap-4">
              <div className="space-y-2">
                <Skeleton className="h-6 w-28 rounded-md" />
                <Skeleton className="h-3 w-44 rounded-full" />
              </div>
              <SettingsSkeletonControl kind="button" className="w-28" />
            </div>
            <Skeleton className="h-1.75 w-full rounded-full" />
          </div>
          {Array.from({ length: 3 }).map((_, i) => (
            <SettingsSkeletonRow
              key={i}
              title={<Skeleton className="h-3.5 w-36 rounded-full" />}
              description={<Skeleton className="h-2.5 w-20 rounded-full" />}
              control={<Skeleton className="h-3.5 w-14 rounded-full" />}
            />
          ))}
        </SettingsSkeleton>
      ) : report ? (
        <>
          {/* Compact overview card */}
          <SettingsCard>
            <div className="space-y-3.5 px-5 py-4.5">
              <div className="flex flex-wrap items-center justify-between gap-4">
                <div>
                  <div className="flex items-baseline gap-2">
                    <span className="text-title-lg font-semibold tabular-nums">
                      {formatStorageBytes(totalOccupied)}
                    </span>
                    <span className="text-caption text-muted-foreground">
                      {t(($) => $.desktop.storage.used_label)}
                    </span>
                  </div>
                  <p className="mt-0.5 text-caption text-muted-foreground tabular-nums">
                    {safeReclaimable > 0
                      ? t(($) => $.desktop.storage.reclaimable_summary, {
                          size: formatStorageBytes(safeReclaimable),
                        })
                      : t(($) => $.desktop.storage.nothing_reclaimable)}
                  </p>
                </div>

                <Button
                  size="sm"
                  variant={safeReclaimable > 0 ? "default" : "outline"}
                  onClick={() => void handleOpenCleanupDialog()}
                  disabled={loading || cleaning || isDaemonOffline}
                >
                  <Trash2 className="mr-1.5 size-3.5" />
                  {safeReclaimable > 0
                    ? t(($) => $.desktop.storage.clean_space, {
                        size: formatStorageBytes(safeReclaimable),
                      })
                    : t(($) => $.desktop.storage.clean_space_short)}
                </Button>
              </div>

              <div className="flex h-1.75 w-full gap-0.5 overflow-hidden rounded-full bg-muted">
                {activeAndCacheBytes > 0 && (
                  <div
                    className="h-full bg-chart-1"
                    style={{ width: `${Math.min(100, (activeAndCacheBytes / barBase) * 100)}%` }}
                  />
                )}
                {safeReclaimable > 0 && (
                  <div
                    className="h-full bg-chart-3"
                    style={{ width: `${Math.min(100, (safeReclaimable / barBase) * 100)}%` }}
                  />
                )}
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 text-caption text-muted-foreground tabular-nums">
                <div className="flex flex-wrap items-center gap-4">
                  <span className="inline-flex items-center gap-1.5">
                    <span className="size-2 rounded-full bg-chart-1" aria-hidden="true" />
                    {t(($) => $.desktop.storage.legend_in_use, {
                      size: formatStorageBytes(activeAndCacheBytes),
                    })}
                  </span>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="size-2 rounded-full bg-chart-3" aria-hidden="true" />
                    {t(($) => $.desktop.storage.legend_cleanable, {
                      size: formatStorageBytes(safeReclaimable),
                    })}
                  </span>
                </div>
                {quotaBytes > 0 && (
                  <span>
                    {t(($) => $.desktop.storage.auto_limit, {
                      quota: formatStorageBytes(quotaBytes),
                    })}
                  </span>
                )}
              </div>
            </div>
          </SettingsCard>

          {/* Local workspaces list */}
          <SettingsSection
            title={t(($) => $.desktop.storage.workspaces_title)}
            action={
              <SettingsViewTabs<ListFilter>
                label={t(($) => $.desktop.storage.workspaces_title)}
                value={filter}
                onChange={setFilter}
                items={[
                  { value: "all", label: t(($) => $.desktop.storage.filter_all), count: sortedTasks.length },
                  { value: "cleanable", label: t(($) => $.desktop.storage.filter_cleanable), count: cleanableCount },
                ]}
              />
            }
          >
            {visibleTasks.length === 0 ? (
              <SettingsCard>
                <div className="px-5 py-10 text-center">
                  <p className="text-body font-medium text-foreground">
                    {t(($) => $.desktop.storage.empty_title)}
                  </p>
                  <p className="mt-1 text-caption text-muted-foreground">
                    {t(($) => $.desktop.storage.empty_desc)}
                  </p>
                </div>
              </SettingsCard>
            ) : (
              <SettingsCard>
                <div className="divide-y divide-surface-border">
                  {visibleTasks.map((item) => {
                    const isRunning = item.is_active === true || item.git_state === "running";
                    const hasWarning = !isRunning && isDirtyState(item.git_state);
                    const warningLabel =
                      item.git_state === "unpushed"
                        ? t(($) => $.desktop.storage.status_unpushed)
                        : t(($) => $.desktop.storage.status_dirty);

                    return (
                      <div
                        key={item.path}
                        className="flex items-center justify-between gap-4 px-4.5 py-3 transition-colors hover:bg-surface-hover/50"
                      >
                        <div className="flex min-w-0 flex-1 items-center gap-3">
                          <div className="grid size-7 shrink-0 place-items-center rounded-md bg-muted text-muted-foreground">
                            <KindIcon item={item} />
                          </div>
                          <div className="min-w-0">
                            <div className="flex items-center gap-2">
                              <span className="truncate text-body font-medium text-foreground">
                                {item.display_label || item.task_short}
                              </span>
                              {hasWarning && (
                                <span className="inline-flex shrink-0 items-center gap-1.5 text-caption text-muted-foreground">
                                  <span
                                    className="size-1.5 rounded-full bg-warning"
                                    aria-hidden="true"
                                  />
                                  {warningLabel}
                                </span>
                              )}
                            </div>
                            <p className="truncate text-caption text-muted-foreground">
                              {isRunning
                                ? t(($) => $.desktop.storage.active_now)
                                : formatAge(item.age_seconds)}
                            </p>
                          </div>
                        </div>

                        <div className="flex shrink-0 items-center gap-3 tabular-nums">
                          <span className="min-w-14 text-right text-body font-medium text-foreground">
                            {formatStorageBytes(item.reclaimable_bytes)}
                          </span>

                          <div className="flex min-w-15 items-center justify-end gap-0.5">
                            {isRunning ? (
                              <span className="inline-flex items-center gap-1.5 text-caption text-muted-foreground">
                                <span
                                  className="size-1.5 rounded-full bg-success"
                                  aria-hidden="true"
                                />
                                {t(($) => $.desktop.storage.status_running)}
                              </span>
                            ) : (
                              <>
                                <Button
                                  variant="ghost"
                                  size="icon-xs"
                                  aria-label={t(($) => $.desktop.storage.action_reveal)}
                                  title={t(($) => $.desktop.storage.action_reveal)}
                                  onClick={() => void handleRevealPath(item.path)}
                                >
                                  <FolderOpen className="size-3.5" />
                                </Button>
                                <Button
                                  variant="ghost"
                                  size="icon-xs"
                                  className="hover:text-destructive"
                                  aria-label={t(($) => $.desktop.storage.action_delete)}
                                  title={t(($) => $.desktop.storage.action_delete)}
                                  disabled={cleaning || isDaemonOffline || gitStatePending}
                                  onClick={() => setDeleteTarget(item)}
                                >
                                  <Trash2 className="size-3.5" />
                                </Button>
                              </>
                            )}
                          </div>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </SettingsCard>
            )}
          </SettingsSection>
        </>
      ) : null}

      {/* Simple one-sentence safe cleanup confirmation */}
      <AlertDialog open={cleanupDialogOpen} onOpenChange={setCleanupDialogOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.desktop.storage.cleanup_title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {cleanupPreviewLoading
                ? t(($) => $.desktop.storage.loading)
                : cleanupPreview && cleanupPreview.total_items > 0
                  ? t(($) => $.desktop.storage.cleanup_desc, {
                      size: formatStorageBytes(cleanupPreview.total_bytes_reclaimed),
                    })
                  : t(($) => $.desktop.storage.cleanup_empty)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={cleaning}>
              {t(($) => $.desktop.storage.confirm_cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={
                cleaning ||
                cleanupPreviewLoading ||
                !cleanupPreview ||
                cleanupPreview.total_items === 0
              }
              onClick={(e) => {
                e.preventDefault();
                void handleConfirmCleanup();
              }}
            >
              {t(($) => $.desktop.storage.confirm_cleanup)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Single-item delete confirmation (with warning if dirty/unpushed) */}
      <AlertDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.desktop.storage.delete_title, {
                name: deleteTarget?.display_label || deleteTarget?.task_short || "",
              })}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.desktop.storage.delete_desc, {
                size: formatStorageBytes(deleteTarget?.reclaimable_bytes ?? 0),
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>

          {deleteTargetRisky && (
            <div className="flex items-start gap-2 rounded-lg border border-destructive/40 bg-destructive/5 p-3 text-caption text-destructive">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{t(($) => $.desktop.storage.delete_dirty_warning)}</span>
            </div>
          )}

          <AlertDialogFooter>
            <AlertDialogCancel disabled={cleaning}>
              {t(($) => $.desktop.storage.confirm_cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={cleaning}
              onClick={(e) => {
                e.preventDefault();
                void handleConfirmDelete();
              }}
            >
              {deleteTargetRisky
                ? t(($) => $.desktop.storage.confirm_force_delete)
                : t(($) => $.desktop.storage.confirm_delete)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}
