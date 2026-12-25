"use client";

import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { createWorkspaceAwareStorage, registerForWorkspaceRehydration } from "../../platform/workspace-storage";
import { defaultStorage } from "../../platform/storage";

export type IssueCreateField =
  | "status"
  | "priority"
  | "labels"
  | "project"
  | "due_date"
  | "start_date";

// Canonical field order — the settings tab renders rows in this order and
// setters normalize persisted arrays against it, so a toggle sequence never
// produces two different persisted encodings of the same selection.
// Assignee is intentionally omitted: it always lives in the top "Assign to"
// quick-switch bar of the unified create-issue dialog.
export const ISSUE_CREATE_FIELDS: IssueCreateField[] = [
  "status",
  "priority",
  "labels",
  "project",
  "due_date",
  "start_date",
];

export const DEFAULT_ISSUE_CREATE_FIELDS: IssueCreateField[] = [
  "status",
  "priority",
  "labels",
  "project",
];

function normalizeFields(raw: unknown): IssueCreateField[] | null {
  if (!Array.isArray(raw)) return null;
  const set = new Set(raw);
  return ISSUE_CREATE_FIELDS.filter((f) => set.has(f));
}

function toggle<F extends string>(all: F[], current: F[], field: F, visible: boolean): F[] {
  return all.filter((f) => (f === field ? visible : current.includes(f)));
}

// Which optional fields the unified create-issue dialog keeps directly on its
// toolbar. Owned by Settings → Preferences → Issue creation; any field toggled
// off stays reachable from the dialog's ⋯ overflow and re-surfaces while it
// holds a non-default value.
interface IssueCreateSettingsState {
  issueCreateFields: IssueCreateField[];
  setIssueCreateFieldVisible: (field: IssueCreateField, visible: boolean) => void;
}

export const useIssueCreateSettingsStore = create<IssueCreateSettingsState>()(
  persist(
    (set) => ({
      issueCreateFields: DEFAULT_ISSUE_CREATE_FIELDS,
      setIssueCreateFieldVisible: (field, visible) =>
        set((s) => ({
          issueCreateFields: toggle(
            ISSUE_CREATE_FIELDS,
            s.issueCreateFields,
            field,
            visible,
          ),
        })),
    }),
    {
      name: "multica_issue_create_settings",
      storage: createJSONStorage(() => createWorkspaceAwareStorage(defaultStorage)),
      merge: (persistedState, currentState) => {
        const persisted = (persistedState ?? {}) as Partial<IssueCreateSettingsState> & {
          manualCreateFields?: unknown;
        };
        const migrated =
          normalizeFields(persisted.issueCreateFields) ??
          normalizeFields(persisted.manualCreateFields) ??
          DEFAULT_ISSUE_CREATE_FIELDS;
        return {
          ...currentState,
          issueCreateFields: migrated,
        };
      },
    },
  ),
);

registerForWorkspaceRehydration(() => useIssueCreateSettingsStore.persist.rehydrate());
