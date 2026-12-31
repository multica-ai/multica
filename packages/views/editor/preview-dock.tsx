"use client";

import { createContext, useCallback, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { ArrowLeft, ChevronDown } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@multica/ui/components/ui/dropdown-menu";
import { DOCKED_PEEK_WIDTH } from "@multica/core/issues/stores/issue-opening-store";
import { MIN_CONTENT_WIDTH, MIN_DOCK_WIDTH } from "../layout/dock-divider";
import { useT } from "../i18n";

/** Keep temporary file layout separate from the user's saved properties / peek layout. */
export function usePreviewDock(hasDetails: boolean, {
  observeHost = false,
  compact = false,
  covered = false,
  measureHostRef,
  onBeforeStart,
  renderBack,
}: {
  observeHost?: boolean;
  compact?: boolean;
  /** Another right-side panel (e.g. an enclosing IssuePeekHost) currently owns the slot. */
  covered?: boolean;
  /** Optional outer host whose width determines dock eligibility when the local host is narrowed. */
  measureHostRef?: RefObject<HTMLElement | null>;
  /** Invoked synchronously before opening a docked file preview so a peer panel can yield. */
  onBeforeStart?: () => void;
  renderBack?: (onBack: () => void) => ReactNode;
} = {}) {
  const hostRef = useRef<HTMLDivElement>(null);
  const onBeforeStartRef = useRef(onBeforeStart);
  onBeforeStartRef.current = onBeforeStart;
  const [filename, setFilename] = useState<string | null>(null);
  const [peekInFront, setPeekInFront] = useState(false);
  const [collapsed, setCollapsed] = useState(false);
  const [peekCollapsed, setPeekCollapsed] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [belowMinimum, setNarrow] = useState(false);
  const narrow = compact || belowMinimum;
  const [width, setWidth] = useState<number>(DOCKED_PEEK_WIDTH.default);
  const active = filename !== null;
  const details = active && (covered || (hasDetails && peekInFront));

  // A narrow launch stays a plain modal. A docked file keeps its DOM when
  // covered by a peek or when the window shrinks.
  const start = useCallback((name: string) => {
    const host = hostRef.current;
    const measureHost = measureHostRef?.current ?? host;
    if (compact || !host || !measureHost || measureHost.clientWidth < MIN_DOCK_WIDTH) return null;
    onBeforeStartRef.current?.();
    setNarrow(false);
    setFilename(name);
    setPeekInFront(false);
    setCollapsed(false);
    setExpanded(false);
    return host;
  }, [compact, measureHostRef]);
  const close = useCallback(() => {
    setFilename(null);
    setPeekInFront(false);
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
    setPeekInFront(true);
  }, []);

  const observing = active || observeHost;
  useLayoutEffect(() => {
    const host = measureHostRef?.current ?? hostRef.current;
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
  }, [observing, measureHostRef]);

  const fullscreen = active && !details && !collapsed && (expanded || narrow);
  return {
    hostRef, active, details, fullscreen, narrow, filename, setFilename, renderBack,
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
    setWidth, start, close, toggle, showDetails, setExpanded,
  };
}

export type PreviewDock = ReturnType<typeof usePreviewDock>;

// A floating chat has a separate viewer. Its modal can own the keyboard
// even when a click on a non-focusable image left focus on document.body.
export function hasFullscreenPreview() {
  return document.querySelector('[data-preview-fullscreen]:not([aria-hidden="true"])') !== null;
}

// The full conversation owns the dock outside its virtualized message list.
// Floating chats and the issue rendered inside a peek do not opt in.
export const ChatPreviewDockContext = createContext<PreviewDock | undefined>(undefined);

export function PreviewBack({ label, onBack }: { label: string; onBack: () => void }) {
  const { t } = useT("editor");
  return (
    <Button
      variant="ghost"
      size="sm"
      className="min-w-0 max-w-[45%] gap-1 px-1.5 text-muted-foreground"
      aria-label={t(($) => $.attachment.back_to, { name: label })}
      title={label}
      onClick={onBack}
    >
      <ArrowLeft className="size-4 shrink-0" />
      <span className="truncate">{label}</span>
    </Button>
  );
}

export interface PreviewFiles {
  names: string[];
  select: (index: number) => void;
}

export function PreviewDockTitle({ dock, filename, icon, accessory, onClose, files }: {
  dock: PreviewDock;
  filename: string;
  icon: ReactNode;
  accessory?: ReactNode;
  onClose?: () => void;
  files?: PreviewFiles;
}) {
  const { t } = useT("editor");
  const file = <>{icon}<span className="truncate">{filename}</span></>;
  return (
    <div className="flex min-w-0 items-center gap-1 text-body">
      {dock.hasDetails && onClose && (
        <>
          {dock.renderBack?.(onClose) ?? <PreviewBack label={t(($) => $.attachment.properties_and_files)} onBack={onClose} />}
          <span className="mx-1 h-4 w-px shrink-0 bg-border" />
        </>
      )}
      {files ? (
        <DropdownMenu>
          <DropdownMenuTrigger
            title={filename}
            render={<Button variant="ghost" size="sm" className="min-w-0 shrink gap-1 px-1.5" />}
          >
            {file}<ChevronDown className="size-3.5 shrink-0" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="max-w-xs">
            {files.names.map((name, index) => (
              <DropdownMenuItem key={index} onClick={() => files.select(index)}>
                <span className="truncate">{name}</span>
              </DropdownMenuItem>
            ))}
          </DropdownMenuContent>
        </DropdownMenu>
      ) : <div className="flex min-w-0 items-center gap-1.5 px-2 font-medium">{file}</div>}
      {accessory}
    </div>
  );
}
