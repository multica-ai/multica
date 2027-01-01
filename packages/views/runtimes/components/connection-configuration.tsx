"use client";

import type { ReactNode } from "react";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { memberListOptions } from "@multica/core/workspace/queries";

export function ConnectionConfiguration<T extends { available: boolean; configured: boolean }>({
  wsId, query, labels, children,
}: {
  wsId: string; query: UseQueryResult<T, Error>;
  labels: { loading: string; unavailable: string; connected: string; adminHint: string };
  children: (data: T) => ReactNode;
}) {
  const user = useAuthStore((s) => s.user);
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const member = members.find((m) => m.user_id === user?.id);
  const canManage = member?.role === "owner" || member?.role === "admin";
  if (query.isPending) return <p role="status">{labels.loading}</p>;
  if (query.isError) return <p role="alert">{query.error.message}</p>;
  if (query.data?.available !== true)
    return <p>{labels.unavailable}</p>;
  if (query.data.configured)
    return <p role="status">{labels.connected}</p>;
  if (!canManage)
    return (
      <p className="text-caption text-muted-foreground">
        {labels.adminHint}
      </p>
    );
  return children(query.data);
}
