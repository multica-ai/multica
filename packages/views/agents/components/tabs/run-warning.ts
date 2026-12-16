import type { useT } from "../../../i18n";

type AgentsT = ReturnType<typeof useT<"agents">>["t"];

// A completed run may carry warnings in
// `result.warnings` (server/pkg/protocol/run_warning.go). `result`
// is untyped server JSON, so it is read defensively and anything unexpected
// yields no label.

const SAFEGUARDS_INTERRUPTED = "safeguards_interrupted";

type RunWarning = { code: string; category?: string };

function readRunWarnings(result: unknown): RunWarning[] {
  if (!result || typeof result !== "object") return [];
  const warnings = (result as { warnings?: unknown }).warnings;
  if (!Array.isArray(warnings)) return [];
  const out: RunWarning[] = [];
  for (const item of warnings) {
    if (!item || typeof item !== "object") continue;
    const { code, category } = item as { code?: unknown; category?: unknown };
    if (typeof code !== "string" || code === "") continue;
    out.push({ code, category: typeof category === "string" && category ? category : undefined });
  }
  return out;
}

/**
 * Localized label for the first warning of a completed run, or `null` when it
 * has none. Other statuses explain themselves through their failure reason.
 */
export function runWarningLabel(
  task: { status: string; result?: unknown },
  t: AgentsT,
): string | null {
  if (task.status !== "completed") return null;
  const [warning] = readRunWarnings(task.result);
  if (!warning) return null;
  if (warning.code === SAFEGUARDS_INTERRUPTED) {
    return warning.category
      ? t(($) => $.task_failure.run_warnings.safeguards_interrupted_category, { category: warning.category })
      : t(($) => $.task_failure.run_warnings.safeguards_interrupted);
  }
  return t(($) => $.task_failure.run_warnings.unknown);
}
