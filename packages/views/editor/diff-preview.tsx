"use client";

/**
 * DiffPreview — unified diff / git patch renderer with per-file collapsible
 * sections, old/new line numbers, and addition/deletion statistics.
 */

import { useMemo, useState } from "react";
import { ChevronDown, ChevronRight, FileCode } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { CodeBlockStatic } from "./code-block-static";
import { parseUnifiedDiff, type DiffFile } from "./utils/parse-diff";

export function DiffPreview({
  text,
  wrap,
}: {
  text: string;
  wrap: boolean;
}) {
  const { t } = useT("editor");
  const parsed = useMemo(() => parseUnifiedDiff(text), [text]);
  const [collapsed, setCollapsed] = useState<Record<number, boolean>>({});

  if (parsed.files.length === 0) {
    return (
      <CodeBlockStatic
        language="diff"
        body={text}
        lineNumbers
        wrap={wrap}
        className="min-h-full"
      />
    );
  }

  const toggle = (index: number) =>
    setCollapsed((prev) => ({ ...prev, [index]: !prev[index] }));

  return (
    <div className="space-y-4 p-4" data-testid="diff-preview">
      <div className="flex flex-wrap items-center gap-3 border-b border-border pb-3 text-caption text-muted-foreground">
        <span>{t(($) => $.attachment.diff_files, { count: parsed.files.length })}</span>
        <span className="font-mono font-medium text-emerald-600 dark:text-emerald-400">
          +{parsed.totalAdditions}
        </span>
        <span className="font-mono font-medium text-rose-600 dark:text-rose-400">
          -{parsed.totalDeletions}
        </span>
      </div>
      {parsed.files.map((file, index) => (
        <DiffFileCard
          key={`${file.displayPath}:${index}`}
          file={file}
          collapsed={!!collapsed[index]}
          wrap={wrap}
          onToggle={() => toggle(index)}
        />
      ))}
    </div>
  );
}

function DiffFileCard({
  file,
  collapsed,
  wrap,
  onToggle,
}: {
  file: DiffFile;
  collapsed: boolean;
  wrap: boolean;
  onToggle: () => void;
}) {
  return (
    <section className="overflow-hidden rounded-lg border border-border bg-card">
      <button
        type="button"
        onClick={onToggle}
        aria-expanded={!collapsed}
        className="flex w-full items-center gap-2 border-b border-border bg-muted/40 px-3 py-2 text-left text-caption transition-colors hover:bg-muted/70"
      >
        {collapsed ? (
          <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
        ) : (
          <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
        )}
        <FileCode className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1 truncate font-mono font-medium text-foreground">
          {file.displayPath}
        </span>
        {file.additions > 0 && (
          <span className="shrink-0 font-mono text-emerald-600 dark:text-emerald-400">
            +{file.additions}
          </span>
        )}
        {file.deletions > 0 && (
          <span className="shrink-0 font-mono text-rose-600 dark:text-rose-400">
            -{file.deletions}
          </span>
        )}
      </button>
      {!collapsed && (
        <div className="overflow-x-auto font-mono text-xs leading-5">
          <table className="w-full border-collapse">
            <tbody>
              {file.lines.map((line, i) => {
                if (line.kind === "hunk") {
                  return (
                    <tr key={i} className="bg-muted/60 text-muted-foreground">
                      <td className="w-10 select-none border-r border-border/50 px-2 py-0.5 text-right" />
                      <td className="w-10 select-none border-r border-border/50 px-2 py-0.5 text-right" />
                      <td className="w-5 select-none px-1 py-0.5 text-center" />
                      <td className={cn("px-2 py-0.5", wrap ? "whitespace-pre-wrap break-all" : "whitespace-pre")}>
                        {line.content}
                      </td>
                    </tr>
                  );
                }
                const rowClass =
                  line.kind === "add"
                    ? "bg-emerald-500/12 text-foreground"
                    : line.kind === "del"
                      ? "bg-rose-500/12 text-foreground"
                      : line.kind === "meta"
                        ? "bg-muted/30 text-muted-foreground italic"
                        : "text-foreground";
                const gutterClass =
                  line.kind === "add"
                    ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300"
                    : line.kind === "del"
                      ? "bg-rose-500/15 text-rose-700 dark:text-rose-300"
                      : "text-muted-foreground";
                const marker = line.kind === "add" ? "+" : line.kind === "del" ? "-" : " ";
                return (
                  <tr key={i} className={rowClass}>
                    <td className={cn("w-10 select-none border-r border-border/40 px-2 py-0 text-right tabular-nums", gutterClass)}>
                      {line.oldLine ?? ""}
                    </td>
                    <td className={cn("w-10 select-none border-r border-border/40 px-2 py-0 text-right tabular-nums", gutterClass)}>
                      {line.newLine ?? ""}
                    </td>
                    <td className={cn("w-5 select-none px-1 py-0 text-center", gutterClass)}>
                      {marker}
                    </td>
                    <td className={cn("px-2 py-0", wrap ? "whitespace-pre-wrap break-all" : "whitespace-pre")}>
                      {line.content}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
