"use client";

import { Component, type ErrorInfo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../ui/button";

export interface ErrorBoundaryProps {
  children: ReactNode;
  /** Element rendered when the boundary catches. Receives `reset` so the
   *  fallback can offer a "try again" button. Defaults to a small inline
   *  panel suitable for a section, not a full-page takeover. */
  fallback?: (args: { error: Error; reset: () => void }) => ReactNode;
  /** Hook for telemetry/logging. Called with the captured error and the
   *  React error info (component stack). */
  onError?: (error: Error, info: ErrorInfo) => void;
  /** When any value in this array changes between renders, the boundary
   *  resets. Use this to auto-recover when navigating to a new resource
   *  (e.g. a different issueId) without forcing the user to click "retry". */
  resetKeys?: ReadonlyArray<unknown>;
}

interface ErrorBoundaryState {
  error: Error | null;
}

const INITIAL_STATE: ErrorBoundaryState = { error: null };

const CHUNK_RELOAD_KEY = "multica:chunk-reloaded-errors";
const MAX_RECORDED_CHUNK_ERRORS = 20;

function chunkErrorKey(error: unknown): string {
  if (error == null) return "unknown";
  if (typeof error === "string") return error.trim() || "unknown";
  if (typeof error === "object") {
    const name =
      "name" in error ? String((error as { name?: unknown }).name ?? "") : "";
    const message =
      error instanceof Error
        ? error.message
        : "message" in error
          ? String((error as { message?: unknown }).message ?? "")
          : "";
    const key = `${name}:${message}`.trim();
    return key && key !== ":" ? key : "unknown";
  }
  return String(error);
}

/** True when a lazy route or UI chunk failed to load, usually after a deploy replaced hashed files. */
export function isChunkLoadError(error: unknown): boolean {
  if (error == null) return false;
  const name =
    typeof error === "object" && error !== null && "name" in error
      ? String((error as { name?: unknown }).name ?? "")
      : "";
  const message =
    error instanceof Error
      ? error.message
      : typeof error === "string"
        ? error
        : "";
  if (name === "ChunkLoadError") return true;
  return /Failed to load chunk\b|Loading chunk [\w-]+ failed|Loading CSS chunk [\w-]+ failed|Failed to fetch dynamically imported module|error loading dynamically imported module|Importing a module script failed/i.test(
    message,
  );
}

/** Reload once for a given stale chunk error, staying on the error screen if the same error recurs or storage is unavailable. */
export function reloadOnceForStaleChunk(error?: unknown): boolean {
  if (typeof window === "undefined") return false;
  const key = chunkErrorKey(error);
  try {
    const raw = window.sessionStorage.getItem(CHUNK_RELOAD_KEY);
    let seen: string[] = [];
    if (raw) {
      try {
        const parsed: unknown = JSON.parse(raw);
        if (Array.isArray(parsed)) {
          seen = parsed.filter((item): item is string => typeof item === "string");
        }
      } catch {
        seen = [];
      }
    }
    if (seen.includes(key)) {
      return false;
    }
    const next = [...seen, key].slice(-MAX_RECORDED_CHUNK_ERRORS);
    window.sessionStorage.setItem(CHUNK_RELOAD_KEY, JSON.stringify(next));
  } catch {
    // Without storage we cannot guard against an infinite reload loop; leave the manual button.
    return false;
  }
  window.location.reload();
  return true;
}

/**
 * Section-level error boundary. Wrap individual UI sections (the timeline,
 * the comment list, a sidebar panel) so a render-time crash in one section
 * does not blank the whole page.
 *
 * For full-page takeovers prefer route-level error UIs (Next.js error.tsx,
 * router error elements). This component is for the in-page recovery case.
 */
export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  state: ErrorBoundaryState = INITIAL_STATE;

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { error };
  }

  override componentDidCatch(error: Error, info: ErrorInfo): void {
    this.props.onError?.(error, info);
    // Log unconditionally so a missing onError doesn't swallow the trace.
    // Console is fine here — the platform logger isn't bound to UI yet.
    console.error("ErrorBoundary caught:", error, info.componentStack);
  }

  override componentDidUpdate(prevProps: ErrorBoundaryProps): void {
    if (this.state.error == null) return;
    const prev = prevProps.resetKeys;
    const next = this.props.resetKeys;
    if (!prev || !next) return;
    if (prev.length !== next.length) {
      this.reset();
      return;
    }
    for (let i = 0; i < prev.length; i++) {
      if (!Object.is(prev[i], next[i])) {
        this.reset();
        return;
      }
    }
  }

  reset = (): void => {
    this.setState(INITIAL_STATE);
  };

  override render(): ReactNode {
    const { error } = this.state;
    if (error == null) return this.props.children;
    if (this.props.fallback) {
      return this.props.fallback({ error, reset: this.reset });
    }
    return <DefaultFallback error={error} reset={this.reset} />;
  }
}

function DefaultFallback({ error, reset }: { error: Error; reset: () => void }) {
  const { t } = useTranslation("ui");
  const chunkError = isChunkLoadError(error);
  return (
    <div
      role="alert"
      className="flex flex-col items-start gap-3 rounded-md border border-dashed border-border bg-muted/30 p-4 text-body"
    >
      <div className="space-y-1">
        <p className="font-medium text-foreground">
          {t(($) => $.error_boundary.title)}
        </p>
        <p className="text-muted-foreground">
          {chunkError
            ? t(($) => $.error_boundary.chunk_description)
            : error.message || t(($) => $.error_boundary.description)}
        </p>
      </div>
      <Button
        size="sm"
        variant="outline"
        onClick={chunkError ? () => window.location.reload() : reset}
      >
        {chunkError ? t(($) => $.error_boundary.reload) : t(($) => $.error_boundary.try_again)}
      </Button>
    </div>
  );
}
