"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import type { WorkspacePullRequest } from "@multica/core/api/schemas";
import { useReducedMotion } from "@multica/core/appearance";
import { workspacePullRequestsOptions } from "@multica/core/github";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import { CheckCircle2, Clock, GitPullRequest, TriangleAlert, XCircle } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@multica/ui/components/ui/select";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import {
  CollectionNoMatches,
  CollectionPageHeader,
  CollectionPageState,
  CollectionResetButton,
  CollectionSearch,
} from "../../layout/collection-page";
import { PAGE_GUTTER } from "../../layout/page-header";
import { AppLink } from "../../navigation";
import { VCS_PROVIDER_LABELS } from "../../settings/components/code-host";
import { PULL_REQUEST_STATE_ICON } from "./pull-request-chips";

const EMPTY: WorkspacePullRequest[] = [];
const STATES = ["open", "draft", "merged", "closed"] as const;
const PROVIDERS: Record<string, string> = { github: "GitHub", ...VCS_PROVIDER_LABELS };
const INITIAL = { repo: "", project: "", assignee: "", author: "", ci: "", state: "", search: "", sort: "" };
const PAGE_SIZE = 50;

function useOverviewRows(prs: WorkspacePullRequest[]) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  return useMemo(() => prs.map((pr) => {
    const host = new URL(pr.html_url).host;
    const provider = PROVIDERS[pr.provider] ?? pr.provider;
    const repo = `${provider}${host === "github.com" ? "" : " · " + host} · ${pr.repo_owner}/${pr.repo_name}`;
    const author = pr.author_login ? `@${pr.author_login}` : t(($) => $.pr_overview.unknown_author);
    return {
      ...pr, repo, author,
      ci: pr.snapshot_stale ? "stale" : pr.checks_conclusion ?? "unavailable",
      issues: pr.issues.map((issue) => ({
        ...issue,
        project: issue.project_title ?? t(($) => $.filters.no_project),
        assignee: issue.assignee_id && issue.assignee_type
          ? getActorName(issue.assignee_type, issue.assignee_id)
          : t(($) => $.table.unassigned),
        assigneeKey: issue.assignee_id ? `${issue.assignee_type}:${issue.assignee_id}` : "unassigned",
      })),
    };
  }), [prs, getActorName, t]);
}

type Row = ReturnType<typeof useOverviewRows>[number];
type Filters = typeof INITIAL;

function matches(row: Row, filters: Filters, query: string) {
  if (filters.repo && row.repo !== filters.repo) return false;
  if (filters.author && row.author !== filters.author) return false;
  const prMatches = !query || `${row.title} #${row.number}`.toLowerCase().includes(query);
  // All issue predicates must match the same visible link.
  return row.issues.some((issue) =>
    (!filters.project || (issue.project_id ?? "none") === filters.project) &&
    (!filters.assignee || issue.assigneeKey === filters.assignee) &&
    (prMatches || `${issue.identifier} ${issue.title}`.toLowerCase().includes(query)),
  );
}

