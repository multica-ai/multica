"use client";

import { createContext, useContext, type CSSProperties, type ReactNode } from "react";

/**
 * Set by a frameless window whose page header is its title bar: the Desktop
 * issue window, where a separate empty strip above the header would spend a
 * second 48px row on chrome and never line up with the traffic lights.
 *
 * `leadingInset` is the room the native window controls take at the start of
 * the row. Anything that floats over the top of the page instead of starting
 * it (the side peek) resets this to `null`, so its own header stays a header.
 */
export interface WindowTitleBar {
  leadingInset: number;
  /**
   * Windows draws its min/max/close buttons over the client area at the end of
   * the row, so a row that reaches the window's top-right corner has to keep
   * clear of them. A page whose row stops short of that corner (a panel sits
   * beside it) overrides this to `false` for as long as that holds.
   */
  captionOverlay?: boolean;
}

const WindowTitleBarContext = createContext<WindowTitleBar | null>(null);

export function WindowTitleBarProvider({
  value,
  children,
}: {
  value: WindowTitleBar | null;
  children: ReactNode;
}) {
  return (
    <WindowTitleBarContext.Provider value={value}>
      {children}
    </WindowTitleBarContext.Provider>
  );
}

export function useWindowTitleBar(): WindowTitleBar | null {
  return useContext(WindowTitleBarContext);
}

/**
 * Turns a header row into the window's drag region. Every control inside has
 * to opt back out, or a click on it moves the window instead.
 */
export const WINDOW_TITLE_BAR_CLASS =
  "[&_:is(a,button,input,textarea,select,[role=button],[contenteditable=true])]:[-webkit-app-region:no-drag]";

/**
 * Room between the end of a title-bar row and the caption buttons Windows
 * draws over it, so the row's last control never sits flush against them.
 * The step is the spacing token the issue page already uses between its own
 * header zones.
 */
export const CAPTION_BUTTON_GAP_PX = 8;

export function windowTitleBarStyle(titleBar: WindowTitleBar): CSSProperties {
  return {
    WebkitAppRegion: "drag",
    // Only a window with native controls at the row's start overrides the
    // row's own gutter; an inline padding would otherwise replace it, so a
    // zero inset would strip the page's left padding entirely.
    ...(titleBar.leadingInset > 0 ? { paddingLeft: titleBar.leadingInset } : {}),
    ...(titleBar.captionOverlay === false
      ? {}
      : // Windows draws its caption buttons over the client area at the end of
        // the row; the inset is 0 everywhere the overlay is not in use.
        {
          paddingRight:
            "calc(var(--win-caption-inset, 0px) + var(--win-caption-gap, 0px))",
        }),
  } as CSSProperties;
}
