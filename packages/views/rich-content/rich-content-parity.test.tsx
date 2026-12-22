/**
 * Five-surface RichContent parity (MUL-4922).
 *
 * The acceptance naiyuan set: ONE completed Markdown fixture must produce the
 * SAME semantic blocks in Chat (user message, live assistant, persisted
 * assistant), an Issue description and a Comment. Density/CSS may differ;
 * capability may not. A Mermaid fence must be a diagram in all five, not a code
 * block in some of them.
 *
 * The surfaces are exercised through their real entry points — ReadonlyContent
 * for Issue/Comment and ChatMessageList for the three Chat rows — so a
 * regression that reintroduces a Chat-only renderer fails here.
 */
import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactElement } from "react";

const { resolveIssueIdentifierMock, mermaidRenderMock } = vi.hoisted(() => ({
  resolveIssueIdentifierMock: vi.fn(),
  mermaidRenderMock: vi.fn(),
}));

vi.mock("../issues/hooks", () => ({
  useResolveIssueIdentifier: (identifier: string) =>
    resolveIssueIdentifierMock(identifier),
}));

vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  const chat = (await import("../locales/en/chat.json")).default;
  const agents = (await import("../locales/en/agents.json")).default;
  return {
    useT: (ns?: string) => ({
      t: (
        select: (bundle: Record<string, unknown>) => string,
        opts?: { count?: number },
      ) => {
        const bundle = ns === "chat" ? chat : ns === "agents" ? agents : editor;
        const resolved = select(bundle as Record<string, unknown>);
        if (resolved !== undefined) return resolved;
        if (opts?.count != null) return `${opts.count} steps`;
        return "";
      },
    }),
    useTimeAgo: () => "just now",
    useLocale: () => "en",
  };
});

vi.mock("@multica/core/api", () => ({
  api: { getAttachmentTextContent: vi.fn() },
  PreviewTooLargeError: class extends Error {},
  PreviewUnsupportedError: class extends Error {},
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/test/issues/${id}`,
    projectDetail: (id: string) => `/test/projects/${id}`,
  }),
  useWorkspaceSlug: () => "test",
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), openInNewTab: vi.fn() }),
  useOptionalNavigation: () => ({ push: vi.fn(), openInNewTab: vi.fn() }),
  resolveClickIntent: () => "push",
  useAppOrigin: () => null,
  AppLink: ({ href, children }: { href: string; children: React.ReactNode }) => (
    <a href={href}>{children}</a>
  ),
}));

vi.mock("../issues/components/issue-mention-card", () => ({
  IssueMentionCard: ({ issueId, fallbackLabel }: { issueId: string; fallbackLabel?: string }) => (
    <span data-testid="issue-mention">{fallbackLabel ?? issueId}</span>
  ),
}));

vi.mock("../projects/components/project-chip", () => ({
  ProjectChip: ({ projectId }: { projectId: string }) => (
    <span data-testid="project-chip">{projectId}</span>
  ),
}));

vi.mock("../editor/link-hover-card", () => ({
  useLinkHover: () => ({}),
  LinkHoverCard: () => null,
}));

vi.mock("mermaid", () => ({
  default: {
    initialize: vi.fn(),
    render: mermaidRenderMock,
  },
}));

// react-virtuoso does not virtualize under jsdom's zero-height viewport, so
// render every row directly. computeItemKey is still exercised: it is what
// gives the live row and the persisted row one identity.
vi.mock("react-virtuoso", () => ({
  Virtuoso: ({
    data,
    itemContent,
    computeItemKey,
    components,
    context,
  }: {
    data: unknown[];
    itemContent: (i: number, item: unknown) => ReactElement;
    computeItemKey: (i: number, item: unknown) => string;
    components?: { Footer?: (p: { context?: unknown }) => ReactElement | null };
    context?: unknown;
  }) => {
    const Footer = components?.Footer;
    return (
      <div>
        {data.map((item, i) => (
          <div key={computeItemKey(i, item)} data-row-key={computeItemKey(i, item)}>
            {itemContent(i, item)}
          </div>
        ))}
        {Footer ? <Footer context={context} /> : null}
      </div>
    );
  },
}));

Object.defineProperty(HTMLCanvasElement.prototype, "getContext", {
  value: () => ({
    fillStyle: "#000",
    fillRect: vi.fn(),
    getImageData: () => ({ data: new Uint8ClampedArray([12, 34, 56, 255]) }),
  }),
});

import { ReadonlyContent } from "../editor/readonly-content";
import { ChatMessageList } from "../chat/components/chat-message-list";
import { taskMessagesOptions } from "@multica/core/chat/queries";

// naiyuan's fixture, corrected to a single closed fence.
const MERMAID_FIXTURE = [
  "```mermaid",
  "flowchart LR",
  '    HTML["HTML"] --> WEB["网页"]',
  '    CSS["CSS"] --> WEB',
  "```",
].join("\n");

const TASK_ID = "11111111-1111-4111-8111-111111111111";

function makeClient(): QueryClient {
  return new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  });
}

