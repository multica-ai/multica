"use client";

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ComponentType,
  type MouseEvent as ReactMouseEvent,
} from "react";
import {
  autoUpdate,
  computePosition,
  flip,
  offset,
  shift,
  size,
  type Middleware,
} from "@floating-ui/dom";
import { ReactRenderer } from "@tiptap/react";
import { exitSuggestion, type SuggestionKeyDownProps, type SuggestionProps } from "@tiptap/suggestion";
import type { PluginKey } from "@tiptap/pm/state";
import { prefersReducedMotion } from "@multica/core/appearance";
import { contextMenuOrigin } from "@multica/ui/lib/context-menu-origin";
import { UI_EASE_OUT_CSS, UI_MOTION_DURATION } from "@multica/ui/lib/motion";

interface SuggestionPopupRenderOptions<
  TItem,
  TSelected = TItem,
  TRef = unknown,
  TComponentProps extends object = object,
> {
  pluginKey: PluginKey;
  component: ComponentType<TComponentProps>;
  getProps: (props: SuggestionProps<TItem, TSelected>) => TComponentProps;
  /** Refresh an active popup when its externally supplied catalog changes. */
  subscribe?: (refresh: () => void) => () => void;
  onKeyDown?: (
    ref: TRef | null | undefined,
    props: SuggestionKeyDownProps,
  ) => boolean;
  /** Preferred side; `flip` still moves it when that side lacks room. */
  placement?: "top-start" | "bottom-start";
  /** Cap the popup height so flip/shift use the real max footprint, not the current row count. */
  maxHeightCap?: number;
  /**
   * below this viewport width the popup anchors to the bottom of the
   * screen as a sheet (12px side/bottom margins) instead of following the
   * caret, and publishes `--mention-row-h: 56px` for taller touch rows.
   * Undefined keeps the caret-anchored behaviour everywhere.
   */
  bottomSheetBelowPx?: number;
  /**
   * stamp the ARIA combobox pattern onto the editor's
   * contenteditable while the picker is open (role="combobox",
   * aria-expanded, aria-controls → the popup container). The active-option
   * pointer itself is maintained by the list component, which knows the
   * highlight index. All stamped attributes are removed on exit.
   */
  combobox?: boolean;
}

/** Bias flip toward the capped max height so a short first paint still flips near the viewport edge. */
function flipHeightHint(maxHeightCap?: number): Middleware {
  return {
    name: "flipHeightHint",
    fn({ rects, elements }) {
      if (!maxHeightCap) return {};
      const hintedHeight = Math.min(
        maxHeightCap,
        Math.max(rects.floating.height, elements.floating.scrollHeight),
      );
      if (hintedHeight <= rects.floating.height) return {};
      return {
        reset: {
          rects: {
            ...rects,
            floating: {
              ...rects.floating,
              height: hintedHeight,
            },
          },
        },
      };
    },
  };
}

export function createSuggestionPopupRender<
  TItem,
  TSelected = TItem,
  TRef = unknown,
  TComponentProps extends object = object,
