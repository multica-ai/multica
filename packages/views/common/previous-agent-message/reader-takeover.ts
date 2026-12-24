const MODIFIER_KEYS = new Set(["Meta", "Control", "Alt", "Shift"]);

/**
 * Tells a programmatic scroll that the reader has taken over. Listens on the
 * document, so a click on another jump control ends the scroll as well.
 * Input inside `ignore` (a selector) does not count.
 */
export function onReaderTakeover(doc: Document, callback: () => void, ignore?: string): () => void {
  const listener = (event: Event) => {
    if (ignore && event.target instanceof Element && event.target.closest(ignore)) return;
    if (event.type === "keydown" && MODIFIER_KEYS.has((event as KeyboardEvent).key)) return;
    callback();
  };
  const types = ["wheel", "touchstart", "pointerdown", "keydown"] as const;
  for (const type of types) doc.addEventListener(type, listener, { capture: true, passive: true });
  return () => {
    for (const type of types) doc.removeEventListener(type, listener, true);
  };
}
