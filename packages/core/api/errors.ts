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

/** The person closed the second step a request asked for, so it was not sent again. */
export class SecondFactorCancelledError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "SecondFactorCancelledError";
  }
}

/**
 * True only when the server has no such route, which is how a server older than
 * the client answers a newer endpoint: chi's default 404 is plain text.
 *
 * Not every 404 means that. When the route exists but the record is deleted or
 * not visible, the server sends a JSON 404, and telling that user to update the
 * server is wrong advice. `body` is the discriminator: the client leaves it
 * undefined when the response was not JSON.
 */
export function isMissingRouteError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 404 && err.body === undefined;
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
