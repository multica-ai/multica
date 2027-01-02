"use client";

import { useMemo, useRef, useState } from "react";
import {
  getCommitDiffs,
  type CommitDiff,
} from "@multica/core/chat/commit-diff";
import { useTaskMessages } from "@multica/core/chat/queries";
import type { AgentTask, TaskMessagePayload } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@multica/ui/components/ui/dialog";
import { FilePen } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { DiffDetailSurface } from "../task-transcript/detail-surfaces";
import { parseUnifiedDiff } from "../task-transcript/trace-event-presenter";

export function TaskCommitChanges({ task }: { task: Pick<AgentTask, "id" | "completed_at"> }) {
  const [open, setOpen] = useState(false);
  const { data, isPending, isError, refetch } = useTaskMessages(
    task,
    false,
    open,
  );
  const diffs = useMemo(() => getCommitDiffs(data ?? []), [data]);
  return (
    <ChangesDialog
      open={open}
      onOpenChange={setOpen}
      diffs={diffs}
      pending={isPending}
      error={isError}
      retry={() => void refetch()}
    />
  );
}

export function CommitChanges({
  messages,
}: {
  messages: readonly TaskMessagePayload[];
}) {
  const [open, setOpen] = useState(false);
  const diffs = useMemo(() => getCommitDiffs(messages), [messages]);
  return <ChangesDialog open={open} onOpenChange={setOpen} diffs={diffs} />;
}

function ChangesDialog({
  open,
  onOpenChange,
  diffs,
  pending = false,
  error = false,
  retry,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  diffs: CommitDiff[];
  pending?: boolean;
  error?: boolean;
  retry?: () => void;
}) {
  const { t } = useT("chat");
  const groups = useMemo(() => groupComparisons(diffs), [diffs]);
  const fileCount = groups.reduce((sum, group) => sum + group.paths.size, 0);
  const filePreview = groups.length === 1 ? [...groups[0]!.paths].slice(0, 2).join(", ") : "";
  const repositoriesOmitted = diffs.some((diff) => diff.repositories_omitted);
  const incomplete = diffs.some((diff) =>
    diff.repositories_omitted || diff.truncated || (diff.unavailable && diff.scope_error !== "new") ||
    diff.changes.some((change) => change.truncated || change.unavailable),
  );
  // Keep capture warnings accessible even if no file could be recorded.
  const hasNew = diffs.some((diff) => diff.scope_error === "new");
  if (!open && !fileCount && !incomplete && !hasNew && !diffs.some((diff) => diff.branch_changed)) return null;
  const summary = [
    groups.length > 1 && t(($) => $.commit_changes.repositories, { total: groups.length }),
    incomplete ? t(($) => $.commit_changes.incomplete_record)
      : fileCount > 0 && t(($) => $.commit_changes.recorded_files, { count: fileCount }),
    hasNew && t(($) => $.commit_changes.new_repository),
  ].filter(Boolean).join(" · ");
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <div className="my-2 flex min-w-0 items-center gap-2">
        <DialogTrigger render={<Button variant="outline" size="sm" className="max-w-full" />}>
          <FilePen />
          <span className="min-w-0 truncate">
            {t(($) => $.commit_changes.heading)}
            {summary && ` · ${summary}`}
          </span>
        </DialogTrigger>
        {filePreview && (
          <span className="hidden min-w-0 truncate font-mono text-caption text-muted-foreground sm:block" title={filePreview}>
            {filePreview}
          </span>
        )}
      </div>
      <DialogContent className="flex h-[85%] w-[94%] max-w-[1100px] flex-col gap-0 overflow-hidden p-0 sm:max-w-[1100px]">
        <DialogHeader className="shrink-0 border-b px-5 py-3 pr-12">
          <DialogTitle>{t(($) => $.commit_changes.heading)}</DialogTitle>
        </DialogHeader>
        {repositoriesOmitted && (
          <p role="status" className="shrink-0 border-b px-5 py-2 text-caption text-muted-foreground">
            {t(($) => $.commit_changes.repositories_omitted)}
          </p>
        )}
        {error && (
          <div role="alert" className="shrink-0 p-5">
            <Button variant="outline" onClick={retry}>
              {t(($) => $.commit_changes.retry)}
            </Button>
          </div>
        )}
        {pending ? (
          <p role="status" className="p-5 text-body text-muted-foreground">
            {t(($) => $.commit_changes.loading)}
          </p>
        ) : groups.length > 0 ? (
          <ChangesViewer groups={groups} />
        ) : !error && !repositoriesOmitted ? (
          <p className="p-5 text-body text-muted-foreground">
            {t(($) => $.commit_changes.empty)}
          </p>
        ) : null}
      </DialogContent>
    </Dialog>
  );
}

