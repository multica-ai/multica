"use client";

import { createContext, useContext } from "react";

export interface IssueLinkContextValue {
  onOpenIssue: (issueId: string) => void;
}

const IssueLinkContext = createContext<IssueLinkContextValue | null>(null);

export const IssueLinkProvider = IssueLinkContext.Provider;

export function useIssueLinkContext(): IssueLinkContextValue | null {
  return useContext(IssueLinkContext);
}
