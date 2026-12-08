"use client";

import { useState } from "react";
import {
  Check,
  ChevronRight,
  FileCode,
  FilePen,
  GitBranch,
  GitPullRequest,
  ScrollText,
  Terminal,
  X,
} from "@multica/ui/icons";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import {
  DiffDetailSurface,
  FileWriteSurface,
  ToolDetailSurface,
} from "./detail-surfaces";
import type {
  RunCommandOutcome,
  RunFileOutcome,
  RunOutcome,
} from "./run-outcome";
import { formatStepDuration } from "./semantic-step";
import { unwrapToolOutput } from "./trace-event-presenter";

const INITIAL_VISIBLE_FILES = 5;
const INITIAL_VISIBLE_COMMANDS = 4;

function splitDisplayPath(path: string): { dir: string; file: string } {
  const slash = path.lastIndexOf("/");
  if (slash < 0) return { dir: "", file: path };
  const dir = path.slice(0, slash + 1);
  const file = path.slice(slash + 1);
  const parts = dir.split("/").filter(Boolean);
  const compactDir = parts.length > 3 ? `…/${parts.slice(-2).join("/")}/` : dir;
  return { dir: compactDir, file };
}

/**
 * Compact header pill for settled agent replies — zero vertical bloat while
 * closed; expands the inline `RunWorkDigest` drawer on click.
 */
export function WorkDigestTriggerPill({
  outcome,
  open,
  onClick,
  controlsId,
}: {
  outcome: RunOutcome | null;
  open: boolean;
  onClick: (event: React.MouseEvent<HTMLButtonElement>) => void;
  controlsId?: string;
}) {
  const { t } = useT("agents");
  const hasFiles = (outcome?.files.length ?? 0) > 0;
  const hasCommands = (outcome?.commandCount ?? 0) > 0;

  return (
    <button
      type="button"
      data-slot="work-digest-trigger"
      aria-expanded={open}
      aria-controls={open ? controlsId : undefined}
      onClick={onClick}
      className={cn(
        "inline-flex h-6 max-w-[18rem] items-center gap-1.5 rounded-md border px-2 text-micro transition-colors focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-ring",
        open
          ? "border-surface-border bg-surface-selected text-foreground"
          : "border-surface-border/80 bg-surface text-muted-foreground hover:bg-surface-hover hover:text-foreground",
      )}
    >
      {hasFiles ? (
        <FilePen aria-hidden className="size-3 shrink-0 text-brand" />
      ) : hasCommands ? (
        <Terminal aria-hidden className="size-3 shrink-0 text-muted-foreground" />
      ) : (
        <FileCode aria-hidden className="size-3 shrink-0 text-muted-foreground" />
      )}

      {outcome && (hasFiles || hasCommands) ? (
        <span className="flex min-w-0 items-center gap-1 truncate tabular-nums">
          {hasFiles && (
            <span className="shrink-0 font-medium text-foreground">
              {t(($) => $.transcript.outcome_files, { count: outcome.files.length })}
            </span>
          )}
          {hasFiles && outcome.addedLines > 0 && (
            <span className="shrink-0 font-mono text-success">+{outcome.addedLines}</span>
          )}
          {hasFiles && outcome.removedLines > 0 && (
            <span className="shrink-0 font-mono text-destructive">−{outcome.removedLines}</span>
          )}
          {hasFiles && hasCommands && (
            <span aria-hidden className="text-faint-foreground">·</span>
          )}
          {hasCommands && (
            <span className="truncate">
              {t(($) => $.transcript.outcome_commands, { count: outcome.commandCount })}
            </span>
          )}
        </span>
      ) : (
        <span className="truncate">{t(($) => $.transcript.digest_toggle)}</span>
      )}

      <ChevronRight
        aria-hidden
        className={cn(
          "size-3 shrink-0 text-faint-foreground transition-transform duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none",
          open && "rotate-90",
        )}
      />
    </button>
  );
}

