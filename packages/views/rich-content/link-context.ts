"use client";

import { createContext } from "react";

export type ResolveRichLink = (href: string) => (() => void) | null;

/** Optional surface behavior without making the cached Markdown tree surface-specific. */
export const RichLinkContext = createContext<ResolveRichLink | null>(null);

/**
 * Carries the authored target of a surface-resolved link. Such a link has no
 * `href`, since the browser would resolve it against the page URL, but the
 * hover card still has to show and copy what the author wrote.
 */
export const RICH_LINK_TARGET_ATTRIBUTE = "data-rich-link-target";
