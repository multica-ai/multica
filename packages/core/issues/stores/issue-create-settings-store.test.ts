// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest";
import {
  DEFAULT_ISSUE_CREATE_FIELDS,
  selectDefaultProjectId,
  useIssueCreateSettingsStore,
} from "./issue-create-settings-store";
import { setCurrentWorkspace } from "../../platform/workspace-storage";

const flush = () => new Promise((resolve) => queueMicrotask(() => resolve(null)));

describe("issue create settings store", () => {
  beforeEach(async () => {
    localStorage.clear();
    setCurrentWorkspace(null, null);
    await flush();
    useIssueCreateSettingsStore.setState({
      issueCreateFields: DEFAULT_ISSUE_CREATE_FIELDS,
      defaultProjectByUser: {},
    });
  });

  it("keeps fields in canonical order regardless of toggle sequence", () => {
    const { setIssueCreateFieldVisible } = useIssueCreateSettingsStore.getState();

    setIssueCreateFieldVisible("start_date", true);
    setIssueCreateFieldVisible("due_date", true);
    setIssueCreateFieldVisible("labels", false);

    expect(useIssueCreateSettingsStore.getState().issueCreateFields).toEqual([
      "status",
      "priority",
      "project",
      "due_date",
      "start_date",
    ]);
  });

  it("is a no-op to re-enable an already visible field", () => {
    const { setIssueCreateFieldVisible } = useIssueCreateSettingsStore.getState();

    setIssueCreateFieldVisible("status", true);

    expect(useIssueCreateSettingsStore.getState().issueCreateFields).toEqual(
      DEFAULT_ISSUE_CREATE_FIELDS,
    );
  });

  it("migrates persisted manualCreateFields and drops assignee", () => {
    const options = useIssueCreateSettingsStore.persist.getOptions();
    const merged = options.merge!(
      { manualCreateFields: ["project", "assignee", "due_date", "status"] },
      useIssueCreateSettingsStore.getState(),
    );
    expect(merged.issueCreateFields).toEqual(["status", "project", "due_date"]);
    expect(merged.defaultProjectByUser).toEqual({});
  });

  it("rejects malformed persisted default projects", () => {
    const options = useIssueCreateSettingsStore.persist.getOptions();
    const merged = options.merge!(
      {
        defaultProjectByUser: {
          u1: "proj-1",
          u2: null,
          u3: "",
          u4: 42,
          "": "proj-empty-user",
        },
      },
      useIssueCreateSettingsStore.getState(),
    );
    expect(merged.defaultProjectByUser).toEqual({ u1: "proj-1" });
  });

  it("persists a per-user default project and clear in the workspace namespace", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    await flush();

    useIssueCreateSettingsStore.getState().setDefaultProject("user-1", "project-1");

    const stored = () =>
      JSON.parse(
        localStorage.getItem("multica_issue_create_settings:acme") ?? "{}",
      ).state as { defaultProjectByUser?: Record<string, string> };
    expect(stored().defaultProjectByUser).toEqual({ "user-1": "project-1" });
    expect(
      selectDefaultProjectId("user-1")(useIssueCreateSettingsStore.getState()),
    ).toBe("project-1");

    const saved = localStorage.getItem("multica_issue_create_settings:acme")!;
    useIssueCreateSettingsStore.setState({ defaultProjectByUser: {} });
    localStorage.setItem("multica_issue_create_settings:acme", saved);
    await useIssueCreateSettingsStore.persist.rehydrate();
    expect(
      selectDefaultProjectId("user-1")(useIssueCreateSettingsStore.getState()),
    ).toBe("project-1");

    useIssueCreateSettingsStore.getState().setDefaultProject("user-1", undefined);
    expect(stored().defaultProjectByUser).toEqual({});
    expect(
      selectDefaultProjectId("user-1")(useIssueCreateSettingsStore.getState()),
    ).toBeUndefined();
    expect(
      selectDefaultProjectId("user-2")(useIssueCreateSettingsStore.getState()),
    ).toBeUndefined();
  });

  it("keeps accounts separate within the same workspace", () => {
    setCurrentWorkspace("acme", "ws_a");
    useIssueCreateSettingsStore.getState().setDefaultProject("user-1", "project-1");
    useIssueCreateSettingsStore.getState().setDefaultProject("user-2", "project-2");

    const state = useIssueCreateSettingsStore.getState();
    expect(selectDefaultProjectId("user-1")(state)).toBe("project-1");
    expect(selectDefaultProjectId("user-2")(state)).toBe("project-2");
    expect(selectDefaultProjectId(null)(state)).toBeUndefined();
    expect(selectDefaultProjectId(undefined)(state)).toBeUndefined();

    useIssueCreateSettingsStore.getState().setDefaultProject(null, "project-3");
    expect(useIssueCreateSettingsStore.getState().defaultProjectByUser).toEqual({
      "user-1": "project-1",
      "user-2": "project-2",
    });

    useIssueCreateSettingsStore.getState().setDefaultProject("user-1", undefined);
    expect(
      selectDefaultProjectId("user-1")(useIssueCreateSettingsStore.getState()),
    ).toBeUndefined();
    expect(
      selectDefaultProjectId("user-2")(useIssueCreateSettingsStore.getState()),
    ).toBe("project-2");
  });

  it("isolates and restores settings across workspace switches", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    await flush();
    useIssueCreateSettingsStore.getState().setDefaultProject("user-1", "project-a");

    setCurrentWorkspace("beta", "ws_b");
    await flush();
    await flush();
    expect(useIssueCreateSettingsStore.getState().defaultProjectByUser).toEqual({});
    expect(
      selectDefaultProjectId("user-1")(useIssueCreateSettingsStore.getState()),
    ).toBeUndefined();

    useIssueCreateSettingsStore.getState().setDefaultProject("user-1", "project-b");
    expect(useIssueCreateSettingsStore.getState().defaultProjectByUser).toEqual({
      "user-1": "project-b",
    });

    setCurrentWorkspace("acme", "ws_a");
    await flush();
    await flush();
    expect(useIssueCreateSettingsStore.getState().defaultProjectByUser).toEqual({
      "user-1": "project-a",
    });
  });
});
