import { useState, useEffect, useCallback, useMemo, useRef } from "react";
import {
  AlertCircle,
  AlertTriangle,
  CircleDot,
  Database,
  FolderGit2,
  FolderOpen,
  Info,
  Lock,
  MessageSquare,
  Package,
  RefreshCw,
  Trash2,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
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
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import {
  SettingsCard,
  SettingsSection,
  SettingsTab,
  SettingsViewTabs,
} from "@multica/views/settings";
import { useT } from "@multica/views/i18n";
import {
  formatStorageBytes,
  type StorageCleanResponse,
  type StorageGitState,
  type StorageRepoCacheItem,
  type StorageReport,
  type StorageTaskItem,
} from "../../../shared/daemon-types";

type StatusFilter = "all" | "safe" | "dirty" | "running";
type KindFilter = "all" | "issue" | "chat" | "local";
type SortField = "physical" | "artifacts" | "age";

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

function matchesStatusFilter(item: StorageTaskItem, filter: StatusFilter): boolean {
  switch (filter) {
    case "safe":
      return item.safe_to_delete === true && !item.is_active;
    case "dirty":
      return isDirtyState(item.git_state) && !item.is_active;
    case "running":
      return item.is_active === true || item.git_state === "running";
    default:
      return true;
  }
}

function matchesKindFilter(item: StorageTaskItem, kind: KindFilter): boolean {
  switch (kind) {
    case "issue":
      return item.kind === "issue" && !item.local_directory;
    case "chat":
      return item.kind === "chat";
    case "local":
      return item.local_directory === true;
    default:
      return true;
  }
}

function compareTasks(a: StorageTaskItem, b: StorageTaskItem, sortField: SortField): number {
  if (sortField === "artifacts") {
    const diff = (b.artifact_reclaimable_bytes || 0) - (a.artifact_reclaimable_bytes || 0);
    if (diff !== 0) return diff;
  } else if (sortField === "age") {
    const diff = (b.age_seconds || 0) - (a.age_seconds || 0);
    if (diff !== 0) return diff;
  }
  const physDiff = (b.reclaimable_bytes || 0) - (a.reclaimable_bytes || 0);
  if (physDiff !== 0) return physDiff;
  return (b.size_bytes || 0) - (a.size_bytes || 0);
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

function GitStateIndicator({
  item,
  t,
}: {
  item: StorageTaskItem;
  t: ReturnType<typeof useT<"settings">>["t"];
}) {
  const state: StorageGitState = item.is_active ? "running" : (item.git_state ?? "unknown");
  const config: Record<StorageGitState, { dot: string; label: string; emphasis?: boolean }> = {
    running: { dot: "bg-success", label: t(($) => $.desktop.storage.status_running), emphasis: true },
    merged: { dot: "bg-brand", label: t(($) => $.desktop.storage.status_merged) },
    unchanged: { dot: "bg-faint-foreground", label: t(($) => $.desktop.storage.status_unchanged) },
    pushed_unmerged: { dot: "bg-faint-foreground", label: t(($) => $.desktop.storage.status_clean) },
    no_repo: { dot: "bg-faint-foreground", label: t(($) => $.desktop.storage.status_no_repo) },
    dirty: { dot: "bg-warning", label: t(($) => $.desktop.storage.status_dirty), emphasis: true },
    unpushed: { dot: "bg-warning", label: t(($) => $.desktop.storage.status_unpushed), emphasis: true },
    unknown: { dot: "bg-faint-foreground", label: t(($) => $.desktop.storage.status_unknown) },
  };
  const { dot, label, emphasis } = config[state] ?? config.unknown;
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1.5 text-caption whitespace-nowrap",
        emphasis ? "font-medium text-foreground" : "text-muted-foreground",
      )}
    >
      <span className={cn("size-1.5 shrink-0 rounded-full", dot)} aria-hidden="true" />
      {label}
    </span>
  );
}

