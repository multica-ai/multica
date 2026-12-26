"use client";

import { useCallback, useEffect, useState } from "react";

interface EditedValue<T> {
  value: T;
  edited: boolean;
  edit: (value: T) => void;
  /** The save of `value` succeeded. */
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
   * Whether a save of this field is in flight. When given, an edit that
   * matches the saved value while nothing is saving ends too, as if it had
   * been saved: the user typed it back, or a save failed after they did. The
   * saved value must then be what the server holds, without this form's own
   * optimistic writes (see `useServerValue`). While a save is in flight it
   * stays an edit: that save may land, and the value still has to be queued
   * after it.
   */
  saving?: boolean;
}

interface Draft<T> {
  value: T;
  /** The server has this value; the edit ends once the saved value catches up. */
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
    if (!draft.saved && saving !== false) return;
    if (isEqual(draft.value, savedValue)) setDraft(null);
    else if (matchesSaved(draft.value, savedValue)) {
      setDraft({ value: draft.value, saved: true, inSync: true });
    }
  }, [draft, isEqual, matchesSaved, savedValue, saving]);

  const edit = useCallback(
    (value: T) => setDraft({ value, saved: false, inSync: false }),
    [],
  );
  const markSaved = useCallback(
    (value: T) => {
      setDraft((current) =>
        current && matchesSaved(current.value, value)
          ? { ...current, saved: true }
          : current,
      );
    },
    [matchesSaved],
  );

  return {
    value: draft ? draft.value : savedValue,
    edited: draft !== null && !draft.inSync,
    edit,
    markSaved,
  };
}
