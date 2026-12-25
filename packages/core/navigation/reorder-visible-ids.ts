/**
 * Replace only the slots involved in a drag. Pinned projects and unresolved
 * views keep their positions until they reappear.
 */
export function reorderVisibleIds(order: readonly string[], visibleIds: readonly string[]): string[] {
  const visible = new Set(visibleIds);
  const queue = [...visible];
  let index = 0;
  const next = [...new Set(order)].map((id) => (visible.has(id) ? queue[index++]! : id));
  return [...next, ...queue.slice(index)];
}
