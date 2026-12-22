// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ChatQueuedTask, Project } from "@multica/core/types";
import {
  canActivateProjectChat,
  canUseProjectChat,
  hasProjectChat,
  isProjectChatOwner,
  isProjectUserQueuedTask,
  isProjectWorkbenchEnabled,
  projectChatDraftKey,
} from "./project-chat";

function makeProject(over: Partial<Project> = {}): Project {
  return {
    id: "proj-1",
    workspace_id: "ws-1",
    title: "Launch Plan",
    description: null,
    icon: null,
    status: "in_progress",
    priority: "none",
    lead_type: null,
    lead_id: null,
    lead_agent_id: "agent-1",
    chat_session_id: "sess-1",
    chat_session_owner_id: "user-1",
    archived_at: null,
    start_date: null,
    due_date: null,
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    issue_count: 2,
    done_count: 0,
    resource_count: 0,
    ...over,
  };
}

describe("project-chat helpers", () => {
  it("checks the workspace multica_v1 feature flag", () => {
    expect(isProjectWorkbenchEnabled(undefined)).toBe(false);
    expect(isProjectWorkbenchEnabled({})).toBe(false);
    expect(
      isProjectWorkbenchEnabled({
        feature_flags: { multica_v1: false },
      }),
    ).toBe(false);
    expect(
      isProjectWorkbenchEnabled({
        feature_flags: { multica_v1: true },
      }),
    ).toBe(true);
  });

  it("allows Project Chat only for non-guest owners when multica_v1 is enabled", () => {
    const project = makeProject();

    expect(
      canUseProjectChat(project, {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(true);

    // Flag off
    expect(
      canUseProjectChat(project, {
        workbenchEnabled: false,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(false);

    // Guest
    expect(
      canUseProjectChat(project, {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: true,
      }),
    ).toBe(false);

    // Second member on a shared project
    expect(
      canUseProjectChat(project, {
        workbenchEnabled: true,
        userId: "user-2",
        isGuest: false,
      }),
    ).toBe(false);

    // Archived projects still allow read-only chat access for the owner
    expect(
      canUseProjectChat(makeProject({ archived_at: "2026-12-10T00:00:00Z" }), {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(true);
  });

  it("allows activating Project Chat only on non-archived legacy projects for non-guest owners", () => {
    const legacy = makeProject({
      lead_agent_id: null,
      chat_session_id: null,
      chat_session_owner_id: null,
    });

    expect(hasProjectChat(legacy)).toBe(false);
    expect(isProjectChatOwner(legacy, "user-1")).toBe(true);
    expect(
      canActivateProjectChat(legacy, {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(true);

    // Already activated
    expect(
      canActivateProjectChat(makeProject(), {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: false,
      }),
    ).toBe(false);

    // Archived legacy project cannot be activated
    expect(
      canActivateProjectChat(
        makeProject({
          lead_agent_id: null,
          chat_session_id: null,
          chat_session_owner_id: null,
          archived_at: "2026-12-10T00:00:00Z",
        }),
        { workbenchEnabled: true, userId: "user-1", isGuest: false },
      ),
    ).toBe(false);

    // Guest cannot activate
    expect(
      canActivateProjectChat(legacy, {
        workbenchEnabled: true,
        userId: "user-1",
        isGuest: true,
      }),
    ).toBe(false);
  });

  it("filters out wakeup, kickoff, and check-in system turns from user queued bubbles", () => {
    const humanTask: ChatQueuedTask = {
      task_id: "t-1",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-1",
      message_kind: "message",
      content: "Follow up on API",
    };
    const legacyHumanTask: ChatQueuedTask = {
      task_id: "t-2",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-2",
      content: "Legacy server without message_kind",
    };
    const wakeupTask: ChatQueuedTask = {
      task_id: "t-3",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-3",
      wakeup_id: "wk-1",
      content: "Check status",
    };
    const checkinTask: ChatQueuedTask = {
      task_id: "t-4",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-4",
      message_kind: "project_checkin",
    };
    const kickoffTask: ChatQueuedTask = {
      task_id: "t-5",
      status: "queued",
      created_at: "2026-12-22T00:00:00Z",
      message_id: "m-5",
      message_kind: "project_kickoff",
    };

    expect(isProjectUserQueuedTask(humanTask)).toBe(true);
    expect(isProjectUserQueuedTask(legacyHumanTask)).toBe(true);
    expect(isProjectUserQueuedTask(wakeupTask)).toBe(false);
    expect(isProjectUserQueuedTask(checkinTask)).toBe(false);
    expect(isProjectUserQueuedTask(kickoffTask)).toBe(false);
  });

  it("namespaces project chat drafts per project", () => {
    expect(projectChatDraftKey("proj-42")).toBe("project-workbench:proj-42");
  });
});
