import type { IssueMetadata, IssueMetadataValue } from "../types";

// Client-side filtering and grouping by custom metadata, shared by the list
// pages of every resource that carries it.

/** One key to write; a null value deletes the key. */
export interface MetadataWrite {
  key: string;
  value: IssueMetadataValue | null;
}

export interface MetadataFilterKey {
  key: string;
  values: { token: string; label: string; count: number }[];
}

export interface MetadataGroup<T> {
  /** `metadataToken` of the group's value; empty for rows without the key. */
  token: string;
  /** Null for rows without the key. */
  label: string | null;
  rows: T[];
}

const KEY_PATTERN = /^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$/;

export function isValidMetadataKey(key: string): boolean {
  return KEY_PATTERN.test(key);
}

/** A key/value pair as one string, keeping `"1"` and `1` apart. */
export function metadataToken(key: string, value: IssueMetadataValue): string {
  return JSON.stringify([key, value]);
}

function tokenKey(token: string): string | null {
  try {
    const parsed: unknown = JSON.parse(token);
    return Array.isArray(parsed) && typeof parsed[0] === "string" ? parsed[0] : null;
  } catch {
    return null;
  }
}

/** Values of one key are alternatives (OR); different keys all have to match. */
export function matchesMetadataFilter(
  metadata: IssueMetadata | undefined,
  tokens: readonly string[],
): boolean {
  const byKey = new Map<string, string[]>();
  for (const token of tokens) {
    const key = tokenKey(token);
    if (key === null) continue;
    byKey.set(key, [...(byKey.get(key) ?? []), token]);
  }
  for (const [key, selected] of byKey) {
    const value = metadata?.[key];
    if (value === undefined || !selected.includes(metadataToken(key, value))) return false;
  }
  return true;
}

/** Every key and value in use, sorted, with the number of rows carrying it. */
export function collectMetadataKeys(
  metadatas: readonly (IssueMetadata | undefined)[],
): MetadataFilterKey[] {
  const keys = new Map<string, Map<string, { token: string; label: string; count: number }>>();
  for (const metadata of metadatas) {
    for (const [key, value] of Object.entries(metadata ?? {})) {
      const values = keys.get(key) ?? new Map();
      keys.set(key, values);
      const token = metadataToken(key, value);
      const entry = values.get(token);
      if (entry) entry.count += 1;
      else values.set(token, { token, label: String(value), count: 1 });
    }
  }
  return [...keys]
    .map(([key, values]) => ({
      key,
      values: [...values.values()].sort((a, b) => compareLabels(a.label, b.label)),
    }))
    .sort((a, b) => a.key.localeCompare(b.key));
}

/** Groups rows by one key's value, keeping row order. Rows without it go last. */
export function groupByMetadata<T>(
  rows: readonly T[],
  key: string,
  getMetadata: (row: T) => IssueMetadata | undefined,
): MetadataGroup<T>[] {
  const groups = new Map<string, MetadataGroup<T>>();
  for (const row of rows) {
    const value = getMetadata(row)?.[key];
    const token = value === undefined ? "" : metadataToken(key, value);
    const group = groups.get(token);
    if (group) group.rows.push(row);
    else groups.set(token, { token, label: value === undefined ? null : String(value), rows: [row] });
  }
  return [...groups.values()].sort((a, b) => {
    if (a.label === null) return 1;
    if (b.label === null) return -1;
    return compareLabels(a.label, b.label);
  });
}

function compareLabels(a: string, b: string): number {
  return a.localeCompare(b, undefined, { numeric: true });
}

/**
 * Types user input the way `metadata set` does in the CLI: booleans and numbers
 * become typed values, anything else stays text. Editing a text value keeps it
 * text.
 */
export function parseMetadataInput(input: string, previous?: IssueMetadataValue): IssueMetadataValue {
  const text = input.trim();
  if (typeof previous === "string") return text;
  if (text === "true") return true;
  if (text === "false") return false;
  if (/^-?(0|[1-9]\d*)(\.\d+)?$/.test(text) && String(Number(text)) === text) return Number(text);
  return text;
}
