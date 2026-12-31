/**
 * Parses a `structured` attachment (JSON, JSON Lines, YAML) for the viewer's
 * tree. A failure carries the parser's own message — it names the line — so
 * the viewer can say why it fell back to the source.
 */

import { isScalar, parseAllDocuments, type ParsedNode, type ScalarTag, type Tags } from "yaml";
import type { StructuredFormat } from "./preview";

export type StructuredParse =
  | { ok: true; value: unknown }
  | { ok: false; message: string };

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

// A number cannot hold every integer above 2^53, so a 64-bit record ID would
// show with its last digits changed. Those integers become bigints instead.
// JSON needs the source text for that; a browser that does not pass it to the
// reviver keeps the number.
function reviveJson(_key: string, value: unknown, context?: { source?: string }): unknown {
  if (typeof value !== "number" || Number.isSafeInteger(value)) return value;
  const source = context?.source;
  return source !== undefined && /^-?\d+$/.test(source) ? BigInt(source) : value;
}

// Every integer that does not fit in a number has at least 16 digits, so a
// text without a 16-digit run parses without the reviver, which costs a call
// per value and recurses once per nesting level.
const UNSAFE_INTEGER_HINT = /\d{16}/;

function parseJson(text: string): unknown {
  return UNSAFE_INTEGER_HINT.test(text) ? JSON.parse(text, reviveJson) : JSON.parse(text);
}

// YAML integers resolve as before, except one a number cannot hold, which
// stays a bigint. Resolving per scalar keeps duplicate-key checks and toJS
// (with its alias cap and self-referencing aliases) exactly as they were.
function keepUnsafeIntegers(tags: Tags): Tags {
  return tags.map((tag) => {
    if (typeof tag === "string" || tag.tag !== "tag:yaml.org,2002:int") return tag;
    const scalar = tag as ScalarTag;
    const resolve = scalar.resolve;
    return {
      ...scalar,
      resolve: (str, onError, options) => {
        const exact = resolve(str, onError, { ...options, intAsBigInt: true });
        return typeof exact === "bigint" && !Number.isSafeInteger(Number(exact))
          ? exact
          : resolve(str, onError, options);
      },
    } satisfies ScalarTag;
  });
}

// yaml's own duplicate-key check compares values with ===, so a bigint key
// never matches a number or string. Both still become the same object key in toJS
// (9007199254740992 and 9007199254740992.0 are both "9007199254740992"), so
// the later one would silently replace the earlier. A bigint key and a number
// or string key count as repeated when their key text matches. Two bigints
// are already compared by ===, so they skip the string conversion.
function sameKey(a: ParsedNode, b: ParsedNode): boolean {
  if (a === b) return true;
  if (!isScalar(a) || !isScalar(b)) return false;
  if (a.value === b.value) return true;
  const [big, other] =
    typeof a.value === "bigint" ? [a.value, b.value] : [b.value, a.value];
  return (
    typeof big === "bigint" &&
    (typeof other === "number" || typeof other === "string") &&
    String(big) === String(other)
  );
}

function parseJsonLines(text: string): StructuredParse {
  const values: unknown[] = [];
  const lines = text.split(/\r\n|\n|\r/);
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!;
    if (line.trim() === "") continue;
    try {
      values.push(parseJson(line));
    } catch (error) {
      return { ok: false, message: `Line ${i + 1}: ${errorMessage(error)}` };
    }
  }
  return { ok: true, value: values };
}

function parseYaml(text: string): StructuredParse {
  // Every document in the stream: a multi-document file (`---` separated,
  // e.g. Kubernetes manifests) shows as a list of its documents.
  const documents = parseAllDocuments(text, {
    customTags: keepUnsafeIntegers,
    uniqueKeys: sameKey,
  });
  const values: unknown[] = [];
  for (const document of documents) {
    const [firstError] = document.errors;
    if (firstError) return { ok: false, message: firstError.message };
    // toJS enforces yaml's alias expansion cap, so a "billion laughs" file
    // throws here instead of exhausting memory.
    values.push(document.toJS());
  }
  if (values.length === 0) return { ok: true, value: null };
  return { ok: true, value: values.length === 1 ? values[0] : values };
}

export function parseStructured(
  text: string,
  format: StructuredFormat,
): StructuredParse {
  try {
    switch (format) {
      case "json":
        return { ok: true, value: parseJson(text) };
      case "jsonl":
        return parseJsonLines(text);
      case "yaml":
        return parseYaml(text);
    }
  } catch (error) {
    return { ok: false, message: errorMessage(error) };
  }
}
