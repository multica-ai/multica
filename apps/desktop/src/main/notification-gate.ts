/**
 * Main-process authority for native notification eligibility. Renderer focus
 * is window-local, so only main can answer whether any Multica window is in
 * the foreground and collapse the same realtime event from N renderers.
 */
export class NotificationGate {
  private readonly seenItemIds = new Set<string>();

  constructor(private readonly maxRememberedItems = 1_000) {}

  shouldShow(itemId: string, anyWindowFocused: boolean): boolean {
    const normalizedItemId = itemId.trim();
    if (!normalizedItemId) return false;
    if (this.seenItemIds.has(normalizedItemId)) return false;

    this.seenItemIds.add(normalizedItemId);
    if (this.seenItemIds.size > this.maxRememberedItems) {
      const oldest = this.seenItemIds.values().next().value;
      if (typeof oldest === "string") this.seenItemIds.delete(oldest);
    }
    return !anyWindowFocused;
  }
}

/**
 * Holds notifications that can still be clicked. Electron only keeps a weak
 * reference to them: once one is garbage collected its banner stays on screen
 * or in the notification list, but a click no longer reaches our listener.
 */
export class ShownNotifications<T> {
  private readonly held = new Set<T>();

  constructor(private readonly maxHeld = 1_000) {}

  hold(notification: T): void {
    this.held.add(notification);
    if (this.held.size > this.maxHeld) {
      const [oldest] = this.held;
      this.held.delete(oldest as T);
    }
  }

  release(notification: T): void {
    this.held.delete(notification);
  }
}

export interface NativeNotificationPayload {
  slug: string;
  itemId: string;
  issueKey?: string;
  chatSessionId?: string;
  projectId?: string;
  title: string;
  body: string;
}

export function parseNativeNotificationPayload(
  value: unknown,
): NativeNotificationPayload | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as Record<string, unknown>;
  const limits = {
    slug: 256,
    itemId: 256,
    title: 512,
    body: 2_000,
  };
  const result = {} as NativeNotificationPayload;
  for (const key of Object.keys(limits) as (keyof typeof limits)[]) {
    const field = candidate[key];
    const mayBeEmpty = key === "slug" || key === "body";
    if (
      typeof field !== "string" ||
      (!mayBeEmpty && !field.trim()) ||
      field.length > limits[key]
    ) {
      return null;
    }
    result[key] = field;
  }
  const targetKey = candidate.chatSessionId === undefined ? "issueKey" : "chatSessionId";
  const target = candidate[targetKey];
  if (typeof target !== "string" || !target.trim() || target.length > 256) return null;
  if (candidate.projectId !== undefined) {
    const id = candidate.projectId;
    if (targetKey !== "chatSessionId" || typeof id !== "string" || !id.trim() || id.length > 256) return null;
    result.projectId = id;
  }
  result[targetKey] = target;
  return result;
}
