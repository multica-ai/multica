"use client";

import { createContext, useCallback, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { DOCKED_PEEK_WIDTH } from "@multica/core/issues/stores/issue-opening-store";
import { MIN_CONTENT_WIDTH, MIN_DOCK_WIDTH } from "../layout/dock-divider";
import { useT } from "../i18n";

/** Keep temporary file layout separate from the user's saved properties / peek layout. */
export function usePreviewDock(hasDetails: boolean, observeHost = false) {
  const hostRef = useRef<HTMLDivElement>(null);
  const [tab, setTab] = useState<"file" | "details" | null>(null);
  const [collapsed, setCollapsed] = useState(false);
  const [peekCollapsed, setPeekCollapsed] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [narrow, setNarrow] = useState(false);
  const [width, setWidth] = useState<number>(DOCKED_PEEK_WIDTH.default);
  const active = tab !== null;

  // Capture the host on the initial click. Paging (including into other file
  // types) never changes the open mode. A narrow launch stays a plain modal.
  const start = useCallback(() => {
    const host = hostRef.current;
    if (!host || host.clientWidth < MIN_DOCK_WIDTH) return null;
    setNarrow(false);
    setTab("file");
    setCollapsed(false);
    setExpanded(false);
    return host;
  }, []);
  const close = useCallback(() => {
    setTab(null);
    setCollapsed(false);
    setExpanded(false);
    setWidth(DOCKED_PEEK_WIDTH.default);
  }, []);
  const toggle = useCallback(() => {
    if (active) setCollapsed((hidden) => !hidden);
    else setPeekCollapsed((hidden) => !hidden);
  }, [active]);
  const showDetails = useCallback(() => {
    setCollapsed(false);
    setPeekCollapsed(false);
    setTab((current) => current && "details");
  }, []);
  const showFile = useCallback(() => setTab("file"), []);

  const observing = active || observeHost;
  useLayoutEffect(() => {
    const host = hostRef.current;
    if (!host || !observing) return;
    const measure = () => {
      // An inactive desktop tab has no box. Leave its last layout alone.
      const width = host.getBoundingClientRect().width;
      if (width) setNarrow(width < MIN_DOCK_WIDTH);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(host);
    return () => observer.disconnect();
  }, [observing]);

  const fullscreen = active && !collapsed && (expanded || narrow);
  const details = tab === "details" && hasDetails && !fullscreen;
  return {
    hostRef, active, details, fullscreen, narrow,
    hasDetails: hasDetails && (!active || !peekCollapsed),
    collapsed: active ? collapsed : peekCollapsed,
    width: `min(var(--drag-preview-width, ${width}px), calc(100% - ${MIN_CONTENT_WIDTH}px))`,
    pixels: width,
    // During a drag both columns follow the pointer without re-rendering
    // the entire conversation or timeline on every pointermove.
    drag: (value: number | null) => {
      const host = hostRef.current;
      if (!host) return;
      host.toggleAttribute("data-preview-resizing", value !== null);
      if (value === null) host.style.removeProperty("--drag-preview-width");
      else host.style.setProperty("--drag-preview-width", `${value}px`);
    },
    setWidth, start, close, toggle, showDetails, showFile, setExpanded,
  };
}

export type PreviewDock = ReturnType<typeof usePreviewDock>;

// The full conversation owns the dock outside its virtualized message list.
// Floating chats and the issue rendered inside a peek do not opt in.
export const ChatPreviewDockContext = createContext<PreviewDock | undefined>(undefined);

export function PreviewDockTitle({ dock, filename, icon, accessory }: {
  dock: PreviewDock;
  filename: string;
  icon: ReactNode;
  accessory?: ReactNode;
}) {
  const { t } = useT("editor");
  const file = <>{icon}<span className="truncate">{filename}</span></>;
  return (
    <div className="flex h-full min-w-0 items-center gap-1.5 text-body">
      {dock.hasDetails ? (
        <Tabs
          className="h-full min-w-0"
          value={dock.details ? "details" : "file"}
          onValueChange={(value) => value === "details" ? dock.showDetails() : dock.showFile()}
        >
          <TabsList variant="line" className="max-w-full justify-start gap-0 p-0 group-data-horizontal/tabs:h-full">
            <TabsTrigger value="details" className="h-full max-w-2/5 flex-none rounded-none px-2">
              <span className="truncate">{t(($) => $.attachment.issue_details)}</span>
            </TabsTrigger>
            <TabsTrigger value="file" className="h-full min-w-0 rounded-none px-2" title={filename}>
              {file}
            </TabsTrigger>
          </TabsList>
        </Tabs>
      ) : (
        <div className="flex min-w-0 items-center gap-1.5 px-2 font-medium">{file}</div>
      )}
      {!dock.details && accessory}
    </div>
  );
}