function withClient(ui: ReactElement, client: QueryClient) {
  return <QueryClientProvider client={client}>{ui}</QueryClientProvider>;
}

/** A persisted assistant chat_message carrying `content`. */
function assistantMessage(content: string) {
  return {
    id: "msg-assistant-1",
    role: "assistant" as const,
    content,
    task_id: TASK_ID,
    attachments: [],
    elapsed_ms: 1200,
  };
}

function userMessage(content: string) {
  return {
    id: "msg-user-1",
    role: "user" as const,
    content,
    task_id: null,
    attachments: [],
  };
}

/** Seed the task-messages cache the way useRealtimeSync does during a run. */
function seedTimeline(client: QueryClient, text: string) {
  client.setQueryData(taskMessagesOptions(TASK_ID).queryKey, [
    {
      task_id: TASK_ID,
      issue_id: null,
      seq: 1,
      type: "text",
      content: text,
    },
  ] as never);
}

beforeEach(() => {
  vi.clearAllMocks();
  mermaidRenderMock.mockResolvedValue({
    svg: '<svg viewBox="0 0 123 45"><g><text>diagram</text></g></svg>',
  });
  resolveIssueIdentifierMock.mockReturnValue(null);
});

/**
 * The Mermaid leaf's own container — NOT a bare `svg` query, which also matches
 * the icons in code-block chrome.
 */
const mermaidLeaf = (container: HTMLElement): Element | null =>
  container.querySelector(".mermaid-diagram");

/** Every surface must expose the diagram through the same Mermaid leaf. */
async function expectMermaidRendered(container: HTMLElement) {
  await waitFor(() => {
    expect(mermaidLeaf(container)).not.toBeNull();
  });
  // Rendered, not still loading: the diagram's sandboxed frame carries the SVG.
  await waitFor(() => {
    const frame = mermaidLeaf(container)?.querySelector<HTMLIFrameElement>(".mermaid-diagram-frame");
    expect(frame?.srcdoc).toContain("<svg");
  });
  // Not a plain code block: the fence was upgraded.
  expect(container.querySelector("code.hljs")).toBeNull();
}

describe("Mermaid parity across the five surfaces", () => {
  it("renders a diagram in an Issue description", async () => {
    const { container } = render(<ReadonlyContent content={MERMAID_FIXTURE} />);
    await expectMermaidRendered(container);
  });

  it("renders a diagram in a Comment", async () => {
    // Comment and Issue description share ReadonlyContent; asserting both keeps
    // the acceptance list honest about what was actually exercised.
    const { container } = render(
      <ReadonlyContent content={MERMAID_FIXTURE} attachments={[]} />,
    );
    await expectMermaidRendered(container);
  });

  it("renders a diagram in a Chat user message", async () => {
    const client = makeClient();
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[userMessage(MERMAID_FIXTURE)] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    );
    await expectMermaidRendered(container);
  });

  it("renders a diagram in a persisted Chat assistant message", async () => {
    const client = makeClient();
    seedTimeline(client, MERMAID_FIXTURE);
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[assistantMessage(MERMAID_FIXTURE)] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    );
    await expectMermaidRendered(container);
  });

  it("renders a diagram in a live (streaming) Chat assistant row", async () => {
    const client = makeClient();
    seedTimeline(client, MERMAID_FIXTURE);
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );
    await expectMermaidRendered(container);
  });
});

