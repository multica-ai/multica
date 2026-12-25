"use client";

import { useCallback, useEffect, useState } from "react";

interface ServerSave {
  succeed: () => void;
  fail: () => void;
}

interface ServerValue<T> {
  /** The saved value to compare drafts and queued edits against. */
  value: T;
  /** Whether a save started with `begin` is still in flight. */
  saving: boolean;
  /** Starts a save of `sent`; settle it with `succeed` or `fail`. */
  begin: (sent: T) => ServerSave;
}

interface Snapshot<T> {
  value: T;
  cached: T;
  refreshPending: boolean;
}

/**
 * Keep the comparison value stable while a save is in flight. If the user
 * undoes that edit, the queue must send the undo only if the save succeeds.
 * The cache may meanwhile show our optimistic write or another editor's work.
 */
export function useServerValue<T>(
  cached: T,
  isEqual: (left: T, right: T) => boolean,
): ServerValue<T> {
  const [state, setState] = useState<Snapshot<T>>({
    value: cached,
    cached,
    refreshPending: false,
  });
  const [sending, setSending] = useState<{ sent: T } | null>(null);

  let value = state.value;
  if (!isEqual(cached, state.cached)) {
    if (!sending) value = cached;
    setState({
      value,
      cached,
      refreshPending: !!sending && !isEqual(cached, sending.sent),
    });
  }

  // On failure, let useEditedValue clear an undo against the pre-save value
  // before exposing the latest refresh. Never promote our optimistic write.
  useEffect(() => {
    if (sending || !state.refreshPending) return;
    setState({ value: state.cached, cached: state.cached, refreshPending: false });
  }, [sending, state]);

  const begin = useCallback((sent: T): ServerSave => {
    setSending({ sent });
    return {
      succeed: () => {
        setState((current) => ({ ...current, value: sent, refreshPending: false }));
        setSending(null);
      },
      fail: () => setSending(null),
    };
  }, []);

  return { value, saving: sending !== null, begin };
}