function DigestFileRow({ file }: { file: RunFileOutcome }) {
  const [open, setOpen] = useState(false);
  const { dir, file: filename } = splitDisplayPath(file.path);
  const hasPreview = Boolean(file.diffLines?.length || file.fileWrite);

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <div className="min-w-0">
        <CollapsibleTrigger
          disabled={!hasPreview}
          title={file.path}
          className={cn(
            "flex w-full min-w-0 items-center gap-1.5 rounded-sm px-1.5 py-1 text-left text-caption transition-colors",
            hasPreview
              ? "cursor-pointer hover:bg-surface-hover focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-ring"
              : "cursor-default",
            open && "bg-surface-selected/70",
          )}
        >
          <ChevronRight
            aria-hidden
            className={cn(
              "size-3 shrink-0 text-faint-foreground transition-transform duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none",
              open && "rotate-90",
              !hasPreview && "invisible",
            )}
          />
          <FilePen
            aria-hidden
            className={cn(
              "size-3.5 shrink-0",
              open ? "text-brand" : "text-muted-foreground",
            )}
          />
          <span className="min-w-0 flex-1 truncate font-mono text-micro">
            {dir && <span className="text-muted-foreground">{dir}</span>}
            <span className="text-foreground">{filename}</span>
          </span>
          <span className="flex shrink-0 items-center gap-1.5 font-mono text-micro tabular-nums">
            {file.addedLines > 0 && <span className="text-success">+{file.addedLines}</span>}
            {file.removedLines > 0 && (
              <span className="text-destructive">−{file.removedLines}</span>
            )}
          </span>
        </CollapsibleTrigger>

        {hasPreview && (
          <CollapsibleContent>
            <div className="mt-1 mb-1.5 overflow-hidden rounded-md border border-border/80 bg-surface">
              {file.diffLines && file.diffLines.length > 0 ? (
                <DiffDetailSurface lines={file.diffLines} path={file.path} />
              ) : file.fileWrite ? (
                <FileWriteSurface
                  text={file.fileWrite.text}
                  lineCount={file.fileWrite.lineCount}
                  path={file.path}
                />
              ) : null}
            </div>
          </CollapsibleContent>
        )}
      </div>
    </Collapsible>
  );
}

function DigestCommandRow({ cmd }: { cmd: RunCommandOutcome }) {
  const { t } = useT("agents");
  const [open, setOpen] = useState(false);
  const outputText = cmd.output ? unwrapToolOutput(cmd.output).trim() : "";
  const hasOutput = outputText.length > 0;
  const duration = formatStepDuration(cmd.durationMs);

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <div className="min-w-0">
        <CollapsibleTrigger
          disabled={!hasOutput}
          title={cmd.command}
          className={cn(
            "flex w-full min-w-0 items-center gap-1.5 rounded-sm px-1.5 py-1 text-left text-caption transition-colors",
            hasOutput
              ? "cursor-pointer hover:bg-surface-hover focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-ring"
              : "cursor-default",
            open && "bg-surface-selected/70",
          )}
        >
          <Terminal aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="min-w-0 flex-1 truncate font-mono text-micro text-foreground">
            {cmd.command}
          </span>
          <span className="flex shrink-0 items-center gap-1 text-micro tabular-nums text-muted-foreground">
            {cmd.status === "passed" && (
              <span className="inline-flex items-center gap-0.5 text-success">
                <Check aria-hidden className="size-3" />
                <span>{t(($) => $.transcript.step_exit_passed)}</span>
              </span>
            )}
            {cmd.status === "failed" && (
              <span className="inline-flex items-center gap-0.5 text-destructive">
                <X aria-hidden className="size-3" />
                <span>{t(($) => $.transcript.step_exit_failed)}</span>
              </span>
            )}
            {duration && (
              <>
                {(cmd.status === "passed" || cmd.status === "failed") && (
                  <span aria-hidden className="text-faint-foreground">·</span>
                )}
                <span className="text-faint-foreground">{duration}</span>
              </>
            )}
            {hasOutput && (
              <ChevronRight
                aria-hidden
                className={cn(
                  "size-3 shrink-0 text-faint-foreground transition-transform duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none",
                  open && "rotate-90",
                )}
              />
            )}
          </span>
        </CollapsibleTrigger>

        {hasOutput && (
          <CollapsibleContent>
            <div className="mt-1 mb-1.5 overflow-hidden rounded-md border border-border/70 bg-surface">
              <ToolDetailSurface text={outputText} />
            </div>
          </CollapsibleContent>
        )}
      </div>
    </Collapsible>
  );
}

/**
 * Intermediate Work Digest surface bridging the 1-line collapsed run chip and
 * the full `AgentTranscriptDialog`. Displays touched files with inline
 * syntax-highlighted diffs, verification commands with honest exit states,
 * branch/PR artifacts, and one-click escalation to full steps or full log.
 */
