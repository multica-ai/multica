import { useEffect } from "react";
import { act, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

vi.mock("@multica/ui/hooks/use-mobile", () => ({ useIsMobile: () => false }));

import { ChatTopicsSplit, useChatTopicsRail } from "./chat-topics-rail";

const mounts = vi.fn();

function Conversation() {
  useEffect(() => {
    mounts();
  }, []);
  return <div>conversation</div>;
}

function Harness({ rail, selection = null }: { rail: React.ReactNode; selection?: string | null }) {
  const controller = useChatTopicsRail({ selection });
  return (
    <ChatTopicsSplit controller={controller} railLabel="Topics" rail={rail}>
      <Conversation />
    </ChatTopicsSplit>
  );
}

describe("ChatTopicsSplit", () => {
  it("keeps the conversation mounted when the rail arrives with the chat's first message", () => {
    const { rerender, container } = render(<Harness rail={null} />);
    expect(container.querySelector("[data-right-sidebar-panel]")).toBeNull();

    rerender(<Harness rail={<div>rail</div>} />);
    expect(container.querySelector("[data-right-sidebar-panel]")).not.toBeNull();
    expect(screen.getByText("rail")).toBeInTheDocument();
    expect(mounts).toHaveBeenCalledTimes(1);
  });

  it("opens on a topic link whose rail and selection arrive together", async () => {
    // The page mounts before the chat's topics are known, then learns both.
    const { rerender } = render(<Harness rail={null} />);
    rerender(<Harness rail={<div>rail</div>} selection="t1" />);
    await act(() => new Promise<void>((done) => requestAnimationFrame(() => done())));
    expect(screen.getByText("rail")).toBeInTheDocument();
    expect(screen.getByText("conversation")).toBeInTheDocument();
  });
});
