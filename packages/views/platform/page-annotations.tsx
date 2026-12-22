import { createContext, useContext, type ReactNode } from "react";
import type { Attachment } from "@multica/core/types";

export interface PageAnnotations {
  issueId: string;
  hasContent: boolean;
  render: (disabled: boolean) => ReactNode;
  compose: (content: string) => string;
  prepare: () => Promise<{ attachments: Attachment[]; accepted: () => void; settled?: () => void }>;
}

const Context = createContext<PageAnnotations | null>(null);
export const PageAnnotationsProvider = Context.Provider;
export function usePageAnnotations(issueId: string) {
  const annotations = useContext(Context);
  return annotations?.issueId === issueId ? annotations : null;
}