export function RunWorkDigest({
  outcome,
  branch,
  stepCount,
  stepsOpen,
  onToggleSteps,
  onOpenFullLog,
  className,
}: {
  outcome: RunOutcome;
  branch?: string | null;
  stepCount?: number;
  stepsOpen?: boolean;
  onToggleSteps?: () => void;
  onOpenFullLog?: (event: React.MouseEvent<HTMLButtonElement>) => void;
  className?: string;
}) {
  const { t } = useT("agents");
  const [showAllFiles, setShowAllFiles] = useState(false);
  const [showAllCommands, setShowAllCommands] = useState(false);

  const visibleFiles = showAllFiles
    ? outcome.files
    : outcome.files.slice(0, INITIAL_VISIBLE_FILES);
  const hiddenFilesCount = outcome.files.length - visibleFiles.length;

  const visibleCommands = showAllCommands
    ? outcome.commands
    : outcome.commands.slice(0, INITIAL_VISIBLE_COMMANDS);
  const hiddenCommandsCount = outcome.commands.length - visibleCommands.length;

  return (
    <div
      data-slot="run-work-digest"
      className={cn(
        "min-w-0 overflow-hidden rounded-lg border border-surface-border bg-muted/35 dark:bg-surface-raised/45",
        className,
      )}
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-border/80 px-2.5 py-1.5 text-micro text-muted-foreground">
        <span className="inline-flex items-center gap-1.5 text-caption font-medium text-foreground">
          <FileCode aria-hidden className="size-3.5 text-muted-foreground" />
          {t(($) => $.transcript.digest_title)}
        </span>

        {outcome.pullRequests.map((pr) => (
          <a
            key={pr.url}
            href={pr.url}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1 rounded-md bg-success/10 px-2 py-0.5 font-mono text-micro text-success transition-colors hover:bg-success/15"
          >
            <GitPullRequest aria-hidden className="size-3 shrink-0" />
            <span>{t(($) => $.transcript.digest_pr_label, { number: pr.number })}</span>
          </a>
        ))}

        {branch && (
          <span
            title={branch}
            className="inline-flex max-w-[14rem] items-center gap-1 rounded-xs bg-muted px-1.5 py-0.5 font-mono text-micro text-muted-foreground"
          >
            <GitBranch aria-hidden className="size-3 shrink-0" />
            <span className="truncate">{branch}</span>
          </span>
        )}

        <div className="ml-auto flex shrink-0 items-center gap-2">
          {onToggleSteps && typeof stepCount === "number" && stepCount > 0 && (
            <button
              type="button"
              onClick={onToggleSteps}
              aria-expanded={Boolean(stepsOpen)}
              className="inline-flex items-center gap-1 rounded-xs px-1 py-0.5 text-micro text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span>{t(($) => $.transcript.digest_show_steps, { count: stepCount })}</span>
              <ChevronRight
                aria-hidden
                className={cn(
                  "size-3 transition-transform duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none",
                  stepsOpen && "rotate-90",
                )}
              />
            </button>
          )}
          {onOpenFullLog && (
            <button
              type="button"
              onClick={onOpenFullLog}
              className="inline-flex items-center gap-1 rounded-xs px-1 py-0.5 text-micro font-medium text-foreground transition-colors hover:text-brand focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-ring"
            >
              <ScrollText aria-hidden className="size-3" />
              <span>{t(($) => $.transcript.digest_open_full_log)}</span>
            </button>
          )}
        </div>
      </div>

      {outcome.files.length > 0 && (
        <div className="space-y-0.5 px-1.5 py-1.5">
          {visibleFiles.map((file) => (
            <DigestFileRow key={file.path} file={file} />
          ))}
          {hiddenFilesCount > 0 && (
            <button
              type="button"
              onClick={() => setShowAllFiles(true)}
              className="px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:text-foreground"
            >
              {t(($) => $.transcript.digest_more_files, { count: hiddenFilesCount })}
            </button>
          )}
        </div>
      )}

      {outcome.commands.length > 0 && (
        <div
          className={cn(
            "space-y-0.5 px-1.5 py-1.5",
            outcome.files.length > 0 && "border-t border-border/70",
          )}
        >
          {visibleCommands.map((cmd) => (
            <DigestCommandRow key={cmd.stepSeq} cmd={cmd} />
          ))}
          {hiddenCommandsCount > 0 && (
            <button
              type="button"
              onClick={() => setShowAllCommands(true)}
              className="px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:text-foreground"
            >
              {t(($) => $.transcript.digest_more_commands, { count: hiddenCommandsCount })}
            </button>
          )}
        </div>
      )}
    </div>
  );
}
