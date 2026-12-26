import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { AgentTask, CommentTriggerPreviewAgent, TimelineEntry } from "@multica/core/types";
import { issueKeys } from "@multica/core/issues/queries";
import { useCommentComposerStore } from "@multica/core/issues/stores";
import { useRecipientActions } from "./use-recipient-actions";

const requests = vi.hoisted(() => ({ tasks: vi.fn(), timeline: vi.fn() }));
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(),
  api: { listTasksByIssue: requests.tasks, listTimeline: requests.timeline },
}));
const agents = ["a", "b"].map((id) => ({ id, name: id, source: "thread_parent", reason: "" }) as CommentTriggerPreviewAgent);
function task(id: string, agentId = "a", status: AgentTask["status"] = "running"): AgentTask {
  return { id, agent_id: agentId, issue_id: "issue", status, supplement_capability: "task-supplement-v1", can_supplement: true } as AgentTask;
}
function reply(taskId: string, actorId = "a"): TimelineEntry {
  return { type: "comment", id: "reply-" + taskId, actor_type: "agent", actor_id: actorId, comment_type: "comment", source_task_id: taskId, content: "Synthetic reply", created_at: "2026-12-01T00:00:00Z" } as TimelineEntry;
}
function setup(tasks: AgentTask[], timeline?: TimelineEntry[]) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  client.setQueryData(issueKeys.tasks("issue"), tasks);
  if (timeline) client.setQueryData(issueKeys.timeline("issue"), timeline);
  let renders = 0;
  const props = { agents: [agents[0]!], allowSteer: true };
  const hook = renderHook((p: typeof props) => {
    renders++;
    return useRecipientActions({ issueId: "issue", ...p, steerByDefault: () => true, resetKey: "thread" });
  }, { initialProps: props, wrapper: ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider> });
  return { ...hook, client, renders: () => renders, observers: () => client.getQueryCache().find({ queryKey: issueKeys.timeline("issue"), exact: true })?.getObserversCount() ?? 0 };
}
beforeEach(() => {
  vi.clearAllMocks();
  requests.tasks.mockRejectedValue(new Error("Unexpected task fetch"));
  requests.timeline.mockRejectedValue(new Error("Unexpected timeline fetch"));
  useCommentComposerStore.setState({ runningAgentReply: "steer" });
});
describe("independent published-reply cache contracts", () => {
  it("reads a cached reply without fetching the timeline or tasks", async () => {
    const h = setup([task("turn")], [reply("turn")]);
    await waitFor(() => expect(h.result.current.recipients[0]?.action).toBe("after_run"));
    expect(h.result.current.routing.steerTaskIds).toEqual([]);
    expect(requests.tasks).not.toHaveBeenCalled();
    expect(requests.timeline).not.toHaveBeenCalled();
  });
  it("does not fetch an absent timeline and switches when its cache is populated", async () => {
    const h = setup([task("turn")]);
    expect(h.result.current.recipients[0]?.action).toBe("steer");
    await act(async () => { h.client.setQueryData(issueKeys.timeline("issue"), [reply("turn")]); });
    await waitFor(() => expect(h.result.current.recipients[0]?.action).toBe("after_run"));
    expect(requests.timeline).not.toHaveBeenCalled();
  });
  it("subscribes only while a relevant running recipient can be steered", async () => {
    const h = setup([task("other", "b")], []);
    expect(h.observers()).toBe(0);
    await act(async () => { h.client.setQueryData(issueKeys.tasks("issue"), [task("turn")]); });
    await waitFor(() => expect(h.observers()).toBe(1));
    h.rerender({ agents: [agents[0]!], allowSteer: false });
    expect(h.observers()).toBe(0);
    h.rerender({ agents: [agents[0]!], allowSteer: true });
    expect(h.observers()).toBe(1);
    await act(async () => { h.client.setQueryData(issueKeys.tasks("issue"), [task("turn", "a", "queued")]); });
    await waitFor(() => expect(h.observers()).toBe(0));
    h.unmount();
    expect(h.observers()).toBe(0);
    expect(requests.timeline).not.toHaveBeenCalled();
  });
  it("keeps explicit steering independent for each recipient when another reply arrives", async () => {
    const h = setup([task("turn-a"), task("turn-b", "b")], [reply("turn-a")]);
    h.rerender({ agents, allowSteer: true });
    expect(h.result.current.recipients.map((r) => r.action)).toEqual(["after_run", "steer"]);
    act(() => h.result.current.setAction("a", "steer"));
    await act(async () => { h.client.setQueryData(issueKeys.timeline("issue"), [reply("turn-a"), reply("turn-b", "b")]); });
    await waitFor(() => expect(h.result.current.recipients.map((r) => r.action)).toEqual(["steer", "after_run"]));
    expect(h.result.current.routing.steerTaskIds).toEqual(["turn-a"]);
  });
  it("ignores unrelated timeline updates and a previous turn's reply", async () => {
    const h = setup([task("current")], [reply("old")]);
    const before = h.renders();
    await act(async () => {
      h.client.setQueryData(issueKeys.timeline("issue"), [reply("old"), reply("other", "b")]);
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    expect(h.renders()).toBe(before);
    expect(h.result.current.recipients[0]?.action).toBe("steer");
    await act(async () => { h.client.setQueryData(issueKeys.timeline("issue"), [reply("current")]); });
    await waitFor(() => expect(h.result.current.recipients[0]?.action).toBe("after_run"));
    await act(async () => { h.client.setQueryData(issueKeys.tasks("issue"), [task("next")]); });
    await waitFor(() => expect(h.result.current.recipients[0]?.action).toBe("steer"));
    expect(h.result.current.routing.steerTaskIds).toEqual(["next"]);
  });
});