describe("streaming fence gate in Chat", () => {
  it("renders a quiet generating DynamicBlock instead of leaking raw Mermaid code while open", async () => {
    const client = makeClient();
    // Same content, closing fence not yet streamed.
    seedTimeline(client, '```mermaid title="Flow"\nflowchart LR\n  A --> B\n');
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );

    // Generating frame shows title + status; raw DSL is NOT dumped onto screen.
    await waitFor(() => {
      const frame = container.querySelector('[data-dynamic-block="mermaid"]');
      expect(frame).not.toBeNull();
      expect(frame?.hasAttribute("data-dynamic-block-generating")).toBe(true);
    });
    expect(screen.getByText("Flow")).toBeInTheDocument();
    expect(
      container.querySelector('[data-dynamic-block="mermaid"]')?.textContent,
    ).toContain("Generating Mermaid diagram...");
    expect(container.textContent).not.toContain("flowchart LR");
    expect(mermaidRenderMock).not.toHaveBeenCalled();
    expect(mermaidLeaf(container)).toBeNull();

    // Users who want to inspect live code can opt in via the Source button.
    fireEvent.click(screen.getByRole("button", { name: "Source" }));
    await waitFor(() => {
      expect(container.textContent).toContain("flowchart LR");
    });
  });

  it("renders a quiet generating DynamicBlock for open HTML fences without creating an iframe", async () => {
    const client = makeClient();
    seedTimeline(client, '```html title="Weekly p95"\n<div><h1>Secret draft</h1>');
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );

    await waitFor(() => {
      const frame = container.querySelector('[data-dynamic-block="html"]');
      expect(frame).not.toBeNull();
      expect(frame?.hasAttribute("data-dynamic-block-generating")).toBe(true);
    });
    expect(screen.getByText("Weekly p95")).toBeInTheDocument();
    expect(
      container.querySelector('[data-dynamic-block="html"]')?.textContent,
    ).toContain("Generating HTML preview...");
    expect(container.textContent).not.toContain("Secret draft");
    expect(container.querySelector("iframe")).toBeNull();
  });

  it("holds back incomplete trailing fence openers without blocking ordinary or nested code blocks", async () => {
    const client = makeClient();
    seedTimeline(client, 'Intro paragraph.\n\n```html title="Weekly');
    const { container, rerender } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );

    expect(container.textContent).toContain("Intro paragraph.");
    expect(container.textContent).not.toContain("```html");
    expect(container.querySelector("pre")).toBeNull();
    expect(container.querySelector("[data-dynamic-block]")).toBeNull();

    // Ordinary code streams immediately.
    seedTimeline(client, "```ts\nconst x = 1;");
    rerender(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => {
      expect(container.querySelector("code.hljs")).not.toBeNull();
    });
    expect(container.querySelector("[data-dynamic-block]")).toBeNull();

    // Nested ```html inside ````md stays an ordinary markdown code block.
    seedTimeline(client, "````md\n```html\n<b>example</b>\n");
    rerender(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => {
      expect(container.textContent).toContain("<b>example</b>");
    });
    expect(container.querySelector("[data-dynamic-block]")).toBeNull();
  });

  it("upgrades the same DynamicBlock frame in place once the closing fence arrives", async () => {
    const client = makeClient();
    seedTimeline(client, "```mermaid\nflowchart LR\n  A --> B\n");
    const { container, rerender } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => {
      expect(container.querySelector("[data-dynamic-block-generating]")).not.toBeNull();
    });
    const generatingFrame = container.querySelector('[data-dynamic-block="mermaid"]');
    expect(mermaidRenderMock).not.toHaveBeenCalled();

    // Closing fence streams in.
    seedTimeline(client, "```mermaid\nflowchart LR\n  A --> B\n```");
    rerender(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );

    await waitFor(() => {
      expect(mermaidLeaf(container)).not.toBeNull();
    });
    // Same DynamicBlock frame instance upgraded in place.
    expect(container.querySelector('[data-dynamic-block="mermaid"]')).toBe(generatingFrame);
    expect(generatingFrame?.hasAttribute("data-dynamic-block-generating")).toBe(false);
  });

  it("renders a closed earlier block while a later block in the same message is still generating", async () => {
    const client = makeClient();
    seedTimeline(
      client,
      [
        '```mermaid title="Diagram 1"',
        "flowchart LR",
        "  A --> B",
        "```",
        "",
        "Now building chart:",
        "",
        '```html title="Chart 2"',
        "<div>raw html body",
      ].join("\n"),
    );
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );

    await waitFor(() => {
      expect(mermaidLeaf(container)).not.toBeNull();
    });
    const htmlFrame = container.querySelector('[data-dynamic-block="html"]');
    expect(htmlFrame).not.toBeNull();
    expect(htmlFrame?.hasAttribute("data-dynamic-block-generating")).toBe(true);
    expect(container.textContent).toContain("Now building chart:");
    expect(container.textContent).not.toContain("raw html body");
    expect(htmlFrame?.querySelector("iframe")).toBeNull();
  });

  it("keeps a settled-but-unclosed fence as source", async () => {
    // Task finished/stopped, fence still malformed: completion must exit
    // generating state immediately and fall back to source.
    const client = makeClient();
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[assistantMessage("```mermaid\nflowchart LR\n  A --> B\n")] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => {
      expect(container.querySelector("code")).not.toBeNull();
    });
    expect(container.querySelector("[data-dynamic-block-generating]")).toBeNull();
    expect(mermaidRenderMock).not.toHaveBeenCalled();
  });

  it("does not leave an unclosed fence in earlier preface text stuck generating while a later tool runs", async () => {
    const client = makeClient();
    client.setQueryData(taskMessagesOptions(TASK_ID).queryKey, [
      {
        task_id: TASK_ID,
        issue_id: null,
        seq: 1,
        type: "text",
        content: "```html\n<div>truncated before tool",
      },
      {
        task_id: TASK_ID,
        issue_id: null,
        seq: 2,
        type: "tool_use",
        tool: "Bash",
        input: { command: "ls" },
      },
    ] as never);

    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );

    await waitFor(() => {
      expect(container.querySelector("code")).not.toBeNull();
    });
    expect(container.querySelector("[data-dynamic-block-generating]")).toBeNull();
  });

  it("renders an empty body (not literal undefined) when Source is opened right after the opener line", async () => {
    const client = makeClient();
    seedTimeline(client, '```html title="Chart"\n');
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );

    await waitFor(() => {
      expect(container.querySelector('[data-dynamic-block="html"][data-dynamic-block-generating]')).not.toBeNull();
    });
    fireEvent.click(screen.getByRole("button", { name: "Source" }));
    await waitFor(() => {
      expect(container.querySelector("pre")).not.toBeNull();
    });
    expect(container.textContent).not.toContain("undefined");
  });

  it("treats hyphenated html-template as ordinary code, rejects ``~ closers, and closes fences inside blockquotes and nested lists", async () => {
    const client = makeClient();
    // 1. Hyphenated language must stay ordinary code (not html dynamic block).
    seedTimeline(client, "```html-template\n<div>{{name}}</div>\n```");
    const { container, rerender } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => expect(container.querySelector("code.hljs")).not.toBeNull());
    expect(container.querySelector("[data-dynamic-block]")).toBeNull();
    expect(container.querySelector("iframe")).toBeNull();

    // 2. Two backticks + tilde (``~) must NOT close an HTML block early.
    seedTimeline(client, "```html\n<b>draft</b>\n``~");
    rerender(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => {
      expect(container.querySelector('[data-dynamic-block="html"][data-dynamic-block-generating]')).not.toBeNull();
    });
    expect(container.querySelector("iframe")).toBeNull();

    // 3. Valid closed fences inside blockquotes and nested lists must render previews, not stay generating.
    seedTimeline(
      client,
      [
        "> ```html",
        "> <b>quoted</b>",
        "> ```",
        "",
        "- outer",
        "  - inner",
        "",
        "    ```html",
        "    <b>listed</b>",
        "    ```",
      ].join("\n"),
    );
    rerender(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => {
      expect(container.querySelectorAll("iframe").length).toBe(2);
    });
    expect(container.querySelector("[data-dynamic-block-generating]")).toBeNull();
  });

  it("preserves an unclosed streaming block as copyable source when stopped (persisted Stopped. row)", async () => {
    const client = makeClient();
    const partial = 'Intro line:\n\n```html title="Draft"\n<div>partial html content';
    seedTimeline(client, partial);

    // Simulate reload / persisted cancel: server wrote assistant content "Stopped."
    // while task_message retains the streamed draft.
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[assistantMessage("Stopped.")] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    );

    await waitFor(() => {
      expect(container.querySelector("code.hljs")).not.toBeNull();
    });
    expect(container.querySelector("[data-dynamic-block-generating]")).toBeNull();
    expect(container.textContent).toContain("partial html content");
    expect(container.textContent).toContain("Stopped.");
    expect(screen.getByRole("button", { name: "Copy code" })).toBeInTheDocument();
  });

  it("does not duplicate Stopped. or leak progress narration when a completed reply ends with Stopped.", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText },
      configurable: true,
    });
    const client = makeClient();
    client.setQueryData(taskMessagesOptions(TASK_ID).queryKey, [
      {
        task_id: TASK_ID,
        issue_id: null,
        seq: 1,
        type: "text",
        content: "Stopping the preview server.",
      },
      {
        task_id: TASK_ID,
        issue_id: null,
        seq: 2,
        type: "text",
        content: "Stopped.",
      },
    ] as never);
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[assistantMessage("Stopped.")] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => {
      expect(screen.getAllByText("Stopped.")).toHaveLength(1);
    });
    expect(container.textContent).not.toContain("Stopping the preview server.");
    expect(container.querySelector("code")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    await waitFor(() => {
      expect(writeText).toHaveBeenCalledWith("Stopped.");
    });
  });

  it("buffers partial first-line fence openers inside blockquotes and lists without flashing raw markers", async () => {
    const client = makeClient();
    for (const prefix of ["> ", "- "]) {
      for (const partial of ["`", "``", "```", "```ht", '```html title="Half']) {
        seedTimeline(client, `${prefix}${partial}`);
        const view = render(
          withClient(
            <ChatMessageList
              messages={[]}
              pendingTask={{ task_id: TASK_ID, status: "running" } as never}
              availability={undefined}
            />,
            client,
          ),
        );
        expect(view.container.querySelector("pre")).toBeNull();
        expect(view.container.querySelector("code")).toBeNull();
        expect(view.container.querySelector("[data-dynamic-block]")).toBeNull();
        expect(view.container.textContent).not.toContain("`");
        expect(view.container.textContent).not.toContain("Half");
        view.unmount();
      }
    }
  });

  it("holds the generating height while Mermaid renders after closing instead of jumping to 280px", async () => {
    let resolveMermaid!: (value: { svg: string }) => void;
    mermaidRenderMock.mockImplementation(
      () => new Promise<{ svg: string }>((resolve) => { resolveMermaid = resolve; }),
    );
    const client = makeClient();
    seedTimeline(client, "```mermaid\nflowchart LR\n  A --> B\n");
    const { container, rerender } = render(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );
    await waitFor(() => {
      expect(container.querySelector("[data-dynamic-block-generating]")).not.toBeNull();
    });

    // Closing fence arrives while Mermaid render is still pending.
    seedTimeline(client, "```mermaid\nflowchart LR\n  A --> B\n```");
    rerender(
      withClient(
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" } as never}
          availability={undefined}
        />,
        client,
      ),
    );

    await waitFor(() => {
      const diagram = container.querySelector<HTMLElement>(".mermaid-diagram");
      expect(diagram).not.toBeNull();
      // Must hold the generating body height (156px), NOT jump to 280px.
      expect(diagram?.style.minHeight).toBe("156px");
    });

    resolveMermaid({ svg: '<svg viewBox="0 0 120 40"><g><text>done</text></g></svg>' });
    await waitFor(() => {
      const frame = mermaidLeaf(container)?.querySelector<HTMLIFrameElement>(".mermaid-diagram-frame");
      expect(frame?.srcdoc).toContain("<svg");
    });
  });
});

