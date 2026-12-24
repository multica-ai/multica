import { infiniteQueryOptions } from "@tanstack/react-query";
import { api } from "../api";

/** Account-scoped: a person's own events do not depend on the workspace. */
export const mySecurityEventsKey = ["account-security-events"] as const;

export const mySecurityEventsOptions = () =>
  infiniteQueryOptions({
    queryKey: mySecurityEventsKey,
    queryFn: ({ pageParam }) => api.listMySecurityEvents(pageParam || undefined),
    initialPageParam: "",
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    // The list grows on its own, so opening the page again reads it again.
    staleTime: 30_000,
  });
