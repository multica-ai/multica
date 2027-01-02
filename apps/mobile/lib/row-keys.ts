const aliases = new Map<string, string>();

export function rowKey(id: string): string {
  return aliases.get(id) ?? id;
}

export function keepRowKey(savedId: string, localId: string): void {
  aliases.set(savedId, rowKey(localId));
}
