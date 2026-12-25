import { api } from "../api";
import { useAuthStore } from "../auth";
import type { User } from "../types";

export { useLayoutTourStore, type TourAnchor } from "./store";

/** Whether the tour should still start by itself for this user. */
export function isLayoutTourDue(user: Pick<User, "layout_tour_seen_at"> | null): boolean {
  return user?.layout_tour_seen_at === null;
}

// Only onto the account the request was made for: a response can land after a
// logout or an account switch.
function applySeenAt(userId: string, seenAt: string) {
  const current = useAuthStore.getState().user;
  if (current?.id === userId) {
    useAuthStore.getState().setUser({ ...current, layout_tour_seen_at: seenAt });
  }
}

/**
 * Asks the server again right before the tour starts by itself: another tab or
 * device may have shown it since this session loaded its user.
 */
export async function confirmLayoutTourDue(): Promise<boolean> {
  const requester = useAuthStore.getState().user;
  if (!requester || !isLayoutTourDue(requester)) return false;
  const fresh = await api.getMe();
  if (fresh.id !== requester.id) return false;
  if (fresh.layout_tour_seen_at) applySeenAt(requester.id, fresh.layout_tour_seen_at);
  return isLayoutTourDue(fresh);
}

/**
 * Records that the tour appeared. Kept locally even when the request fails, so
 * the tour does not restart in this session.
 */
export async function markLayoutTourSeen(): Promise<void> {
  const requester = useAuthStore.getState().user;
  if (!requester || !isLayoutTourDue(requester)) return;
  applySeenAt(requester.id, new Date().toISOString());
  await api.markLayoutTourSeen();
}
