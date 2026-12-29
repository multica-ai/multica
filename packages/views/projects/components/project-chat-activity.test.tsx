import { useState } from "react";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { api, type ProjectChatActivity } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ProjectActivityProvider, ProjectReplyMark, useReadProjectReply } from "./project-chat-activity";

vi.mock("@multica/core/api", async (load) => ({
  ...(await load<typeof import("@multica/core/api")>()),
  api: { projectChatActivity: vi.fn(), readProjectReply: vi.fn() },
}));
vi.mock("../../common/use-app-foreground", () => ({ useAppForeground: () => true }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: unknown) => unknown) => select({ user: { id: "me" } }),
}));
const workspaceFlags = vi.hoisted(() => ({ current: { multica_v1: true } as Record<string, boolean> }));

vi.mock("@multica/core/paths", async (load) => ({
  ...(await load<typeof import("@multica/core/paths")>()),
  useCurrentWorkspace: () => ({ id: "ws", slug: "acme", feature_flags: workspaceFlags.current }),
}));

const row = (project: string, unread_failure: boolean): ProjectChatActivity => ({
  project_id: project, title: project, session_id: `s-${project}`, message_id: `m-${project}`,
  failed: false, unread_failure, archived: false,
});

beforeEach(() => {
  workspaceFlags.current = { multica_v1: true };
  vi.mocked(api.projectChatActivity).mockClear();
  vi.mocked(api.projectChatActivity).mockResolvedValue([row("reply", false), row("both", true)]);
});

function show(mark: React.ReactNode) {
  return renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <ProjectActivityProvider>{mark}</ProjectActivityProvider>
    </QueryClientProvider>,
  );
}

it.each([
  ["reply", "New reply from lead", "unread"],
  ["both", "Lead run failed", "failed"],
  [undefined, "Lead run failed", "failed"],
])("marks %s with a single labelled dot", async (projectId, label, state) => {
  show(<ProjectReplyMark projectId={projectId} />);
  const mark = await screen.findByRole("img", { name: label });
  expect(mark).toHaveAttribute("title", label);
  expect(mark).toHaveAttribute("data-project-reply", state);
  expect(screen.getAllByRole("img")).toHaveLength(1);
  expect(mark.querySelector("svg")).toBeNull();
});

it("only reads the matching reply after returning to chat and seeing the message", async () => {
  const observe = vi.fn();
  let intersect!: (height: number) => void;
  vi.stubGlobal("IntersectionObserver", class {
    observe = observe;
    disconnect = vi.fn();
    constructor(callback: IntersectionObserverCallback) {
      intersect = (height) => callback(
        [{ isIntersecting: height > 0, intersectionRect: { height } } as IntersectionObserverEntry],
        this as unknown as IntersectionObserver,
      );
    }
  });
  vi.mocked(api.readProjectReply).mockResolvedValue(undefined);
  function Pane() {
    const [visible, setVisible] = useState(false);
    const ref = useReadProjectReply("ws", "s-reply", visible);
    return (
      <section ref={ref}>
        <button onClick={() => setVisible(true)}><ProjectReplyMark projectId="reply" /></button>
        <div data-chat-message="m-reply">Reply</div>
      </section>
    );
  }
  try {
    show(<Pane />);
    await screen.findByRole("img", { name: "New reply from lead" });
    expect(observe).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button"));
    await waitFor(() => expect(observe).toHaveBeenCalledWith(screen.getByText("Reply")));
    intersect(0);
    expect(api.readProjectReply).not.toHaveBeenCalled();
    intersect(12);
    expect(api.readProjectReply).toHaveBeenCalledWith("ws", "s-reply", "m-reply");
  } finally {
    vi.unstubAllGlobals();
  }
});

it("enables project activity dots in the classic layout and stays idle on a server without the workbench", async () => {
  workspaceFlags.current = { new_project: true, multica_v1: false };
  const view = show(<ProjectReplyMark projectId="reply" />);
  expect(await screen.findByRole("img", { name: "New reply from lead" })).toBeInTheDocument();
  expect(api.projectChatActivity).toHaveBeenCalledTimes(1);
  view.unmount();

  vi.mocked(api.projectChatActivity).mockClear();
  workspaceFlags.current = { new_project: false, multica_v1: false };
  show(<ProjectReplyMark projectId="reply" />);
  expect(api.projectChatActivity).not.toHaveBeenCalled();
  expect(screen.queryByRole("img")).toBeNull();
});
