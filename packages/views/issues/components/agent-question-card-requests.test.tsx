import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import { configStore } from "@multica/core/config";
import { resetAllRegisteredDrafts } from "@multica/core/drafts";
import { issueKeys, issueTimelineOptions } from "@multica/core/issues/queries";
import { setCurrentWorkspace } from "@multica/core/platform";
import type { TimelineEntry } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

// Runs the real mutations: these cases are about a request that outlives the
// card that sent it.
const answerCommentQuestion = vi.hoisted(() => vi.fn());
const dismissCommentQuestion = vi.hoisted(() => vi.fn());
const listTimeline = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: { answerCommentQuestion, dismissCommentQuestion, listTimeline },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-id-a" }));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Elon" }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
const toastError = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { warning: vi.fn(), error: toastError } }));
vi.mock("../../editor", () => ({ ReadonlyContent: () => null }));

import { CommentBodyContent } from "./agent-question-card";

const ISSUE = "issue-1";
const TIMELINE = issueKeys.timeline(ISSUE);

const open: TimelineEntry = {
  type: "comment",
  id: "q-1",
  actor_type: "agent",
  actor_id: "agent-1",
  content: "",
  parent_id: null,
  created_at: "2026-12-16T08:00:00Z",
  question: {
    questions: [
      {
        id: "scope",
        type: "single",
        title: "Which orders?",
        options: [{ id: "filtered", label: "Current filter" }, { id: "all", label: "All orders" }],
        allow_other: false,
      },
    ],
  },
};
const answered: TimelineEntry = { ...open, question_answered_at: "2026-12-16T08:01:00Z" };

let qc: QueryClient;
let serverEntry: TimelineEntry;

function Card() {
  const { data } = useQuery(issueTimelineOptions(ISSUE));
  return data?.[0] ? <CommentBodyContent issueId={ISSUE} entry={data[0]} /> : null;
}

const mount = () => renderWithI18n(<QueryClientProvider client={qc}><Card /></QueryClientProvider>);
const option = (name: string) => screen.getByRole("radio", { name: new RegExp(name) });
const checked = (name: string) => option(name).getAttribute("aria-checked") === "true";
const submit = () => screen.getByTestId("agent-question-submit") as HTMLButtonElement;
const dismiss = () => screen.getByTestId("agent-question-dismiss") as HTMLButtonElement;

/** A request that stays in flight until the test settles it. */
function deferred(request: typeof answerCommentQuestion) {
  let resolve!: (value: unknown) => void;
  let reject!: (error: unknown) => void;
  request.mockImplementationOnce(() => new Promise((res, rej) => { resolve = res; reject = rej; }));
  return {
    resolve: (value: unknown) => act(async () => resolve(value)),
    reject: (error: unknown) => act(async () => reject(error)),
  };
}

describe("question card requests that outlive the card", () => {
  beforeEach(() => {
    setCurrentWorkspace("ws-a", "ws-id-a");
    resetAllRegisteredDrafts();
    // These cases exercise the dismiss request lifecycle, not the capability
    // gate, so declare the route the way a current server would.
    configStore.getState().setQuestionDismissSupported(true);
    vi.clearAllMocks();
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    serverEntry = open;
    listTimeline.mockImplementation(async () => [serverEntry]);
    qc.setQueryData(TIMELINE, [open]);
  });

  afterEach(() => {
    qc.clear();
    resetAllRegisteredDrafts();
    configStore.getState().setQuestionDismissSupported(false);
    setCurrentWorkspace(null, null);
  });

  it("stays locked after a remount while the answer is being sent, and unlocks with the draft when it fails", async () => {
    const request = deferred(answerCommentQuestion);
    const first = mount();
    fireEvent.click(option("All orders"));
    fireEvent.click(submit());
    await waitFor(() => expect(submit().disabled).toBe(true));
    first.unmount();

    mount();
    expect(checked("All orders")).toBe(true);
    expect(submit().disabled).toBe(true);
    expect(dismiss().disabled).toBe(true);
    fireEvent.click(submit());
    fireEvent.click(dismiss());
    fireEvent.click(option("Current filter"));
    fireEvent.keyDown(screen.getByTestId("agent-question-card"), { key: "Enter" });
    expect(checked("All orders")).toBe(true);
    expect(answerCommentQuestion).toHaveBeenCalledTimes(1);
    expect(dismissCommentQuestion).not.toHaveBeenCalled();

    await request.reject(new ApiError("boom", 500, "Internal Server Error"));
    await waitFor(() => expect(submit().disabled).toBe(false));
    expect(checked("All orders")).toBe(true);
    expect(toastError).toHaveBeenCalledTimes(1);
  });

  it("stays locked after a remount while the dismissal is being sent", async () => {
    const request = deferred(dismissCommentQuestion);
    const first = mount();
    fireEvent.click(option("All orders"));
    fireEvent.click(dismiss());
    await waitFor(() => expect(dismiss().disabled).toBe(true));
    first.unmount();

    mount();
    expect(submit().disabled).toBe(true);
    fireEvent.click(submit());
    fireEvent.click(dismiss());
    expect(answerCommentQuestion).not.toHaveBeenCalled();
    expect(dismissCommentQuestion).toHaveBeenCalledTimes(1);

    await request.reject(new ApiError("boom", 500, "Internal Server Error"));
    await waitFor(() => expect(submit().disabled).toBe(false));
    expect(checked("All orders")).toBe(true);
  });

  it.each([
    ["mounted", false],
    ["unmounted before the request fails", true],
  ])("keeps the answer when the question closes only until the agent fails to start (%s)", async (_name, away) => {
    const request = deferred(answerCommentQuestion);
    const first = mount();
    fireEvent.click(option("All orders"));
    fireEvent.click(submit());
    await waitFor(() => expect(submit().disabled).toBe(true));

    // A timeline refresh lands while the answer is saved but not yet withdrawn.
    serverEntry = answered;
    await act(() => qc.refetchQueries({ queryKey: TIMELINE }));
    await waitFor(() => expect(screen.queryByTestId("agent-question-card")).toBeNull());
    if (away) first.unmount();

    serverEntry = open;
    await request.reject(new ApiError("not started", 503, "Service Unavailable"));
    if (away) mount();
    await waitFor(() => expect(checked("All orders")).toBe(true));
    expect(submit().disabled).toBe(false);
  });

  it("drops the answer once a refresh confirms the question stayed closed after our request failed", async () => {
    const request = deferred(answerCommentQuestion);
    mount();
    fireEvent.click(option("All orders"));
    fireEvent.click(submit());
    await waitFor(() => expect(submit().disabled).toBe(true));

    // Someone else answered, the event was missed, and our request fails
    // without saying so. The refreshed entry equals the cached one.
    serverEntry = answered;
    await act(() => qc.refetchQueries({ queryKey: TIMELINE }));
    await waitFor(() => expect(screen.queryByTestId("agent-question-card")).toBeNull());
    const refresh = deferred(listTimeline);
    await request.reject(new Error("network"));
    // Let the card render the settled request before the refresh lands.
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(qc.isMutating()).toBe(0);
    expect(qc.isFetching()).toBe(1);
    await refresh.resolve([answered]);
    await waitFor(() => expect(qc.isFetching()).toBe(0));

    // Deleting that answer reopens the question under the same id.
    serverEntry = open;
    await act(() => qc.refetchQueries({ queryKey: TIMELINE }));
    await waitFor(() => expect(screen.queryByTestId("agent-question-card")).not.toBeNull());
    expect(checked("All orders")).toBe(false);
  });
});
