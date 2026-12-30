// Report React list key warnings after rendering so cleanup still runs.
import { format } from "node:util";
import { afterEach, beforeEach } from "vitest";

const FATAL_REACT_ERROR_PATTERNS: readonly RegExp[] = [
  /Encountered two children with the same key/i,
  /Each child in a list should have a unique "key" prop/i,
];

const GUARD_KEY = Symbol.for("multica.vitest.reactConsoleGuard");

interface GuardState {
  recorded: string[];
}

export function matchFatalReactConsoleError(args: unknown[]): string | null {
  const [first, ...rest] = args;
  if (typeof first !== "string") return null;
  const message = format(first, ...rest);
  for (const pattern of FATAL_REACT_ERROR_PATTERNS) {
    if (pattern.test(message)) {
      return message;
    }
  }
  return null;
}

function getGuardState(): GuardState | undefined {
  return (globalThis as Record<PropertyKey, unknown>)[GUARD_KEY] as GuardState | undefined;
}

export function consumeRecordedReactConsoleErrors(): string[] {
  const state = getGuardState();
  if (!state) return [];
  return state.recorded.splice(0, state.recorded.length);
}

function installGuard(): GuardState {
  const existing = getGuardState();
  if (existing) return existing;

  const originalConsoleError = console.error.bind(console);
  const state: GuardState = {
    recorded: [],
  };
  (globalThis as Record<PropertyKey, unknown>)[GUARD_KEY] = state;

  console.error = (...args: unknown[]) => {
    const matched = matchFatalReactConsoleError(args);
    if (matched) {
      state.recorded.push(matched);
    }
    originalConsoleError(...args);
  };

  return state;
}

const guardState = installGuard();

beforeEach(() => {
  guardState.recorded.length = 0;
});

afterEach(() => {
  if (guardState.recorded.length === 0) return;
  const errors = guardState.recorded.splice(0, guardState.recorded.length);
  throw new Error(
    `Unexpected React console.error (${errors.length}):\n${errors.map((e) => `  - ${e}`).join("\n")}`,
  );
});
