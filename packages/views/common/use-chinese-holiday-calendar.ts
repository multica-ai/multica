import { useAuthStore, type AuthState } from "@multica/core/auth";
import { EMPTY_AUTH_STORE } from "@multica/core/auth/empty-store";

const UNINITIALIZED_AUTH_STORE = Symbol.for("multica.authStore.uninitialized");

function authStoreUninitialized(): boolean {
  return Boolean(
    (useAuthStore as unknown as Record<symbol, unknown>)[
      UNINITIALIZED_AUTH_STORE
    ],
  );
}

/**
 * Reads the current user's opt-in preference for Chinese statutory holiday
 * calendar options in Autopilot schedules and issue wakeups. Defaults to off
 * when unset. Safe in component trees whose tests do not register an auth
 * store.
 */
export function useChineseHolidayCalendarEnabled(): boolean {
  const useStore = authStoreUninitialized() ? EMPTY_AUTH_STORE : useAuthStore;
  const stored = useStore(
    (s: Pick<AuthState, "user">) => s?.user?.chinese_holiday_calendar,
  );
  return stored === true;
}
