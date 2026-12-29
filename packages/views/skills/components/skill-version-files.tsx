"use client";

import { useEffect, useId, useMemo, useState, type ReactNode } from "react";
import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import type { SkillVersion } from "@multica/core/types";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { UI_INDICATOR_SPRING } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { SkillMarkdownLinkProvider } from "../markdown-links";
import { FileViewer, type FileMode } from "./file-viewer";

const SKILL_MD = "SKILL.md";

/** Read-only files from one saved snapshot. Only the history tab supplies a restore action. */
export function SkillVersionFiles({
  detail,
  children,
}: {
  detail: SkillVersion | undefined;
  children?: ReactNode;
}) {
  const { t } = useT("skills");
  const [selectedPath, setSelectedPath] = useState(SKILL_MD);
  const [mode, setMode] = useState<FileMode>("preview");
  const fileMap = useMemo(() => {
    const map = new Map<string, string>();
    map.set(SKILL_MD, detail?.content ?? "");
    for (const file of detail?.files ?? []) {
      map.set(file.path, file.content);
    }
    return map;
  }, [detail]);
  const filePaths = useMemo(() => Array.from(fileMap.keys()), [fileMap]);
  useEffect(() => {
    if (!filePaths.includes(selectedPath)) setSelectedPath(SKILL_MD);
  }, [filePaths, selectedPath]);
  const selectedContent = fileMap.get(selectedPath) ?? "";

  return (
    <>
      <div className="flex h-10 shrink-0 items-center gap-3 border-b px-3 sm:px-4">
        <div
          role="tablist"
          aria-label={t(($) => $.detail.files.list_aria)}
          className="flex min-w-0 items-center gap-1 overflow-x-auto"
        >
          {filePaths.map((p) => (
            <button
              key={p}
              type="button"
              role="tab"
              aria-selected={p === selectedPath}
              onClick={() => setSelectedPath(p)}
              className={cn(
                "h-6 shrink-0 rounded-xs px-2 font-mono text-caption transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
                p === selectedPath
                  ? "bg-muted text-foreground"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              {p}
            </button>
          ))}
        </div>
        <div className="ml-auto flex shrink-0 items-center gap-1">
          <VersionModeToggle mode={mode} onModeChange={setMode} />
          {children}
        </div>
      </div>

      <div className="min-h-0 flex-1">
        {!detail ? (
          <div className="space-y-3 p-4">
            <Skeleton className="h-4 w-full" />
            <Skeleton className="h-4 w-3/4" />
          </div>
        ) : (
          <SkillMarkdownLinkProvider
            currentPath={selectedPath}
            fileMap={fileMap}
            onOpen={(path) => {
              setSelectedPath(path);
              setMode("preview");
            }}
          >
            <FileViewer
              key={`${detail.id}:${selectedPath}`}
              path={selectedPath}
              content={selectedContent}
              mode={mode}
              readOnly
              onChange={() => {}}
            />
          </SkillMarkdownLinkProvider>
        )}
      </div>
    </>
  );
}

function VersionModeToggle({
  mode,
  onModeChange,
}: {
  mode: FileMode;
  onModeChange: (mode: FileMode) => void;
}) {
  const { t } = useT("skills");
  const indicatorId = useId();
  const reduceMotion = useReducedMotion();
  return (
    <div
      role="group"
      aria-label={t(($) => $.detail.files.mode_aria)}
      className="flex items-center gap-0.5 rounded-lg bg-muted p-0.5"
    >
      {(["preview", "raw"] as const).map((value) => {
        const active = mode === value;
        return (
          <button
            key={value}
            type="button"
            aria-pressed={active}
            onClick={() => onModeChange(value)}
            className={cn(
              "relative h-6 rounded-md px-2 text-caption font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
              active ? "text-foreground" : "text-muted-foreground hover:text-foreground",
            )}
          >
            {active && (
              <motion.span
                layoutId={indicatorId}
                transition={reduceMotion ? { duration: 0 } : UI_INDICATOR_SPRING}
                aria-hidden="true"
                data-slot="version-mode-indicator"
                className="pointer-events-none absolute inset-0 rounded-md bg-surface shadow-surface"
              />
            )}
            <span className="relative z-10">
              {value === "preview"
                ? t(($) => $.detail.files.mode_preview)
                : t(($) => $.detail.files.mode_raw)}
            </span>
          </button>
        );
      })}
    </div>
  );
}
