"use client";

import { Fragment } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { taskContextReceiptOptions } from "@multica/core/agents";
import type {
  ContextReceipt,
  ContextReceiptSource,
} from "@multica/core/types/agent";
import { Layers, TriangleAlert } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { providerDisplayName } from "@multica/core/runtimes";
import { useT } from "../../i18n";
import { formatBytes } from "../format-bytes";
import { ReceiptSkillVersion } from "./receipt-skill-version";

// Per-run context receipt (MUL-9013): what the daemon handed this run, where
// each piece went and how sure we are the runtime loaded it. The daemon only
// reports metadata. Opening a linked skill reads its files from history.

type LoadTone = "ok" | "warn" | "muted";

export function loadTone(load: string): LoadTone {
  switch (load) {
    case "delivered":
    case "verified":
      return "ok";
    case "not_delivered":
      return "warn";
    default:
      return "muted";
  }
}

/** Top-level rows: sources that stand on their own, not sections of another. */
export function topLevelSources(receipt: ContextReceipt): ContextReceiptSource[] {
  return receipt.sources.filter((s) => !s.parent);
}

/** Delivery describes preparation, independently of later file-load evidence. */
export function receiptDeliveryBytes(receipt: ContextReceipt) {
  const totals = { direct: 0, files: 0, instructionFiles: 0, skillPackages: 0, otherFiles: 0 };
  for (const source of topLevelSources(receipt)) {
    if (source.delivery === "inline" || source.delivery === "prompt") totals.direct += source.bytes;
    else if (source.delivery === "file") {
      totals.files += source.bytes;
      switch (source.kind) {
        case "runtime_brief":
        case "existing_instructions":
        case "agent_instructions":
        case "project_description":
          totals.instructionFiles += source.bytes;
          break;
        case "skill":
          totals.skillPackages += source.bytes;
          break;
        default:
          totals.otherFiles += source.bytes;
      }
    }
  }
  return totals;
}

