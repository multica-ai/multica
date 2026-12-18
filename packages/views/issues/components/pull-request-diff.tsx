"use client";

import { useEffect, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { useVirtualizer } from "@tanstack/react-virtual";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { githubKeys, pullRequestDiffOptions } from "@multica/core/github";
import { useWorkspaceId } from "@multica/core/hooks";
import { isImeComposing } from "@multica/core/utils";
import type { GitHubDiffFile, GitHubPullRequest } from "@multica/core/types";
import {
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  Copy,
  ExternalLink,
  RefreshCw,
} from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { DialogDescription, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { SegmentedToggle } from "../../common/segmented-toggle";
import { useT } from "../../i18n";
import { parsePatch, patchRows, type PatchLine } from "./pull-request-patch";
import "../../editor/styles/code.css";

type Mode = "unified" | "split";

function Counts({ additions = 0, deletions = 0 }: { additions?: number; deletions?: number }) {
  return (
    <span className="inline-flex shrink-0 gap-1 font-mono text-caption tabular-nums">
      <span className="text-success">+{additions}</span>
      <span className="text-destructive">−{deletions}</span>
    </span>
  );
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const { t } = useT("issues");
  return (
    <IconButton
      size="icon-xs"
      label={label}
      onClick={() =>
        void copyText(text).then((ok) => {
          if (ok) toast.success(t(($) => $.pr_diff.copied));
          else toast.error(t(($) => $.pr_diff.copy_failed));
        })
      }
    >
      <Copy />
    </IconButton>
  );
}

export default function PullRequestDiff({
  issueId,
  pr,
  headSha,
  verdict,
}: {
  issueId: string;
  pr: GitHubPullRequest;
  headSha: string;
  verdict: ReactNode;
}) {
  const { t } = useT("issues");
  const client = useQueryClient();
  const options = pullRequestDiffOptions(useWorkspaceId(), issueId, pr.id, headSha);
  const query = useInfiniteQuery(options);
  const pages = query.data?.pages;
  const source = pages?.[0];
  const [filter, setFilter] = useState("");
  const [path, setPath] = useState("");
  const [mode, setMode] = useState<Mode>("unified");
  const files = useMemo(() => {
    const term = filter.trim().toLowerCase();
    return (
      pages
        ?.flatMap((page) => page.files)
        .filter(
          (file) =>
            file.filename.toLowerCase().includes(term) ||
            file.previous_filename?.toLowerCase().includes(term),
        ) ?? []
    );
  }, [pages, filter]);
  const index = Math.max(
    0,
    files.findIndex((file) => file.filename === path),
  );
  const file = files[index];
  const list = useRef<HTMLDivElement>(null);
  const virtual = useVirtualizer({
    count: files.length,
    getScrollElement: () => list.current,
    estimateSize: () => 48,
    overscan: 6,
  });
  const select = (next: number) => {
    if (!files[next]) return;
    setPath(files[next].filename);
    virtual.scrollToIndex(next, { align: "auto" });
  };
  const title = `${pr.repo_owner}/${pr.repo_name}#${pr.number} · ${pr.title}`;
  const totals = t(($) => $.detail.pull_request_card_files_count, { count: pr.changed_files ?? 0 });
  const refs =
    source &&
    `${source.base_ref} (${source.base_sha.slice(0, 7)}) ← ${source.head_ref} (${headSha.slice(0, 7)})`;
  const summary = [title, refs, `${totals} +${pr.additions ?? 0} −${pr.deletions ?? 0}`, pr.html_url]
    .filter(Boolean)
    .join("\n");
  const status = query.error instanceof ApiError ? query.error.status : null;
  const error =
    status === 403
      ? t(($) => $.pr_diff.denied)
      : status === 409
        ? t(($) => $.pr_diff.stale)
        : t(($) => $.pr_diff.failed);
  const refresh = () => {
    void client.invalidateQueries({ queryKey: githubKeys.pullRequests(issueId) });
    void client.resetQueries({ queryKey: options.queryKey });
  };

  return (
    <div
      className="flex min-h-0 flex-1 flex-col"
      onKeyDown={(event) => {
        if (event.target instanceof HTMLInputElement || event.ctrlKey || event.metaKey || event.altKey)
          return;
        if (event.key === "j" || event.key === "k") {
          event.preventDefault();
          select(index + (event.key === "j" ? 1 : -1));
        }
      }}
    >
      <header className="flex flex-wrap items-center gap-3 border-b py-3 ps-4 pe-12">
        <div className="min-w-0 flex-1">
          <DialogTitle className="truncate text-title-sm" title={title}>
            {title}
          </DialogTitle>
          <DialogDescription className="mt-1 flex items-center gap-2 text-caption">
            <span className="shrink-0">{totals}</span>
            <Counts additions={pr.additions} deletions={pr.deletions} />
            <span className="truncate font-mono" title={refs}>
              {refs}
            </span>
          </DialogDescription>
        </div>
        {verdict}
        <div className="flex items-center gap-1">
          <CopyButton label={t(($) => $.pr_diff.copy_summary)} text={summary} />
          <IconButton label={t(($) => $.pr_diff.refresh)} onClick={refresh} disabled={query.isFetching}>
            <RefreshCw />
          </IconButton>
          <a
            className={buttonVariants({ variant: "outline", size: "sm" })}
            href={pr.html_url}
            target="_blank"
            rel="noopener noreferrer"
          >
            {t(($) => $.pr_diff.github)} <ExternalLink />
          </a>
        </div>
      </header>
      {query.isPending || query.isError ? (
        <p className="m-auto px-4 text-body text-muted-foreground" role="status">
          {query.isPending ? t(($) => $.pr_diff.loading) : error}
        </p>
      ) : (
        <div className="flex min-h-0 flex-1 flex-col sm:flex-row">
          <aside className="flex h-44 shrink-0 flex-col border-b sm:h-auto sm:w-64 sm:border-e sm:border-b-0 lg:w-80">
            <div className="flex h-12 shrink-0 items-center gap-1 border-b px-2">
              <Input
                type="search"
                aria-label={t(($) => $.pr_diff.filter)}
                placeholder={t(($) => $.pr_diff.filter)}
                value={filter}
                onChange={(e) => {
                  setFilter(e.target.value);
                  list.current?.scrollTo(0, 0);
                }}
              />
              <IconButton
                label={t(($) => $.pr_diff.previous_file)}
                shortcut={<kbd>K</kbd>}
                disabled={!index}
                onClick={() => select(index - 1)}
              >
                <ChevronLeft />
              </IconButton>
              <IconButton
                label={t(($) => $.pr_diff.next_file)}
                shortcut={<kbd>J</kbd>}
                disabled={index + 1 >= files.length}
                onClick={() => select(index + 1)}
              >
                <ChevronRight />
              </IconButton>
            </div>
            <div
              ref={list}
              className="min-h-0 flex-1 overflow-auto"
              aria-label={t(($) => $.pr_diff.files)}
              role="group"
            >
              <div className="relative" style={{ height: virtual.getTotalSize() }}>
                {virtual.getVirtualItems().map((item) => {
                  const entry = files[item.index]!;
                  const label =
                    entry.status === "added"
                      ? t(($) => $.pr_diff.added)
                      : entry.status === "removed"
                        ? t(($) => $.pr_diff.deleted)
                        : entry.status === "renamed"
                          ? t(($) => $.pr_diff.renamed)
                          : t(($) => $.pr_diff.modified);
                  return (
                    <button
                      key={entry.filename}
                      type="button"
                      title={entry.filename}
                      aria-pressed={item.index === index}
                      onClick={() => select(item.index)}
                      className="absolute inset-x-0 top-0 flex h-12 flex-col justify-center gap-0.5 border-b px-3 text-start transition-colors hover:bg-accent/50 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring aria-pressed:bg-surface-selected"
                      style={{ transform: `translateY(${item.start}px)` }}
                    >
                      <span className="w-full truncate text-label font-medium">{entry.filename}</span>
                      <span className="flex w-full justify-between text-caption text-muted-foreground">
                        {label} <Counts additions={entry.additions} deletions={entry.deletions} />
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>
            {query.hasNextPage && (
              <Button
                variant="ghost"
                size="sm"
                disabled={query.isFetchingNextPage}
                onClick={() => void query.fetchNextPage()}
              >
                {query.isFetchingNextPage ? t(($) => $.pr_diff.loading) : t(($) => $.pr_diff.load_more)}
              </Button>
            )}
            {pages?.at(-1)?.truncated && (
              <p className="p-3 text-caption text-muted-foreground">{t(($) => $.pr_diff.limit)}</p>
            )}
          </aside>
          {file ? (
            <PatchView key={file.filename} file={file} mode={mode} setMode={setMode} />
          ) : (
            <p className="m-auto text-muted-foreground">
              {filter ? t(($) => $.pr_diff.no_matches) : t(($) => $.pr_diff.empty)}
            </p>
          )}
        </div>
      )}
    </div>
  );
}

function PatchView({
  file,
  mode,
  setMode,
}: {
  file: GitHubDiffFile;
  mode: Mode;
  setMode: (mode: Mode) => void;
}) {
  const { t } = useT("issues");
  const [context, setContext] = useState(true);
  const [search, setSearch] = useState("");
  const [match, setMatch] = useState(0);
  const split = mode === "split";
  const lines = useMemo(() => parsePatch(file.patch ?? "", file.filename), [file]);
  const rows = useMemo(() => patchRows(lines, split, context), [lines, split, context]);
  const matches = useMemo(() => {
    const term = search.toLowerCase();
    return term
      ? rows.flatMap((row, i) =>
          [row.left, row.right].some((line) => line?.content.toLowerCase().includes(term)) ? [i] : [],
        )
      : [];
  }, [search, rows]);
  const scroll = useRef<HTMLDivElement>(null);
  const virtual = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scroll.current,
    estimateSize: () => 24,
    overscan: 12,
  });
  const activeMatch = matches[match] ?? matches[0];
  useEffect(() => {
    if (activeMatch !== undefined) virtual.scrollToIndex(activeMatch, { align: "center" });
  }, [activeMatch, virtual]);
  // A shared width keeps split columns aligned as virtual rows scroll in.
  const width = useMemo(() => {
    const columns = lines.reduce(
      (max, line) => Math.max(max, line.content.replaceAll("\t", "        ").length),
      0,
    );
    return split ? `calc(${2 * columns}ch + 10rem)` : `calc(${columns}ch + 8rem)`;
  }, [lines, split]);
  const jump = (step: number) => {
    const start = Math.floor((scroll.current?.scrollTop ?? 0) / 24);
    const next =
      step > 0
        ? rows.findIndex((row, i) => i > start && row.hunk)
        : rows.findLastIndex((row, i) => i < start && row.hunk);
    if (next >= 0) virtual.scrollToIndex(next, { align: "start" });
  };
  const find = (event: KeyboardEvent<HTMLInputElement>) => {
    if (isImeComposing(event)) return;
    if (event.key !== "Enter" || !matches.length) return;
    const next = (match + (event.shiftKey ? -1 : 1) + matches.length) % matches.length;
    setMatch(next);
  };
  const filename = file.previous_filename ? `${file.previous_filename} → ${file.filename}` : file.filename;

  return (
    <section
      className="flex min-h-0 min-w-0 flex-1 flex-col animate-inbox-enter-fade"
      onKeyDown={(e) => {
        if (e.target instanceof HTMLInputElement || e.metaKey || e.ctrlKey || e.altKey) return;
        if (e.key === "[" || e.key === "]") jump(e.key === "[" ? -1 : 1);
      }}
    >
      <div className="flex h-12 shrink-0 items-center gap-2 border-b px-3">
        <span className="min-w-0 flex-1 truncate font-mono text-label" title={filename}>
          {filename}
        </span>
        <CopyButton label={t(($) => $.pr_diff.copy_path)} text={file.filename} />
        <Counts additions={file.additions} deletions={file.deletions} />
        <SegmentedToggle<Mode>
          value={mode}
          onChange={(next) => {
            setMode(next);
            setMatch(0);
          }}
          options={[
            ["unified", t(($) => $.pr_diff.unified)],
            ["split", t(($) => $.pr_diff.split)],
          ]}
        />
      </div>
      {rows.length === 0 ? (
        <p role="status" className="m-auto p-4 text-muted-foreground">
          {t(($) => $.pr_diff.unavailable)}
        </p>
      ) : (
        <>
          <div className="flex items-center gap-1 border-b px-3 py-1.5">
            <Input
              className="max-w-60"
              type="search"
              placeholder={t(($) => $.pr_diff.search)}
              aria-label={t(($) => $.pr_diff.search)}
              value={search}
              onKeyDown={find}
              onChange={(e) => {
                setSearch(e.target.value);
                setMatch(0);
              }}
            />
            <span className="me-auto text-caption text-muted-foreground" role="status">
              {search && (matches.length ? `${match + 1}/${matches.length}` : t(($) => $.pr_diff.no_matches))}
            </span>
            <Button
              variant="ghost"
              size="xs"
              onClick={() => {
                setContext(!context);
                setMatch(0);
              }}
            >
              {context ? t(($) => $.pr_diff.collapse) : t(($) => $.pr_diff.expand)}
            </Button>
            <IconButton
              label={t(($) => $.pr_diff.previous_hunk)}
              shortcut={<kbd>[</kbd>}
              onClick={() => jump(-1)}
            >
              <ChevronUp />
            </IconButton>
            <IconButton label={t(($) => $.pr_diff.next_hunk)} shortcut={<kbd>]</kbd>} onClick={() => jump(1)}>
              <ChevronDown />
            </IconButton>
          </div>
          <div
            ref={scroll}
            className="transcript-code min-h-0 flex-1 overflow-auto font-mono text-caption"
            dir="ltr"
          >
            <div className="relative min-w-full" style={{ height: virtual.getTotalSize(), width }}>
              {virtual.getVirtualItems().map((item) => {
                const row = rows[item.index]!;
                return (
                  <div
                    key={item.key}
                    className={cn(
                      "absolute inset-x-0 top-0 flex h-6 items-stretch",
                      activeMatch === item.index && "ring-2 ring-inset ring-warning",
                    )}
                    style={{ transform: `translateY(${item.start}px)` }}
                  >
                    {row.hunk ? (
                      <div className="flex w-full items-center gap-2 bg-muted px-3 text-muted-foreground">
                        <span className="truncate">{row.hunk.header}</span>
                        <CopyButton label={t(($) => $.pr_diff.copy_hunk)} text={row.hunk.text} />
                      </div>
                    ) : (
                      <>
                        <Line line={row.left} side={split ? "left" : "both"} />
                        {split && <Line line={row.right} side="right" />}
                      </>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        </>
      )}
    </section>
  );
}

function Line({ line, side }: { line?: PatchLine; side: "both" | "left" | "right" }) {
  return (
    <div
      className={cn(
        "flex min-w-0 flex-1 items-center whitespace-pre",
        side === "right" && "border-s",
        line?.kind === "add" && "bg-success/10",
        line?.kind === "del" && "bg-destructive/10",
        !line && "bg-muted/50",
      )}
    >
      {side !== "right" && (
        <span className="w-12 shrink-0 pe-2 text-right text-muted-foreground select-none">
          {line?.oldLine}
        </span>
      )}
      {side !== "left" && (
        <span className="w-12 shrink-0 pe-2 text-right text-muted-foreground select-none">
          {line?.newLine}
        </span>
      )}
      <span className="w-5 shrink-0 text-center select-none">
        {line?.kind === "add" ? "+" : line?.kind === "del" ? "−" : ""}
      </span>
      {line?.html ? <span dangerouslySetInnerHTML={{ __html: line.html }} /> : line?.content}
    </div>
  );
}
