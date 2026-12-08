import { stripShellWrapper, traceEventDetail, type TraceDiffLine } from "./trace-event-presenter";
import { parseCommandExitStatus, type CommandExitStatus } from "./semantic-step";
import { redactSecrets } from "./redact";
import { callDetailsHidden } from "./tool-details-hidden";
import type { TraceStep } from "./build-steps";

export interface RunFileOutcome {
  path: string;
  changeKind: "add" | "update" | "delete";
  addedLines: number;
  removedLines: number;
  /** Sequence number of the latest step that touched this file. */
  stepSeq: number;
  /** Preview diff lines from the latest edit/patch on this file, if available. */
  diffLines?: TraceDiffLine[];
  /** Whole-file content when created/overwritten without a prior diff. */
  fileWrite?: { text: string; lineCount: number };
}

export interface RunCommandOutcome {
  command: string;
  stepSeq: number;
  durationMs?: number;
  status: CommandExitStatus;
  output?: string;
}

export interface RunPullRequestRef {
  url: string;
  repo: string;
  number: number;
}

/**
 * What a run produced, aggregated from the calls it made.
 *
 * This is the layer most readers actually want: "what did it do, can I trust
 * it" is answerable from the files it touched, the commands it ran, and any
 * PRs it opened — without reading a single step. Everything here is derived
 * honestly from data we already persist: command pass/fail is only set when
 * the output explicitly carries an exit code, never guessed.
 */
export interface RunOutcome {
  /** Distinct paths touched, in first-touch order. */
  paths: string[];
  addedLines: number;
  removedLines: number;
  commandCount: number;
  /** Per-file aggregated changes in first-touch order, for Work Digest. */
  files: RunFileOutcome[];
  /** Shell commands executed during the run, in stream order. */
  commands: RunCommandOutcome[];
  /** GitHub pull request links emitted by tool outputs during the run. */
  pullRequests: RunPullRequestRef[];
}

const GITHUB_PR_URL_RE = /https:\/\/github\.com\/([A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+)\/pull\/(\d+)\b/g;

function extractPullRequests(text: string | undefined, seen: Set<string>, out: RunPullRequestRef[]) {
  if (!text) return;
  for (const match of text.matchAll(GITHUB_PR_URL_RE)) {
    const url = match[0];
    const repo = match[1];
    const num = Number.parseInt(match[2] ?? "", 10);
    if (!url || !repo || !Number.isFinite(num) || seen.has(url)) continue;
    seen.add(url);
    out.push({ url, repo, number: num });
  }
}

function isEmpty(outcome: RunOutcome): boolean {
  return (
    outcome.paths.length === 0 &&
    outcome.commandCount === 0 &&
    outcome.pullRequests.length === 0
  );
}

export function buildRunOutcome(
  steps: TraceStep[],
  options?: { formatText?: (text: string) => string },
): RunOutcome | null {
  const paths: string[] = [];
  const fileMap = new Map<string, RunFileOutcome>();
  const commands: RunCommandOutcome[] = [];
  const pullRequests: RunPullRequestRef[] = [];
  const seenPrs = new Set<string>();
  let addedLines = 0;
  let removedLines = 0;
  let commandCount = 0;

  const ensureFile = (
    path: string,
    changeKind: "add" | "update" | "delete",
    stepSeq: number,
  ): RunFileOutcome | null => {
    if (path.length === 0) return null;
    const existing = fileMap.get(path);
    if (existing) {
      existing.stepSeq = stepSeq;
      if (changeKind === "delete") existing.changeKind = "delete";
      return existing;
    }
    const created: RunFileOutcome = {
      path,
      changeKind,
      addedLines: 0,
      removedLines: 0,
      stepSeq,
    };
    paths.push(path);
    fileMap.set(path, created);
    return created;
  };

  for (const step of steps) {
    if (step.kind !== "call" || !step.call) continue;
    // Never leak hidden tool inputs or outputs into Work Digest summaries.
    if (callDetailsHidden(step)) continue;

    extractPullRequests(step.result?.output, seenPrs, pullRequests);
    const detail = traceEventDetail(step.call);

    switch (detail.kind) {
      case "diff": {
        const entry = ensureFile(detail.path, "update", step.seq);
        let add = 0;
        let rem = 0;
        for (const line of detail.lines) {
          if (line.kind === "add") add += 1;
          else if (line.kind === "remove") rem += 1;
        }
        addedLines += add;
        removedLines += rem;
        if (entry) {
          entry.addedLines += add;
          entry.removedLines += rem;
          entry.diffLines = detail.lines;
          entry.fileWrite = undefined;
        }
        break;
      }
      case "file": {
        const entry = ensureFile(detail.path, "add", step.seq);
        addedLines += detail.lineCount;
        if (entry) {
          entry.addedLines += detail.lineCount;
          entry.fileWrite = { text: detail.text, lineCount: detail.lineCount };
          entry.diffLines = undefined;
        }
        break;
      }
      case "patch": {
        for (const file of detail.files) {
          const kind =
            file.changeKind === "add" || file.changeKind === "delete"
              ? file.changeKind
              : "update";
          const entry = ensureFile(file.path, kind, step.seq);
          if (file.body.kind === "diff") {
            let add = 0;
            let rem = 0;
            for (const line of file.body.lines) {
              if (line.kind === "add") add += 1;
              else if (line.kind === "remove") rem += 1;
            }
            addedLines += add;
            removedLines += rem;
            if (entry) {
              entry.addedLines += add;
              entry.removedLines += rem;
              entry.diffLines = file.body.lines;
              entry.fileWrite = undefined;
            }
          } else if (file.body.kind === "file") {
            addedLines += file.body.lineCount;
            if (entry) {
              entry.addedLines += file.body.lineCount;
              entry.fileWrite = { text: file.body.text, lineCount: file.body.lineCount };
              entry.diffLines = undefined;
            }
          }
        }
        break;
      }
      case "command":
      case "text": {
        // Shell-shaped by input, not by tool name: every backend names its
        // shell differently (Bash, shell, run_command, terminal) but they all
        // pass the command in a `command` string.
        const rawCmd = step.call.input?.command;
        if (typeof rawCmd === "string") {
          commandCount += 1;
          const stripped = stripShellWrapper(rawCmd);
          const formatted = options?.formatText ? options.formatText(stripped) : stripped;
          const cmd = redactSecrets(formatted).trim();
          if (cmd) {
            commands.push({
              command: cmd,
              stepSeq: step.seq,
              durationMs: step.durationMs,
              status: parseCommandExitStatus(step.result?.output),
              output: step.result?.output ? redactSecrets(step.result.output) : undefined,
            });
          }
        }
        break;
      }
    }
  }

  const files = paths.map((p) => fileMap.get(p)!);
  const outcome: RunOutcome = {
    paths,
    addedLines,
    removedLines,
    commandCount,
    files,
    commands,
    pullRequests,
  };
  // A run that read files and posted a comment produced nothing this row can
  // name; showing "0 files · 0 commands" would read as "it did nothing".
  return isEmpty(outcome) ? null : outcome;
}