function sourcePath(source: ContextReceiptSource): string | undefined {
  if (source.kind === "skill" && source.delivery === "file" && source.path) {
    // URI identifiers are not filesystem paths, even when their suffix matches.
    if (/^[a-z][a-z0-9+.-]*:\/\//i.test(source.path)) return source.path;
    // Existing receipts name the entry file but measure the complete package.
    return source.path.replace(/(^|[/\\])SKILL\.md$/, "$1") || ".";
  }
  return source.path;
}

function DeliveryPath({ path }: { path: string }) {
  // Explicit breaks preserve separators and copied text, including URI schemes.
  return path.split(/([/\\]+)/).map((part, index) => (
    <Fragment key={index}>
      {part}{/[/\\]$/.test(part) && <wbr />}
    </Fragment>
  ));
}

/** Only failed delivery needs attention. Missing load evidence is informational. */
export function receiptWarnings(receipt: ContextReceipt): ContextReceiptSource[] {
  return topLevelSources(receipt).filter((s) => loadTone(s.load) === "warn");
}

export function ContextReceiptButton({ taskId, open }: { taskId: string; open: boolean }) {
  const wsId = useWorkspaceId();
  const { t } = useT("agents");
  const { data } = useQuery({
    ...taskContextReceiptOptions(wsId, taskId),
    enabled: open && !!wsId && !!taskId,
  });
  const receipt = data?.receipt;
  // Runs from a daemon that predates receipts have none; no dead button.
  if (!receipt) return null;
  const warnings = receiptWarnings(receipt);

  return (
    <Popover>
      <PopoverTrigger
        render={
          <IconButton
            variant="ghost"
            size="icon-sm"
            label={t(($) => $.transcript.context_receipt_title)}
            tooltipSide="bottom"
            className={cn("text-muted-foreground", warnings.length > 0 && "text-warning")}
          />
        }
      >
        <Layers className="h-3.5 w-3.5" />
      </PopoverTrigger>
      <PopoverContent
        align="end"
        className="w-[36rem] max-w-[calc(100vw-2rem)] max-h-[min(36rem,calc(100vh-8rem))] overflow-y-auto p-3"
      >
        <ContextReceiptView receipt={receipt} />
      </PopoverContent>
    </Popover>
  );
}

export function ContextReceiptView({ receipt }: { receipt: ContextReceipt }) {
  const { t } = useT("agents");
  const topLevel = topLevelSources(receipt);
  const bytes = receiptDeliveryBytes(receipt);
  const warnings = receiptWarnings(receipt);

  const runtimeLabel = [providerDisplayName(receipt.runtime), receipt.runtime_version]
    .filter(Boolean)
    .join(" ");

  return (
    <div className="space-y-3 text-caption [overflow-wrap:anywhere]" data-testid="context-receipt">
      <div>
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="text-label font-medium text-foreground">{t(($) => $.transcript.context_receipt_title)}</span>
          <span className="text-muted-foreground">
            {t(($) => $.transcript.context_receipt_summary, { count: topLevel.length })}
          </span>
        </div>
        <p className="mt-1 text-muted-foreground">{t(($) => $.transcript.context_receipt_scope)}</p>
      </div>

      {warnings.length > 0 && (
        <div role="alert" className="space-y-1 rounded-md border border-warning/30 bg-warning/10 px-2.5 py-2">
          {warnings.map((s, i) => (
            <div key={`${s.kind}-${s.name ?? ""}-${i}`} className="flex items-start gap-1.5 text-foreground">
              <TriangleAlert aria-hidden className="mt-0.5 h-3 w-3 shrink-0 text-warning" />
              <span>{t(($) => $.transcript.context_receipt_warning, { source: sourceLabel(s, t) })}</span>
            </div>
          ))}
        </div>
      )}

      <div className="grid grid-cols-[5rem_minmax(0,1fr)] gap-x-3 gap-y-1">
        <span className="text-muted-foreground">{t(($) => $.transcript.details_runtime)}</span>
        <span className="text-foreground">{runtimeLabel || "—"}</span>
        {receipt.model && (
          <>
            <span className="text-muted-foreground">{t(($) => $.transcript.context_receipt_model)}</span>
            <span className="font-mono text-foreground">{receipt.model}</span>
          </>
        )}
        <span className="text-muted-foreground">{t(($) => $.transcript.context_receipt_session)}</span>
        <span className="text-foreground">
          {receipt.resumed_session
            ? t(($) => $.transcript.context_receipt_session_resumed)
            : receipt.fresh_retry
              ? t(($) => $.transcript.context_receipt_session_fresh_retry)
              : t(($) => $.transcript.context_receipt_session_new)}
        </span>
        <span className="text-muted-foreground">{t(($) => $.transcript.context_receipt_mcp)}</span>
        <span className="text-foreground">
          {receipt.mcp_servers.length > 0
            ? receipt.mcp_servers.join(", ")
            : t(($) => $.transcript.context_receipt_mcp_none)}
        </span>
        <span className="text-muted-foreground">{t(($) => $.transcript.context_receipt_direct)}</span>
        <span>{formatBytes(bytes.direct)}</span>
        <span className="text-muted-foreground">{t(($) => $.transcript.context_receipt_files)}</span>
        <div className="flex flex-wrap gap-x-2 text-muted-foreground">
          <span className="text-foreground">{formatBytes(bytes.files)}</span>
          <span>{t(($) => $.transcript.context_receipt_instruction_file_bytes, { size: formatBytes(bytes.instructionFiles) })}</span>
          <span>{t(($) => $.transcript.context_receipt_skill_package_bytes, { size: formatBytes(bytes.skillPackages) })}</span>
          {bytes.otherFiles > 0 && (
            <span>{t(($) => $.transcript.context_receipt_other_file_bytes, { size: formatBytes(bytes.otherFiles) })}</span>
          )}
        </div>
      </div>

      <table className="w-full table-fixed border-collapse">
        <thead>
          <tr className="border-b text-left text-muted-foreground">
            <th className="w-[31%] py-1.5 pr-2 font-normal">{t(($) => $.transcript.context_receipt_col_source)}</th>
            <th className="w-[max(15%,3.5rem)] py-1.5 pr-2 text-right font-normal sm:pr-3">{t(($) => $.transcript.context_receipt_col_size)}</th>
            <th className="w-[29%] py-1.5 pr-2 font-normal">{t(($) => $.transcript.context_receipt_col_delivery)}</th>
            <th className="py-1.5 font-normal">{t(($) => $.transcript.context_receipt_col_status)}</th>
          </tr>
        </thead>
        <tbody>
          {receipt.sources.map((s, i) => (
            <tr key={`${s.kind}-${s.name ?? ""}-${i}`} className="border-b align-top last:border-b-0">
              <td className={cn("py-1.5 pr-2 text-foreground", s.parent && "pl-3 text-muted-foreground")}>
                <div>
                  {/* eslint-disable-next-line no-restricted-syntax -- technical SHA-256 hash prefix */}
                  <span title={s.sha256 ? `sha256 ${s.sha256}` : undefined}>
                    {s.parent ? "└ " : ""}
                    {sourceLabel(s, t)}
                  </span>
                  {s.kind === "skill" && s.delivery === "file" && s.load !== "not_delivered" &&
                    s.skill_id && s.revision_id && s.skill_version !== undefined && (
                      <ReceiptSkillVersion
                        name={s.name || sourceLabel(s, t)}
                        skillId={s.skill_id}
                        revisionId={s.revision_id}
                        version={s.skill_version}
                      />
                    )}
                </div>
                {s.sha256 && <div className="font-mono text-micro text-muted-foreground">{s.sha256}</div>}
              </td>
              <td className="py-1.5 pr-2 text-right tabular-nums text-foreground sm:pr-3">
                <div>{formatBytes(s.bytes)}</div>
                {s.kind === "skill" && s.delivery === "file" && (
                  <div className="text-micro text-muted-foreground">{t(($) => $.transcript.context_receipt_package)}</div>
                )}
              </td>
              <td className="py-1.5 pr-3">
                <div
                  className={s.delivery === "file" ? "font-mono text-foreground" : "text-muted-foreground"}
                  title={sourcePath(s)}
                >
                  {s.delivery === "file" ? <DeliveryPath path={deliveryLabel(s, t)} /> : deliveryLabel(s, t)}
                </div>
              </td>
              <td className="py-1.5"><SourceStatus source={s} t={t} /></td>
            </tr>
          ))}
        </tbody>
      </table>

      <p className="text-micro text-muted-foreground">{t(($) => $.transcript.context_receipt_footnote)}</p>
    </div>
  );
}

type T = ReturnType<typeof useT<"agents">>["t"];

function sourceLabel(source: ContextReceiptSource, t: T): string {
  switch (source.kind) {
    case "runtime_brief":
      return t(($) => $.transcript.context_source_runtime_brief);
    case "agent_instructions":
      return t(($) => $.transcript.context_source_agent_instructions);
    case "project_description":
      return t(($) => $.transcript.context_source_project_description);
    case "existing_instructions":
      return t(($) => $.transcript.context_source_existing_instructions);
    case "task_prompt":
      return t(($) => $.transcript.context_source_task_prompt);
    case "skill":
      return t(($) => $.transcript.context_source_skill, { name: source.name ?? "" });
    default:
      return source.name ? `${source.kind}: ${source.name}` : source.kind;
  }
}

function deliveryLabel(source: ContextReceiptSource, t: T): string {
  switch (source.delivery) {
    case "file":
      return sourcePath(source) ?? t(($) => $.transcript.context_delivery_file);
    case "inline":
      return t(($) => $.transcript.context_delivery_inline);
    case "prompt":
      return t(($) => $.transcript.context_delivery_prompt);
    case "embedded":
      return t(($) => $.transcript.context_delivery_embedded);
    case "none":
      return source.kind === "skill" ? "—" : t(($) => $.transcript.context_delivery_none);
    default:
      return source.delivery;
  }
}

function SourceStatus({ source, t }: { source: ContextReceiptSource; t: T }) {
  if (source.parent) {
    return <span className="text-muted-foreground">{t(($) => $.transcript.context_receipt_same_as_brief)}</span>;
  }
  const tone = loadTone(source.load);
  return (
    <div className={cn("flex items-start gap-1.5", tone === "muted" && "text-muted-foreground")}>
      {tone !== "muted" && (
        <span aria-hidden className={cn("mt-1.5 size-1.5 shrink-0 rounded-full", tone === "ok" ? "bg-success" : "bg-warning")} />
      )}
      <div>{loadLabel(source, t)}</div>
    </div>
  );
}

function loadLabel(source: ContextReceiptSource, t: T) {
  switch (source.load) {
    case "delivered":
      return t(($) => $.transcript.context_load_delivered);
    case "verified":
      return t(($) => $.transcript.context_load_verified);
    case "verified_other_version":
    case "unverified": {
      // A prepared skill package has no per-run signal for reads or usage.
      if (source.kind === "skill" && source.delivery === "file" && source.load === "unverified") {
        return t(($) => $.transcript.context_load_written);
      }
      const evidence = source.load === "verified_other_version" && source.verified_version
        ? t(($) => $.transcript.context_load_verified_other_version, { version: source.verified_version })
        : t(($) => $.transcript.context_load_unverified);
      // Repository instructions can already exist before Multica writes the brief.
      if (source.delivery !== "file" || source.kind !== "runtime_brief") return evidence;
      return (
        <>
          <span>{t(($) => $.transcript.context_load_written)}</span>
          <div className="text-micro">{evidence}</div>
        </>
      );
    }
    case "not_delivered":
      return t(($) => $.transcript.context_load_not_delivered);
    default:
      return source.load;
  }
}
