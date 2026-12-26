import { useEffect } from "react";
import { render, screen } from "@testing-library/react";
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

function Harness({ rail }: { rail: React.ReactNode }) {
  const controller = useChatTopicsRail({ openOnMount: false });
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
});
