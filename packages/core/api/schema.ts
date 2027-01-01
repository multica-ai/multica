import type { ZodType } from "zod";
import { type Logger, noopLogger } from "../logger";

// Module-level logger for schema warnings. Defaults to no-op so test
// runs don't spam stderr; the platform layer wires a real logger via
// `setSchemaLogger` at app boot.
let schemaLogger: Logger = noopLogger;

export function setSchemaLogger(logger: Logger): void {
  schemaLogger = logger;
}

export interface ParseOptions {
  /** Endpoint identifier used in the warning log so we can grep for which
   *  contract drifted in production telemetry. */
  endpoint: string;
  /** Keep the payload out of the log. Set this for responses that carry
   *  secrets or personal data: the warning then records the top-level field
   *  names and each issue's code / expected type, never a value and never a
   *  nested key that could name one. */
  redactPayload?: boolean;
}

// Top-level field names only: enough to see which part of the contract
// drifted, and nothing that could itself be a value.
function receivedFieldNames(data: unknown): string[] | null {
  if (typeof data !== "object" || data === null || Array.isArray(data)) return null;
  return Object.keys(data as Record<string, unknown>);
}

/**
 * Validate a JSON value parsed from an API response against a zod schema,
 * returning the parsed value on success or `fallback` on failure.
 *
 * On failure we log a warning with the endpoint and zod's structured error,
 * but never throw — the UI layer must keep rendering. This is the boundary
 * defense that turns "API contract drifted" from a white-screen incident
 * into a degraded-but-rendering page.
 *
 * The return type is anchored to `T` (inferred from `fallback`), not to the
 * schema's `z.infer` type. Schemas are intentionally **lenient** — string
 * enums kept as `z.string()` so an unknown enum value still parses, etc. —
 * so the parsed runtime value can be wider than the strict TS type at the
 * call site. The caller asserts compatibility by typing the fallback to the
 * expected `T`; downstream code is already responsible for handling unknown
 * enum values via `default`-bearing switches and optional chaining.
 */
export function parseWithFallback<T>(
  data: unknown,
  schema: ZodType,
  fallback: T,
  opts: ParseOptions,
): T {
  const result = schema.safeParse(data);
  if (result.success) return result.data as T;
  if (opts.redactPayload) {
    schemaLogger.warn(
      `API response failed schema validation: ${opts.endpoint}`,
      {
        endpoint: opts.endpoint,
        issues: result.error.issues.map((issue) => {
          const loose = issue as unknown as { code?: unknown; path?: unknown; expected?: unknown };
          return {
            code: loose.code,
            // Only the top-level field: a nested path can name a secret's key.
            field: Array.isArray(loose.path) ? loose.path.slice(0, 1) : [],
            expected: typeof loose.expected === "string" ? loose.expected : undefined,
          };
        }),
        receivedFields: receivedFieldNames(data),
      },
    );
    return fallback;
  }
  schemaLogger.warn(
    `API response failed schema validation: ${opts.endpoint}`,
    {
      endpoint: opts.endpoint,
      issues: result.error.issues,
      received: data,
    },
  );
  return fallback;
}
