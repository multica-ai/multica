"use client";

import { useCallback, useRef, useState } from "react";

interface ServerSave {
  succeed: () => void;
  fail: () => void;
}

interface ServerValue<T> {
  /** What the server holds, as far as this form knows. */
  value: T;
  /** Whether a save started with `begin` is still in flight. */
  saving: boolean;
  /** Starts a save of `sent`; settle it with `succeed` or `fail`. */
  begin: (sent: T) => ServerSave;
}

/**
 * The value the server holds for a field this form saves. The cached value
 * also shows the form's own optimistic writes, which the server may still
 * reject. Those are skipped here: only a successful save, or a change made
 * elsewhere (a rollback included), moves this value. A failed save leaves the
 * value it would have replaced.
 */
export function useServerValue<T>(
  cached: T,
  isEqual: (left: T, right: T) => boolean,
): ServerValue<T> {
  const [state, setState] = useState({ value: cached, cached });
  const [saving, setSaving] = useState(false);
  const sendingRef = useRef<{ value: T } | null>(null);

  let value = state.value;
  if (!isEqual(cached, state.cached)) {
    const sending = sendingRef.current;
    if (!sending || !isEqual(cached, sending.value)) value = cached;
    setState({ value, cached });
  }

  const begin = useCallback((sent: T): ServerSave => {
    const sending = { value: sent };
    sendingRef.current = sending;
    setSaving(true);
    const settle = (succeeded: boolean) => {
      if (sendingRef.current === sending) sendingRef.current = null;
      setSaving(false);
      if (succeeded) setState((current) => ({ ...current, value: sent }));
    };
    return { succeed: () => settle(true), fail: () => settle(false) };
  }, []);

  return { value, saving, begin };
}
