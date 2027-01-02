"use client";

import { createContext, useContext } from "react";
import type { Editor } from "@tiptap/core";

// React node views are portals. Notify them when the document page changes
// editability without rebuilding their DOM or losing local preview state.
export const DocumentReadingMode = createContext(false);

export function useNodeViewEditable(editor: Editor | undefined) {
  const reading = useContext(DocumentReadingMode);
  return !reading && (editor?.isEditable ?? false);
}
