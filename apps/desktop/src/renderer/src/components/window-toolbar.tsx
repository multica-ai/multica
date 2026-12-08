import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PointerEventHandler,
} from "react";
import { ArrowLeft, ArrowRight } from "@multica/ui/icons";
import { SidebarTrigger } from "@multica/ui/components/ui/sidebar";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import {
  ResourceLeadingVisual,
  useAppShell,
  useTabPresentation,
} from "@multica/views/layout";
import { ActionShortcutKeycaps } from "@multica/views/common/shortcut-keycaps";
import { useT } from "@multica/views/i18n";
import { useTabHistory } from "@/hooks/use-tab-history";
import { browsingHistoryKeyForUrl } from "@/stores/tab-store";

// Controls sit left-aligned just past the macOS traffic lights, which end
// around x=76 with trafficLightPosition { x: 16 }. The clearance covers that
// inset plus Back, Forward and the panel toggle (3 × 28px, 2 × 8px gaps) and
// a 12px trailing pad. It spans the rail and the start of the tab bar, which
// pads itself past it.
export const TRAFFIC_LIGHT_CLEARANCE = 88;
export const WINDOW_TOOLBAR_CLEARANCE = 200;

// Windows draws its caption buttons at the far end of the row, so nothing
// needs the leading inset macOS traffic lights do. The panel toggle takes
// that space back and centres on the rail column instead, so the whole group
// reads as part of the rail above it:
//   toggle x = (RAIL_WIDTH - BUTTON_SIZE) / 2 = (56 - 28) / 2 = 14
//   Back   x = RAIL_WIDTH = 56, the rail's right edge and the workspace's
//              left edge, which is 14 + 28 + 8 (group gap) + 6.
// The toolbar is then as wide as the rail plus Back and Forward, so the tab
// bar starts where Forward ends.
const RAIL_WIDTH = 56;
const BUTTON_SIZE = 28;
const BUTTON_GAP = 8;
export const WINDOWS_TOOLBAR_INSET = (RAIL_WIDTH - BUTTON_SIZE) / 2;
export const WINDOWS_TOOLBAR_CLEARANCE =
  RAIL_WIDTH + BUTTON_SIZE * 2 + BUTTON_GAP;
const WINDOWS_TOGGLE_TRAILING_GAP =
  RAIL_WIDTH - BUTTON_SIZE - BUTTON_GAP - WINDOWS_TOOLBAR_INSET;

/** Windows has no traffic lights, so the toolbar reflows around the rail. */
export function isWindowsToolbar(): boolean {
  return window.desktopAPI?.appInfo?.os === "windows";
}
const LONG_PRESS_DURATION_MS = 500;
const LONG_PRESS_MOVE_TOLERANCE_PX = 8;
const MAX_HISTORY_MENU_ITEMS = 30;

type HistoryMenuMode = "back" | "forward";

interface OpenHistoryMenu {
  mode: HistoryMenuMode;
  anchor: HTMLElement;
}

interface LongPressHandlers {
  onPointerDown: PointerEventHandler<HTMLButtonElement>;
  onPointerMove: PointerEventHandler<HTMLButtonElement>;
  onPointerUp: PointerEventHandler<HTMLButtonElement>;
  onPointerCancel: PointerEventHandler<HTMLButtonElement>;
  onPointerLeave: PointerEventHandler<HTMLButtonElement>;
  consumeClick: () => boolean;
}

function useLongPress(
  disabled: boolean,
  onLongPress: (anchor: HTMLButtonElement) => void,
): LongPressHandlers {
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const originRef = useRef<{ x: number; y: number } | null>(null);
  const suppressClickRef = useRef(false);

  const clearPressTimer = useCallback(() => {
    if (timerRef.current !== null) clearTimeout(timerRef.current);
    timerRef.current = null;
    originRef.current = null;
  }, []);

  useEffect(() => {
    return clearPressTimer;
  }, [clearPressTimer]);

  const onPointerDown = useCallback<PointerEventHandler<HTMLButtonElement>>(
    (event) => {
      if (disabled || event.button !== 0) return;
      clearPressTimer();
      // A completed long press suppresses the click produced by that same
      // pointer gesture. Starting a new gesture makes any stale suppression
      // irrelevant (for example, if the previous pointer left the button and
      // therefore produced no click).
      suppressClickRef.current = false;
      originRef.current = { x: event.clientX, y: event.clientY };
      const anchor = event.currentTarget;
      timerRef.current = setTimeout(() => {
        timerRef.current = null;
        originRef.current = null;
        suppressClickRef.current = true;
        onLongPress(anchor);
      }, LONG_PRESS_DURATION_MS);
    },
    [clearPressTimer, disabled, onLongPress],
  );

  const onPointerMove = useCallback<PointerEventHandler<HTMLButtonElement>>(
    (event) => {
      const origin = originRef.current;
      if (!origin) return;
      if (
        Math.abs(event.clientX - origin.x) > LONG_PRESS_MOVE_TOLERANCE_PX ||
        Math.abs(event.clientY - origin.y) > LONG_PRESS_MOVE_TOLERANCE_PX
      ) {
        clearPressTimer();
      }
    },
    [clearPressTimer],
  );

  const consumeClick = useCallback(() => {
    if (!suppressClickRef.current) return false;
    suppressClickRef.current = false;
    return true;
  }, []);

  return {
    onPointerDown,
    onPointerMove,
    onPointerUp: clearPressTimer,
    onPointerCancel: clearPressTimer,
    onPointerLeave: clearPressTimer,
    consumeClick,
  };
}

