"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowUpRight,
  Ban,
  ChevronDown,
  ChevronRight,
  CircleCheck,
  Loader2,
  RefreshCw,
  X,
  XCircle,
} from "@multica/ui/icons";
import type { ListMcpCallLogsParams, McpCallLog } from "@multica/core/types";
import { issueRouteRef, paths, useCurrentWorkspace } from "@multica/core/paths";
import { api } from "@multica/core/api";
import { Button } from "@multica/ui/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { SettingsCard } from "./settings-layout";

type LogFilter = "all" | "write" | "failed";
type LogScope = "me" | "workspace";

const FILTER_OPTIONS: readonly LogFilter[] = ["all", "write", "failed"];
const SCOPE_OPTIONS: readonly LogScope[] = ["me", "workspace"];
const ALL_CLIENTS_VALUE = "__all__";
const PAGE_SIZE = 50;

const KNOWN_TOOLS = new Set([
  "list_workspaces",
  "search",
  "get_project_context",
  "list_issues",
  "get_issue",
  "list_docs",
  "get_doc",
  "list_agents_and_squads",
  "list_members",
  "create_issue",
  "update_issue",
  "add_comment",
  "create_doc",
  "edit_doc",
]);

function LogStatusIcon({ status }: { status: McpCallLog["status"] }) {
  switch (status) {
    case "ok":
      return <CircleCheck className="size-3.5 shrink-0 text-success" aria-hidden="true" />;
    case "denied":
      return <Ban className="size-3.5 shrink-0 text-warning" aria-hidden="true" />;
    default:
      return <XCircle className="size-3.5 shrink-0 text-destructive" aria-hidden="true" />;
  }
}