>({
  pluginKey,
  component,
  getProps,
  subscribe,
  onKeyDown,
  placement = "top-start",
  maxHeightCap,
  bottomSheetBelowPx,
  combobox = false,
}: SuggestionPopupRenderOptions<TItem, TSelected, TRef, TComponentProps>) {
  return () => {
    let renderer: ReactRenderer<TRef> | null = null;
    let popup: HTMLDivElement | null = null;
    let removeOutsideListeners: (() => void) | null = null;
    let removeAutoUpdate: (() => void) | null = null;
    let comboboxDom: HTMLElement | null = null;
    let unsubscribe: (() => void) | undefined;
    let currentProps: SuggestionProps<TItem, TSelected> | null = null;
    let entered = false;

    const wantsBottomSheet = (doc: Document): boolean =>
      bottomSheetBelowPx != null &&
      doc.documentElement.clientWidth < bottomSheetBelowPx;

    const applyBottomSheet = (el: HTMLDivElement) => {
      el.dataset.sheet = "true";
      el.style.setProperty("--mention-row-h", "56px");
      // the sheet anchors to the viewport and never runs the
      // `size` middleware, so the fixed-height shell would keep its 420px
      // fallback and overflow short viewports. Publish the same viewport
      // budget the caret path gets: the design max clamped to the viewport
      // minus the sheet's 12px top and bottom margins. Floor at 0 — a
      // negative custom property would invalidate the `min()` height.
      const viewportBudget = Math.max(0, window.innerHeight - 24);
      el.style.setProperty(
        "--suggestion-available-height",
        `${Math.min(420, viewportBudget)}px`,
      );
      // Clear anything the caret-anchored path may have set earlier.
      el.style.top = "";
      el.style.bottom = "12px";
      el.style.left = "12px";
      el.style.right = "12px";
      el.style.removeProperty("max-height");
    };

    const cleanup = () => {
      unsubscribe?.();
      unsubscribe = undefined;
      currentProps = null;
      entered = false;
      removeOutsideListeners?.();
      removeOutsideListeners = null;
      removeAutoUpdate?.();
      removeAutoUpdate = null;
      const exitingPopup = popup;
      const exitingRenderer = renderer;
      // Only strip what we stamped: the editor dom predates the picker.
      if (comboboxDom) {
        comboboxDom.removeAttribute("role");
        comboboxDom.removeAttribute("aria-expanded");
        comboboxDom.removeAttribute("aria-haspopup");
        comboboxDom.removeAttribute("aria-controls");
        comboboxDom.removeAttribute("aria-activedescendant");
        comboboxDom = null;
      }
      popup = null;
      renderer = null;
      if (exitingPopup && typeof exitingPopup.animate === "function" && !prefersReducedMotion()) {
        const side = exitingPopup.dataset.side === "bottom" ? "bottom" : "top";
        const dy = side === "top" ? 4 : -4;
        exitingPopup.style.pointerEvents = "none";
        const anim = exitingPopup.animate(
          [
            { opacity: 1, transform: "translateY(0) scale(1)" },
            { opacity: 0, transform: `translateY(${dy}px) scale(0.97)` },
          ],
          { duration: UI_MOTION_DURATION.micro * 1000, easing: "cubic-bezier(0.4, 0, 1, 1)", fill: "forwards" },
        );
        const finish = () => {
          exitingRenderer?.destroy();
          exitingPopup.remove();
        };
        anim.onfinish = finish;
        anim.oncancel = finish;
      } else {
        exitingRenderer?.destroy();
        exitingPopup?.remove();
      }
    };

    const requestExit = (props: SuggestionProps<TItem, TSelected>) => {
      exitSuggestion(props.editor.view, pluginKey);
    };

    const isInsideSuggestionSurface = (
      eventTarget: EventTarget | null,
      props: SuggestionProps<TItem, TSelected>,
    ) => {
      const target = contextMenuOrigin(eventTarget);
      if (!(target instanceof Node)) return false;
      return props.editor.view.dom.contains(target) || !!popup?.contains(target);
    };

    const installOutsideListeners = (props: SuggestionProps<TItem, TSelected>) => {
      removeOutsideListeners?.();
      const doc = props.editor.view.dom.ownerDocument;
      const win = doc.defaultView ?? window;

      const onPointerDown = (event: PointerEvent) => {
        if (isInsideSuggestionSurface(event.target, props)) return;
        requestExit(props);
      };

      const onFocusIn = (event: FocusEvent) => {
        if (isInsideSuggestionSurface(event.target, props)) return;
        requestExit(props);
      };

      const onWindowBlur = () => {
        requestExit(props);
      };

      doc.addEventListener("pointerdown", onPointerDown, true);
      doc.addEventListener("focusin", onFocusIn, true);
      win.addEventListener("blur", onWindowBlur);

      removeOutsideListeners = () => {
        doc.removeEventListener("pointerdown", onPointerDown, true);
        doc.removeEventListener("focusin", onFocusIn, true);
        win.removeEventListener("blur", onWindowBlur);
      };
    };

    const revealPopup = (
      el: HTMLDivElement,
      side: "top" | "bottom",
      transformOrigin: string,
    ) => {
      el.dataset.side = side;
      if (entered) return;
      entered = true;
      el.style.opacity = "";
      el.style.pointerEvents = "";
      el.style.transformOrigin = transformOrigin;
      if (typeof el.animate === "function" && !prefersReducedMotion()) {
        const dy = side === "top" ? 4 : -4;
        el.animate(
          [
            { opacity: 0, transform: `translateY(${dy}px) scale(0.97)` },
            { opacity: 1, transform: "translateY(0) scale(1)" },
          ],
          { duration: UI_MOTION_DURATION.fast * 1000, easing: UI_EASE_OUT_CSS },
        );
      }
    };

    const updatePosition = (
      el: HTMLDivElement,
      clientRect: (() => DOMRect | null) | null | undefined,
    ) => {
      const doc = el.ownerDocument;
      if (wantsBottomSheet(doc)) {
        applyBottomSheet(el);
        revealPopup(el, "top", "bottom center");
        return;
      }
      el.dataset.sheet = "false";
      el.style.removeProperty("--mention-row-h");
      // Drop the sheet's viewport budget so a stale value from a prior sheet
      // layout can't win the frame before `size` publishes the caret one.
      el.style.removeProperty("--suggestion-available-height");
      el.style.bottom = "";
      el.style.right = "";
      if (!clientRect) return;
      const virtualEl = {
        getBoundingClientRect: () => clientRect() ?? new DOMRect(),
      };
      computePosition(virtualEl, el, {
        // Open upward by default. The dominant hosts are bottom-anchored
        // composers (chat input, issue comment/reply) whose roomy side is above
        // the caret; preferring that side means `size` clamps to a large budget
        // with no visible compression, and `flip` only sends it down in the rare
        // case the caret sits near the viewport top. A `bottom-start` default
        // instead stayed down whenever *any* space existed below — even when far
        // more room was above — which read as "mostly opens down and gets
        // squashed". Document-body editors (issue/project description, agent
        // instructions) also host this popup; there the caret usually has room
        // both ways, so `flip` keeps them on-screen regardless of the default.
        // The Docs block menu opts into `bottom-start`: it reads down the page.
        placement,
        strategy: "fixed",
        middleware: [
          offset(6),
          ...(maxHeightCap ? [flipHeightHint(maxHeightCap)] : []),
          flip({ padding: 8 }),
          shift({ padding: 8 }),
          size({
            padding: 8,
            apply({ availableHeight }) {
              // Publish the viewport-aware height budget as a CSS variable so
              // the list component (the real scroll container) can clamp its own
              // max-height to `min(designMax, availableHeight)`. Writing
              // maxHeight on this wrapper is inert — the wrapper does not clip,
              // the inner list scrolls — so it would let a fixed-height list
              // overflow past the viewport edge. No floor here: when space is
              // tight a short scrollable list beats one clipped off-screen.
              el.style.setProperty(
                "--suggestion-available-height",
                // Guard against a negative budget (caret scrolled just out of
                // the boundary): a negative max-height is invalid CSS and would
                // drop the clamp entirely, letting the list overflow.
                `${Math.max(0, Math.round(availableHeight))}px`,
              );
            },
          }),
        ],
      }).then(({ x, y, placement }) => {
        if (popup !== el || wantsBottomSheet(el.ownerDocument)) return;
        el.style.left = `${x}px`;
        el.style.top = `${y}px`;
        const side = placement.startsWith("top") ? "top" : "bottom";
        revealPopup(el, side, side === "top" ? "bottom left" : "top left");
      });
    };

    const trackPosition = (
      el: HTMLDivElement,
      clientRect: (() => DOMRect | null) | null | undefined,
    ) => {
      removeAutoUpdate?.();
      removeAutoUpdate = null;
      // The sheet anchors to the viewport, not the caret — listen for resize
      // to refresh the height budget and switch to caret tracking at >= breakpoint.
      if (wantsBottomSheet(el.ownerDocument)) {
        const win = el.ownerDocument.defaultView ?? window;
        const onResize = () => {
          if (popup !== el) return;
          if (!wantsBottomSheet(el.ownerDocument)) {
            trackPosition(el, clientRect);
          }
          updatePosition(el, clientRect);
        };
        win.addEventListener("resize", onResize);
        removeAutoUpdate = () => {
          win.removeEventListener("resize", onResize);
        };
        return;
      }
      if (!clientRect) return;
      const virtualEl = {
        getBoundingClientRect: () => clientRect() ?? new DOMRect(),
      };
      removeAutoUpdate = autoUpdate(virtualEl, el, () => updatePosition(el, clientRect), {
        ancestorResize: true,
        ancestorScroll: true,
        elementResize: true,
        layoutShift: true,
      });
    };

    return {
      onStart: (props: SuggestionProps<TItem, TSelected>) => {
        currentProps = props;
        renderer = new ReactRenderer(component, {
          props: getProps(props),
          editor: props.editor,
        });

        const doc = props.editor.view.dom.ownerDocument;
        popup = doc.createElement("div");
        popup.style.position = "fixed";
        popup.style.zIndex = "var(--z-popover)";
        popup.style.display = "flex";
        popup.style.flexDirection = "column";
        popup.style.overflow = "hidden";
        if (typeof popup.animate === "function" && !prefersReducedMotion()) {
          popup.style.opacity = "0";
          popup.style.pointerEvents = "none";
        }
        const owner = props.editor.view.dom.closest("[data-editor-overlay-owner]")?.getAttribute("data-editor-overlay-owner");
        if (owner) popup.setAttribute("data-editor-overlay-owner", owner);
        popup.appendChild(renderer.element);
        doc.body.appendChild(popup);

        if (combobox) {
          const editorDom = props.editor.view.dom;
          comboboxDom = editorDom;
          editorDom.setAttribute("role", "combobox");
          editorDom.setAttribute("aria-expanded", "true");
          editorDom.setAttribute("aria-haspopup", "listbox");
          popup.id = "mention-popup";
          editorDom.setAttribute("aria-controls", popup.id);
        }

        installOutsideListeners(props);
        trackPosition(popup, props.clientRect);
        updatePosition(popup, props.clientRect);
        unsubscribe = subscribe?.(() => {
          if (!currentProps || !renderer) return;
          renderer.updateProps(getProps(currentProps));
          if (popup) updatePosition(popup, currentProps.clientRect);
        });
      },

      onUpdate: (props: SuggestionProps<TItem, TSelected>) => {
        currentProps = props;
        renderer?.updateProps(getProps(props));
        if (popup) {
          trackPosition(popup, props.clientRect);
          updatePosition(popup, props.clientRect);
        }
      },

      onKeyDown: (props: SuggestionKeyDownProps) => {
        // `Esc` is the legacy alias the suggestion plugin also matches on.
        if (props.event.key === "Escape" || props.event.key === "Esc") {
          // Escape while a picker is open must close ONLY the picker. Returning
          // true makes ProseMirror call preventDefault(), but ProseMirror never
          // stops propagation, and Base UI's dismiss layer listens for Escape on
          // `document` in the bubble phase without consulting defaultPrevented.
          // Without stopPropagation the same keypress that closes this popup
          // also closes the host Dialog and discards the draft (MUL-5429).
          // This handler is the only layer that knows a picker is open, so
          // stopping here fixes every host at once (create-issue dialog, chat
          // input, comment composer).
          props.event.preventDefault();
          props.event.stopPropagation();
          cleanup();
          return true;
        }
        return onKeyDown?.(renderer?.ref, props) ?? false;
      },

      onExit: () => {
        cleanup();
      },
    };
  };
}

