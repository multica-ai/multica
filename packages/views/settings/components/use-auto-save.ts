"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { isClosing, isUnanswered, useSaveOnLeave } from "../../common/use-save-on-leave";
import type { SettingsSaveStatus } from "./settings-layout";

interface UseAutoSaveOptions<T> {
  value: T;
  savedValue: T;
  onSave: (value: T) => Promise<void>;
  onSuccess?: (value: T) => void;
  onError?: (error: unknown) => void;
  enabled?: boolean;
  delay?: number;
  isEqual: (left: T, right: T) => boolean;
}

interface AutoSaveResult<T> {
  status: SettingsSaveStatus;
  flush: () => void;
  saveNow: (value: T) => void;
}

/**
 * Debounces text-heavy settings while serializing requests. If a user edits
 * again during an in-flight save, only the latest queued value is persisted
 * next, so a slower response can never overwrite a newer request.
 */
export function useAutoSave<T>({
  value,
  savedValue,
  onSave,
  onSuccess,
  onError,
  enabled = true,
  delay = 650,
  isEqual,
}: UseAutoSaveOptions<T>): AutoSaveResult<T> {
  const [status, setStatus] = useState<SettingsSaveStatus>("idle");
  const mountedRef = useRef(true);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const savingRef = useRef(false);
  const unansweredRef = useRef(false);
  /** The latest edit is on its way in a request that outlives the page. */
  const sentClosingRef = useRef(false);
  const queuedRef = useRef<{ value: T } | null>(null);
  const latestValueRef = useRef(value);
  const persistedRef = useRef(savedValue);
  const observedSavedRef = useRef(savedValue);
  const enabledRef = useRef(enabled);
  const onSaveRef = useRef(onSave);
  const onSuccessRef = useRef(onSuccess);
  const onErrorRef = useRef(onError);
  const isEqualRef = useRef(isEqual);

  latestValueRef.current = value;
  enabledRef.current = enabled;
  onSaveRef.current = onSave;
  onSuccessRef.current = onSuccess;
  onErrorRef.current = onError;
  isEqualRef.current = isEqual;

  if (!isEqual(savedValue, observedSavedRef.current)) {
    observedSavedRef.current = savedValue;
    persistedRef.current = savedValue;
  }

  const runSave = useCallback(async (next: T, evenIfSaved = false) => {
    if (!enabledRef.current) {
      return;
    }
    sentClosingRef.current = false;
    if (savingRef.current) {
      queuedRef.current = { value: next };
      return;
    }

    if (!evenIfSaved && isEqualRef.current(next, persistedRef.current)) return;

    savingRef.current = true;
    unansweredRef.current = true;
    let succeeded = false;
    if (mountedRef.current) setStatus("saving");
    try {
      await onSaveRef.current(next);
      persistedRef.current = next;
      unansweredRef.current = false;
      succeeded = true;
    } catch (error) {
      unansweredRef.current = isUnanswered(error);
      if (mountedRef.current) setStatus("error");
      onErrorRef.current?.(error);
    } finally {
      savingRef.current = false;
      sentClosingRef.current = false;
      const queued = queuedRef.current;
      queuedRef.current = null;
      if (queued && !isEqualRef.current(queued.value, persistedRef.current)) {
        void runSave(queued.value);
      } else if (
        succeeded &&
        mountedRef.current &&
        enabledRef.current &&
        isEqualRef.current(next, latestValueRef.current)
      ) {
        setStatus("saved");
        onSuccessRef.current?.(next);
      }
    }
  }, []);

  const saveNow = useCallback(
    (next: T) => {
      if (timerRef.current) {
        clearTimeout(timerRef.current);
        timerRef.current = null;
      }
      void runSave(next);
    },
    [runSave],
  );

  const flush = useCallback(() => {
    saveNow(latestValueRef.current);
  }, [saveNow]);

  useEffect(() => {
    if (timerRef.current) clearTimeout(timerRef.current);

    if (!enabled) queuedRef.current = null;
    if (!enabled || (!savingRef.current && isEqual(value, persistedRef.current))) {
      timerRef.current = null;
      if (!enabled) setStatus("idle");
      return;
    }

    // A ready queue must follow edits even when they match the old saved value.
    if (savingRef.current && queuedRef.current) {
      queuedRef.current = { value };
    }

    setStatus("saving");
    timerRef.current = setTimeout(() => {
      timerRef.current = null;
      void runSave(latestValueRef.current);
    }, delay);

    return () => {
      if (timerRef.current) {
        clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };
  }, [delay, enabled, isEqual, runSave, value]);

  useEffect(() => {
    // Restore the invariant on every mount. Under React StrictMode the initial
    // setup/cleanup/setup cycle would otherwise leave mountedRef pinned to false
    // for the component's whole life, stranding status at "saving".
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  // The debounce dies with the page, and so does a save still on its way.
  useSaveOnLeave((event) => {
    if (!enabledRef.current) return;
    const unsaved = queuedRef.current !== null || unansweredRef.current;
    if (!timerRef.current && (sentClosingRef.current || !unsaved)) return;
    const inFlight = savingRef.current;
    if (timerRef.current) clearTimeout(timerRef.current);
    timerRef.current = null;
    // The server may have the unanswered save, so undoing it has to be sent too.
    void runSave(latestValueRef.current, unansweredRef.current);
    // Behind a save in flight that only queues it, and a closing page never sees
    // that save settle: send it now as well. If the back/forward cache brings the
    // page back, the queue sends it once more, so it ends up last.
    if (inFlight && isClosing(event)) {
      void onSaveRef.current(latestValueRef.current).catch(() => {});
    }
    sentClosingRef.current = isClosing(event);
  });

  return { status, flush, saveNow };
}
