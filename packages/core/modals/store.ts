"use client";

import { create } from "zustand";

type ModalType =
  | "create-issue"
  | "quick-create-issue"
  | "create-project"
  | "create-squad"
  | "export-squad"
  | "import-squad"
  | "feedback"
  | "issue-set-parent"
  | "issue-mark-duplicate"
  | "issue-add-child"
  | "issue-add-blocker"
  | "issue-add-blocking"
  | "project-add-issue"
  | "project-rename"
  | "issue-rename"
  | "issue-delete-confirm"
  | "issue-run-confirm"
  | "inbox-snooze"
  | "issue-workflow-handoff"
  | "keyboard-shortcuts"
  | "held-runs"
  | "theme-store"
  | null;

interface ModalStore {
  modal: ModalType;
  data: Record<string, unknown> | null;
  open: (modal: NonNullable<ModalType>, data?: Record<string, unknown> | null) => void;
  close: () => void;
}

export const useModalStore = create<ModalStore>((set) => ({
  modal: null,
  data: null,
  open: (modal, data = null) => set({ modal, data }),
  close: () => set({ modal: null, data: null }),
}));
