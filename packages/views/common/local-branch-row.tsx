"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Bot, ChevronRight, Copy } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import type { MergedPullRequestBranch } from "@multica/core/types";
import { useT } from "../i18n";
import {
  mergeLocalBranch,
  type LocalBranchFile,
  type LocalBranchMergeResult,
  type LocalBranchState,
} from "../platform/local-branches";

/**
 * The state a row can show. `unavailable` is not a git answer: the folder the
 * branch lives in is not on this computer, so nothing local knows.
 */
export type LocalBranchRowState = LocalBranchState | "unavailable";

export interface LocalBranchRowBranch {
  branch: string;
  /** Absent when nothing local can be asked — the web app has no filesystem. */
  state?: LocalBranchRowState;
  /** What merging would bring in, against the branch it would land in. */
  files?: LocalBranchFile[];
  files_total?: number;
  additions?: number;
  deletions?: number;
}

// A folder can hold dozens of files in the way; the sentence names a few and the
// count says how many are behind them.
const UNTRACKED_NAMED_MAX = 3;

// Status letters are git's, not ours: anyone reading a diff already knows them.
const FILE_STATUS: Record<string, { letter: string; tone: string }> = {
  added: { letter: "A", tone: "text-success" },
  modified: { letter: "M", tone: "text-muted-foreground" },
  deleted: { letter: "D", tone: "text-destructive" },
  renamed: { letter: "R", tone: "text-muted-foreground" },
  other: { letter: "?", tone: "text-muted-foreground" },
};

/**
 * One delivered branch: its name, what it changes, where it stands, and the two
 * things a member can do about it — copy the merge command, or merge it here.
 *
 * Shared by the project resource row (a folder's branches) and the issue sidebar
 * (one issue's branches), which is why the state arrives as a prop instead of
 * being asked for here: each caller already knows where to look. The wording
 * lives in the `projects` namespace for the same reason — one place to change a
 * merge explanation that reads badly.
 *
 * Layout follows the sidebar's run rows: one line per branch with its state on
 * the right, and on hover-capable surfaces that state gives way in place to the
 * actions. The file list is one click away rather than always open, because a
 * branch can touch fifty files and the state is the thing being scanned for.
 */