/**
 * Tracks an explicit item selection key (`null` = default to the first
 * selectable row) and synchronously resets it to `null` whenever `scope`
 * changes (e.g. typed query or filter tab). Because the reset happens during
 * render instead of in a post-commit effect, the new query's first paint and
 * any immediate Enter keypress never observe a stale selection from an earlier
 * query, while same-scope async result updates preserve an active user pick.
 */
export function useScopedSelectionKey(scope: string) {
  const [state, setState] = useState<{ scope: string; key: string | null }>({
    scope,
    key: null,
  });

  const activeKey = state.scope === scope ? state.key : null;

  if (state.scope !== scope) {
    setState({ scope, key: null });
  }

  const activeRef = useRef<{ scope: string; key: string | null }>({
    scope,
    key: activeKey,
  });
  activeRef.current = { scope, key: activeKey };

  const setSelectedKey = useCallback(
    (key: string | null) => {
      if (activeRef.current.scope === scope && activeRef.current.key === key) {
        return;
      }
      activeRef.current = { scope, key };
      setState((prev) =>
        prev.scope === scope && prev.key === key ? prev : { scope, key },
      );
    },
    [scope],
  );

  return [activeKey, setSelectedKey] as const;
}

/**
 * Gates hover-to-select handlers on genuine pointer movement.
 *
 * When a suggestion popup opens, animates, grows with async results, or
 * scrolls under a stationary cursor, browsers synthesize `mouseenter` (and
 * Chromium's fake `mousemove` timer dispatches identical-coordinate events
 * with zero `movementX`/`movementY`). Wiring rows to `onMouseMove` through
 * this guard keeps default row-0 and keyboard selection intact until the user
 * actually moves the pointer, while still responding on the very first move
 * into a row when the browser reports non-zero pointer displacement.
 */
export function usePointerHoverGuard() {
  const lastPointerRef = useRef<{ x: number; y: number } | null>(null);

  useEffect(() => {
    const onDocumentMouseMove = (event: MouseEvent) => {
      lastPointerRef.current = { x: event.clientX, y: event.clientY };
    };
    document.addEventListener("mousemove", onDocumentMouseMove, { passive: true });
    return () => {
      document.removeEventListener("mousemove", onDocumentMouseMove);
    };
  }, []);

  return useCallback(
    (event: ReactMouseEvent, onHover: () => void) => {
      const prev = lastPointerRef.current;
      const next = { x: event.clientX, y: event.clientY };
      lastPointerRef.current = next;
      const movedFromPrev = prev !== null && (prev.x !== next.x || prev.y !== next.y);
      const nativeEvent = event.nativeEvent;
      const hasInitialMovement =
        prev === null &&
        ((nativeEvent.movementX ?? 0) !== 0 || (nativeEvent.movementY ?? 0) !== 0);
      if (!movedFromPrev && !hasInitialMovement) return;
      onHover();
    },
    [],
  );
}
