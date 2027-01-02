import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import enChat from "../../locales/en/chat.json";
import enAgents from "../../locales/en/agents.json";
import { ChatThinkingStream } from "./chat-thinking-stream";
import { resetChatViewMemory } from "./chat-view-memory";
import { useModalStore } from "@multica/core/modals";
import { signInForTest } from "../../test/session";

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Ana" }),
}));

const RESOURCES = { en: { chat: enChat, agents: enAgents } };

function wrap(node: React.ReactNode) {
  return (
    <TooltipProvider>
      <I18nProvider locale="en" resources={RESOURCES}>
        {node}
      </I18nProvider>
    </TooltipProvider>
  );
}

describe("ChatThinkingStream", () => {
  it("renders pre-stream pending stages in the unified header without an empty disclosure", () => {
    const { rerender } = render(
      wrap(
        <ChatThinkingStream
          foldKey="task-pre-1"
          items={[]}
          pendingTask={{ task_id: "task-pre-1", status: "queued" }}
          availability="online"
          isStreaming
          isActivePhase
        />,
      ),
    );

    expect(screen.getByText("Queued")).toBeInTheDocument();
    expect(document.querySelector('[data-slot="thinking-pixel-mark"]')).not.toBeNull();
    expect(screen.queryByRole("button")).toBeNull();

    rerender(
      wrap(
        <ChatThinkingStream
          foldKey="task-pre-1"
          items={[]}
          pendingTask={{
            task_id: "task-pre-1",
            status: "waiting_local_directory",
            wait_reason: "multica (MUL-42)",
          }}
          availability="online"
          isStreaming
          isActivePhase
        />,
      ),
    );

    expect(screen.getByText("Waiting for multica (MUL-42)")).toBeInTheDocument();
  });

  it("waits for two-step verification with a way to give it", () => {
    signInForTest({ userId: "user-1" });
    const stream = (person: string) =>
      wrap(
        <ChatThinkingStream
          foldKey="task-held-1"
          items={[]}
          pendingTask={{ task_id: "task-held-1", status: "deferred", needs_verification_from: person }}
          availability="online"
          isStreaming
          isActivePhase
        />,
      );
    const { rerender } = render(stream("user-1"));
    expect(screen.getByText("Waiting for two-step verification")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Verify" }));
    expect(useModalStore.getState()).toMatchObject({ modal: "held-runs", data: { taskIds: ["task-held-1"] } });

    rerender(stream("user-2"));
    expect(screen.getByText("Waiting for Ana to verify")).toBeInTheDocument();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("expands +N more source chips inline and supports silent click-to-inspect details", () => {
    resetChatViewMemory();
    const results = [
      { title: "Stripe Webhooks", url: "https://stripe.com/docs/webhooks" },
      { title: "GitHub Redeliveries", url: "https://docs.github.com/en/webhooks" },
      { title: "Svix Retries", url: "https://svix.com/docs/retries" },
      { title: "RFC 9110", url: "https://httpwg.org/specs/rfc9110.html" },
      { title: "MDN Fetch", url: "https://developer.mozilla.org/docs/fetch" },
    ];

    render(
      wrap(
        <ChatThinkingStream
          sessionId="sess-inspect"
          foldKey="task-inspect-1"
          items={[
            {
              seq: 1,
              type: "tool_use",
              tool: "web_search",
              callId: "w1",
              input: { query: "webhook retries" },
            },
            {
              seq: 2,
              type: "tool_result",
              tool: "web_search",
              callId: "w1",
              output: JSON.stringify({ results }),
            },
            {
              seq: 3,
              type: "tool_use",
              tool: "edit_file",
              callId: "e1",
              input: {
                file_path: "server/webhook.go",
                old_string: "maxRetries = 3",
                new_string: "maxRetries = 5",
              },
            },
            {
              seq: 4,
              type: "tool_result",
              tool: "edit_file",
              callId: "e1",
              output: "updated",
            },
          ]}
          isStreaming={false}
          isActivePhase={false}
          elapsedMs={18000}
        />,
      ),
    );

    // Collapsed by default once settled, displaying Worked for 18s.
    const head = screen.getByRole("button", { name: /Worked for 18s/i });
    expect(head).toHaveAttribute("aria-expanded", "false");

    act(() => {
      fireEvent.click(head);
    });
    expect(head).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Finished thinking")).toBeInTheDocument();

    // First 3 web chips + "+2 more" button.
    expect(screen.getByRole("link", { name: /stripe\.com/i })).toHaveAttribute(
      "href",
      "https://stripe.com/docs/webhooks",
    );
    expect(screen.queryByRole("link", { name: /httpwg\.org/i })).toBeNull();

    const moreBtn = screen.getByRole("button", { name: "+2 more" });
    fireEvent.click(moreBtn);
    expect(screen.getByRole("link", { name: /httpwg\.org/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Show less" })).toBeInTheDocument();

    // Silent click-to-inspect expands the diff surface for the edit step inline.
    const stepsEl = document.querySelector<HTMLElement>('[data-slot="thinking-steps"]')!;
    const editTrigger = within(stepsEl).getByRole("button", {
      name: /Edit server\/webhook\.go/i,
    });
    expect(document.querySelector('[data-slot="thinking-step-detail"]')).toBeNull();
    fireEvent.click(editTrigger);
    const detail = document.querySelector('[data-slot="thinking-step-detail"]');
    expect(detail).not.toBeNull();
    expect(detail).toHaveTextContent("maxRetries = 3");
    expect(detail).toHaveTextContent("maxRetries = 5");
    // Tool-call disclosure runs on the 260ms narrative tier.
    const collapsiblePanel = detail?.closest<HTMLElement>('[data-slot="collapsible-content"]');
    expect(collapsiblePanel?.className).toContain("duration-260");
    expect(collapsiblePanel?.className).toContain("data-ending-style:duration-200");
  });

  it("caps long live runs to the newest 6 steps with a Show earlier steps toggle", () => {
    resetChatViewMemory();
    const items = Array.from({ length: 8 }, (_, idx) => ({
      seq: idx + 1,
      type: "thinking" as const,
      content: `Reasoning step ${idx + 1}`,
    }));

    render(
      wrap(
        <ChatThinkingStream
          foldKey="task-long-live"
          items={items}
          isStreaming
          isActivePhase
        />,
      ),
    );

    expect(screen.queryByText("Reasoning step 1")).toBeNull();
    expect(screen.getByText("Reasoning step 8")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Show 2 earlier steps" }));
    expect(screen.getByText("Reasoning step 1")).toBeInTheDocument();
  });

  it("shows a tool's image and remarks only on one that lost something", () => {
    const text = { type: "text", text: "Read image file" };
    const image = { type: "image", source: { type: "base64", media_type: "image/jpeg", data: "AAAA" } };
    const show = (blocks: unknown[], output_truncated: boolean) =>
      render(
        wrap(
          <ChatThinkingStream
            foldKey={`task-image-${JSON.stringify(blocks).length}-${output_truncated}`}
            items={[
              { seq: 1, type: "tool_use", tool: "read", callId: "c1", input: { path: "a.png" } },
              { seq: 2, type: "tool_result", tool: "read", callId: "c1", output: JSON.stringify(blocks), output_truncated },
            ]}
            isStreaming
            isActivePhase
          />,
        ),
      );
    const open = () => fireEvent.click(screen.getByRole("button", { name: /a\.png/ }));

    const whole = show([image, text], false);
    open();
    expect(screen.getByRole("img", { name: "read" })).toHaveAttribute("src", "data:image/jpeg;base64,AAAA");
    expect(screen.getByText("Read image file")).toBeInTheDocument();
    expect(screen.queryByText(/may be incomplete/i)).toBeNull();
    whole.unmount();

    const partial = show([image, text], true);
    open();
    expect(screen.getByText(/may be incomplete/i)).toBeInTheDocument();
    partial.unmount();

    show([{ type: "image", omitted: true }, text], true);
    open();
    expect(screen.queryByRole("img", { name: "read" })).toBeNull();
    expect(screen.getByText(/image could not be previewed/i)).toBeInTheDocument();
    expect(screen.getByText(/may be incomplete/i)).toBeInTheDocument();
    expect(screen.getByText("Read image file")).toBeInTheDocument();
  });

  it("opens only the clicked file chip cleanly without redundant path JSON", () => {
    resetChatViewMemory();
    render(
      wrap(
        <ChatThinkingStream
          foldKey="task-file-chip"
          items={[
            {
              seq: 1,
              type: "tool_use",
              tool: "Read",
              callId: "r1",
              input: { file_path: "server/a.go" },
            },
            {
              seq: 2,
              type: "tool_result",
              tool: "Read",
              callId: "r1",
              output: "const alpha = 1",
            },
            {
              seq: 3,
              type: "tool_use",
              tool: "Read",
              callId: "r2",
              input: { file_path: "server/b.go" },
            },
            {
              seq: 4,
              type: "tool_result",
              tool: "Read",
              callId: "r2",
              output: "const beta = 2",
            },
          ]}
          isStreaming
          isActivePhase
        />,
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: "b.go" }));
    const detail = document.querySelector('[data-slot="thinking-step-detail"]');
    expect(detail).not.toBeNull();
    expect(detail).toHaveTextContent("const beta = 2");
    expect(detail).not.toHaveTextContent("const alpha = 1");
    expect(detail).not.toHaveTextContent('"file_path"');
  });

  it("renders shell commands on a single monospace line and highlights parallel running steps", () => {
    render(
      wrap(
        <ChatThinkingStream
          foldKey="task-parallel-shell"
          items={[
            {
              seq: 1,
              type: "tool_use",
              tool: "exec_command",
              callId: "c1",
              input: { command: `/bin/zsh -lc 'df -h / "$HOME"'` },
            },
            {
              seq: 2,
              type: "tool_result",
              tool: "exec_command",
              callId: "c1",
              output: "Filesystem Size Used Avail",
            },
            {
              seq: 3,
              type: "tool_use",
              tool: "exec_command",
              callId: "c2",
              input: {
                command: `/bin/zsh -lc 'du -x -k -d 2 "$HOME" 2> >(awk '"'END {print \\"Unreadable\\"}' >&2) | head -90"`,
              },
            },
            {
              seq: 4,
              type: "tool_use",
              tool: "exec_command",
              callId: "c3",
              input: { command: `/bin/zsh -lc "python3 - <<'PY'\nimport os\nprint(1)\nPY"` },
            },
          ]}
          isStreaming
          isActivePhase
        />,
      ),
    );

    const activeRows = document.querySelectorAll('li[data-active="true"]');
    expect(activeRows).toHaveLength(2);
    const codeEls = document.querySelectorAll("ol[data-slot='thinking-steps'] code");
    expect(codeEls).toHaveLength(3);
    expect(codeEls[1]?.textContent).not.toContain("/bin/zsh");
    expect(codeEls[2]?.textContent).toBe("python3 - <<'PY'");
  });

  it("folds finished steps without an exit animation when the answer starts, and animates a manual fold", () => {
    resetChatViewMemory();
    // An animation that never ends keeps an animated panel in the document.
    const style = document.head.appendChild(document.createElement("style"));
    style.textContent = '[data-slot="collapsible-content"] { animation-name: none; transition-duration: 200ms; }';
    const getAnimations = vi.fn(() => [{ finished: new Promise(() => {}) }]);
    Object.defineProperty(Element.prototype, "getAnimations", { configurable: true, value: getAnimations });
    try {
      const view = (isActivePhase: boolean) =>
        wrap(
          <ChatThinkingStream
            foldKey="task-fold"
            items={[
              { seq: 1, type: "tool_use", tool: "read_file", input: { file_path: "a.ts" } },
              { seq: 2, type: "tool_result", tool: "read_file", output: "ok" },
            ]}
            isStreaming
            isActivePhase={isActivePhase}
          />,
        );
      const { rerender } = render(view(true));
      const panel = () => document.querySelector('[data-slot="thinking-steps"]')?.closest('[data-slot="collapsible-content"]');
      expect(panel()).not.toHaveClass("hidden");

      rerender(view(false));
      const trigger = screen.getAllByRole("button").find((el) => el.hasAttribute("aria-expanded"))!;
      expect(trigger).toHaveAttribute("aria-expanded", "false");
      expect(panel() === undefined || panel()!.classList.contains("hidden")).toBe(true);

      fireEvent.click(trigger);
      expect(panel()).not.toHaveClass("hidden");
      fireEvent.click(trigger);
      expect(trigger).toHaveAttribute("aria-expanded", "false");
      expect(panel()).toBeInTheDocument();
      expect(panel()).not.toHaveClass("hidden");
    } finally {
      style.remove();
      delete (Element.prototype as { getAnimations?: unknown }).getAnimations;
    }
  });
});
