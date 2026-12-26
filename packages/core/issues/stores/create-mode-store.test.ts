import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  openCreateIssueWithPreference,
  useCreateModeStore,
} from "./create-mode-store";
import { useModalStore } from "../../modals";

describe("openCreateIssueWithPreference", () => {
  beforeEach(() => {
    useModalStore.getState().close();
  });

  afterEach(() => {
    useModalStore.getState().close();
  });

  it("opens the unified create-issue dialog", () => {
    openCreateIssueWithPreference();
    expect(useModalStore.getState().modal).toBe("create-issue");
    expect(useModalStore.getState().data).toBeNull();
  });

  it("forwards seed data to the unified dialog", () => {
    openCreateIssueWithPreference({ project_id: "p1" });
    expect(useModalStore.getState().modal).toBe("create-issue");
    expect(useModalStore.getState().data).toEqual({ project_id: "p1" });
  });
});

describe("useCreateModeStore expanded", () => {
  afterEach(() => {
    useCreateModeStore.getState().setExpanded(false);
  });

  it("defaults to the compact dialog", () => {
    expect(useCreateModeStore.getState().expanded).toBe(false);
  });

  it("remembers the last dialog size", () => {
    useCreateModeStore.getState().setExpanded(true);
    expect(useCreateModeStore.getState().expanded).toBe(true);
    useCreateModeStore.getState().setExpanded(false);
    expect(useCreateModeStore.getState().expanded).toBe(false);
  });
});