export function historyIndicesForMenu(
  mode: HistoryMenuMode,
  currentIndex: number,
  historyLength: number,
): number[] {
  if (mode === "back") {
    return Array.from(
      { length: Math.min(currentIndex, MAX_HISTORY_MENU_ITEMS) },
      (_, offset) => currentIndex - offset - 1,
    );
  }
  return Array.from(
    {
      length: Math.min(
        Math.max(0, historyLength - currentIndex - 1),
        MAX_HISTORY_MENU_ITEMS,
      ),
    },
    (_, offset) => currentIndex + offset + 1,
  );
}

function HistoryMenuItem({
  url,
  fallbackTitle,
  onSelect,
}: {
  url: string;
  fallbackTitle?: string;
  onSelect: () => void;
}) {
  const { visual, title } = useTabPresentation(url, fallbackTitle);

  return (
    <TruncatedTooltip content={title}>
      <DropdownMenuItem
        className="h-8 min-w-0 gap-2 px-2"
        onClick={onSelect}
      >
        <ResourceLeadingVisual visual={visual} />
        <span className="min-w-0 flex-1 truncate">
          {title}
        </span>
      </DropdownMenuItem>
    </TruncatedTooltip>
  );
}

export function WindowToolbar() {
  const { t } = useT("layout");
  const shell = useAppShell();
  const {
    canGoBack,
    canGoForward,
    historyEntries,
    historyIndex,
    browsingHistory,
    goBack,
    goForward,
    goToHistoryIndex,
  } = useTabHistory();
  const [menu, setMenu] = useState<OpenHistoryMenu | null>(null);
  const [tooltip, setTooltip] = useState<HistoryMenuMode | null>(null);
  const menuAnchorRef = useRef<HTMLElement | null>(null);
  const menuContentRef = useRef<HTMLDivElement | null>(null);

  const openMenu = useCallback((mode: HistoryMenuMode, anchor: HTMLElement) => {
    menuAnchorRef.current = anchor;
    setMenu({ mode, anchor });
  }, []);
  useEffect(() => {
    if (menu === null) return;
    const focusTimer = setTimeout(() => {
      menuContentRef.current
        ?.querySelector<HTMLElement>('[role="menuitem"]')
        ?.focus();
    }, 0);
    return () => clearTimeout(focusTimer);
  }, [menu]);
  const openBackMenu = useCallback(
    (anchor: HTMLButtonElement) => openMenu("back", anchor),
    [openMenu],
  );
  const openForwardMenu = useCallback(
    (anchor: HTMLButtonElement) => openMenu("forward", anchor),
    [openMenu],
  );
  const backPress = useLongPress(!canGoBack, openBackMenu);
  const forwardPress = useLongPress(!canGoForward, openForwardMenu);

  const menuIndices = useMemo(
    () =>
      menu
        ? historyIndicesForMenu(menu.mode, historyIndex, historyEntries.length)
        : [],
    [historyEntries.length, historyIndex, menu],
  );
  const browsingHistoryTitles = useMemo(
    () =>
      new Map(
        browsingHistory.flatMap((entry) =>
          entry.title
            ? [[browsingHistoryKeyForUrl(entry.url), entry.title] as const]
            : [],
        ),
      ),
    [browsingHistory],
  );
  const menuLabel =
    menu?.mode === "forward"
      ? t(($) => $.window.forward_history)
      : t(($) => $.window.back_history);
  const navButtonClassName =
    "flex size-7 items-center justify-center rounded-md text-faint-foreground transition-colors duration-150 hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:outline-2 focus-visible:outline-offset-2 disabled:pointer-events-none disabled:opacity-30 motion-reduce:transition-none";
  const windows = isWindowsToolbar();
  // Windows keeps the DOM order matching the visual order: the toggle first.
  const sidebarToggle = (
    <SidebarTrigger
      className="size-7 text-faint-foreground hover:bg-sidebar-accent hover:text-sidebar-accent-foreground"
      shortcut={<ActionShortcutKeycaps action="toggleSidebar" />}
      onClick={
        shell
          ? (event) => {
              event.preventDefault();
              shell.toggleNav();
            }
          : undefined
      }
      style={
        {
          WebkitAppRegion: "no-drag",
          marginRight: windows ? WINDOWS_TOGGLE_TRAILING_GAP : undefined,
        } as React.CSSProperties
      }
    />
  );

  const selectHistoryIndex = useCallback(
    (index: number) => {
      goToHistoryIndex(index);
      setMenu(null);
    },
    [goToHistoryIndex],
  );

  return (
    <div
      data-slot="window-toolbar"
      data-mc="window-toolbar"
      className="fixed left-0 top-0 z-30 flex h-10 shrink-0 items-center pr-3"
      style={
        {
          WebkitAppRegion: "drag",
          width: windows ? WINDOWS_TOOLBAR_CLEARANCE : WINDOW_TOOLBAR_CLEARANCE,
          paddingLeft: windows ? WINDOWS_TOOLBAR_INSET : TRAFFIC_LIGHT_CLEARANCE,
        } as React.CSSProperties
      }
    >
      <div
        className="flex items-center gap-2"
        style={{ WebkitAppRegion: "no-drag" } as React.CSSProperties}
      >
        {windows && sidebarToggle}
        <Tooltip
          // Stays shut while a history menu is open over the same button.
          open={tooltip === "back" && menu === null}
          onOpenChange={(open) => setTooltip(open ? "back" : null)}
        >
          <TooltipTrigger
            render={
              <button
                type="button"
                disabled={!canGoBack}
                aria-label={t(($) => $.window.go_back)}
                aria-haspopup="menu"
                aria-expanded={menu?.mode === "back"}
                className={navButtonClassName}
                onPointerDown={backPress.onPointerDown}
                onPointerMove={backPress.onPointerMove}
                onPointerUp={backPress.onPointerUp}
                onPointerCancel={backPress.onPointerCancel}
                onPointerLeave={backPress.onPointerLeave}
                onContextMenu={(event) => {
                  event.preventDefault();
                  openMenu("back", event.currentTarget);
                }}
                onKeyDown={(event) => {
                  if (event.key !== "ArrowDown") return;
                  event.preventDefault();
                  openMenu("back", event.currentTarget);
                }}
                onClick={(event) => {
                  if (backPress.consumeClick()) {
                    event.preventDefault();
                    return;
                  }
                  goBack();
                }}
              >
                <ArrowLeft aria-hidden className="size-4" />
              </button>
            }
          />
          <TooltipContent side="bottom">
            {t(($) => $.window.go_back)}
            <ActionShortcutKeycaps action="goBack" />
            <span className="text-muted-foreground">{t(($) => $.window.hold_for_history)}</span>
          </TooltipContent>
        </Tooltip>
        <Tooltip
          open={tooltip === "forward" && menu === null}
          onOpenChange={(open) => setTooltip(open ? "forward" : null)}
        >
          <TooltipTrigger
            render={
              <button
                type="button"
                disabled={!canGoForward}
                aria-label={t(($) => $.window.go_forward)}
                aria-haspopup="menu"
                aria-expanded={menu?.mode === "forward"}
                className={navButtonClassName}
                onPointerDown={forwardPress.onPointerDown}
                onPointerMove={forwardPress.onPointerMove}
                onPointerUp={forwardPress.onPointerUp}
                onPointerCancel={forwardPress.onPointerCancel}
                onPointerLeave={forwardPress.onPointerLeave}
                onContextMenu={(event) => {
                  event.preventDefault();
                  openMenu("forward", event.currentTarget);
                }}
                onKeyDown={(event) => {
                  if (event.key !== "ArrowDown") return;
                  event.preventDefault();
                  openMenu("forward", event.currentTarget);
                }}
                onClick={(event) => {
                  if (forwardPress.consumeClick()) {
                    event.preventDefault();
                    return;
                  }
                  goForward();
                }}
              >
                <ArrowRight aria-hidden className="size-4" />
              </button>
            }
          />
          <TooltipContent side="bottom">
            {t(($) => $.window.go_forward)}
            <ActionShortcutKeycaps action="goForward" />
            <span className="text-muted-foreground">{t(($) => $.window.hold_for_history)}</span>
          </TooltipContent>
        </Tooltip>
        {!windows && sidebarToggle}
      </div>
      <DropdownMenu
        open={menu !== null}
        onOpenChange={(open) => {
          if (!open) setMenu(null);
        }}
        onOpenChangeComplete={(open) => {
          if (!open) menuAnchorRef.current?.focus();
        }}
      >
        <DropdownMenuContent
          ref={menuContentRef}
          align="start"
          anchor={menu?.anchor}
          finalFocus={false}
          className="w-80 max-w-[calc(100vw-1rem)] motion-reduce:animate-none motion-reduce:transition-none"
        >
          <DropdownMenuGroup>
            <DropdownMenuLabel>{menuLabel}</DropdownMenuLabel>
            {menuIndices.map((index) => (
              <HistoryMenuItem
                key={`${index}:${historyEntries[index]}`}
                url={historyEntries[index]}
                fallbackTitle={browsingHistoryTitles.get(
                  browsingHistoryKeyForUrl(historyEntries[index]),
                )}
                onSelect={() => selectHistoryIndex(index)}
              />
            ))}
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}
