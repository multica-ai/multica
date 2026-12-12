import { ApiError, errorCode } from "@multica/core/api";
import type { useT } from "../i18n";

type IssuesT = ReturnType<typeof useT<"issues">>["t"];

// The server refuses a comment over its length limit with a 413:
// field_too_long carries the limit and the comment's length, and a body too
// large to read carries neither. Both tell the writer to attach the text.
// `locale` is the UI locale from `useLocale()`, used to format the counts.
export function commentWriteErrorMessage(err: unknown, t: IssuesT, fallback: string, locale: string): string {
  if (errorCode(err) === "field_too_long") {
    const { max_chars: max, actual_chars: actual } = (err as ApiError).body as {
      max_chars?: unknown;
      actual_chars?: unknown;
    };
    if (typeof max === "number" && typeof actual === "number") {
      return t(($) => $.comment.too_long, {
        max: max.toLocaleString(locale),
        actual: actual.toLocaleString(locale),
      });
    }
  }
  if (err instanceof ApiError && err.status === 413) {
    return t(($) => $.comment.too_large);
  }
  return err instanceof Error && err.message ? err.message : fallback;
}
