"use client";

import { useCallback, useEffect, useState } from "react";

interface EditedValue<T> {
  value: T;
  edited: boolean;
  edit: (value: T) => void;
  markSaved: (value: T) => void;
}

interface EditedValueOptions<T> {
  /** Whether two values are the same; defaults to `Object.is`. */
  isEqual?: (left: T, right: T) => boolean;
  /**
   * Whether a value is what the server stores as `saved`, for a server that
   * normalizes it (e.g. trims). Defaults to `isEqual`.
   */
  matchesSaved?: (value: T, saved: T) => boolean;
  /**
   * Whether a save of this field is in flight. When given, typing the field
   * back to the saved value while nothing is saving ends the edit, as if it
   * had been saved. While a save is in flight it stays an edit: that save may
   * land, and the value still has to be queued after it. This is decided only
   * when the user edits: after a failed save the saved value can still be the
   * optimistic one until the rollback arrives.
   */
  saving?: boolean;
}

interface Draft<T> {
  value: T;
  saved: boolean;
  /** Matches the saved value; kept only so the typed text stays as typed. */
  inSync: boolean;
}

function sameValue<T>(left: T, right: T) {
  return Object.is(left, right);
}

/**
 * A form field that follows the saved value until the user edits it, so a form
 * left open neither shows nor writes back a value changed elsewhere. An edit
 * ends when its own save has succeeded and the saved value has caught up:
 * an optimistic value that is rolled back must not take the typed text with it.
 * When the server stores the edit normalized, the field keeps the typed text
 * and follows the next change made elsewhere.
 */
export function useEditedValue<T = string>(
  savedValue: T,
  resetKey: string | undefined,
  { isEqual = sameValue, matchesSaved = isEqual, saving }: EditedValueOptions<T> = {},
): EditedValue<T> {
  const [draft, setDraft] = useState<Draft<T> | null>(null);

  useEffect(() => {
    setDraft(null);
  }, [resetKey]);

  useEffect(() => {
    if (!draft) return;
    if (draft.inSync) {
      if (!matchesSaved(draft.value, savedValue)) setDraft(null);
      return;
    }
    if (!draft.saved) return;
    if (isEqual(draft.value, savedValue)) setDraft(null);
    else if (matchesSaved(draft.value, savedValue)) {
      setDraft({ ...draft, inSync: true });
    }
  }, [draft, isEqual, matchesSaved, savedValue]);

  const edit = useCallback(
    (value: T) => {
      const idle = saving === false;
      if (idle && isEqual(value, savedValue)) {
        setDraft(null);
        return;
      }
      const inSync = idle && matchesSaved(value, savedValue);
      setDraft({ value, saved: false, inSync });
    },
    [isEqual, matchesSaved, savedValue, saving],
  );
  const markSaved = useCallback(
    (value: T) => {
      setDraft((current) =>
        current && isEqual(current.value, value)
          ? { ...current, saved: true }
          : current,
      );
    },
    [isEqual],
  );

  return {
    value: draft ? draft.value : savedValue,
    edited: draft !== null && !draft.inSync,
    edit,
    markSaved,
  };
}
