import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import { defaultStorage } from "../../platform/storage";

interface ExecutionLogState {
  includeSubIssues: boolean;
  setIncludeSubIssues: (includeSubIssues: boolean) => void;
}

/**
 * Whether the issue sidebar's execution log also lists sub-issue runs. A
 * reading preference saved on this device, shared by every issue and workspace.
 */
export const useExecutionLogStore = create<ExecutionLogState>()(
  persist(
    (set) => ({
      includeSubIssues: false,
      setIncludeSubIssues: (includeSubIssues) => set({ includeSubIssues }),
    }),
    {
      name: "multica_execution_log",
      storage: createJSONStorage(() => defaultStorage),
      partialize: ({ includeSubIssues }) => ({ includeSubIssues }),
      merge: (persisted, current) => ({
        ...current,
        includeSubIssues: (persisted as Partial<ExecutionLogState> | null | undefined)?.includeSubIssues === true,
      }),
    },
  ),
);
