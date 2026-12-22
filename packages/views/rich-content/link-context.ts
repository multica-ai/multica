"use client";

import { createContext } from "react";

export type ResolveRichLink = (href: string) => (() => void) | null;

/** Optional surface behavior without making the cached Markdown tree surface-specific. */
export const RichLinkContext = createContext<ResolveRichLink | null>(null);
