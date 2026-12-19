"use client";

import type {
  DashboardContextAttribution,
  DashboardContextSource,
} from "@multica/core/types";
import { useT } from "../../i18n";
import { formatTokens } from "../../runtimes/utils";

/**
 * Token-optimization attribution view: where the agent's context bytes and
 * tokens went. It joins fixed context sources (brief / skills / prompt / MCP
 * schema), per-command CLI and MCP tool reads, and auxiliary LLM calls against
 * the exact task_usage totals for the same window.
 */
export function ContextAttributionCard({
  data,
}: {
  data: DashboardContextAttribution;
}) {
  const { t } = useT("usage");
  const sourceLabel = (source: DashboardContextSource["source"]): string => {
    switch (source) {
      case "brief":
        return t(($) => $.context.source_brief);
      case "skills":
        return t(($) => $.context.source_skills);
      case "prompt":
        return t(($) => $.context.source_prompt);
      case "mcp_schema":
        return t(($) => $.context.source_mcp_schema);
      case "tool_reads":
        return t(($) => $.context.source_tool_reads);
      case "assistant_output":
        return t(($) => $.context.source_assistant_output);
      case "cache_read":
        return t(($) => $.context.source_cache_read);
      case "assist_llm":
        return t(($) => $.context.source_assist_llm);
      default:
        return source;
    }
  };
  const purposeLabel = (purpose: string): string => {
    switch (purpose) {
      case "chat_title":
        return t(($) => $.context.purpose_chat_title);
      case "chat_quick_actions":
        return t(($) => $.context.purpose_chat_quick_actions);
      default:
        return purpose;
    }
  };
  const formatBytes = (n: number) => `${formatTokens(n)} B`;
  const formatPercent = (n: number) => `${Math.round(n * 1000) / 10}%`;
  const formatDuration = (ms: number) =>
    ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${ms}ms`;
  const empty =
    data.task_count === 0 &&
    data.sources.length === 0 &&
    data.commands.length === 0 &&
    data.assist.length === 0;

  if (empty) {
    return (
      <section className="rounded-lg border bg-card p-4">
        <h3 className="text-body font-semibold">
          {t(($) => $.context.title)}
        </h3>
        <p className="mt-2 text-caption text-muted-foreground">
          {t(($) => $.context.empty)}
        </p>
      </section>
    );
  }

  return (
    <section className="space-y-4">
      <div className="rounded-lg border bg-card p-4">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h3 className="text-body font-semibold">
            {t(($) => $.context.title)}
          </h3>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.context.description)}
          </p>
        </div>
        <div className="mt-4 grid grid-cols-2 gap-x-6 gap-y-4 sm:grid-cols-3 lg:grid-cols-5">
          <Metric
            label={t(($) => $.context.input_tokens)}
            value={formatTokens(data.input_tokens)}
          />
          <Metric
            label={t(($) => $.context.output_tokens)}
            value={formatTokens(data.output_tokens)}
          />
          <Metric
            label={t(($) => $.context.cache_read_ratio)}
            value={formatPercent(data.cache_read_ratio)}
          />
          <Metric
            label={t(($) => $.context.input_tokens_p99)}
            value={formatTokens(data.input_tokens_p99)}
          />
          <Metric
            label={t(($) => $.context.task_count)}
            value={data.task_count.toLocaleString()}
          />
          <Metric
            label={t(($) => $.context.tool_read_bytes)}
            value={formatBytes(data.tool_read_bytes)}
          />
          <Metric
            label={t(($) => $.context.tool_read_calls)}
            value={data.tool_read_calls.toLocaleString()}
          />
          <Metric
            label={t(($) => $.context.repeat_read_rate)}
            value={formatPercent(data.repeat_read_rate)}
          />
          <Metric
            label={t(($) => $.context.assist_calls)}
            value={data.assist_calls.toLocaleString()}
          />
          <Metric
            label={t(($) => $.context.assist_tokens)}
            value={formatTokens(data.assist_input_tokens + data.assist_output_tokens)}
          />
        </div>
      </div>

      {data.alerts.length > 0 ? (
        <div className="rounded-lg border bg-card p-4">
          <h4 className="text-body font-semibold">
            {t(($) => $.context.alerts_title)}
          </h4>
          <ul className="mt-2 space-y-1">
            {data.alerts.map((alert) => (
              <li
                key={alert.type}
                className="text-caption text-muted-foreground"
              >
                {alert.message}
              </li>
            ))}
          </ul>
        </div>
      ) : null}

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <div className="rounded-lg border bg-card p-4">
          <h4 className="text-body font-semibold">
            {t(($) => $.context.sources_title)}
          </h4>
          {data.sources.length === 0 ? (
            <p className="mt-2 text-caption text-muted-foreground">
              {t(($) => $.context.sources_empty)}
            </p>
          ) : (
            <table className="mt-3 w-full text-caption">
              <thead>
                <tr className="text-left text-muted-foreground">
                  <th className="pb-1 font-medium">
                    {t(($) => $.context.source)}
                  </th>
                  <th className="pb-1 text-right font-medium">
                    {t(($) => $.context.bytes)}
                  </th>
                  <th className="pb-1 text-right font-medium">
                    {t(($) => $.context.estimated_tokens)}
                  </th>
                  <th className="pb-1 text-right font-medium">
                    {t(($) => $.context.tokens)}
                  </th>
                </tr>
              </thead>
              <tbody>
                {data.sources.map((source) => (
                  <tr key={source.source} className="border-t">
                    <td className="py-1">{sourceLabel(source.source)}</td>
                    <td className="py-1 text-right tabular-nums">
                      {source.bytes > 0 ? formatBytes(source.bytes) : "—"}
                    </td>
                    <td className="py-1 text-right tabular-nums">
                      {source.estimated_tokens > 0
                        ? formatTokens(source.estimated_tokens)
                        : "—"}
                    </td>
                    <td className="py-1 text-right tabular-nums">
                      {source.tokens > 0 ? formatTokens(source.tokens) : "—"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>

        <div className="rounded-lg border bg-card p-4">
          <h4 className="text-body font-semibold">
            {t(($) => $.context.assist_title)}
          </h4>
          {data.assist.length === 0 ? (
            <p className="mt-2 text-caption text-muted-foreground">
              {t(($) => $.context.assist_empty)}
            </p>
          ) : (
            <table className="mt-3 w-full text-caption">
              <thead>
                <tr className="text-left text-muted-foreground">
                  <th className="pb-1 font-medium">
                    {t(($) => $.context.purpose)}
                  </th>
                  <th className="pb-1 text-right font-medium">
                    {t(($) => $.context.calls)}
                  </th>
                  <th className="pb-1 text-right font-medium">
                    {t(($) => $.context.input_tokens)}
                  </th>
                  <th className="pb-1 text-right font-medium">
                    {t(($) => $.context.output_tokens)}
                  </th>
                </tr>
              </thead>
              <tbody>
                {data.assist.map((row) => (
                  <tr key={row.purpose} className="border-t">
                    <td className="py-1">{purposeLabel(row.purpose)}</td>
                    <td className="py-1 text-right tabular-nums">
                      {row.calls.toLocaleString()}
                    </td>
                    <td className="py-1 text-right tabular-nums">
                      {formatTokens(row.input_tokens)}
                    </td>
                    <td className="py-1 text-right tabular-nums">
                      {formatTokens(row.output_tokens)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </div>

      <div className="rounded-lg border bg-card p-4">
        <h4 className="text-body font-semibold">
          {t(($) => $.context.commands_title)}
        </h4>
        {data.commands.length === 0 ? (
          <p className="mt-2 text-caption text-muted-foreground">
            {t(($) => $.context.commands_empty)}
          </p>
        ) : (
          <table className="mt-3 w-full text-caption">
            <thead>
              <tr className="text-left text-muted-foreground">
                <th className="pb-1 font-medium">
                  {t(($) => $.context.command)}
                </th>
                <th className="pb-1 text-right font-medium">
                  {t(($) => $.context.calls)}
                </th>
                <th className="pb-1 text-right font-medium">
                  {t(($) => $.context.bytes)}
                </th>
                <th className="pb-1 text-right font-medium">
                  {t(($) => $.context.truncated_calls)}
                </th>
                <th className="pb-1 text-right font-medium">
                  {t(($) => $.context.duration)}
                </th>
              </tr>
            </thead>
            <tbody>
              {data.commands.slice(0, 12).map((command) => (
                <tr key={command.command} className="border-t">
                  <td className="py-1 font-mono">{command.command}</td>
                  <td className="py-1 text-right tabular-nums">
                    {command.calls.toLocaleString()}
                  </td>
                  <td className="py-1 text-right tabular-nums">
                    {formatBytes(command.result_bytes)}
                  </td>
                  <td className="py-1 text-right tabular-nums">
                    {command.truncated_calls.toLocaleString()}
                  </td>
                  <td className="py-1 text-right tabular-nums">
                    {formatDuration(command.duration_ms)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </section>
  );
}

function Metric({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <div className="text-caption text-muted-foreground">{label}</div>
      <div className="mt-0.5 text-body font-medium tabular-nums">{value}</div>
    </div>
  );
}