export function StorageSettingsTab() {
  const { t } = useT("settings");
  const [report, setReport] = useState<StorageReport | null>(null);
  const [source, setSource] = useState<"daemon" | "cli" | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [kindFilter, setKindFilter] = useState<KindFilter>("all");
  const [sortField, setSortField] = useState<SortField>("physical");
  const [selectedPaths, setSelectedPaths] = useState<Set<string>>(() => new Set());
  const frozenOrderRef = useRef<Map<string, number> | null>(null);

  const [cleaning, setCleaning] = useState(false);
  const [previewOpen, setPreviewOpen] = useState(false);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewData, setPreviewData] = useState<StorageCleanResponse | null>(null);

  const [deleteDialogTargets, setDeleteDialogTargets] = useState<StorageTaskItem[] | null>(null);

  const loadStorage = useCallback(async (opts?: { refresh?: boolean; progressive?: boolean }) => {
    const isRefresh = opts?.refresh === true;
    if (isRefresh) {
      setRefreshing(true);
    } else {
      setLoading(true);
    }
    setError(null);

    try {
      // Progressive two-stage load on initial mount: fetch fast directory sizes
      // first so the list paints immediately, then backfill Git state.
      if (opts?.progressive) {
        const fastRes = await window.daemonAPI.getStorage({ includeGit: false, refresh: false });
        if (fastRes.ok) {
          setReport(fastRes.report);
          setSource(fastRes.source);
          setLoading(false);
          // Offline CLI fallback already returns the full local scan; skip a
          // redundant second CLI invocation when the daemon is stopped.
          if (fastRes.source === "cli") {
            return;
          }
        }
      }

      const fullRes = await window.daemonAPI.getStorage({ includeGit: true, refresh: isRefresh });
      if (fullRes.ok) {
        setReport(fullRes.report);
        setSource(fullRes.source);
        setSelectedPaths((prev) => {
          if (prev.size === 0) return prev;
          const live = new Set(fullRes.report.tasks.map((item) => item.path));
          const next = new Set([...prev].filter((p) => live.has(p)));
          return next.size === prev.size ? prev : next;
        });
      } else {
        setError(fullRes.error);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void loadStorage({ progressive: true });
  }, [loadStorage]);

  const tasks = useMemo(() => report?.tasks ?? [], [report?.tasks]);
  const repoCaches = useMemo(() => report?.repo_caches ?? [], [report?.repo_caches]);

  const counts = useMemo(() => {
    let safe = 0;
    let dirty = 0;
    let running = 0;
    for (const item of tasks) {
      if (item.is_active || item.git_state === "running") {
        running++;
      } else if (item.safe_to_delete) {
        safe++;
      } else if (isDirtyState(item.git_state)) {
        dirty++;
      }
    }
    return { all: tasks.length, safe, dirty, running };
  }, [tasks]);

  // Freeze row ordering while the user has checkboxes selected so background
  // refreshes never cause rows to jump under the pointer.
  const sortLocked = selectedPaths.size > 0;

  const visibleTasks = useMemo(() => {
    const filtered = tasks.filter(
      (item) => matchesStatusFilter(item, statusFilter) && matchesKindFilter(item, kindFilter),
    );
    if (sortLocked && frozenOrderRef.current) {
      const order = frozenOrderRef.current;
      return [...filtered].sort((a, b) => {
        const ai = order.get(a.path) ?? Number.MAX_SAFE_INTEGER;
        const bi = order.get(b.path) ?? Number.MAX_SAFE_INTEGER;
        return ai - bi;
      });
    }
    const sorted = [...filtered].sort((a, b) => compareTasks(a, b, sortField));
    frozenOrderRef.current = new Map(sorted.map((item, idx) => [item.path, idx]));
    return sorted;
  }, [tasks, statusFilter, kindFilter, sortField, sortLocked]);

  const selectableVisible = useMemo(
    () => visibleTasks.filter((item) => !item.is_active),
    [visibleTasks],
  );

  const selectedVisibleCount = useMemo(
    () => selectableVisible.filter((item) => selectedPaths.has(item.path)).length,
    [selectableVisible, selectedPaths],
  );

  const allVisibleSelected =
    selectableVisible.length > 0 && selectedVisibleCount === selectableVisible.length;
  const someVisibleSelected =
    selectedVisibleCount > 0 && selectedVisibleCount < selectableVisible.length;

  const selectedItems = useMemo(
    () => tasks.filter((item) => selectedPaths.has(item.path) && !item.is_active),
    [tasks, selectedPaths],
  );

  const selectedReclaimableBytes = useMemo(
    () => selectedItems.reduce((sum, item) => sum + (item.reclaimable_bytes || 0), 0),
    [selectedItems],
  );

  const selectedArtifactBytes = useMemo(
    () => selectedItems.reduce((sum, item) => sum + (item.artifact_reclaimable_bytes || 0), 0),
    [selectedItems],
  );

  const toggleSelectAll = useCallback(
    (checked: boolean) => {
      if (!checked) {
        setSelectedPaths(new Set());
        return;
      }
      setSelectedPaths(new Set(selectableVisible.map((item) => item.path)));
    },
    [selectableVisible],
  );

  const toggleSelectOne = useCallback((targetPath: string, checked: boolean) => {
    setSelectedPaths((prev) => {
      const next = new Set(prev);
      if (checked) {
        next.add(targetPath);
      } else {
        next.delete(targetPath);
      }
      return next;
    });
  }, []);

  const handleOpenSafeGCPreview = useCallback(async () => {
    setPreviewOpen(true);
    setPreviewLoading(true);
    setPreviewData(null);
    const res = await window.daemonAPI.cleanStorage({ mode: "safe_gc", dry_run: true });
    setPreviewLoading(false);
    if (res.ok) {
      setPreviewData(res.result);
    } else {
      setPreviewOpen(false);
      toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: res.error }));
    }
  }, [t]);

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

  const handleConfirmSafeGC = useCallback(async () => {
    setCleaning(true);
    const res = await window.daemonAPI.cleanStorage({ mode: "safe_gc", dry_run: false });
    setCleaning(false);
    setPreviewOpen(false);
    if (res.ok) {
      reportCleanOutcome(res.result);
      setSelectedPaths(new Set());
      void loadStorage({ refresh: true });
    } else {
      toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: res.error }));
    }
  }, [loadStorage, reportCleanOutcome, t]);

  const handleCleanArtifacts = useCallback(
    async (paths: string[]) => {
      if (paths.length === 0) return;
      setCleaning(true);
      const res = await window.daemonAPI.cleanStorage({ mode: "artifacts", target_paths: paths });
      setCleaning(false);
      if (res.ok) {
        reportCleanOutcome(res.result);
        setSelectedPaths(new Set());
        void loadStorage({ refresh: true });
      } else {
        toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: res.error }));
      }
    },
    [loadStorage, reportCleanOutcome, t],
  );

  const handleConfirmDeleteTargets = useCallback(async () => {
    if (!deleteDialogTargets || deleteDialogTargets.length === 0) return;
    const hasRisky = deleteDialogTargets.some((item) => !item.safe_to_delete);
    setCleaning(true);
    const res = await window.daemonAPI.cleanStorage({
      mode: "delete",
      target_paths: deleteDialogTargets.map((item) => item.path),
      force: hasRisky,
    });
    setCleaning(false);
    setDeleteDialogTargets(null);
    if (res.ok) {
      reportCleanOutcome(res.result);
      setSelectedPaths(new Set());
      void loadStorage({ refresh: true });
    } else {
      toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: res.error }));
    }
  }, [deleteDialogTargets, loadStorage, reportCleanOutcome, t]);

  const handleCleanRepoCaches = useCallback(
    async (caches: StorageRepoCacheItem[]) => {
      const paths = caches.filter((c) => c.safe_to_remove).map((c) => c.path);
      if (paths.length === 0) return;
      setCleaning(true);
      const res = await window.daemonAPI.cleanStorage({ mode: "repo_cache", target_paths: paths });
      setCleaning(false);
      if (res.ok) {
        reportCleanOutcome(res.result);
        void loadStorage({ refresh: true });
      } else {
        toast.error(t(($) => $.desktop.storage.toast_clean_failed, { error: res.error }));
      }
    },
    [loadStorage, reportCleanOutcome, t],
  );

  const handleRevealPath = useCallback(async (targetPath: string) => {
    const res = await window.daemonAPI.revealStoragePath(targetPath);
    if (!res.ok && res.error) {
      toast.error(res.error);
    }
  }, []);

  // Derived totals for summary bar.
  const taskReclaimable = report?.total_reclaimable_bytes ?? 0;
  const repoPhysical = report?.repo_cache_physical_bytes ?? report?.repo_cache_size_bytes ?? 0;
  const trashBytes = report?.trash_size_bytes ?? 0;
  const orphanBytes = report?.orphan_session_bytes ?? 0;
  const trashAndOrphan = trashBytes + orphanBytes;
  const totalOccupied = taskReclaimable + repoPhysical + trashAndOrphan;
  const safeReclaimable = report?.safe_reclaimable_bytes ?? 0;
  const protectedTaskBytes = Math.max(
    0,
    tasks.reduce(
      (sum, item) => sum + (!item.safe_to_delete ? item.reclaimable_bytes || 0 : 0),
      0,
    ),
  );
  const safeTaskBytes = Math.max(0, taskReclaimable - protectedTaskBytes);
  const quotaBytes = report?.max_bytes ?? 0;
  const barBase = Math.max(quotaBytes, totalOccupied, 1);

  const idleRepoCaches = useMemo(
    () => repoCaches.filter((c) => c.safe_to_remove),
    [repoCaches],
  );
  const idleRepoBytes = useMemo(
    () => idleRepoCaches.reduce((sum, c) => sum + (c.physical_bytes || c.size_bytes), 0),
    [idleRepoCaches],
  );

  const isDaemonOffline = source === "cli";

  const deleteDialogDirtyCount = useMemo(
    () => (deleteDialogTargets ?? []).filter((item) => !item.safe_to_delete).length,
    [deleteDialogTargets],
  );
  const deleteDialogTotalBytes = useMemo(
    () =>
      (deleteDialogTargets ?? []).reduce((sum, item) => sum + (item.reclaimable_bytes || 0), 0),
    [deleteDialogTargets],
  );

  return (
    <TooltipProvider>
      <SettingsTab
        title={t(($) => $.desktop.storage.title)}
        description={t(($) => $.desktop.storage.description)}
        scope="device"
        actions={
          <div className="flex items-center gap-2">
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
            <Button
              size="sm"
              onClick={() => void handleOpenSafeGCPreview()}
              disabled={loading || cleaning || isDaemonOffline}
            >
              <Trash2 className="mr-1.5 size-3.5" />
              {safeReclaimable > 0
                ? t(($) => $.desktop.storage.clean_reclaimable, {
                    size: formatStorageBytes(safeReclaimable),
                  })
                : t(($) => $.desktop.storage.clean_reclaimable_short)}
            </Button>
          </div>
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

        {error && !report && (
          <div className="flex items-start gap-3 rounded-lg border border-destructive/40 bg-destructive/5 px-4 py-3">
            <AlertCircle className="mt-0.5 size-4 shrink-0 text-destructive" />
            <div className="min-w-0 flex-1">
              <p className="text-body font-medium text-destructive">
                {t(($) => $.desktop.storage.load_failed)}
              </p>
              <p className="mt-0.5 text-caption text-muted-foreground">{error}</p>
            </div>
            <Button size="sm" variant="outline" onClick={() => void loadStorage({ refresh: true })}>
              {t(($) => $.desktop.storage.retry)}
            </Button>
          </div>
        )}

        {loading && !report ? (
          <SettingsCard>
            <div className="px-5 py-10 text-center text-body text-muted-foreground">
              {t(($) => $.desktop.storage.loading)}
            </div>
          </SettingsCard>
        ) : (
          <>
            {/* Summary card */}
            <SettingsCard>
              <div className="space-y-2.5 px-5 py-4">
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <div className="flex items-baseline gap-2">
                    <span className="text-title font-semibold tabular-nums">
                      {formatStorageBytes(totalOccupied)}
                    </span>
                    <span className="text-caption text-muted-foreground tabular-nums">
                      {quotaBytes > 0
                        ? t(($) => $.desktop.storage.used_of_quota, {
                            quota: formatStorageBytes(quotaBytes),
                          })
                        : t(($) => $.desktop.storage.used_label)}
                    </span>
                  </div>
                  <span className="text-label text-muted-foreground tabular-nums">
                    {t(($) => $.desktop.storage.safe_reclaimable, {
                      size: formatStorageBytes(safeReclaimable),
                    })}
                  </span>
                </div>

                <div className="flex h-2 w-full gap-0.5 overflow-hidden rounded-full bg-muted">
                  {protectedTaskBytes > 0 && (
                    <div
                      className="h-full bg-chart-1"
                      style={{ width: `${Math.min(100, (protectedTaskBytes / barBase) * 100)}%` }}
                    />
                  )}
                  {safeTaskBytes > 0 && (
                    <div
                      className="h-full bg-chart-2"
                      style={{ width: `${Math.min(100, (safeTaskBytes / barBase) * 100)}%` }}
                    />
                  )}
                  {repoPhysical > 0 && (
                    <div
                      className="h-full bg-chart-3"
                      style={{ width: `${Math.min(100, (repoPhysical / barBase) * 100)}%` }}
                    />
                  )}
                  {trashAndOrphan > 0 && (
                    <div
                      className="h-full bg-chart-4"
                      style={{ width: `${Math.min(100, (trashAndOrphan / barBase) * 100)}%` }}
                    />
                  )}
                </div>

                <div className="flex flex-wrap gap-x-4 gap-y-1 text-caption text-muted-foreground tabular-nums">
                  <span className="inline-flex items-center gap-1.5">
                    <span className="size-2 rounded-xs bg-chart-1" aria-hidden="true" />
                    {t(($) => $.desktop.storage.legend_protected, {
                      size: formatStorageBytes(protectedTaskBytes),
                    })}
                  </span>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="size-2 rounded-xs bg-chart-2" aria-hidden="true" />
                    {t(($) => $.desktop.storage.legend_reclaimable, {
                      size: formatStorageBytes(safeTaskBytes),
                    })}
                  </span>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="size-2 rounded-xs bg-chart-3" aria-hidden="true" />
                    {t(($) => $.desktop.storage.legend_repos, {
                      size: formatStorageBytes(repoPhysical),
                    })}
                  </span>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="size-2 rounded-xs bg-chart-4" aria-hidden="true" />
                    {t(($) => $.desktop.storage.legend_trash, {
                      size: formatStorageBytes(trashAndOrphan),
                    })}
                  </span>
                </div>
              </div>

              <div className="grid grid-cols-1 divide-y divide-surface-border border-t border-surface-border md:grid-cols-3 md:divide-x md:divide-y-0">
                <div className="flex flex-col gap-1 px-5 py-3.5">
                  <span className="text-caption font-medium text-muted-foreground">
                    {t(($) => $.desktop.storage.metric_tasks_title)}
                  </span>
                  <span className="text-title-sm font-semibold tabular-nums">
                    {formatStorageBytes(taskReclaimable)}
                  </span>
                  <span className="text-caption text-muted-foreground tabular-nums">
                    {t(($) => $.desktop.storage.metric_tasks_sub, {
                      count: report?.total_task_count ?? 0,
                      artifacts: formatStorageBytes(report?.total_artifact_reclaimable_bytes ?? 0),
                    })}
                  </span>
                </div>

                <div className="flex flex-col gap-1 px-5 py-3.5">
                  <span className="text-caption font-medium text-muted-foreground">
                    {t(($) => $.desktop.storage.metric_repos_title)}
                  </span>
                  <span className="text-title-sm font-semibold tabular-nums">
                    {formatStorageBytes(repoPhysical)}
                  </span>
                  <span className="text-caption text-muted-foreground tabular-nums">
                    {t(($) => $.desktop.storage.metric_repos_sub, {
                      count: report?.repo_cache_count ?? 0,
                      idle: idleRepoCaches.length,
                    })}
                  </span>
                </div>

                <div className="flex flex-col gap-1 px-5 py-3.5">
                  <span className="text-caption font-medium text-muted-foreground">
                    {t(($) => $.desktop.storage.metric_trash_title)}
                  </span>
                  <span className="text-title-sm font-semibold tabular-nums">
                    {formatStorageBytes(trashAndOrphan)}
                  </span>
                  <span className="text-caption text-muted-foreground tabular-nums">
                    {t(($) => $.desktop.storage.metric_trash_sub, {
                      trash: formatStorageBytes(trashBytes),
                      orphans: formatStorageBytes(orphanBytes),
                    })}
                  </span>
                </div>
              </div>
            </SettingsCard>

            {/* Task workdirs catalog */}
            <SettingsSection title={t(($) => $.desktop.storage.metric_tasks_title)}>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <SettingsViewTabs<StatusFilter>
                  label={t(($) => $.desktop.storage.metric_tasks_title)}
                  value={statusFilter}
                  onChange={(next) => {
                    setStatusFilter(next);
                    setSelectedPaths(new Set());
                  }}
                  items={[
                    { value: "all", label: t(($) => $.desktop.storage.filter_all), count: counts.all },
                    { value: "safe", label: t(($) => $.desktop.storage.filter_safe), count: counts.safe },
                    { value: "dirty", label: t(($) => $.desktop.storage.filter_dirty), count: counts.dirty },
                    { value: "running", label: t(($) => $.desktop.storage.filter_running), count: counts.running },
                  ]}
                />

                <div className="flex items-center gap-2">
                  <Select
                    value={kindFilter}
                    items={{
                      all: t(($) => $.desktop.storage.kind_all),
                      issue: t(($) => $.desktop.storage.kind_issue),
                      chat: t(($) => $.desktop.storage.kind_chat),
                      local: t(($) => $.desktop.storage.kind_local),
                    }}
                    onValueChange={(v) => {
                      if (v) setKindFilter(v as KindFilter);
                    }}
                  >
                    <SelectTrigger className="h-7 w-32 text-caption">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="all">{t(($) => $.desktop.storage.kind_all)}</SelectItem>
                      <SelectItem value="issue">{t(($) => $.desktop.storage.kind_issue)}</SelectItem>
                      <SelectItem value="chat">{t(($) => $.desktop.storage.kind_chat)}</SelectItem>
                      <SelectItem value="local">{t(($) => $.desktop.storage.kind_local)}</SelectItem>
                    </SelectContent>
                  </Select>

                  <Select
                    value={sortField}
                    items={{
                      physical: t(($) => $.desktop.storage.sort_physical),
                      artifacts: t(($) => $.desktop.storage.sort_artifacts),
                      age: t(($) => $.desktop.storage.sort_age),
                    }}
                    onValueChange={(v) => {
                      if (v) setSortField(v as SortField);
                    }}
                  >
                    <SelectTrigger className="h-7 w-36 text-caption">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="physical">{t(($) => $.desktop.storage.sort_physical)}</SelectItem>
                      <SelectItem value="artifacts">{t(($) => $.desktop.storage.sort_artifacts)}</SelectItem>
                      <SelectItem value="age">{t(($) => $.desktop.storage.sort_age)}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>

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
                <div className="overflow-hidden rounded-lg border border-surface-border bg-card">
                  <div className="grid grid-cols-[28px_minmax(0,1fr)_128px_148px_92px] items-center gap-2.5 border-b border-surface-border bg-muted/25 px-4 py-2 text-caption font-medium text-muted-foreground">
                    <div>
                      <Checkbox
                        aria-label={t(($) => $.desktop.storage.filter_all)}
                        checked={allVisibleSelected}
                        indeterminate={someVisibleSelected}
                        disabled={selectableVisible.length === 0 || isDaemonOffline}
                        onCheckedChange={(checked) => toggleSelectAll(checked === true)}
                      />
                    </div>
                    <div>{t(($) => $.desktop.storage.col_task)}</div>
                    <div>{t(($) => $.desktop.storage.col_git)}</div>
                    <div className="text-right">{t(($) => $.desktop.storage.col_size)}</div>
                    <div className="text-right">{t(($) => $.desktop.storage.col_actions)}</div>
                  </div>

                  <div className="divide-y divide-surface-border">
                    {visibleTasks.map((item) => {
                      const isSelected = selectedPaths.has(item.path);
                      const hasDedup = (item.dedup_saved_bytes ?? 0) > 0 || item.has_pnpm_virtual_store;
                      return (
                        <div
                          key={item.path}
                          className={cn(
                            "grid grid-cols-[28px_minmax(0,1fr)_128px_148px_92px] items-center gap-2.5 px-4 py-2.5 transition-colors",
                            isSelected ? "bg-brand/5" : "hover:bg-surface-hover/50",
                          )}
                        >
                          <div>
                            <Checkbox
                              aria-label={item.display_label || item.task_short}
                              checked={isSelected}
                              disabled={item.is_active === true || isDaemonOffline}
                              onCheckedChange={(checked) => toggleSelectOne(item.path, checked === true)}
                            />
                          </div>

                          <div className="flex min-w-0 items-center gap-2.5">
                            <div className="grid size-6.5 shrink-0 place-items-center rounded-md bg-muted text-muted-foreground">
                              <KindIcon item={item} />
                            </div>
                            <div className="min-w-0">
                              <div className="flex items-center gap-1.5">
                                <span className="truncate font-mono text-caption font-medium text-foreground">
                                  {item.display_label || item.task_short}
                                </span>
                                {item.kind && item.kind !== "unknown" && (
                                  <span className="shrink-0 text-micro text-muted-foreground">
                                    {item.kind}
                                  </span>
                                )}
                              </div>
                              <p className="truncate text-caption text-muted-foreground">
                                {item.workspace_short} · {formatAge(item.age_seconds)}
                              </p>
                            </div>
                          </div>

                          <div>
                            <GitStateIndicator item={item} t={t} />
                          </div>

                          <div className="flex flex-col items-end tabular-nums">
                            {hasDedup ? (
                              <Tooltip>
                                <TooltipTrigger
                                  render={
                                    <span className="inline-flex cursor-help items-center gap-1 text-label font-semibold text-foreground">
                                      {formatStorageBytes(item.reclaimable_bytes)}
                                      <Info className="size-3 text-faint-foreground" />
                                    </span>
                                  }
                                />
                                <TooltipContent side="top" className="w-64 p-2.5 text-micro">
                                  <p className="mb-1 font-semibold">
                                    {t(($) => $.desktop.storage.tooltip_title)}
                                  </p>
                                  <div className="flex justify-between gap-2 tabular-nums">
                                    <span className="opacity-80">
                                      {t(($) => $.desktop.storage.tooltip_logical)}
                                    </span>
                                    <span>{formatStorageBytes(item.size_bytes)}</span>
                                  </div>
                                  <div className="flex justify-between gap-2 tabular-nums">
                                    <span className="opacity-80">
                                      {t(($) => $.desktop.storage.tooltip_dedup)}
                                    </span>
                                    <span>
                                      -{formatStorageBytes(item.dedup_saved_bytes ?? 0)}
                                    </span>
                                  </div>
                                  <div className="mt-1 flex justify-between gap-2 border-t border-white/15 pt-1 font-medium tabular-nums">
                                    <span>{t(($) => $.desktop.storage.tooltip_reclaimable)}</span>
                                    <span>{formatStorageBytes(item.reclaimable_bytes)}</span>
                                  </div>
                                </TooltipContent>
                              </Tooltip>
                            ) : (
                              <span className="text-label font-semibold text-foreground">
                                {formatStorageBytes(item.reclaimable_bytes)}
                              </span>
                            )}
                            <span className="text-micro text-muted-foreground">
                              {t(($) => $.desktop.storage.artifacts_sub, {
                                size: formatStorageBytes(item.artifact_reclaimable_bytes),
                              })}
                            </span>
                          </div>

                          <div className="flex items-center justify-end gap-0.5">
                            {item.is_active ? (
                              <span className="inline-flex items-center gap-1 rounded-sm bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
                                <Lock className="size-3" />
                                {t(($) => $.desktop.storage.protected_pill)}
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
                                  aria-label={t(($) => $.desktop.storage.action_clean_artifacts)}
                                  title={t(($) => $.desktop.storage.action_clean_artifacts)}
                                  disabled={
                                    cleaning ||
                                    isDaemonOffline ||
                                    item.artifact_reclaimable_bytes <= 0
                                  }
                                  onClick={() => void handleCleanArtifacts([item.path])}
                                >
                                  <Package className="size-3.5" />
                                </Button>
                                <Button
                                  variant="ghost"
                                  size="icon-xs"
                                  className="hover:text-destructive"
                                  aria-label={t(($) => $.desktop.storage.action_delete)}
                                  title={t(($) => $.desktop.storage.action_delete)}
                                  disabled={cleaning || isDaemonOffline}
                                  onClick={() => setDeleteDialogTargets([item])}
                                >
                                  <Trash2 className="size-3.5" />
                                </Button>
                              </>
                            )}
                          </div>
                        </div>
                      );
                    })}
                  </div>

                  {selectedItems.length > 0 ? (
                    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-surface-border bg-surface-raised px-4 py-2.5">
                      <div className="flex items-center gap-2 text-label tabular-nums">
                        <span className="font-medium">
                          {t(($) => $.desktop.storage.batch_selected, {
                            count: selectedItems.length,
                            size: formatStorageBytes(selectedReclaimableBytes),
                          })}
                        </span>
                        <span className="text-caption text-muted-foreground">
                          · {t(($) => $.desktop.storage.sort_locked_hint)}
                        </span>
                        <Button
                          variant="ghost"
                          size="xs"
                          onClick={() => setSelectedPaths(new Set())}
                        >
                          {t(($) => $.desktop.storage.batch_clear)}
                        </Button>
                      </div>
                      <div className="flex items-center gap-2">
                        <Button
                          variant="outline"
                          size="sm"
                          disabled={cleaning || selectedArtifactBytes <= 0}
                          onClick={() =>
                            void handleCleanArtifacts(selectedItems.map((item) => item.path))
                          }
                        >
                          <Package className="mr-1.5 size-3.5" />
                          {t(($) => $.desktop.storage.batch_clean_artifacts, {
                            size: formatStorageBytes(selectedArtifactBytes),
                          })}
                        </Button>
                        <Button
                          variant="destructive"
                          size="sm"
                          disabled={cleaning}
                          onClick={() => setDeleteDialogTargets(selectedItems)}
                        >
                          <Trash2 className="mr-1.5 size-3.5" />
                          {t(($) => $.desktop.storage.batch_delete, {
                            size: formatStorageBytes(selectedReclaimableBytes),
                          })}
                        </Button>
                      </div>
                    </div>
                  ) : (
                    <div className="flex items-center justify-between border-t border-surface-border bg-muted/20 px-4 py-2 text-caption text-muted-foreground tabular-nums">
                      <span>
                        {t(($) => $.desktop.storage.footer_summary, {
                          shown: visibleTasks.length,
                          total: tasks.length,
                          logical: formatStorageBytes(report?.total_size_bytes ?? 0),
                          reclaimable: formatStorageBytes(taskReclaimable),
                        })}
                      </span>
                    </div>
                  )}
                </div>
              )}
            </SettingsSection>

            {/* Bare repository cache section */}
            {repoCaches.length > 0 && (
              <SettingsSection
                title={t(($) => $.desktop.storage.repos_section_title)}
                description={t(($) => $.desktop.storage.repos_section_desc)}
                action={
                  idleRepoCaches.length > 0 ? (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={cleaning || isDaemonOffline}
                      onClick={() => void handleCleanRepoCaches(idleRepoCaches)}
                    >
                      {t(($) => $.desktop.storage.repos_clean_idle, {
                        size: formatStorageBytes(idleRepoBytes),
                      })}
                    </Button>
                  ) : undefined
                }
              >
                <SettingsCard>
                  <div className="divide-y divide-surface-border">
                    {repoCaches.map((cache) => (
                      <div
                        key={cache.path}
                        className="flex items-center justify-between gap-4 px-4 py-3"
                      >
                        <div className="flex min-w-0 items-center gap-2.5">
                          <Database className="size-4 shrink-0 text-muted-foreground" />
                          <div className="min-w-0">
                            <p className="truncate font-mono text-caption font-medium text-foreground">
                              {cache.name}
                            </p>
                            <p className="text-caption text-muted-foreground">
                              {cache.safe_to_remove
                                ? t(($) => $.desktop.storage.repos_idle_safe)
                                : t(($) => $.desktop.storage.repos_worktrees_count, {
                                    count: cache.worktree_count,
                                  })}
                            </p>
                          </div>
                        </div>
                        <div className="flex shrink-0 items-center gap-3 tabular-nums">
                          <span className="text-label font-semibold">
                            {formatStorageBytes(cache.physical_bytes || cache.size_bytes)}
                          </span>
                          {cache.safe_to_remove && (
                            <Button
                              variant="outline"
                              size="sm"
                              disabled={cleaning || isDaemonOffline}
                              onClick={() => void handleCleanRepoCaches([cache])}
                            >
                              {t(($) => $.desktop.storage.repos_remove)}
                            </Button>
                          )}
                        </div>
                      </div>
                    ))}
                  </div>
                </SettingsCard>
              </SettingsSection>
            )}
          </>
        )}

        {/* Dry-run preview dialog for one-click safe cleanup */}
        <AlertDialog open={previewOpen} onOpenChange={setPreviewOpen}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>{t(($) => $.desktop.storage.preview_title)}</AlertDialogTitle>
              <AlertDialogDescription>
                {previewLoading
                  ? t(($) => $.desktop.storage.loading)
                  : previewData && previewData.total_items > 0
                    ? t(($) => $.desktop.storage.preview_desc, {
                        count: previewData.total_items,
                        size: formatStorageBytes(previewData.total_bytes_reclaimed),
                      })
                    : t(($) => $.desktop.storage.preview_empty)}
              </AlertDialogDescription>
            </AlertDialogHeader>

            {previewData && previewData.items.length > 0 && (
              <div className="max-h-52 divide-y divide-surface-border overflow-y-auto rounded-lg border border-surface-border bg-muted/20 text-caption">
                {previewData.items.slice(0, 12).map((item) => (
                  <div
                    key={`${item.action}:${item.path}`}
                    className="flex items-center justify-between gap-3 px-3 py-1.5"
                  >
                    <span className="min-w-0 truncate font-mono text-micro text-foreground">
                      {item.path.split(/[\\/]/).slice(-2).join("/")}
                    </span>
                    <span className="shrink-0 text-muted-foreground tabular-nums">
                      {formatStorageBytes(item.bytes_reclaimed)}
                    </span>
                  </div>
                ))}
              </div>
            )}

            <AlertDialogFooter>
              <AlertDialogCancel disabled={cleaning}>
                {t(($) => $.desktop.storage.confirm_cancel)}
              </AlertDialogCancel>
              <AlertDialogAction
                disabled={
                  cleaning || previewLoading || !previewData || previewData.total_items === 0
                }
                onClick={(e) => {
                  e.preventDefault();
                  void handleConfirmSafeGC();
                }}
              >
                {t(($) => $.desktop.storage.confirm_proceed)}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        {/* Delete confirmation dialog (with explicit warning for dirty/unpushed dirs) */}
        <AlertDialog
          open={deleteDialogTargets !== null}
          onOpenChange={(open) => {
            if (!open) setDeleteDialogTargets(null);
          }}
        >
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>
                {t(($) => $.desktop.storage.confirm_delete_title, {
                  count: deleteDialogTargets?.length ?? 0,
                })}
              </AlertDialogTitle>
              <AlertDialogDescription>
                {t(($) => $.desktop.storage.confirm_delete_desc, {
                  count: deleteDialogTargets?.length ?? 0,
                  size: formatStorageBytes(deleteDialogTotalBytes),
                })}
              </AlertDialogDescription>
            </AlertDialogHeader>

            {deleteDialogDirtyCount > 0 && (
              <div className="flex items-start gap-2.5 rounded-lg border border-destructive/40 bg-destructive/5 px-3 py-2.5 text-caption text-destructive">
                <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                <span>
                  {t(($) => $.desktop.storage.confirm_dirty_warning, {
                    count: deleteDialogDirtyCount,
                  })}
                </span>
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
                  void handleConfirmDeleteTargets();
                }}
              >
                {deleteDialogDirtyCount > 0
                  ? t(($) => $.desktop.storage.confirm_force_delete)
                  : t(($) => $.desktop.storage.confirm_proceed)}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </SettingsTab>
    </TooltipProvider>
  );
}
