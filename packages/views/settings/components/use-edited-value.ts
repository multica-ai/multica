"use client";

import { useCallback, useEffect, useState } from "react";

interface EditedValue<T> {
  value: T;
  edited: boolean;
  edit: (value: T) => void;
  markSaved: (value: T) => void;
}

function sameValue<T>(left: T, right: T) {
  return Object.is(left, right);
}

/**
 * A form field that follows the saved value until the user edits it, so a form
 * left open neither shows nor writes back a value changed elsewhere. An edit
 * ends when its own save has succeeded and the saved value has caught up:
 * an optimistic value that is rolled back must not take the typed text with it.
 */
export function useEditedValue<T = string>(
  savedValue: T,
  resetKey: string | undefined,
  isEqual: (left: T, right: T) => boolean = sameValue,
): EditedValue<T> {
  const [draft, setDraft] = useState<{ value: T; saved: boolean } | null>(null);

  useEffect(() => {
    setDraft(null);
  }, [resetKey]);

  useEffect(() => {
    if (draft?.saved && isEqual(draft.value, savedValue)) setDraft(null);
  }, [draft, isEqual, savedValue]);

  const edit = useCallback((value: T) => setDraft({ value, saved: false }), []);
  const markSaved = useCallback(
    (value: T) => {
      setDraft((current) =>
        current && isEqual(current.value, value) ? { value, saved: true } : current,
      );
    },
    [isEqual],
  );

  return { value: draft ? draft.value : savedValue, edited: draft !== null, edit, markSaved };
}
