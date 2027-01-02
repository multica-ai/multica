const LOCAL_ID_PREFIXES = ["optimistic-"];

export function newlySent(
  seen: ReadonlySet<string>,
  ids: readonly string[],
): string | null {
  const sent = ids.filter(
    (id) =>
      !seen.has(id) && LOCAL_ID_PREFIXES.some((prefix) => id.startsWith(prefix)),
  );
  return sent[sent.length - 1] ?? null;
}