export function LocalBranchRow({
  path,
  branch,
  upstream,
  onMerged,
  agentName,
  askingAgent = false,
  onAskAgent,
}: {
  /** The folder holding the branch, as this computer sees it. */
  path: string;
  branch: LocalBranchRowBranch;
  /** The merged PR that already carried this branch upstream, when one exists. */
  upstream?: MergedPullRequestBranch;
  onMerged: () => void;
  /** Who could resolve a merge this computer cannot finish, when anyone can. */
  agentName?: string;
  askingAgent?: boolean;
  onAskAgent?: () => void;
}) {
  const { t } = useT("projects");
  const [open, setOpen] = useState(false);
  const [merging, setMerging] = useState(false);
  const [failure, setFailure] = useState<LocalBranchMergeResult | null>(null);

  const files = branch.files ?? [];
  const fileCount = branch.files_total ?? files.length;
  const additions = branch.additions ?? 0;
  const deletions = branch.deletions ?? 0;
  const mergeable = branch.state === "pending";

  const copyMerge = async () => {
    // Enough to do it by hand; the button is the fast path, not the only one.
    if (await copyText(`git merge ${branch.branch}`)) {
      toast.success(t(($) => $.resources.branches_merge_copied));
    }
  };

  const merge = async () => {
    if (merging) return;
    setMerging(true);
    setFailure(null);
    try {
      const result = await mergeLocalBranch(path, branch.branch);
      if (result.ok) {
        onMerged();
        if (result.reason === "merged_stash_conflict") {
          // The branch is in, so this is not a failure — but the member's own
          // edits are sitting in a conflict now, and a row that simply vanished
          // would never say so.
          toast.warning(t(($) => $.resources.branches_merged_edits_conflict), {
            description: result.message,
          });
        } else if (result.reason === "merged_cleaned_untracked") {
          // The folder already held these files untracked, byte for byte what the
          // branch brings; they were removed so the merge could land, and the
          // content is now tracked. Say so rather than reporting a plain merge.
          toast.info(t(($) => $.resources.branches_merged_cleaned), {
            description: result.message,
          });
        } else if (result.reason === "already_merged") {
          toast.success(t(($) => $.resources.branches_merged_already));
        } else {
          toast.success(t(($) => $.resources.branches_merged, { branch: branch.branch }));
        }
        return;
      }
      setFailure(result);
    } finally {
      setMerging(false);
    }
  };

  return (
    <div className="group/branch-row flex flex-col gap-0.5 rounded-md px-2 py-1.5 transition-colors hover:bg-accent/50">
      <div className="flex min-h-5 items-center gap-1.5">
        <button
          type="button"
          aria-expanded={open}
          aria-label={
            fileCount > 0
              ? t(($) => $.resources.branches_files_toggle, { count: fileCount })
              : undefined
          }
          disabled={fileCount === 0}
          onClick={() => setOpen((value) => !value)}
          className="flex size-4 shrink-0 items-center justify-center rounded-sm text-faint-foreground focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:invisible"
        >
          <ChevronRight
            aria-hidden="true"
            className={cn("size-3 transition-transform motion-reduce:transition-none", open && "rotate-90")}
          />
        </button>
        {fileCount > 0 ? (
          <button
            type="button"
            onClick={() => setOpen((value) => !value)}
            title={branch.branch}
            className="min-w-0 flex-1 truncate text-left font-mono text-caption focus-visible:outline-2 focus-visible:outline-ring"
          >
            {branch.branch}
          </button>
        ) : (
          // Nothing to disclose, so the name is not a button: a control that
          // does nothing is worse than plain text.
          <span title={branch.branch} className="min-w-0 flex-1 truncate font-mono text-caption">
            {branch.branch}
          </span>
        )}
        {merging ? (
          <span className="flex h-5 shrink-0 items-center gap-1 text-micro text-muted-foreground">
            <Spinner className="size-3" aria-hidden="true" />
            {t(($) => $.resources.branches_merging)}
          </span>
        ) : (
          <>
            {/* The state keeps the right column while the row is at rest. */}
            <span
              className={cn(
                "flex h-5 shrink-0 items-center whitespace-nowrap text-micro",
                "[@media(hover:hover)]:group-hover/branch-row:hidden",
                branch.state === "pending" ? "text-warning" : "text-muted-foreground",
              )}
            >
              {branch.state === "pending"
                ? t(($) => $.resources.branches_state_pending)
                : branch.state === "unknown"
                  ? t(($) => $.resources.branches_state_unknown)
                  : branch.state === "unavailable"
                    ? t(($) => $.resources.branches_state_elsewhere)
                    : branch.state === "missing"
                      ? t(($) => $.resources.branches_state_missing)
                      : null}
            </span>
            {/* …and gives way in place to the actions on hover. Touch keeps them. */}
            <div className="flex h-5 shrink-0 items-center gap-0.5 [@media(hover:hover)]:hidden [@media(hover:hover)]:group-hover/branch-row:flex">
              <IconButton
                label={t(($) => $.resources.branches_copy_merge, { branch: branch.branch })}
                size="icon-xs"
                className="text-muted-foreground"
                onClick={() => void copyMerge()}
              >
                <Copy />
              </IconButton>
              {mergeable && (
                <Button size="xs" variant="secondary" onClick={() => void merge()}>
                  {t(($) => $.resources.branches_merge)}
                </Button>
              )}
            </div>
          </>
        )}
      </div>

      {fileCount > 0 && (
        <div className="pl-[22px] text-micro text-muted-foreground">
          {t(($) => $.resources.branches_files_summary, {
            count: fileCount,
            added: additions,
            removed: deletions,
          })}
        </div>
      )}

      {upstream && branch.state !== "merged" && (
        <div className="pl-[22px] text-micro">
          {upstream.html_url ? (
            <a
              href={upstream.html_url}
              target="_blank"
              rel="noreferrer noopener"
              title={upstream.title}
              className="text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
            >
              {t(($) => $.resources.branches_upstream_merged, { number: upstream.number })}
            </a>
          ) : (
            // A mirrored PR without a URL still says the work landed upstream; a
            // link to nowhere would look broken instead.
            <span className="text-muted-foreground">
              {t(($) => $.resources.branches_upstream_merged, { number: upstream.number })}
            </span>
          )}
        </div>
      )}

      {open && files.length > 0 && (
        <ul className="mt-1 flex max-h-44 flex-col gap-0.5 overflow-y-auto pl-[22px]">
          {files.map((file) => {
            const status = FILE_STATUS[file.status] ?? FILE_STATUS.other!;
            return (
              <li key={file.path} className="flex min-w-0 items-center gap-1.5 text-micro">
                <span
                  aria-hidden="true"
                  className={cn("w-2.5 shrink-0 font-mono font-medium", status.tone)}
                >
                  {status.letter}
                </span>
                <span className="min-w-0 flex-1 truncate font-mono text-muted-foreground" title={file.path}>
                  {file.path}
                </span>
              </li>
            );
          })}
        </ul>
      )}

      {failure && (
        <div className="flex flex-col gap-1 pl-[22px]">
          <BranchMergeFailure result={failure} />
          {/* Git could not finish this one. Whoever is assigned can: the work is
              ordinary conflict resolution, and it happens in their own run. */}
          {onAskAgent && agentName && (
            <Button
              size="xs"
              variant="ghost"
              onClick={onAskAgent}
              disabled={askingAgent}
              aria-busy={askingAgent || undefined}
              className="-ml-1.5 h-6 justify-start self-start px-1.5 text-micro text-muted-foreground hover:text-foreground"
            >
              {askingAgent ? (
                <Spinner className="size-3" aria-hidden="true" />
              ) : (
                <Bot aria-hidden="true" className="size-3" />
              )}
              {t(($) => $.resources.branches_ask_agent, { name: agentName })}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

/**
 * Why a merge did not happen, in words the member can act on, with git's own
 * lines under it when they add something the sentence cannot.
 */
function BranchMergeFailure({ result }: { result: LocalBranchMergeResult }) {
  const { t } = useT("projects");
  const text = (() => {
    switch (result.reason) {
      case "detached_head":
        return t(($) => $.resources.branches_merge_failed_detached);
      case "conflict":
        return t(($) => $.resources.branches_merge_failed_conflict);
      case "untracked_conflict": {
        // `paths` is the complete list; `message` is the capped one, kept for a
        // result that predates it.
        const named = ("paths" in result ? (result.paths ?? []) : []).slice(0, UNTRACKED_NAMED_MAX);
        return t(($) => $.resources.branches_merge_failed_untracked, {
          files: named.length > 0 ? named.join(", ") : (result.message ?? ""),
        });
      }
      case "branch_missing":
        return t(($) => $.resources.branches_merge_failed_missing);
      case "busy":
        return t(($) => $.resources.branches_merge_failed_busy);
      case "rollback_failed":
        return t(($) => $.resources.branches_merge_failed_rollback);
      case "path_unavailable":
        return t(($) => $.resources.branches_merge_failed_path);
      default:
        return result.message || t(($) => $.resources.branches_merge_failed_unknown);
    }
  })();
  const untrackedPaths = "paths" in result ? (result.paths ?? []) : [];
  const hiddenUntracked =
    result.reason === "untracked_conflict"
      ? Math.max(0, untrackedPaths.length - UNTRACKED_NAMED_MAX)
      : 0;
  // Only these two carry detail the sentence cannot: which files conflicted, or
  // where the folder ended up. The others already name what stands in the way.
  const detail =
    (result.reason === "conflict" || result.reason === "rollback_failed") && result.message
      ? result.message
      : null;
  return (
    <div className="flex flex-col gap-0.5">
      <p role="alert" className="text-micro text-destructive">
        {text}
      </p>
      {hiddenUntracked > 0 && (
        <p className="text-micro text-muted-foreground">
          {t(($) => $.resources.branches_merge_failed_untracked_more, { count: hiddenUntracked })}
        </p>
      )}
      {detail && detail !== text && (
        <pre className="max-h-24 overflow-y-auto whitespace-pre-wrap break-words font-mono text-micro text-muted-foreground">
          {detail}
        </pre>
      )}
    </div>
  );
}
