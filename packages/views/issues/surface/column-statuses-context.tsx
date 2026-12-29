"use client";

import { createContext, use, type ReactNode } from "react";
import type { IssueStatus, IssueWorkflow } from "@multica/core/types";

/**
 * The status columns the surface's Display menu can show or hide, in column
 * order. Each surface page renders its own header, so the list travels by
 * context instead of through every header's props. `null` outside a surface.
 */
interface ColumnOptions {
  statuses: IssueStatus[];
  workflows?: IssueWorkflow[];
}

const ColumnStatusesContext = createContext<ColumnOptions | null>(null);

export function ColumnStatusesProvider({
  children,
  ...options
}: ColumnOptions & { children: ReactNode }) {
  return (
    <ColumnStatusesContext.Provider value={options}>
      {children}
    </ColumnStatusesContext.Provider>
  );
}

export function useColumnStatuses() {
  return use(ColumnStatusesContext);
}