export function MulticaMcpLogs({
  focusedCommentId,
  onClearFocusedComment,
}: {
  focusedCommentId?: string | null;
  onClearFocusedComment?: () => void;
}) {
  const { t } = useT("settings");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const workspace = useCurrentWorkspace();

  const requestId = useRef(0);
  const [scope, setScope] = useState<LogScope>("me");
  const [canViewWorkspace, setCanViewWorkspace] = useState(false);
  const [filter, setFilter] = useState<LogFilter>("all");
  const [clientFilter, setClientFilter] = useState<string>(ALL_CLIENTS_VALUE);
  const [logs, setLogs] = useState<McpCallLog[]>([]);
  const [clients, setClients] = useState<string[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [nextCursor, setNextCursor] = useState<string | undefined>(undefined);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [expandedIds, setExpandedIds] = useState<Set<string>>(() => new Set());

  const buildParams = useCallback(
    (before?: string): ListMcpCallLogsParams => {
      const params: ListMcpCallLogsParams = { limit: PAGE_SIZE };
      if (scope === "workspace") params.scope = "workspace";
      if (focusedCommentId) {
        params.comment_id = focusedCommentId;
      } else {
        if (filter === "write") params.action = "write";
        if (filter === "failed") params.status = "failed";
        if (clientFilter !== ALL_CLIENTS_VALUE) params.client = clientFilter;
      }
      if (before) {
        params.before = before;
        params.include_clients = false;
      }
      return params;
    },
    [clientFilter, filter, focusedCommentId, scope],
  );

  const fetchLogs = useCallback(
    async (opts?: { refresh?: boolean; before?: string }) => {
      const id = ++requestId.current;
      const isLoadMore = !!opts?.before;
      if (isLoadMore) {
        setLoadingMore(true);
      } else if (opts?.refresh) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      try {
        const res = await api.listMcpCallLogs(buildParams(opts?.before));
        if (id !== requestId.current) return;
        setLogs((prev) => (isLoadMore ? [...prev, ...res.logs] : res.logs));
        if (!isLoadMore) setClients(res.clients);
        setHasMore(res.has_more);
        setNextCursor(res.next_cursor);
        setCanViewWorkspace(Boolean(res.can_view_workspace));
        setLoadFailed(false);
        if (!isLoadMore && focusedCommentId && res.logs.length > 0) {
          setExpandedIds(new Set([res.logs[0]!.id]));
        }
      } catch {
        if (id === requestId.current && !isLoadMore) {
          setNextCursor(undefined);
          setLoadFailed(true);
        }
      } finally {
        if (id === requestId.current) {
          setLoading(false);
          setRefreshing(false);
          setLoadingMore(false);
        }
      }
    },
    [buildParams, focusedCommentId],
  );

  useEffect(() => {
    void fetchLogs();
  }, [fetchLogs]);

  const toggleExpanded = useCallback((id: string) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const wsPaths = useMemo(
    () => (workspace?.slug ? paths.workspace(workspace.slug) : null),
    [workspace?.slug],
  );

  const clientItems = useMemo(
    () => [
      { value: ALL_CLIENTS_VALUE, label: t(($) => $.multica_mcp.logs.all_clients) },
      ...clients.map((name) => ({ value: name, label: name })),
    ],
    [clients, t],
  );

  const toolDisplayName = useCallback(
    (toolName: string) => {
      if (toolName === "resources/read") {
        return t(($) => $.multica_mcp.logs.tools.resources_read);
      }
      if (toolName === "resources/list") {
        return t(($) => $.multica_mcp.logs.tools.resources_list);
      }
      if (KNOWN_TOOLS.has(toolName)) {
        return t(($) => $.multica_mcp.logs.tools[toolName as keyof typeof $.multica_mcp.logs.tools]);
      }
      return toolName;
    },
    [t],
  );

  const resolveTarget = useCallback(
    (log: McpCallLog): { label: string; suffix?: string; href: string | null } | null => {
      if (log.target_type === "comment") {
        const issueLabel = log.issue_identifier || (log.issue_id ? log.issue_id.slice(0, 8) : "");
        if (!issueLabel && !log.target_id) return null;
        let href: string | null = null;
        if (wsPaths && (log.issue_id || log.issue_identifier)) {
          const base = wsPaths.issueDetail(
            issueRouteRef({ id: log.issue_id ?? log.issue_identifier ?? "", identifier: log.issue_identifier || null }),
          );
          href = log.target_id ? `${base}#comment-${encodeURIComponent(log.target_id)}` : base;
        }
        return {
          label: issueLabel || t(($) => $.multica_mcp.logs.target_comment),
          suffix: issueLabel ? t(($) => $.multica_mcp.logs.target_comment_suffix) : undefined,
          href,
        };
      }
      if (log.target_type === "issue") {
        const issueLabel = log.issue_identifier || (log.issue_id ? log.issue_id.slice(0, 8) : "");
        if (!issueLabel) return null;
        const href =
          wsPaths && (log.issue_id || log.issue_identifier)
            ? wsPaths.issueDetail(
                issueRouteRef({ id: log.issue_id ?? log.issue_identifier ?? "", identifier: log.issue_identifier || null }),
              )
            : null;
        return { label: issueLabel, href };
      }
      if (log.target_type === "doc" && log.target_id) {
        return {
          label: log.summary || log.target_id.slice(0, 8),
          href: wsPaths ? wsPaths.docDetail(log.target_id) : null,
        };
      }
      if (log.target_type === "project" && log.target_id) {
        return {
          label: log.summary || log.target_id.slice(0, 8),
          href: wsPaths ? wsPaths.projectDetail(log.target_id) : null,
        };
      }
      if (log.target_type === "resource" && log.target_id) {
        return {
          label: log.target_id,
          href: null,
        };
      }
      return null;
    },
    [t, wsPaths],
  );

  return (
    <div className="space-y-4">
      {focusedCommentId ? (
        <div className="flex items-center justify-between gap-3 rounded-lg border border-surface-border bg-muted/40 px-3.5 py-2.5 text-caption">
          <span className="min-w-0 truncate text-foreground">
            {t(($) => $.multica_mcp.logs.focused_comment_notice, {
              id: focusedCommentId.slice(0, 8),
            })}
          </span>
          {onClearFocusedComment ? (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-6 shrink-0 px-2 text-caption"
              onClick={onClearFocusedComment}
            >
              <X className="size-3" aria-hidden="true" />
              {t(($) => $.multica_mcp.logs.show_all)}
            </Button>
          ) : null}
        </div>
      ) : (
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-2">
            {canViewWorkspace ? (
              <div
                role="group"
                aria-label={t(($) => $.multica_mcp.logs.scope_label)}
                className="inline-flex items-center divide-x divide-surface-border overflow-hidden rounded-md border border-surface-border bg-surface"
              >
                {SCOPE_OPTIONS.map((opt) => {
                  const active = scope === opt;
                  return (
                    <button
                      key={opt}
                      type="button"
                      aria-pressed={active}
                      onClick={() => {
                        if (!active) setClients([]);
                        setScope(opt);
                        setClientFilter(ALL_CLIENTS_VALUE);
                      }}
                      className={cn(
                        "inline-flex h-7 items-center px-2.5 text-caption font-medium transition-colors duration-100 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
                        active
                          ? "bg-muted/80 text-foreground"
                          : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                      )}
                    >
                      {opt === "me"
                        ? t(($) => $.multica_mcp.logs.scope_me)
                        : t(($) => $.multica_mcp.logs.scope_workspace)}
                    </button>
                  );
                })}
              </div>
            ) : null}

            <div
              role="group"
              aria-label={t(($) => $.multica_mcp.logs.filter_label)}
              className="inline-flex items-center divide-x divide-surface-border overflow-hidden rounded-md border border-surface-border bg-surface"
            >
              {FILTER_OPTIONS.map((opt) => {
                const active = filter === opt;
                return (
                  <button
                    key={opt}
                    type="button"
                    aria-pressed={active}
                    onClick={() => setFilter(opt)}
                    className={cn(
                      "inline-flex h-7 items-center px-2.5 text-caption font-medium transition-colors duration-100 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
                      active
                        ? "bg-muted/80 text-foreground"
                        : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                    )}
                  >
                    {t(($) => $.multica_mcp.logs.filters[opt])}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="flex items-center gap-2">
            {clients.length > 0 ? (
              <Select
                value={clientFilter}
                onValueChange={(value) => setClientFilter(value || ALL_CLIENTS_VALUE)}
                items={clientItems}
              >
                <SelectTrigger
                  className="h-7.5 w-auto min-w-36 text-caption"
                  aria-label={t(($) => $.multica_mcp.logs.client_filter_label)}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {clientItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            ) : null}
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7.5 px-2.5 text-caption"
              disabled={refreshing || loading}
              onClick={() => void fetchLogs({ refresh: true })}
            >
              <RefreshCw
                className={cn(
                  "size-3.5",
                  refreshing && "animate-spin motion-reduce:animate-none",
                )}
                aria-hidden="true"
              />
              {t(($) => $.multica_mcp.logs.refresh)}
            </Button>
          </div>
        </div>
      )}

      <SettingsCard>
        {loading ? (
          <div className="space-y-3 p-4">
            <Skeleton className="h-12 w-full" />
            <Skeleton className="h-12 w-full" />
            <Skeleton className="h-12 w-full" />
          </div>
        ) : loadFailed ? (
          <div className="flex flex-col items-center gap-2 px-4 py-8 text-center">
            <p className="text-body text-muted-foreground">
              {t(($) => $.multica_mcp.logs.load_failed)}
            </p>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void fetchLogs()}
            >
              {t(($) => $.multica_mcp.logs.retry)}
            </Button>
          </div>
        ) : logs.length === 0 ? (
          <div className="px-4 py-8 text-center text-body text-muted-foreground">
            {t(($) => $.multica_mcp.logs.empty)}
          </div>
        ) : (
          <ul data-slot="mcp-call-log-list" className="divide-y divide-surface-border">
            {logs.map((log) => {
              const expanded = expandedIds.has(log.id);
              const target = resolveTarget(log);
              const clientDisplay =
                log.token_name ||
                log.client_name ||
                t(($) => $.multica_mcp.logs.unknown_client);
              const statusLabel = t(($) => $.multica_mcp.logs.status[log.status]);
              const isError = log.status === "error" || log.status === "denied";

              return (
                <li
                  key={log.id}
                  data-slot="mcp-call-log-row"
                  data-log-id={log.id}
                  className={cn(
                    "transition-colors",
                    expanded ? "bg-muted/35" : "hover:bg-muted/20",
                  )}
                >
                  <div
                    role="button"
                    tabIndex={0}
                    aria-expanded={expanded}
                    onClick={() => toggleExpanded(log.id)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" || e.key === " ") {
                        e.preventDefault();
                        toggleExpanded(log.id);
                      }
                    }}
                    className="cursor-pointer px-4 py-3 outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
                  >
                    <div className="flex min-w-0 flex-wrap items-center gap-2">
                      <LogStatusIcon status={log.status} />
                      <span className="text-body font-medium text-foreground">
                        {toolDisplayName(log.tool_name)}
                      </span>
                      <code className="rounded-sm bg-muted px-1.5 py-0.5 font-mono text-micro text-muted-foreground">
                        {log.tool_name}
                      </code>
                      <span
                        className={cn(
                          "inline-flex items-center rounded-sm border px-1.5 py-0.5 text-micro font-medium",
                          log.action_kind === "write"
                            ? "border-brand/25 bg-brand/10 text-brand"
                            : "border-border text-muted-foreground",
                        )}
                      >
                        {t(($) => $.multica_mcp.logs.kind[log.action_kind])}
                      </span>

                      {target ? (
                        target.href ? (
                          <AppLink
                            href={target.href}
                            onClick={(e) => e.stopPropagation()}
                            className="inline-flex min-w-0 max-w-56 items-center gap-1 text-label font-medium text-brand hover:underline"
                          >
                            <span className="truncate font-mono text-caption">
                              {target.label}
                            </span>
                            {target.suffix ? (
                              <span className="shrink-0 font-sans text-caption text-foreground">
                                {target.suffix}
                              </span>
                            ) : null}
                            <ArrowUpRight className="size-3 shrink-0" aria-hidden="true" />
                          </AppLink>
                        ) : (
                          <span className="inline-flex min-w-0 max-w-56 items-center gap-1 text-caption font-medium text-foreground">
                            <span className="truncate font-mono">{target.label}</span>
                            {target.suffix ? <span>{target.suffix}</span> : null}
                          </span>
                        )
                      ) : null}

                      <div className="ml-auto flex shrink-0 items-center gap-1.5 text-caption tabular-nums text-muted-foreground">
                        {scope === "workspace" && log.user_name ? (
                          <>
                            <span className="max-w-28 truncate text-foreground">
                              {log.user_name}
                            </span>
                            <span aria-hidden="true">·</span>
                          </>
                        ) : null}
                        <span className="max-w-44 truncate">{clientDisplay}</span>
                        <span aria-hidden="true">·</span>
                        <span>
                          {t(($) => $.multica_mcp.logs.duration_ms, { ms: log.duration_ms })}
                        </span>
                        <span aria-hidden="true">·</span>
                        <span title={new Date(log.created_at).toLocaleString(locale)}>
                          {timeAgo(log.created_at)}
                        </span>
                        {expanded ? (
                          <ChevronDown className="size-3.5 shrink-0 text-faint-foreground" aria-hidden="true" />
                        ) : (
                          <ChevronRight className="size-3.5 shrink-0 text-faint-foreground" aria-hidden="true" />
                        )}
                      </div>
                    </div>

                    {!expanded && (log.error_message || log.summary) ? (
                      <div
                        className={cn(
                          "mt-1 truncate pl-5.5 text-caption",
                          isError && log.error_message
                            ? "text-destructive"
                            : "text-muted-foreground",
                        )}
                      >
                        {isError && log.error_message ? log.error_message : log.summary}
                      </div>
                    ) : null}
                  </div>

                  {expanded ? (
                    <div className="px-4 pb-3.5 pl-9.5">
                      <div className="grid grid-cols-1 gap-x-5 gap-y-2.5 rounded-md border border-surface-border bg-card p-3 text-caption sm:grid-cols-2">
                        <div>
                          <div className="text-micro text-muted-foreground">
                            {t(($) => $.multica_mcp.logs.detail.client)}
                          </div>
                          <div className="mt-0.5 flex flex-wrap items-center gap-1.5 font-medium text-foreground">
                            <span>{clientDisplay}</span>
                            {log.token_prefix ? (
                              <code className="font-mono text-micro font-normal text-muted-foreground">
                                {log.token_prefix}…
                              </code>
                            ) : null}
                          </div>
                        </div>

                        <div>
                          <div className="text-micro text-muted-foreground">
                            {t(($) => $.multica_mcp.logs.detail.status)}
                          </div>
                          <div className="mt-0.5 font-medium text-foreground tabular-nums">
                            {[
                              statusLabel,
                              t(($) => $.multica_mcp.logs.duration_ms, { ms: log.duration_ms }),
                              new Date(log.created_at).toLocaleString(locale),
                            ].join(" · ")}
                          </div>
                        </div>

                        {log.user_name ? (
                          <div>
                            <div className="text-micro text-muted-foreground">
                              {t(($) => $.multica_mcp.logs.detail.caller)}
                            </div>
                            <div className="mt-0.5 font-medium text-foreground">
                              {log.user_name}
                            </div>
                          </div>
                        ) : null}

                        {target ? (
                          <div>
                            <div className="text-micro text-muted-foreground">
                              {t(($) => $.multica_mcp.logs.detail.target)}
                            </div>
                            <div className="mt-0.5 font-medium">
                              {target.href ? (
                                <AppLink
                                  href={target.href}
                                  className="inline-flex items-center gap-1 text-brand hover:underline"
                                >
                                  <span>
                                    {target.label}
                                    {target.suffix ? ` ${target.suffix}` : ""}
                                    {log.target_type === "comment" && log.target_id
                                      ? ` #${log.target_id.slice(0, 8)}`
                                      : ""}
                                  </span>
                                  <ArrowUpRight className="size-3 shrink-0" aria-hidden="true" />
                                </AppLink>
                              ) : (
                                <span className="text-foreground">
                                  {target.label}
                                  {target.suffix ? ` ${target.suffix}` : ""}
                                </span>
                              )}
                            </div>
                          </div>
                        ) : null}

                        {log.idempotency_key ? (
                          <div>
                            <div className="text-micro text-muted-foreground">
                              {t(($) => $.multica_mcp.logs.detail.idempotency_key)}
                            </div>
                            <div className="mt-0.5">
                              <code className="font-mono text-micro text-muted-foreground">
                                {log.idempotency_key}
                              </code>
                            </div>
                          </div>
                        ) : null}

                        {log.error_message ? (
                          <div className="sm:col-span-2">
                            <div className="text-micro text-muted-foreground">
                              {t(($) => $.multica_mcp.logs.detail.error)}
                            </div>
                            <div className="mt-1 rounded-sm border border-destructive/20 bg-destructive/5 px-2.5 py-1.5 text-caption text-destructive">
                              {log.error_message}
                            </div>
                          </div>
                        ) : null}

                        {log.summary ? (
                          <div className="sm:col-span-2">
                            <div className="text-micro text-muted-foreground">
                              {log.target_type === "comment"
                                ? t(($) => $.multica_mcp.logs.detail.comment_summary)
                                : t(($) => $.multica_mcp.logs.detail.summary)}
                            </div>
                            <div className="mt-1 rounded-sm bg-muted px-2.5 py-1.5 text-caption leading-5 text-foreground">
                              {log.summary}
                            </div>
                          </div>
                        ) : null}
                      </div>
                    </div>
                  ) : null}
                </li>
              );
            })}
          </ul>
        )}
      </SettingsCard>

      {hasMore && nextCursor ? (
        <div className="flex justify-center">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={loadingMore || refreshing || loading}
            onClick={() => void fetchLogs({ before: nextCursor })}
          >
            {loadingMore ? (
              <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" aria-hidden="true" />
            ) : null}
            {t(($) => $.multica_mcp.logs.load_more)}
          </Button>
        </div>
      ) : null}
    </div>
  );
}
