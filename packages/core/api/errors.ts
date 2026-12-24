// The API error type and its readers live apart from client.ts so code that
// only needs to recognize a failure does not load the whole client, and with
// it every response schema.

export class ApiError extends Error {
  readonly status: number;
  readonly statusText: string;
  // Raw decoded JSON body (when the server returned one). Carries structured
  // error fields like `code` so callers can branch on machine-readable
  // identifiers instead of pattern-matching the human-readable message.
  readonly body?: unknown;
  // How long the server asked the client to wait before trying again, from a
  // `Retry-After` header (seconds or an HTTP date). Absent when not sent.
  readonly retryAfterMs?: number;

  constructor(message: string, status: number, statusText: string, body?: unknown, retryAfterMs?: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.statusText = statusText;
    this.body = body;
    if (retryAfterMs !== undefined) this.retryAfterMs = retryAfterMs;
  }
}

/**
 * Nobody will say how this request went: the server may have it, or may still
 * get it. A TypeError, as for any other lost connection.
 */
export class UnansweredError extends TypeError {
  constructor() {
    super("No answer");
    this.name = "UnansweredError";
  }
}

// errorCode extracts the stable `code` a handler attaches to a failure
// (writeErrorCode), so a caller can render its own localized sentence instead
// of toasting the server's English one. Returns undefined for a non-ApiError,
// or a server that did not send one — the caller then falls back to
// err.message, which is what every endpoint that has not adopted this yet
// produces.
export function errorCode(err: unknown): string | undefined {
  if (err instanceof ApiError && err.body && typeof err.body === "object") {
    const code = (err.body as { code?: unknown }).code;
    if (typeof code === "string" && code.length > 0) return code;
  }
  return undefined;
}
