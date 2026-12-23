"use client";

import { useEffect } from "react";
import { useChatStore } from "@multica/core/chat";
import { useV1LayoutOverride } from "@multica/core/navigation";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { useIsTouchWeb, useMobileBreakpoint } from "@multica/ui/hooks/use-mobile";
import { useAppShell } from "../layout/app-shell-context";
import { useNavigation } from "../navigation";
import { ChatFab } from "./components/chat-fab";
import { ChatWindow } from "./components/chat-window";
import {
  isFloatingChatRouteSuppressed,
  isFloatingChatSurfaceSuppressed,
} from "./floating-chat-visibility";

/**
 * Mount point for the floating chat overlay (FAB + window). Rendered once in
 * each app shell's dashboard layout; owns the gates that decide whether the
 * overlay exists at all:
 *
 *  1. The Settings → Chat preference (`floatingChatEnabled`). When a user turns
 *     the floating window off, Chat lives only in its dedicated tab.
 *  2. The Chat tab route itself. On `/:slug/chat` the full-page surface already
 *     owns the conversation, so a floating copy of the same `activeSessionId`
 *     would be pure duplication — hide it there.
 *  3. Wide touch viewports (`>= md` with `pointer: coarse`: foldables,
 *     landscape phones, tablets). There is no bottom bar and no corner FAB on
 *     these screens because the left rail already surfaces the Chat tab, so
 *     keeping the overlay unmounted prevents orphan windows with no launcher to
 *     return to.
 *
 * A guest (MUL-9420) never chats with agents, so it gets no overlay.
 */
export function FloatingChat() {
  const enabled = useChatStore((s) => s.floatingChatEnabled);
  const isOpen = useChatStore((s) => s.isOpen);
  const setOpen = useChatStore((s) => s.setOpen);
  const { pathname } = useNavigation();
  const wsPaths = useWorkspacePaths();
  const workspace = useCurrentWorkspace();
  const guest = useIsGuest(workspace?.id);
  const shell = useAppShell();
  const { v1LayoutEnabled } = useV1LayoutOverride(workspace);
  const v1Enabled = shell ? shell.v1Enabled : v1LayoutEnabled;
  // `useMobileBreakpoint()` stays `undefined` during SSR/hydration so a
  // portrait phone never trips `surfaceSuppressed` and clears persisted
  // `isOpen` before the viewport width resolves.
  const isMobile = useMobileBreakpoint();
  const touchWeb = useIsTouchWeb();
  const surfaceSuppressed =
    isMobile !== undefined && isFloatingChatSurfaceSuppressed(isMobile, touchWeb);

  // Clear stale/persisted `isOpen` when entering a wide touch surface (e.g.
  // rotating a phone from portrait to landscape) so rail unread badges and
  // corner prompts do not treat an unmounted window as open.
  useEffect(() => {
    if (surfaceSuppressed && isOpen) setOpen(false);
  }, [surfaceSuppressed, isOpen, setOpen]);

  // Multica 1.0 removes the floating quick-chat launcher: the single sidebar
  // already switches to any agent conversation in one click.
  if (v1Enabled || !enabled || guest || surfaceSuppressed) return null;
  // Suppress on the Chat tab — it renders the same conversation full-page.
  if (isFloatingChatRouteSuppressed(pathname, wsPaths.chat())) return null;

  return (
    <>
      <ChatWindow />
      <ChatFab />
    </>
  );
}
