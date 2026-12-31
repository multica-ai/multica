import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const h = vi.hoisted(() => ({
  push: vi.fn(),
  requestComposerFocus: vi.fn(),
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (state: unknown) => unknown) =>
    selector({ activeSessionId: null, requestComposerFocus: h.requestComposerFocus }),
}));
vi.mock("@multica/core/chat/mutations", () => ({
  useSetChatSessionArchived: () => ({ mutate: vi.fn() }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ chat: () => "/acme/chat" }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: h.push }),
}));
vi.mock("../../chat/components/chat-thread-list", () => ({
  ChatThreadList: ({
    onSelectSession,
  }: {
    onSelectSession: (session: { id: string; agent_id: string }) => void;
  }) => (
    <button type="button" onClick={() => onSelectSession({ id: "session-7", agent_id: "agent-1" })}>
      open-thread
    </button>
  ),
}));

import { ChatPeek } from "./list-space-peeks";

beforeEach(() => {
  vi.clearAllMocks();
});

describe("ChatPeek", () => {
  it("opens the picked chat in Chat and asks the page to focus its compose box", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, enabled: false } } });
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatPeek />
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "open-thread" }));

    expect(h.requestComposerFocus).toHaveBeenCalledWith("session-7", "page");
    expect(h.push).toHaveBeenCalledWith("/acme/chat?session=session-7");
    expect(h.requestComposerFocus.mock.invocationCallOrder[0]!).toBeLessThan(
      h.push.mock.invocationCallOrder[0]!,
    );
  });
});