describe("live → persisted row identity", () => {
  // Howard's contract #1: the handoff must be an in-place data swap, not a
  // remount, or every completed task rebuilds its diagrams and the scroll
  // position jumps.
  it("keeps one row key across the handoff and does not re-run Mermaid", async () => {
    const client = makeClient();
    seedTimeline(client, MERMAID_FIXTURE);

    const live = (
      <ChatMessageList
        messages={[]}
        pendingTask={{ task_id: TASK_ID, status: "running" } as never}
        availability={undefined}
      />
    );
    const { container, rerender } = render(withClient(live, client));

    await waitFor(() => expect(mermaidLeaf(container)).not.toBeNull());
    const liveKey = container.querySelector("[data-row-key]")?.getAttribute("data-row-key");
    const rendersWhileLive = mermaidRenderMock.mock.calls.length;
    expect(liveKey).toBe(`task:${TASK_ID}`);

    // The assistant message persists; the pending task clears.
    rerender(
      withClient(
        <ChatMessageList
          messages={[assistantMessage(MERMAID_FIXTURE)] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    );

    await waitFor(() => {
      expect(screen.getByText(/Replied in/i)).toBeInTheDocument();
    });

    // Same key => React reconciled the row instead of remounting it.
    const persistedKey = container
      .querySelector("[data-row-key]")
      ?.getAttribute("data-row-key");
    expect(persistedKey).toBe(liveKey);

    // And the diagram was not re-rendered by the handoff.
    expect(mermaidRenderMock.mock.calls.length).toBe(rendersWhileLive);
    expect(mermaidLeaf(container)).not.toBeNull();
  });

  it("gives a persisted assistant message a task-scoped row key", () => {
    const client = makeClient();
    const { container } = render(
      withClient(
        <ChatMessageList
          messages={[assistantMessage("hi")] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    );
    expect(container.querySelector("[data-row-key]")?.getAttribute("data-row-key")).toBe(
      `task:${TASK_ID}`,
    );
  });
});

describe("semantic parity beyond Mermaid", () => {
  const FIXTURE = [
    "A [link](https://example.com) and a mention [MUL-7](mention://issue/MUL-7).",
    "",
    "```html",
    "<b>preview</b>",
    "```",
    "",
    "```ts",
    "const a = 1;",
    "```",
    "",
    "<mark>highlighted</mark>",
  ].join("\n");

  function renderReadonly() {
    return render(<ReadonlyContent content={FIXTURE} />).container;
  }

  function renderChatUser() {
    const client = makeClient();
    return render(
      withClient(
        <ChatMessageList
          messages={[userMessage(FIXTURE)] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    ).container;
  }

  it("produces the same block set in Issue/Comment and Chat", async () => {
    resolveIssueIdentifierMock.mockImplementation((id: string) =>
      id === "MUL-7" ? { id: "issue-7", identifier: "MUL-7" } : null,
    );

    const readonly = renderReadonly();
    const chat = renderChatUser();

    for (const container of [readonly, chat]) {
      // HTML fence -> sandboxed preview iframe (not a code block)
      await waitFor(() => {
        expect(container.querySelector("iframe")).not.toBeNull();
      });
      expect(container.querySelector("iframe")?.getAttribute("sandbox")).toBe(
        "allow-scripts",
      );
      // Ordinary language -> lowlight static code
      expect(container.querySelector("code.hljs")).not.toBeNull();
      // Mention chip
      expect(within(container).getByTestId("issue-mention")).toBeInTheDocument();
      // Highlight
      expect(container.querySelector("mark")?.textContent).toBe("highlighted");
      // Plain link
      expect(container.querySelector('a[href="https://example.com"]')).not.toBeNull();
    }
  });

  it("does not dispatch htmlbars / mermaidx to rich blocks on either surface", async () => {
    const near = "```htmlbars\n<b>x</b>\n```\n\n```mermaidx\ngraph TD\n```";
    const readonly = render(<ReadonlyContent content={near} />).container;
    const client = makeClient();
    const chat = render(
      withClient(
        <ChatMessageList
          messages={[userMessage(near)] as never}
          pendingTask={null}
          availability={undefined}
        />,
        client,
      ),
    ).container;

    for (const container of [readonly, chat]) {
      expect(container.querySelector("iframe")).toBeNull();
      expect(container.querySelectorAll("code.hljs").length).toBe(2);
    }
    expect(mermaidRenderMock).not.toHaveBeenCalled();
  });
});