function FilterSelect({ label, options, value, onChange }: {
  label: string;
  options: Map<string, string>;
  value: string;
  onChange: (value: string) => void;
}) {
  const items = [{ value: "", label }, ...Array.from(options, ([value, label]) => ({ value, label }))];
  return (
    <Select items={items} value={value} onValueChange={(next) => onChange(next ?? "")}>
      <SelectTrigger size="sm" aria-label={label}
        className={cn("w-full min-w-0 text-caption @4xl:w-fit @4xl:max-w-52", value && "bg-accent")}>
        <SelectValue className="min-w-0"><span className="truncate">{options.get(value) ?? label}</span></SelectValue>
      </SelectTrigger>
      <SelectContent align="start" alignItemWithTrigger={false} className="max-w-[min(24rem,90vw)]">
        {items.map((item) => (
          <SelectItem key={item.value} value={item.value}><span className="truncate">{item.label}</span></SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}

export default function PullRequestsPage() {
  const wsId = useWorkspaceId();
  return <Overview key={wsId} wsId={wsId} />;
}

function Overview({ wsId }: { wsId: string }) {
  const { t } = useT("issues");
  const { data = EMPTY, isPending, isError, refetch } = useQuery(workspacePullRequestsOptions(wsId));
  const rows = useOverviewRows(data);
  const [filters, setFilters] = useState(INITIAL);
  const reduced = useReducedMotion();
  const update = (patch: Partial<Filters>) => setFilters((prev) => ({ ...prev, ...patch }));
  const reset = () => setFilters(INITIAL);
  const choices = useMemo(() => {
    const repo = new Map<string, string>();
    const author = new Map<string, string>();
    const project = new Map<string, string>();
    const assignee = new Map<string, string>();
    for (const row of rows) {
      repo.set(row.repo, row.repo);
      author.set(row.author, row.author);
      for (const issue of row.issues) {
        project.set(issue.project_id ?? "none", issue.project);
        assignee.set(issue.assigneeKey, issue.assignee);
      }
    }
    return { repo, project, assignee, author };
  }, [rows]);
  const states = {
    open: t(($) => $.detail.pull_request_state_open),
    draft: t(($) => $.detail.pull_request_state_draft),
    merged: t(($) => $.detail.pull_request_state_merged),
    closed: t(($) => $.detail.pull_request_state_closed),
  };
  const ci = new Map([
    ["failed", t(($) => $.pr_overview.failed)],
    ["pending", t(($) => $.pr_overview.pending)],
    ["passed", t(($) => $.pr_overview.passed)],
    ["unavailable", t(($) => $.pr_overview.unavailable)],
    ["stale", t(($) => $.pr_overview.stale)],
  ]);
  const { visible, counts, failures, total } = useMemo(() => {
    const query = filters.search.trim().toLowerCase();
    const counts = new Map<string, number>();
    const visible: Row[] = [];
    let total = 0;
    let failures = 0;
    // A state button counts what choosing it would show. The failure
    // shortcut likewise replaces the CI filter while retaining the state.
    for (const row of rows) {
      if (!matches(row, filters, query)) continue;
      const inState = !filters.state || row.state === filters.state;
      if (inState && row.ci === "failed") failures++;
      if (filters.ci && row.ci !== filters.ci) continue;
      total++;
      counts.set(row.state, (counts.get(row.state) ?? 0) + 1);
      if (inState) visible.push(row);
    }
    // Stable sort preserves the server's activity order within each group.
    if (filters.sort) visible.sort((a, b) => Number(b.ci === "failed") - Number(a.ci === "failed"));
    return { visible, counts, failures, total };
  }, [rows, filters]);
  const active = Object.values(filters).some(Boolean);
  return (
    <div className="@container flex min-h-0 min-w-0 flex-1 flex-col">
      <CollectionPageHeader
        title={t(($) => $.detail.section_pull_requests)}
        icon={GitPullRequest}
        tools={<CollectionSearch value={filters.search} label={t(($) => $.pr_overview.search)} onChange={(search) => update({ search })} />}
        actions={active && <CollectionResetButton onClick={reset} />}
      />
      <div className="min-h-0 flex-1 overflow-y-auto">
        {isError ? (
          <CollectionPageState icon={TriangleAlert} role="alert" title={t(($) => $.pr_overview.load_error)}
            actions={<Button variant="outline" size="sm" onClick={() => void refetch()}>{t(($) => $.detail.load_retry)}</Button>} />
        ) : isPending ? (
          <div role="status" className={cn(PAGE_GUTTER, "py-4 text-body text-muted-foreground")}>{t(($) => $.detail.pull_requests_loading)}</div>
        ) : !rows.length ? (
          <CollectionPageState icon={GitPullRequest} title={t(($) => $.detail.pull_requests_empty_title)} />
        ) : (
          <>
            <div className={cn(PAGE_GUTTER, "flex flex-wrap items-center gap-1 py-2")}>
              <Button variant={filters.state ? "ghost" : "secondary"} size="sm" aria-pressed={!filters.state}
                onClick={() => update({ state: "" })}>
                {t(($) => $.scope.all_label)} <NumberFlow value={total} />
              </Button>
              {STATES.map((state) => {
                const { icon: Icon, className } = PULL_REQUEST_STATE_ICON[state];
                return (
                  <Button key={state} variant={filters.state === state ? "secondary" : "ghost"} size="sm"
                    aria-pressed={filters.state === state} onClick={() => update({ state })}>
                    <Icon className={className} />{states[state]}
                    <NumberFlow value={counts.get(state) ?? 0} />
                  </Button>
                );
              })}
              <Button variant={filters.ci === "failed" ? "secondary" : "ghost"} size="sm"
                aria-pressed={filters.ci === "failed"} onClick={() => update({ ci: filters.ci === "failed" ? "" : "failed" })}>
                <XCircle className="text-destructive" />{ci.get("failed")}
                <NumberFlow value={failures} />
              </Button>
              <span className="px-2 text-caption text-muted-foreground @3xl:ml-auto">{t(($) => $.pr_overview.no_review)}</span>
            </div>
            <div className={cn(PAGE_GUTTER, "grid grid-cols-2 gap-2 border-b pb-3 @xl:grid-cols-3 @4xl:flex @4xl:flex-wrap")}>
              <FilterSelect label={t(($) => $.pr_overview.repository)} options={choices.repo} value={filters.repo} onChange={(repo) => update({ repo })} />
              <FilterSelect label={t(($) => $.filters.section_project)} options={choices.project} value={filters.project} onChange={(project) => update({ project })} />
              <FilterSelect label={t(($) => $.filters.section_assignee)} options={choices.assignee} value={filters.assignee} onChange={(assignee) => update({ assignee })} />
              <FilterSelect label={t(($) => $.pr_overview.author)} options={choices.author} value={filters.author} onChange={(author) => update({ author })} />
              <FilterSelect label="CI" options={ci} value={filters.ci} onChange={(ci) => update({ ci })} />
              <FilterSelect label={t(($) => $.pr_overview.recent)} options={new Map([["failed", t(($) => $.pr_overview.failures_first)]])} value={filters.sort} onChange={(sort) => update({ sort })} />
            </div>
            <AnimatePresence mode="wait" initial={false}>
              <Results key={JSON.stringify(filters)} rows={visible} states={states} ci={ci} reduced={reduced} reset={reset} />
            </AnimatePresence>
          </>
        )}
      </div>
    </div>
  );
}

function Results({ rows, states, ci, reduced, reset }: {
  rows: Row[];
  states: Record<string, string>;
  ci: Map<string, string>;
  reduced: boolean;
  reset: () => void;
}) {
  const { t } = useT("issues");
  const paths = useWorkspacePaths();
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const present = useIsPresent();
  const [limit, setLimit] = useState(PAGE_SIZE);
  return (
    <motion.div
      inert={!present}
      initial={{ opacity: reduced ? 1 : 0 }}
      animate={{ opacity: 1, transition: { duration: reduced ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT } }}
      exit={{ opacity: 0, transition: { duration: reduced ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }}
    >
      {!rows.length && <CollectionNoMatches title={t(($) => $.filters.no_results)} hasFilters onReset={reset} />}
      <ul>
        {rows.slice(0, limit).map((pr) => {
          const state = STATES.find((s) => s === pr.state);
          const Icon = state ? PULL_REQUEST_STATE_ICON[state].icon : GitPullRequest;
          const updated = pr.pr_updated_at;
          return (
            <li key={`${pr.provider}:${pr.id}`} className={cn(PAGE_GUTTER,
              "grid min-w-0 grid-cols-1 gap-2 border-b py-3 text-caption text-muted-foreground @4xl:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_auto] @4xl:items-start @4xl:gap-5")}>
              <div className="flex min-w-0 items-start gap-2">
                <Icon aria-hidden className={cn("mt-0.5 size-4 shrink-0", state && PULL_REQUEST_STATE_ICON[state].className)} />
                <div className="min-w-0 space-y-1">
                  <a href={pr.html_url} target="_blank" rel="noopener noreferrer"
                    className="block text-body font-medium wrap-anywhere text-foreground hover:underline">
                    {pr.title} <span className="text-muted-foreground">#{pr.number}</span>
                  </a>
                  <p className="wrap-anywhere">{pr.repo}</p>
                  <p className="wrap-anywhere">{state ? states[state] : t(($) => $.pr_overview.unknown_state)} · {pr.author}</p>
                </div>
              </div>
              <div className="min-w-0 space-y-2 pl-6 @4xl:pl-0">
                {pr.issues.map((issue) => (
                  <div key={issue.id}>
                    <AppLink href={paths.issueDetail(issueRouteRef(issue))} className="block wrap-anywhere hover:underline">
                      {issue.identifier} <span className="text-foreground">{issue.title}</span>
                    </AppLink>
                    <p className="mt-0.5 wrap-anywhere">{issue.project} · {issue.assignee}</p>
                  </div>
                ))}
              </div>
              <div className="flex items-center justify-between gap-1 pl-6 @4xl:min-w-28 @4xl:flex-col @4xl:items-end @4xl:pl-0">
                <span className={cn("flex items-center gap-1", pr.ci === "failed" && "text-destructive", pr.ci === "passed" && "text-success")}>
                  {pr.ci === "passed" && <CheckCircle2 className="size-3.5" />}
                  {pr.ci === "failed" && <XCircle className="size-3.5" />}
                  {pr.ci === "pending" && <Clock className="size-3.5" />}
                  {ci.get(pr.ci)}
                </span>
                {updated && Number.isFinite(Date.parse(updated))
                  ? <time dateTime={updated} title={new Date(updated).toLocaleString(locale)}>{timeAgo(updated)}</time>
                  : t(($) => $.pr_overview.unknown_time)}
              </div>
            </li>
          );
        })}
      </ul>
      {limit < rows.length && (
        <Button className="mx-auto my-3 flex" variant="outline" size="sm" onClick={() => setLimit(limit + PAGE_SIZE)}>
          {t(($) => $.table.load_more)}
        </Button>
      )}
    </motion.div>
  );
}