const comparisonOrder = { worktree: 0, commits: 1, draft: 2 };

function hasRecordedFiles(diff: CommitDiff) {
  return !diff.unavailable && diff.changes.length > 0;
}

function isRecordedPatch(change: CommitDiff["changes"][number]) {
  return !change.truncated && !change.unavailable && !!change.diff;
}

function hasRecordedPatch(diff: CommitDiff) {
  return !diff.unavailable && diff.changes.some(isRecordedPatch);
}

function groupComparisons(diffs: CommitDiff[]) {
  const byId = new Map<string, CommitDiff[]>();
  for (const diff of diffs) {
    if (diff.scope_error === "limit") continue;
    const group = byId.get(diff.repository_id) ?? [];
    group.push(diff);
    byId.set(diff.repository_id, group);
  }
  return [...byId.entries()].map(([id, comparisons]) => {
    comparisons.sort((a, b) => comparisonOrder[a.kind] - comparisonOrder[b.kind]);
    const preferred = comparisons.find(hasRecordedPatch) ?? comparisons.find(hasRecordedFiles) ?? comparisons[0]!;
    const paths = new Set(comparisons.flatMap((diff) => diff.changes.map((change) => change.path)));
    return { id, comparisons, preferred, paths };
  }).filter(({ comparisons, paths }) => paths.size || comparisons.some((diff) =>
    diff.unavailable || diff.truncated || diff.branch_changed || diff.repositories_omitted,
  )).sort((a, b) => Number(!a.paths.size) - Number(!b.paths.size));
}

