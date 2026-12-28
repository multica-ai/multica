"use client"

import * as React from "react"

import { contextMenuOrigin } from "@multica/ui/lib/context-menu-origin"

type Register = (element: Element, isNested?: boolean) => () => void

interface OpenChangeDetails {
  reason: string
  event: Event
  cancel: () => void
}

const OwnerContext = React.createContext<Register | null>(null)

export const ContextMenuOwnerProvider = OwnerContext.Provider

function containsNode(elements: Set<Element>, node: EventTarget | null | undefined) {
  if (!(node instanceof Node)) return false
  for (const element of elements) {
    if (element.contains(node)) return true
  }
  return false
}

/**
 * Whether a dismissal came from a nested popup (DropdownMenu / Popover) or
 * context menu owned by this popup.
 *
 * - For `focus-out`, only inspect real `FocusEvent.relatedTarget` (where focus
 *   is actually moving). Keyboard-driven `focus-out` dismissals such as Base
 *   UI's `Shift+Tab` menu close emit a `KeyboardEvent` whose `target` is inside
 *   the menu itself and must never be cancelled.
 * - For nested popups, match only strictly descendant popups (`nested`), never
 *   the popup's own element (`owned`).
 */
function fromOwnContextMenu(
  owned: Set<Element>,
  nested: Set<Element>,
  details: OpenChangeDetails
) {
  const { reason, event } = details
  if (reason === "focus-out") {
    if (!(event instanceof FocusEvent)) return false
    const destination = event.relatedTarget
    if (containsNode(nested, destination)) return true
    const origin = contextMenuOrigin(destination ?? null)
    return origin !== destination && containsNode(owned, origin)
  }
  if (reason === "outside-press") {
    const target = event?.target
    if (containsNode(nested, target)) return true
    const origin = contextMenuOrigin(target ?? null)
    return origin !== target && containsNode(owned, origin)
  }
  return false
}

/**
 * For a Base UI popup root (Popover, Menu). The app's context menu is
 * portaled to the body and takes focus, so Base UI reads a press or focus in
 * it as outside the popup and closes it, unmounting the field the menu was
 * about to cut from or paste into. This keeps the popup open when the menu
 * was opened inside it, or inside a popup nested in it: provide `register`
 * through `ContextMenuOwnerProvider` and attach `useContextMenuOwnerRef` to
 * the element around the popup.
 */
export function useContextMenuOwner<D extends OpenChangeDetails>(
  onOpenChange: ((open: boolean, details: D) => void) | undefined
) {
  const parent = React.useContext(OwnerContext)
  const owned = React.useRef(new Set<Element>()).current
  const nested = React.useRef(new Set<Element>()).current
  const register = React.useCallback<Register>(
    (element, isNested = false) => {
      owned.add(element)
      if (isNested) nested.add(element)
      const releaseParent = parent?.(element, true)
      return () => {
        owned.delete(element)
        nested.delete(element)
        releaseParent?.()
      }
    },
    [owned, nested, parent]
  )
  const handleOpenChange = (open: boolean, details: D) => {
    if (!open && fromOwnContextMenu(owned, nested, details)) {
      details.cancel()
      return
    }
    onOpenChange?.(open, details)
  }
  return { register, onOpenChange: handleOpenChange }
}

/** A ref that claims an element for the popup roots around it. */
export function useContextMenuOwnerRef() {
  const register = React.useContext(OwnerContext)
  return React.useCallback(
    (element: Element | null) => (element && register ? register(element) : undefined),
    [register]
  )
}
