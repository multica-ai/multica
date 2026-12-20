import { act, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import type { TimelineItem } from "../common/task-transcript";
import { OneShotRunPage } from "./one-shot-run-page";
import common from "../locales/en/common.json";

vi.mock("@multica/core/api", () => ({ api: { getOneShotRun: vi.fn(), listTaskMessages: vi.fn() } }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: vi.fn() }));
vi.mock("../i18n", () => ({ useT: () => ({ t: (selector: (value: typeof common) => string) => selector(common) }) }));
vi.mock("../common/task-transcript", async (importOriginal) => {
  const original = await importOriginal<typeof import("../common/task-transcript")>();
  return {
    ...original,
    AgentTranscriptDialog: ({ items, isLive }: { items: TimelineItem[]; isLive: boolean }) => (
      <div data-testid="transcript" data-live={isLive}>{items.map((item) => item.content)}</div>
    ),
  };
});

beforeEach(() => {
  vi.mocked(useWorkspaceId).mockReturnValue("workspace");
});
afterEach(() => vi.resetAllMocks());

type Messages = Awaited<ReturnType<typeof api.listTaskMessages>>;
const earlier: Messages = [{ task_id: "run", issue_id: "", seq: 1, type: "text", content: "Earlier output" }];

it("retrieves the final transcript tail when a running task completes", async () => {
  const running = { task: { id: "run", status: "running" }, input: { user_prompt: "Review" } };
  vi.mocked(api.getOneShotRun).mockResolvedValue(running as Awaited<ReturnType<typeof api.getOneShotRun>>);
  const finalTail = Promise.withResolvers<Messages>();
  vi.mocked(api.listTaskMessages).mockResolvedValueOnce(earlier).mockReturnValueOnce(finalTail.promise);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const view = render(<QueryClientProvider client={client}><OneShotRunPage taskId="run" /></QueryClientProvider>);
  await waitFor(() => expect(screen.getByTestId("transcript").textContent).toContain("Earlier output"));
  expect(screen.getByTestId("transcript")).toHaveAttribute("data-live", "true");
  act(() => client.setQueryData(["oneshot-run", "workspace", "run"], { ...running, task: { ...running.task, status: "completed" } }));
  await waitFor(() => expect(api.listTaskMessages).toHaveBeenCalledTimes(2));
  expect(screen.getByTestId("transcript").textContent).toContain("Earlier output");
  expect(screen.getByTestId("transcript")).toHaveAttribute("data-live", "true");
  act(() => finalTail.resolve([...earlier, { task_id: "run", issue_id: "", seq: 2, type: "text", content: "Final result" }]));
  await waitFor(() => expect(screen.getByTestId("transcript").textContent).toContain("Final result"));
  expect(screen.getByTestId("transcript")).toHaveAttribute("data-live", "false");
  expect(api.listTaskMessages).toHaveBeenCalledTimes(2);
  view.unmount();
  client.clear();
});

it.each([
  { wsId: "workspace", taskId: "another-run" },
  { wsId: "another-workspace", taskId: "run" },
])("hides the previous transcript while loading $wsId/$taskId", async ({ wsId, taskId }) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const next = Promise.withResolvers<Messages>();
  vi.mocked(api.listTaskMessages).mockResolvedValueOnce(earlier).mockReturnValueOnce(next.promise);
  const page = (workspace: string, id: string) => {
    vi.mocked(useWorkspaceId).mockReturnValue(workspace);
    client.setQueryData(["oneshot-run", workspace, id], {
      task: { id, status: "completed" },
      input: { user_prompt: "Review" },
    });
    return <QueryClientProvider client={client}><OneShotRunPage taskId={id} /></QueryClientProvider>;
  };

  const view = render(page("workspace", "run"));
  await screen.findByText("Earlier output");
  view.rerender(page(wsId, taskId));
  await waitFor(() => expect(api.listTaskMessages).toHaveBeenCalledTimes(2));
  expect(screen.getByTestId("transcript")).toBeEmptyDOMElement();

  act(() => next.resolve([{ task_id: taskId, issue_id: "", seq: 1, type: "text", content: "New output" }]));
  await screen.findByText("New output");
  view.unmount();
  client.clear();
});