function ChangesViewer({ groups }: { groups: ReturnType<typeof groupComparisons> }) {
  const { t } = useT("chat");
  const [selection, setSelection] = useState<{
    repository?: string;
    kind?: CommitDiff["kind"];
    path?: string;
  }>({});
  const comparisonButtons = useRef<Partial<Record<CommitDiff["kind"], HTMLButtonElement | null>>>({});
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const current = groups.find((group) => group.id === selection.repository)
    ?? groups.find((group) => hasRecordedPatch(group.preferred)) ?? groups[0]!;
  const { id: repositoryId, comparisons, preferred } = current;
  const diff = comparisons.find((candidate) => candidate.kind === selection.kind) ?? preferred;
  const unavailableComparisons = diff.unavailable
    ? []
    : comparisons.filter((comparison) => comparison.unavailable);
  const file =
    diff.changes.find((change) => change.path === selection.path) ??
    diff.changes.find(isRecordedPatch) ?? diff.changes[0];
  const lines = useMemo(
    () => (file?.diff ? parseUnifiedDiff(file.diff) : []),
    [file?.diff],
  );
  const label = {
    worktree: t(($) => $.commit_changes.worktree),
    commits: t(($) => $.commit_changes.commits),
    draft: t(($) => $.commit_changes.draft),
  };
  const unavailableLabel = {
    worktree: t(($) => $.commit_changes.worktree_unavailable),
    commits: t(($) => $.commit_changes.commits_unavailable),
    draft: t(($) => $.commit_changes.draft_unavailable),
  };
  const commitRange = diff.kind === "commits" && diff.base && diff.head
    ? `${diff.base.slice(0, 8)} → ${diff.head.slice(0, 8)}`
    : null;

  return (
    <div className="flex min-h-0 flex-1 flex-col sm:flex-row">
      <nav aria-label={t(($) => $.commit_changes.files)}
        hidden={groups.length === 1 && !file}
        className="max-h-44 shrink-0 overflow-auto border-b sm:max-h-none sm:w-64 sm:border-r sm:border-b-0">
        {groups.map(({ id, preferred, comparisons }) => {
          const active = id === repositoryId;
          const visible = active ? diff : preferred;
          const warning = comparisons.some((item) =>
            item.truncated || item.unavailable || item.branch_changed ||
            item.changes.some((change) => change.truncated || change.unavailable),
          );
          return (
            <div key={id} role="group" aria-label={visible.repository}>
              {groups.length > 1 && (
                <button type="button" aria-label={visible.repository}
                  aria-expanded={visible.changes.length ? !collapsed[id] : undefined}
                  className={cn("flex w-full items-center gap-2 border-b px-3 py-2 text-left text-caption hover:bg-muted", active && "bg-muted font-medium")}
                  onClick={() => {
                    if (visible.changes.length) setCollapsed({ ...collapsed, [id]: !collapsed[id] });
                    else setSelection({ repository: id });
                  }}>
                  {visible.changes.length > 0 && <span aria-hidden>{collapsed[id] ? "▸" : "▾"}</span>}
                  <span className="min-w-0 flex-1 truncate" title={visible.repository}>{visible.repository}</span>
                  {visible.scope_error === "new" ? t(($) => $.commit_changes.new_repository) : (
                    <>
                      {warning && <span title={t(($) => $.commit_changes.incomplete_record)}>⚠</span>}
                      {visible.changes.length || null}
                    </>
                  )}
                </button>
              )}
              {(!collapsed[id] || groups.length === 1) && visible.changes.map((change) => {
                const selected = active && change.path === file?.path;
                return (
                  <button key={change.path} type="button" aria-label={change.path}
                    aria-current={selected ? "true" : undefined}
                    className={cn("flex w-full gap-2 px-4 py-3 text-left text-caption hover:bg-muted", selected && "bg-muted font-medium")}
                    onClick={() => setSelection({ repository: id, kind: visible.kind, path: change.path })}>
                    <span className={change.kind === "add" ? "text-success" : change.kind === "delete" ? "text-destructive" : "text-muted-foreground"}>
                      {change.kind === "add" ? "A" : change.kind === "delete" ? "D" : "M"}
                    </span>
                    <span className="break-all">{change.path}</span>
                  </button>
                );
              })}
            </div>
          );
        })}
      </nav>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-auto">
        <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b px-5 py-2 text-caption">
          <span className="font-mono break-all">{diff.repository}</span>
          {comparisons.length > 1 ? (
            <div className="flex flex-wrap gap-1">
              {comparisons.map((comparison) => (
                <Button
                  key={comparison.kind}
                  ref={(button) => {
                    comparisonButtons.current[comparison.kind] = button;
                  }}
                  size="xs"
                  variant={comparison.kind === diff.kind ? "secondary" : "ghost"}
                  aria-pressed={comparison.kind === diff.kind}
                  onClick={() => setSelection({ repository: repositoryId, kind: comparison.kind })}
                >
                  {label[comparison.kind]}
                </Button>
              ))}
            </div>
          ) : (
            <span>{label[diff.kind]}</span>
          )}
          {commitRange && <span className="font-mono text-muted-foreground">{commitRange}</span>}
        </div>
        {unavailableComparisons.length > 0 && (
          <div className="flex shrink-0 flex-wrap gap-x-4 border-b px-5 py-1">
            {unavailableComparisons.map((comparison) => (
              <Button
                key={comparison.kind}
                size="xs"
                variant="link"
                className="h-auto min-w-0 px-0 py-1 whitespace-normal text-left underline underline-offset-2"
                onClick={() => {
                  comparisonButtons.current[comparison.kind]?.focus();
                  setSelection({ repository: repositoryId, kind: comparison.kind });
                }}
              >
                {unavailableLabel[comparison.kind]}
              </Button>
            ))}
          </div>
        )}
        {diff.branch_changed && (
          <p role="status" className="shrink-0 border-b px-5 py-2 text-caption text-muted-foreground">
            {t(($) => $.commit_changes.branch_changed)}
          </p>
        )}
        {diff.unavailable ? (
          <p role="status" className="p-5 text-body text-muted-foreground">
            {diff.scope_error === "mount" ? t(($) => $.commit_changes.scan_failed)
              : diff.scope_error === "new" ? t(($) => $.commit_changes.no_baseline)
              : diff.scope_error === "repository" ? t(($) => $.commit_changes.repository_missing)
              : unavailableLabel[diff.kind]}
          </p>
        ) : (
          <>
            {diff.truncated && (
              <p role="status" className="border-b px-5 py-2 text-caption text-muted-foreground">
                {t(($) => $.commit_changes.incomplete)}
              </p>
            )}
            {diff.changes.length === 0 && !diff.truncated && (
              <p className="p-5 text-body text-muted-foreground">
                {diff.kind === "worktree"
                  ? t(($) => $.commit_changes.worktree_unchanged)
                  : t(($) => $.commit_changes.comparison_unchanged)}
              </p>
            )}
            {file && (
              <div className="min-w-0 flex-1 overflow-auto">
                <div className="border-b px-4 py-3 font-mono text-caption break-all">{file.path}</div>
                {file.truncated || file.unavailable ? (
                  <p className="p-4 text-body text-muted-foreground">
                    {t(($) => $.commit_changes.unavailable)}
                  </p>
                ) : lines.length > 0 ? (
                  <DiffDetailSurface key={JSON.stringify([repositoryId, diff.kind, file.path])} path={file.path} lines={lines} collapsible={false} />
                ) : (
                  <p className="p-4 text-body text-muted-foreground">
                    {t(($) => $.commit_changes.no_text)}
                  </p>
                )}
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
