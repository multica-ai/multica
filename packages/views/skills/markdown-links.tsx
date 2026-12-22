"use client";

import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { toast } from "sonner";
import { useT } from "../i18n";
import { RichLinkContext, type ResolveRichLink } from "../rich-content/link-context";

export type SkillMarkdownLink = { path: string; anchor?: string } | "invalid" | "out-of-bounds" | null;

/** Resolve a package-relative Markdown link without letting `..` escape the package root. */
export function resolveSkillMarkdownLink(href: string, currentPath: string): SkillMarkdownLink {
  const value = href.trim();
  if (!value || value.startsWith("/") || value.startsWith("?")) return null;
  try {
    new URL(value);
    return null;
  } catch {
    // Relative package links have no scheme.
  }
  if (value.includes("\\") || value.includes("\0")) return "invalid";
  const hashIndex = value.indexOf("#");
  const rawPath = hashIndex < 0 ? value : value.slice(0, hashIndex);
  let anchor: string | undefined;
  if (hashIndex >= 0) {
    try {
      anchor = decodeURIComponent(value.slice(hashIndex + 1));
    } catch {
      return "invalid";
    }
    if (!anchor) return "invalid";
  }
  if (hashIndex === 0) return { path: currentPath, anchor };
  if (rawPath.includes("?") || rawPath.endsWith("/")) return "invalid";
  const stack = currentPath.split("/").slice(0, -1);
  for (const rawSegment of rawPath.split("/")) {
    if (!rawSegment || rawSegment === ".") continue;
    let segment: string;
    try {
      segment = decodeURIComponent(rawSegment);
    } catch {
      return "invalid";
    }
    if (segment.includes("/") || segment.includes("\\") || segment.includes("\0")) return "invalid";
    if (segment === ".") continue;
    if (segment === "..") {
      if (stack.length === 0) return "out-of-bounds";
      stack.pop();
      continue;
    }
    stack.push(segment);
  }
  if (stack.length === 0) return "invalid";
  if (stack.length === 1 && stack[0]!.toUpperCase() === "SKILL.MD") stack[0] = "SKILL.md";
  return { path: stack.join("/"), anchor };
}

export function SkillMarkdownLinkProvider({
  currentPath,
  fileMap,
  onOpen,
  onSameFileAnchor,
  children,
}: {
  currentPath: string;
  fileMap: ReadonlyMap<string, string>;
  onOpen: (path: string, anchor?: string) => void;
  onSameFileAnchor?: (anchor: string) => void;
  children: ReactNode;
}) {
  const { t } = useT("skills");
  const rootRef = useRef<HTMLDivElement>(null);
  const [pendingAnchor, setPendingAnchor] = useState<{ path: string; anchor: string; revision: number } | null>(null);
  useEffect(() => {
    if (!pendingAnchor || pendingAnchor.path !== currentPath) return;
    setPendingAnchor(null);
    const target = rootRef.current?.querySelector<HTMLElement>(`[data-heading-slug="${CSS.escape(pendingAnchor.anchor)}"]`);
    // A heading inside a collapsed block has no position until it is opened.
    for (let block = target?.closest("details"); block; block = block.parentElement?.closest("details")) block.open = true;
    let container = target?.parentElement;
    while (container && !["auto", "scroll"].includes(getComputedStyle(container).overflowY)) container = container.parentElement;
    if (!target || !container) return;
    const top = container.scrollTop + target.getBoundingClientRect().top - container.getBoundingClientRect().top;
    container.scrollTo({ top, behavior: "auto" });
  }, [currentPath, pendingAnchor]);
  const resolve = useCallback<ResolveRichLink>((href) => {
    const result = resolveSkillMarkdownLink(href, currentPath);
    if (result === null) return null;
    return () => {
      if (typeof result === "string" || !fileMap.has(result.path)) {
        toast.error(t(($) => $.detail.files.link_unavailable));
        return;
      }
      const { path, anchor } = result;
      if (anchor) {
        setPendingAnchor((previous) => ({
          path,
          anchor,
          revision: (previous?.revision ?? 0) + 1,
        }));
      }
      if (path !== currentPath || !anchor) onOpen(path, anchor);
      else onSameFileAnchor?.(anchor);
    };
  }, [currentPath, fileMap, onOpen, onSameFileAnchor, t]);
  return (
    <RichLinkContext.Provider value={resolve}>
      <div ref={rootRef} className="contents">
        {children}
      </div>
    </RichLinkContext.Provider>
  );
}
