// @vitest-environment jsdom

import { act, cleanup, fireEvent, screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { forwardRef, useImperativeHandle, useState, type ButtonHTMLAttributes, type ReactElement, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import type { RunFileChanges } from "@multica/core/agents/file-changes";
import type { SupportedLocale } from "@multica/core/i18n";
import type { AgentRuntime, AgentTask } from "@multica/core/types/agent";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import { useTranscriptViewStore } from "@multica/core/agents/stores";
import { renderWithI18n } from "../../test/i18n";
import { AgentTranscriptDialog } from "./agent-transcript-dialog";
import type { DeliveredSteer } from "@multica/core/issues/run-steering";
import { issueKeys } from "@multica/core/issues/queries";
import type { TimelineEntry } from "@multica/core/types";
import type { TimelineItem } from "./build-timeline";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace" }));
vi.mock("./use-trace-issue-labels", () => ({
  useTraceIssueLabels: () => (text: string) => text.replaceAll("01a07eca-8e82-775e-be06-e4a97ccfa299", "DEV-17"),
}));

const copyTextMock = vi.hoisted(() => vi.fn().mockResolvedValue(true));
const memberRole = vi.hoisted(() => ({ current: "member" as "owner" | "admin" | "member" }));

const legacyUnavailableFileChanges = vi.hoisted(() => ({
  collectionId: null,
  status: "unavailable",
  reason: "legacy_no_baseline",
  scope: "registered_workdir_roots",
  roots: [],
  files: [],
  filesTotal: 0,
  totalsComplete: false,
  nextCursor: null,
}));

// The reply composer's trigger preview is covered in the issues suite.
const triggerPreview = vi.hoisted(() => ({
  agents: [] as unknown[],
  blocked: [] as unknown[],
  hasAllMembersMention: false,
  isCurrent: true,
}));
vi.mock("../../issues/hooks/use-comment-trigger-preview", () => ({
  useCommentTriggerPreview: () => triggerPreview,
  commentTriggerPreviewSignature: (content: string) => content,
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listRunFileChanges: vi.fn().mockResolvedValue(legacyUnavailableFileChanges),
    getRunFileChangeBody: vi.fn().mockResolvedValue(null),
    getAgent: vi.fn().mockResolvedValue(null),
    listRuntimes: vi.fn().mockResolvedValue([]),
    purgeTaskTranscript: vi.fn(),
    listTimeline: vi.fn().mockResolvedValue([]),
    getTaskUsage: vi.fn().mockResolvedValue([]),
  },
}));

vi.mock("../../editor", async (importOriginal) => {
  const actual = await importOriginal<object>();
  const ContentEditor = forwardRef(function ContentEditor(
    props: { defaultValue?: string; ariaLabel?: string; onUpdate?: (v: string) => void },
    ref,
  ) {
    const [value, setValue] = useState(props.defaultValue ?? "");
    useImperativeHandle(ref, () => ({
      getMarkdown: () => value,
      flushPendingUpdate: () => null,
      insertText: () => true,
      focus: () => {},
    }));
    return (
      <textarea
        aria-label={props.ariaLabel}
        value={value}
        onChange={(event) => {
          setValue(event.target.value);
          props.onUpdate?.(event.target.value);
        }}
      />
    );
  });
  return { ...actual, ContentEditor };
});

vi.mock("@multica/core/permissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/permissions")>()),
  useCurrentMember: () => ({ userId: "user-1", role: memberRole.current, member: null, isLoading: false }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (_type: string, id: string) => (id === "user-1" ? "Ada" : "Unknown"),
    getActorInitials: () => "A",
    getActorAvatarUrl: () => null,
  }),
}));

vi.mock("@multica/ui/lib/clipboard", () => ({
  copyText: copyTextMock,
}));

const virtuosoMock = vi.hoisted(() => ({
  scrollToIndex: vi.fn(),
  snapshot: null as { ranges: unknown[]; scrollTop: number } | null,
  omitIndices: new Set<number>(),
  propsHistory: [] as Array<{
    restoreStateFrom?: unknown;
    initialScrollTop?: number;
    initialTopMostItemIndex?: unknown;
  }>,
  reset() {
    this.scrollToIndex.mockReset();
    this.snapshot = null;
    this.omitIndices.clear();
    this.propsHistory = [];
  },
}));

// Real react-virtuoso renders no data rows under jsdom's zero-height viewport,
// so stub it with a flat render to make rows visible to these tests.
vi.mock("react-virtuoso", () => ({
  Virtuoso: forwardRef(function MockVirtuoso(
    {
      data,
      itemContent,
      computeItemKey,
      restoreStateFrom,
      initialScrollTop,
      initialTopMostItemIndex,
    }: {
      data: TimelineItem[];
      itemContent: (i: number, item: TimelineItem) => ReactNode;
      computeItemKey: (i: number, item: TimelineItem) => number;
      restoreStateFrom?: unknown;
      initialScrollTop?: number;
      initialTopMostItemIndex?: unknown;
    },
    ref,
  ) {
    virtuosoMock.propsHistory.push({
      restoreStateFrom,
      initialScrollTop,
      initialTopMostItemIndex,
    });
    useImperativeHandle(ref, () => ({
      scrollToIndex: virtuosoMock.scrollToIndex,
      scrollTo: vi.fn(),
      getState: (cb: (state: { ranges: unknown[]; scrollTop: number }) => void) => {
        if (virtuosoMock.snapshot) cb(virtuosoMock.snapshot);
      },
    }));
    return (
      <div>
        {data.map((item, i) =>
          virtuosoMock.omitIndices.has(i) ? null : (
            <div key={computeItemKey(i, item)}>{itemContent(i, item)}</div>
          ),
        )}
      </div>
    );
  }),
}));

// The receipt button fetches through React Query and has its own tests
// (context-receipt.test.tsx); this suite renders the dialog without a client.
vi.mock("./context-receipt", () => ({
  ContextReceiptButton: () => null,
}));

vi.mock("../actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));

vi.mock("@multica/ui/components/ui/dialog", async () => {
  const React = await import("react");
  const DialogCtx = React.createContext<{
    onOpenChange?: (
      open: boolean,
      details: { reason: string; cancel: () => void; event: Event },
    ) => void;
  }>({});
  return {
    Dialog: ({
      open,
      onOpenChange,
      children,
    }: {
      open: boolean;
      onOpenChange?: (
        open: boolean,
        details: { reason: string; cancel: () => void; event: Event },
      ) => void;
      children: ReactNode;
    }) =>
      open ? (
        <DialogCtx.Provider value={{ onOpenChange }}>
          <div
            data-slot="dialog-overlay"
            onClick={(e) =>
              onOpenChange?.(false, {
                reason: "outside-press",
                cancel: () => {},
                event: e.nativeEvent,
              })
            }
          />
          {children}
        </DialogCtx.Provider>
      ) : null,
    DialogContent: ({ children }: { children: ReactNode }) => {
      const { onOpenChange } = React.useContext(DialogCtx);
      return (
        <div
          role="dialog"
          onKeyDown={(e) => {
            if (e.key !== "Escape") return;
            let cancelled = false;
            onOpenChange?.(false, {
              reason: "escape-key",
              cancel: () => {
                cancelled = true;
              },
              event: e.nativeEvent,
            });
            if (cancelled) e.preventDefault();
          }}
        >
          {children}
        </div>
      );
    },
    DialogTitle: ({ children }: { children: ReactNode }) => <h2>{children}</h2>,
    SafeAreaLayer: ({ children }: { children: ReactNode }) => <>{children}</>,
  };
});

vi.mock("@multica/ui/components/ui/dropdown-menu", async (importOriginal) => {
  // Menus the dialog does not open here (e.g. the reply composer's) keep the real parts.
  const actual = await importOriginal<object>();
  const React = await import("react");
  const RadioContext = React.createContext<{
    value?: string;
    onValueChange?: (value: string) => void;
  }>({});

  return {
    ...actual,
  DropdownMenu: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DropdownMenuTrigger: ({
    children,
    ...props
  }: ButtonHTMLAttributes<HTMLButtonElement>) => (
    <button type="button" {...props}>
      {children}
    </button>
  ),
  DropdownMenuContent: ({ children }: { children: ReactNode }) => (
    <div>{children}</div>
  ),
  DropdownMenuSeparator: () => <hr />,
  DropdownMenuCheckboxItem: ({
    checked,
    onCheckedChange,
    children,
  }: {
    checked?: boolean;
    onCheckedChange?: (checked: boolean) => void;
    children: ReactNode;
  }) => (
    <button
      type="button"
      role="menuitemcheckbox"
      aria-checked={checked === true}
      onClick={() => onCheckedChange?.(checked !== true)}
    >
      {children}
    </button>
  ),
  DropdownMenuItem: ({
    children,
    onClick,
    className: _className,
  }: ButtonHTMLAttributes<HTMLButtonElement>) => (
    <button type="button" onClick={onClick}>
      {children}
    </button>
  ),
  DropdownMenuRadioGroup: ({
    value,
    onValueChange,
    children,
  }: {
    value?: string;
    onValueChange?: (value: string) => void;
    children: ReactNode;
  }) => (
    <RadioContext.Provider value={{ value, onValueChange }}>{children}</RadioContext.Provider>
  ),
  DropdownMenuRadioItem: ({
    value,
    children,
  }: {
    value: string;
    children: ReactNode;
  }) => {
    const ctx = React.useContext(RadioContext);
    return (
      <button
        type="button"
        role="menuitemradio"
        aria-checked={ctx.value === value}
        onClick={() => ctx.onValueChange?.(value)}
      >
        {children}
      </button>
    );
  },
  };
});

// The transcript body renders agent markdown through RichContent; stub it to
// keep these tests independent of the markdown pipeline.
vi.mock("../../rich-content", () => ({
  RichContent: ({ content, phase }: { content: string; phase?: string }) => (
    <div data-testid="rich-content" data-phase={phase ?? "settled"}>
      {content}
    </div>
  ),
}));

const baseTask: AgentTask = {
  id: "task-1",
  agent_id: "",
  runtime_id: "",
  issue_id: "issue-1",
  status: "completed",
  priority: 0,
  dispatched_at: null,
  started_at: "2026-06-08T08:00:00Z",
  completed_at: "2026-06-08T08:01:00Z",
  result: null,
  error: null,
  created_at: "2026-06-08T08:00:00Z",
};

const liveTask: AgentTask = {
  ...baseTask,
  runtime_id: "runtime-1",
  status: "running",
  completed_at: null,
};

function runtimeFor(provider: string): AgentRuntime {
  return {
    id: "runtime-1",
    workspace_id: "workspace-1",
    daemon_id: "daemon-1",
    name: `${provider} runtime`,
    runtime_mode: "local",
    provider,
    launch_header: "",
    status: "online",
    device_info: "",
    metadata: {},
    owner_id: "owner-1",
    visibility: "private",
    last_seen_at: null,
    created_at: "2026-06-08T08:00:00Z",
    updated_at: "2026-06-08T08:00:00Z",
  };
}

const items: TimelineItem[] = [
  {
    seq: 1,
    type: "text",
    content: "Agent summary\nAgent hidden detail",
  },
  {
    seq: 2,
    type: "thinking",
    content: "Thinking summary\nThinking hidden detail",
  },
  {
    seq: 3,
    type: "tool_use",
    tool: "terminal",
    input: { command: "pnpm test" },
  },
];

function renderWithClient(ui: ReactElement, options: { locale?: SupportedLocale } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } });
  return renderWithI18n(<QueryClientProvider client={client}>{ui}</QueryClientProvider>, options);
}

function renderDialog(
  dialogItems: TimelineItem[] = items,
  options: {
    task?: AgentTask;
    isLive?: boolean;
    locale?: SupportedLocale;
    onOpenChange?: (open: boolean) => void;
    onTranscriptPurged?: () => void;
    steers?: readonly DeliveredSteer[];
  } = {},
) {
  return renderWithClient(
    <AgentTranscriptDialog
      open
      onOpenChange={options.onOpenChange ?? vi.fn()}
      task={options.task ?? baseTask}
      items={dialogItems}
      steers={options.steers ?? []}
      agentName="Codex"
      isLive={options.isLive}
      onTranscriptPurged={options.onTranscriptPurged}
    />,
    { locale: options.locale },
  );
}

beforeEach(() => {
  cleanup();
  copyTextMock.mockClear();
  memberRole.current = "member";
  vi.mocked(api.listRuntimes).mockResolvedValue([]);
  vi.mocked(api.listTimeline).mockResolvedValue([]);
  vi.mocked(api.getTaskUsage).mockReset().mockResolvedValue([]);
  vi.mocked(api.purgeTaskTranscript).mockReset();
  vi.mocked(api.listRunFileChanges).mockResolvedValue(legacyUnavailableFileChanges);
  useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
  useTranscriptViewStore.setState({
    sortDirection: "chronological",
    selectedFilterKeys: [],
  });
});

afterEach(() => {
  cleanup();
  useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
});

// Match a body's raw text: the default matcher collapses newlines.
function codeBlock(text: string) {
  return Array.from(document.querySelectorAll("pre")).find((pre) => pre.textContent === text);
}

describe("AgentTranscriptDialog", () => {
  it.each([
    { type: "thinking", label: "Thinking", icon: ".icon-brain" },
    { type: "error", label: "Error", icon: ".icon-circle-alert" },
  ] as const)("opens inline details with the right label and icon for a $type step", ({ type, label, icon }) => {
    renderDialog([
      { seq: 1, type, content: "Final delivered reply", created_at: baseTask.started_at! },
    ]);

    fireEvent.click(screen.getByRole("button", { name: new RegExp(label) }));

    const details = screen.getByRole("region", { name: label });
    expect(within(details).getByRole("heading", { name: label })).toBeInTheDocument();
    expect(details.querySelector(icon)).not.toBeNull();
    expect(details).toHaveTextContent("Final delivered reply");
  });

  it("shows what was asked in the header and in full inside Run details", async () => {
    const ask = "Merge the three split-out sub-issues back into this PR &amp; ship conditions, history and runaway protection together";
    const expected = "Merge the three split-out sub-issues back into this PR & ship conditions, history and runaway protection together";
    renderDialog(items, { task: { ...baseTask, trigger_comment_id: "comment-1", trigger_summary: ask } });

    expect(screen.getByText(expected)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Run details" }));
    expect(screen.getByText("Trigger")).toBeInTheDocument();
    expect(screen.getAllByText(expected).length).toBeGreaterThanOrEqual(2);
  });

  it.each([
    { locale: "en", label: "Thinking" },
    { locale: "zh-Hans", label: "思考" },
    { locale: "ja", label: "思考" },
    { locale: "ko", label: "사고" },
    { locale: "fr", label: "Réflexion" },
  ] as const)("localizes inline step details in $locale", ({ locale, label }) => {
    renderDialog([
      { seq: 1, type: "thinking", content: "Inspecting the state machine", created_at: baseTask.started_at! },
    ], { locale });

    fireEvent.click(screen.getByRole("button", { name: new RegExp(label) }));

    const details = screen.getByRole("region", { name: label });
    expect(within(details).getByRole("heading", { name: label })).toBeInTheDocument();
    expect(details).toHaveTextContent("Inspecting the state machine");
  });

  it("has no trigger row for a run with no snapshot", () => {
    renderDialog(items, { task: { ...baseTask, trigger_summary: undefined } });
    expect(screen.queryByText("Trigger")).not.toBeInTheDocument();
  });

  it("opens the matching result and duration for parallel same-tool calls", async () => {
    const at = (seconds: number) =>
      new Date(Date.parse(baseTask.started_at!) + seconds * 1000).toISOString();
    renderDialog([
      { seq: 1, type: "tool_use", tool: "Bash", callId: "A", input: { command: "slow-A" }, created_at: at(0) },
      { seq: 2, type: "tool_use", tool: "Bash", callId: "B", input: { command: "fast-B" }, created_at: at(1) },
      { seq: 3, type: "tool_result", tool: "Bash", callId: "B", output: "B finished", created_at: at(3) },
      { seq: 4, type: "tool_result", tool: "Bash", callId: "A", output: "A finished", created_at: at(10) },
    ]);
    const slow = screen.getByRole("button", { name: /^Bash.*slow-A/ });
    const fast = screen.getByRole("button", { name: /^Bash.*fast-B/ });
    expect(slow).toHaveTextContent("10s");
    expect(fast).toHaveTextContent("2.0s");
    fireEvent.click(slow);
    expect(screen.getByText("A finished", { selector: "pre" })).toBeInTheDocument();
    expect(screen.queryByText("B finished", { selector: "pre" })).not.toBeInTheDocument();
    fireEvent.click(fast);
    expect(screen.getByText("B finished", { selector: "pre" })).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.queryByText("A finished", { selector: "pre" })).not.toBeInTheDocument(),
    );
  });

  it("waits for live events from Antigravity", async () => {
    vi.mocked(api.listRuntimes).mockResolvedValue([runtimeFor("antigravity")]);

    renderDialog([], { task: liveTask, isLive: true });

    await screen.findByRole("button", { name: "Run details" });
    expect(screen.getByText("Waiting for events...")).toBeInTheDocument();
  });

  it("keeps waiting for live events from other runtimes", async () => {
    vi.mocked(api.listRuntimes).mockResolvedValue([runtimeFor("hermes")]);

    renderDialog([], { task: liveTask, isLive: true });

    // Runtime detail now lives in the ⓘ popover; its trigger appearing proves
    // the runtime loaded. The non-antigravity live state still waits.
    await screen.findByRole("button", { name: "Run details" });
    expect(screen.getByText("Waiting for events...")).toBeInTheDocument();
  });

  it("shows live Antigravity tool events", async () => {
    vi.mocked(api.listRuntimes).mockResolvedValue([runtimeFor("antigravity")]);

    renderDialog([
      { seq: 1, type: "tool_use", tool: "run_command", input: { CommandLine: "echo hello" } },
      { seq: 2, type: "tool_result", tool: "run_command", output: "hello" },
    ], { task: liveTask, isLive: true });

    await screen.findByRole("button", { name: "Run details" });
    expect(screen.queryByText("Waiting for events...")).not.toBeInTheDocument();
    expect(screen.getAllByText(/run_command/).length).toBeGreaterThan(0);
  });

  it("preserves selected filters across dialog remounts unconditionally", () => {
    const first = renderDialog();

    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "Thinking" }));

    expect(screen.queryByTestId("rich-content")).not.toBeInTheDocument();
    expect(screen.getByText(/Thinking summary/)).toBeInTheDocument();
    expect(useTranscriptViewStore.getState().selectedFilterKeys).toEqual(["thinking"]);

    first.unmount();
    renderDialog();

    expect(screen.queryByTestId("rich-content")).not.toBeInTheDocument();
    expect(screen.getByText(/Thinking summary/)).toBeInTheDocument();
  });

  it("ignores stale persisted filter keys that are not available in the current transcript", () => {
    useTranscriptViewStore.setState({
      selectedFilterKeys: ["thinking"],
    });

    renderDialog([
      {
        seq: 1,
        type: "text",
        content: "Only agent summary\nOnly agent hidden detail",
      },
    ]);

    expect(screen.getByTestId("rich-content")).toHaveTextContent("Only agent summary");
    expect(screen.queryByText("No execution data recorded.")).not.toBeInTheDocument();
  });

  it("reads agent prose in place and keeps tool detail one click away", () => {
    renderDialog();

    // The report is the narrative and renders whole; a tool call is a line
    // whose body waits in the inspector. This inversion is the redesign.
    expect(screen.getByTestId("rich-content")).toHaveTextContent("Agent hidden detail");
    expect(codeBlock("pnpm test")).toBeUndefined();

    fireEvent.click(screen.getByRole("button", { name: /pnpm test/ }));

    expect(codeBlock("pnpm test")).toBeDefined();
  });

  it("shows a command line by line with its other arguments as JSON below", () => {
    renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "Bash",
        input: { command: "pnpm test\npnpm lint", description: "Run checks" },
      },
    ]);

    fireEvent.click(screen.getByRole("button", { name: /^Bash/ }));

    expect(codeBlock("pnpm test\npnpm lint")).toHaveClass("text-foreground");
    expect(screen.queryByText(/"command":/)).not.toBeInTheDocument();
    expect(screen.getByText(/"description": "Run checks"/, { selector: "pre" })).toBeInTheDocument();
  });

  // Regression, #7125: a run of short prose steps under a long agent name put
  // the same semibold name above every one-line body, so the row's heaviest
  // element was the one value that never changes. Identity belongs to the run,
  // and the header already carries it.
  it("states the agent once in the header, not on every prose row", () => {
    renderWithClient(
      <AgentTranscriptDialog
        open
        onOpenChange={vi.fn()}
        task={{ ...baseTask, agent_id: "agent-1" }}
        items={[
          { seq: 1, type: "text", content: "Cleanup done. Starting tests:" },
          { seq: 2, type: "text", content: "Now adding the Feishu row:" },
          { seq: 3, type: "text", content: "Now the version bump:" },
        ]}
        agentName="【Chores|Opus5】Multica Helper"
      />,
    );

    expect(screen.getAllByTestId("rich-content")).toHaveLength(3);
    expect(screen.getAllByText("【Chores|Opus5】Multica Helper")).toHaveLength(1);
    expect(screen.getAllByTestId("actor-avatar")).toHaveLength(1);
  });

  // A facet is only readable if you can see what it selects. Tool facets always
  // could — their rows print the tool name — but prose rows carried no kind
  // mark at all, so "Agent" in the menu pointed at nothing.
  it("anchors each filter facet to the glyph its rows carry", () => {
    renderDialog([
      { seq: 1, type: "text", content: "Committing now:" },
      { seq: 2, type: "tool_use", tool: "Bash", input: { command: "git commit" } },
    ]);

    const agentFacet = screen.getByRole("menuitemcheckbox", { name: "Agent" });
    expect(agentFacet.querySelector(".icon-bot")).not.toBeNull();

    const proseRow = screen.getByTestId("rich-content").closest(".group");
    expect(proseRow?.querySelector(".icon-bot")).not.toBeNull();
  });

  it("reads a runtime notice in place without crediting it to the agent", () => {
    renderDialog([
      { seq: 1, type: "notice", content: "Warning: MCP server docs failed to start." },
      { seq: 2, type: "text", content: "On it." },
    ]);

    const [notice, prose] = screen.getAllByTestId("rich-content").map((el) => el.closest(".group")!);
    expect(notice).toHaveTextContent("Warning: MCP server docs failed to start.");
    expect(notice).toHaveTextContent("Notice");
    expect(notice!.querySelector(".icon-bot")).toBeNull();
    expect(prose!.querySelector(".icon-bot")).not.toBeNull();
    expect(screen.getByRole("menuitemcheckbox", { name: "Notice" })).toBeInTheDocument();
  });

  it("names a tool facet the way its rows do, keeping the prefix in the key", () => {
    renderDialog([{ seq: 1, type: "tool_use", tool: "Bash", input: { command: "ls" } }]);

    expect(screen.getByRole("menuitemcheckbox", { name: "Bash" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitemcheckbox", { name: "tool:Bash" })).toBeNull();

    // The label changed; the persisted facet key did not.
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "Bash" }));
    expect(useTranscriptViewStore.getState().selectedFilterKeys).toEqual(["tool:Bash"]);
  });

  it("folds a call and its result into one step instead of two rows", () => {
    renderDialog([
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "ls" } },
      { seq: 2, type: "tool_result", tool: "Bash", output: "total 0" },
    ]);

    // One row for the call, and the result body is not in the list at all.
    expect(screen.getAllByRole("button", { name: /^Bash/ })).toHaveLength(1);
    expect(screen.queryByText("total 0")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^Bash/ }));
    expect(screen.getByText("total 0")).toBeInTheDocument();
  });

  it("shows a meaningful bound instead of rounding a fast call to zero", () => {
    renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "Bash",
        input: { command: "sed -n 1,20p README.md" },
        created_at: "2026-06-08T08:00:00.000Z",
      },
      {
        seq: 2,
        type: "tool_result",
        tool: "Bash",
        output: "ok",
        created_at: "2026-06-08T08:00:00.040Z",
      },
    ]);

    expect(screen.getByRole("button", { name: /^Bash.*README\.md/ })).toHaveTextContent("<0.1s");
    expect(screen.queryByText("0.0s")).not.toBeInTheDocument();
  });

  it("does not claim a duration for legacy calls whose batched timestamps are identical", () => {
    renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "Bash",
        input: { command: "pwd" },
        created_at: "2026-06-08T08:00:00.000Z",
      },
      {
        seq: 2,
        type: "tool_result",
        tool: "Bash",
        output: "/repo",
        created_at: "2026-06-08T08:00:00.000Z",
      },
    ]);

    const row = screen.getByRole("button", { name: /Exact duration is unavailable\./ });
    const unknownDuration = within(row).getByText("—");
    expect(unknownDuration).toHaveAttribute("aria-hidden", "true");
    expect(unknownDuration.parentElement).toHaveAttribute("title", "Exact duration is unavailable.");
    expect(unknownDuration.parentElement).not.toHaveAttribute("aria-label");
    expect(screen.getByText("Exact duration is unavailable.")).toHaveClass("sr-only");
    fireEvent.click(row);
    expect(screen.getAllByText("Exact duration is unavailable.")).toHaveLength(2);
    expect(screen.queryByText("0.0s")).not.toBeInTheDocument();
  });

  it("keeps a screenshot out of the list and renders it as an image", () => {
    const output = JSON.stringify([
      { type: "image", source: { type: "base64", media_type: "image/png", data: "iVBORw0KGgo=" } },
    ]);
    renderDialog([
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "screenshot" } },
      { seq: 2, type: "tool_result", tool: "Bash", output },
    ]);

    // The old surface printed the whole base64 payload into the row.
    expect(screen.queryByText(/iVBORw0KGgo/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /screenshot/ }));

    expect(screen.getByRole("img", { name: "Image" })).toHaveAttribute(
      "src",
      "data:image/png;base64,iVBORw0KGgo=",
    );
  });

  it("folds consecutive same-tool calls into one group that expands", () => {
    renderDialog([
      { seq: 1, type: "tool_use", tool: "Read", input: { file_path: "/a.ts" } },
      { seq: 2, type: "tool_result", tool: "Read", output: "a" },
      { seq: 3, type: "tool_use", tool: "Read", input: { file_path: "/b.ts" } },
      { seq: 4, type: "tool_result", tool: "Read", output: "b" },
      { seq: 5, type: "tool_use", tool: "Read", input: { file_path: "/c.ts" } },
      { seq: 6, type: "tool_result", tool: "Read", output: "c" },
    ]);

    // The folded row still names what it touched first — "Read · 3 calls"
    // alone would hide the only detail that makes a group scannable.
    const group = screen.getByRole("button", { name: /\/a\.ts.*3 calls/ });
    expect(screen.queryByText("/c.ts")).not.toBeInTheDocument();

    fireEvent.click(group);

    expect(screen.getByText("/c.ts")).toBeInTheDocument();
  });

  it("sizes the offset column to the run's longest label so it clears the rail", () => {
    // "+73:12:05" is nine monospace characters; a fixed column sized for
    // "+00:30" let it run into the rail beside it.
    renderDialog(
      [
        { seq: 1, type: "text", content: "Starting", created_at: "2026-06-08T08:00:30Z" },
        { seq: 2, type: "text", content: "Still going", created_at: "2026-06-11T09:12:05Z" },
      ],
      { task: { ...baseTask, completed_at: "2026-06-11T09:12:10Z" } },
    );

    // Every row shares the run's widest label so the rails stay in one line.
    expect(screen.getByText("+73:12:05")).toHaveStyle({ width: "9ch" });
    expect(screen.getByText("+00:30")).toHaveStyle({ width: "9ch" });
  });

  it("keeps the minutes-only width for a run under an hour", () => {
    renderDialog([
      { seq: 1, type: "text", content: "Starting", created_at: "2026-06-08T08:00:30Z" },
    ]);

    expect(screen.getByText("+00:30")).toHaveStyle({ width: "6ch" });
  });

  it("sizes the offset column past completed_at when a step is stamped later", () => {
    // Clock skew: the last step lands after the run's recorded completion,
    // across the hour, so the column must fit its label too.
    renderDialog(
      [
        { seq: 1, type: "text", content: "Starting", created_at: "2026-06-08T08:00:30Z" },
        { seq: 2, type: "text", content: "Late", created_at: "2026-06-08T09:00:05Z" },
      ],
      { task: { ...baseTask, completed_at: "2026-06-08T08:59:50Z" } },
    );

    expect(screen.getByText("+1:00:05")).toHaveStyle({ width: "8ch" });
  });

  it("renders expanded group members on the shared waterfall grid and opens inline details beneath the clicked child", () => {
    renderDialog(
      [
        { seq: 1, type: "tool_use", tool: "Read", input: { file_path: "/a.ts" }, created_at: "2026-06-08T08:00:30Z" },
        { seq: 2, type: "tool_result", tool: "Read", output: "a content", created_at: "2026-06-08T08:00:31Z" },
        { seq: 3, type: "tool_use", tool: "Read", input: { file_path: "/b.ts" }, created_at: "2026-06-08T08:00:32Z" },
        { seq: 4, type: "tool_result", tool: "Read", output: "b content", created_at: "2026-06-08T08:00:34Z" },
        { seq: 5, type: "tool_use", tool: "Read", input: { file_path: "/c.ts" }, created_at: "2026-06-08T08:00:35Z" },
        { seq: 6, type: "tool_result", tool: "Read", output: "c content", created_at: "2026-06-08T08:00:36Z" },
        { seq: 7, type: "text", content: "Done", created_at: "2026-06-11T09:12:05Z" },
      ],
      { task: { ...baseTask, completed_at: "2026-06-11T09:12:10Z" } },
    );

    fireEvent.click(screen.getByRole("button", { name: /\/a\.ts.*3 calls/ }));

    const childRow = screen.getByRole("button", { name: /^Read.*\/b\.ts/ });
    expect(within(childRow).getByText("+00:32")).toHaveStyle({ width: "9ch" });
    fireEvent.click(childRow);
    const details = screen.getByRole("region", { name: "Read" });
    expect(details).toHaveTextContent("b content");
  });

  it("narrows the list to steps matching the search", () => {
    renderDialog();

    fireEvent.change(screen.getByLabelText("Search this run..."), {
      target: { value: "pnpm" },
    });

    expect(screen.getByRole("button", { name: /pnpm test/ })).toBeInTheDocument();
    expect(screen.queryByTestId("rich-content")).not.toBeInTheDocument();
    expect(screen.getByText("1 of 3 steps")).toBeInTheDocument();
  });

  it("hides the waterfall axis and model/tool breakdown when steps have no timestamps", () => {
    const { container } = renderDialog();

    expect(screen.queryByText(/Model .* · Tools /)).not.toBeInTheDocument();
    expect(container.querySelector("[data-waterfall-axis]")).toBeNull();
  });

  it.each([{ count: 1, seconds: 20 }, { count: 8, seconds: 30 }, { count: 8, seconds: 320 }])("shows the waterfall axis and model/tool summary for $count steps over $seconds seconds", ({ count, seconds }) => {
    const at = (seconds: number) =>
      new Date(Date.parse("2026-06-08T08:00:00Z") + seconds * 1000).toISOString();
    const longRun: TimelineItem[] = [];
    for (let i = 0; i < count; i++) {
      const start = (seconds / count) * i;
      longRun.push(
        { seq: i * 2 + 1, type: "tool_use", tool: "Bash", input: { command: `step ${i}` }, created_at: at(start) },
        { seq: i * 2 + 2, type: "tool_result", tool: "Bash", output: "ok", created_at: at(start + seconds / count / 2) },
      );
    }

    const { container } = renderDialog(longRun, {
      task: { ...baseTask, started_at: at(0), completed_at: at(seconds) },
    });

    expect(screen.getByText(/Model .* · Tools /)).toBeInTheDocument();
    expect(container.querySelector("[data-waterfall-axis]")).not.toBeNull();
  });

  it("jumps from the Slowest step summary button into a folded group and opens its inline details", () => {
    const at = (seconds: number) =>
      new Date(Date.parse(baseTask.started_at!) + seconds * 1000).toISOString();
    renderDialog([
      { seq: 1, type: "tool_use", tool: "Read", input: { file_path: "/fast-1.ts" }, created_at: at(0) },
      { seq: 2, type: "tool_result", tool: "Read", output: "fast 1", created_at: at(1) },
      { seq: 3, type: "tool_use", tool: "Read", input: { file_path: "/slowest.ts" }, created_at: at(2) },
      { seq: 4, type: "tool_result", tool: "Read", output: "slowest body", created_at: at(18) },
      { seq: 5, type: "tool_use", tool: "Read", input: { file_path: "/fast-2.ts" }, created_at: at(19) },
      { seq: 6, type: "tool_result", tool: "Read", output: "fast 2", created_at: at(20) },
    ]);

    expect(screen.queryByText("/slowest.ts")).not.toBeInTheDocument();

    const jumpBtn = screen.getByRole("button", { name: /Jump to slowest step: Read · \/slowest\.ts/ });
    fireEvent.click(jumpBtn);

    expect(screen.getByText("/slowest.ts")).toBeInTheDocument();
    const details = screen.getByRole("region", { name: "Read" });
    expect(details).toHaveTextContent("slowest body");
    expect(screen.getByText("Slowest")).toBeInTheDocument();
  });

  it("counts an in-flight tool call in the summary using the same live window as the waterfall", () => {
    const startMs = Date.parse("2026-06-08T08:00:00.000Z");
    const at = (seconds: number) => new Date(startMs + seconds * 1000).toISOString();
    vi.useFakeTimers();
    vi.setSystemTime(startMs + 30_000);
    try {
      renderDialog(
        [{ seq: 1, type: "tool_use", tool: "Bash", input: { command: "pnpm test" }, created_at: at(5) }],
        { task: { ...liveTask, started_at: at(0), usage: [] }, isLive: true },
      );

      expect(screen.getByText("Model 5s · Tools 25s")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("expands the currently displayed filtered group when jumping to the slowest step, clears filters when hidden, and re-locates on repeated clicks", () => {
    const at = (seconds: number) =>
      new Date(Date.parse(baseTask.started_at!) + seconds * 1000).toISOString();
    const scrollIntoView = vi.fn();
    const origScrollIntoView = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = scrollIntoView;
    try {
      renderDialog([
        { seq: 1, type: "tool_use", tool: "Read", input: { file_path: "/other.ts" }, created_at: at(0) },
        { seq: 2, type: "tool_result", tool: "Read", output: "other", created_at: at(1) },
        { seq: 3, type: "tool_use", tool: "Read", input: { file_path: "/match-1.ts" }, created_at: at(2) },
        { seq: 4, type: "tool_result", tool: "Read", output: "m1", created_at: at(3) },
        { seq: 5, type: "tool_use", tool: "Read", input: { file_path: "/match-2.ts" }, created_at: at(4) },
        { seq: 6, type: "tool_result", tool: "Read", output: "m2", created_at: at(5) },
        { seq: 7, type: "tool_use", tool: "Read", input: { file_path: "/match-slowest.ts" }, created_at: at(6) },
        { seq: 8, type: "tool_result", tool: "Read", output: "slowest body", created_at: at(26) },
      ]);

      const search = screen.getByLabelText("Search this run...");
      const jumpBtn = screen.getByRole("button", {
        name: /Jump to slowest step: Read · \/match-slowest\.ts/,
      });

      // Search matches the last 3 Reads, creating a filtered group keyed at seq 3 (not seq 1).
      fireEvent.change(search, { target: { value: "match-" } });
      expect(screen.queryByText("/match-slowest.ts")).not.toBeInTheDocument();

      fireEvent.click(jumpBtn);

      expect(search).toHaveValue("match-");
      expect(screen.getByRole("region", { name: "Read" })).toHaveTextContent("slowest body");
      const targetRowBtn = screen.getByRole("button", { name: /^Read.*\/match-slowest\.ts/ });
      expect(document.activeElement).toBe(targetRowBtn);
      expect(scrollIntoView).toHaveBeenCalledTimes(1);

      // Re-clicking when already expanded still scrolls and re-focuses the target child row.
      search.focus();
      expect(document.activeElement).toBe(search);
      fireEvent.click(jumpBtn);
      expect(document.activeElement).toBe(targetRowBtn);
      expect(scrollIntoView).toHaveBeenCalledTimes(2);

      // When search hides the slowest step, jumping clears the search, expands the unfiltered group, and opens details.
      fireEvent.change(search, { target: { value: "other.ts" } });
      expect(screen.queryByText("slowest body")).not.toBeInTheDocument();
      fireEvent.click(jumpBtn);
      expect(search).toHaveValue("");
      expect(screen.getByRole("region", { name: "Read" })).toHaveTextContent("slowest body");
      expect(document.activeElement).toBe(
        screen.getByRole("button", { name: /^Read.*\/match-slowest\.ts/ }),
      );
    } finally {
      HTMLElement.prototype.scrollIntoView = origScrollIntoView;
    }
  });

  it("collapses inline step details on first Escape with focus on the row button, then closes the dialog on second Escape", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    renderDialog(
      [
        { seq: 1, type: "tool_use", tool: "Bash", input: { command: "echo hi" } },
        { seq: 2, type: "tool_result", tool: "Bash", output: "hi" },
      ],
      { onOpenChange },
    );

    const rowBtn = screen.getByRole("button", { name: /^Bash.*echo hi/ });
    await user.click(rowBtn);
    expect(document.activeElement).toBe(rowBtn);
    expect(screen.getByRole("region", { name: "Bash" })).toBeInTheDocument();

    // First Escape collapses details and keeps the dialog open.
    await user.keyboard("{Escape}");
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(rowBtn);
    await waitFor(() =>
      expect(screen.queryByRole("region", { name: "Bash" })).not.toBeInTheDocument(),
    );

    // Second Escape closes the dialog itself.
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("shows initiator and trigger source inside Run details even when trigger_summary is present", async () => {
    const user = userEvent.setup();
    renderDialog(items, {
      task: {
        ...baseTask,
        trigger_comment_id: "comment-1",
        trigger_summary: "Fix the failing CI check",
        attribution: {
          initiator: { id: "user-1", name: "Jiayuan", email: "j@example.com" },
          source: "comment_source",
          precise: true,
        },
      },
    });

    await user.click(screen.getByRole("button", { name: "Run details" }));

    expect(screen.getByText("Triggered by")).toBeInTheDocument();
    expect(screen.getByText("Jiayuan")).toBeInTheDocument();
    expect(screen.getByText("Source")).toBeInTheDocument();
    expect(screen.getByText("From a comment")).toBeInTheDocument();
    expect(screen.getByText("Trigger")).toBeInTheDocument();
  });

  it("collapses step details and folded groups synchronously in one frame under reduced motion", () => {
    useAppearanceStore.setState({ ...DEFAULT_APPEARANCE, reduceMotion: true });
    const at = (seconds: number) =>
      new Date(Date.parse(baseTask.started_at!) + seconds * 1000).toISOString();
    renderDialog([
      { seq: 1, type: "tool_use", tool: "Read", input: { file_path: "/a.ts" }, created_at: at(0) },
      { seq: 2, type: "tool_result", tool: "Read", output: "a", created_at: at(1) },
      { seq: 3, type: "tool_use", tool: "Read", input: { file_path: "/b.ts" }, created_at: at(2) },
      { seq: 4, type: "tool_result", tool: "Read", output: "b", created_at: at(3) },
      { seq: 5, type: "tool_use", tool: "Read", input: { file_path: "/c.ts" }, created_at: at(4) },
      { seq: 6, type: "tool_result", tool: "Read", output: "c", created_at: at(5) },
    ]);

    const groupBtn = screen.getByRole("button", { name: /^Read.*\/a\.ts/ });
    fireEvent.click(groupBtn);
    const childBtn = screen.getByRole("button", { name: /^Read.*\/b\.ts/ });
    fireEvent.click(childBtn);
    expect(screen.getByRole("region", { name: "Read" })).toBeInTheDocument();

    // Closing details unmounts immediately without waiting for exit animation.
    fireEvent.click(childBtn);
    expect(screen.queryByRole("region", { name: "Read" })).not.toBeInTheDocument();

    // Collapsing the group also unmounts immediately.
    fireEvent.click(groupBtn);
    expect(screen.queryByRole("button", { name: /^Read.*\/b\.ts/ })).not.toBeInTheDocument();
  });

  it("copies RFC 3339 timestamps before event labels", async () => {
    renderDialog([
      {
        seq: 1,
        type: "text",
        content: "Agent summary\nAgent hidden detail",
        created_at: "2026-06-08T08:00:00+08:00",
      },
      {
        seq: 2,
        type: "thinking",
        content: "Thinking summary",
        created_at: "2026-06-08T08:00:05.123Z",
      },
    ]);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Copy all" }));
    });

    // Full body (not the truncated summary) with the RFC 3339 prefix, events
    // separated by a blank line.
    expect(copyTextMock).toHaveBeenCalledWith(
      [
        "[2026-06-08T00:00:00.000Z] [Agent] Agent summary\nAgent hidden detail",
        "[2026-06-08T08:00:05.123Z] [Thinking] Thinking summary",
      ].join("\n\n"),
    );
  });

  it("keeps older events without a valid timestamp copyable", async () => {
    renderDialog([
      {
        seq: 1,
        type: "text",
        content: "Missing timestamp",
      },
      {
        seq: 2,
        type: "error",
        content: "Invalid timestamp",
        created_at: "not-a-date",
      },
    ]);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Copy all" }));
    });

    expect(copyTextMock).toHaveBeenCalledWith(
      ["[Agent] Missing timestamp", "[Error] Invalid timestamp"].join("\n\n"),
    );
  });

  it("cancels copy feedback timers when the dialog unmounts", async () => {
    vi.useFakeTimers();
    try {
      // Usage passed in keeps React Query's own fetch scheduling out of the count.
      const { unmount } = renderDialog(items, { task: { ...baseTask, usage: [] } });

      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "Copy all" }));
        await Promise.resolve();
      });
      expect(vi.getTimerCount()).toBeGreaterThan(0);

      unmount();

      // TanStack Query can leave one short bookkeeping timer behind when its
      // snapshot query settles around the unmount. Advancing past it — but
      // staying short of the 2s copy-feedback window — proves this
      // component's own timer was the one cleaned up.
      await act(async () => {
        vi.advanceTimersByTime(1_000);
      });

      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.clearAllTimers();
      vi.useRealTimers();
    }
  });

  it("renders a file edit as a diff instead of escaped JSON strings", () => {
    const { container } = renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "Edit",
        input: {
          file_path: "/repo/src/counter.rs",
          old_string: "pub count: u32,",
          new_string: "pub count: u32,\npub total: u64,",
        },
      },
    ]);

    fireEvent.click(screen.getByRole("button", { name: /Edit/ }));

    // Changed lines read as diff rows. Text is asserted on the row, not on a
    // leaf node: syntax highlighting splits a line across `hljs-*` spans.
    const rowText = (selector: string) =>
      Array.from(container.querySelectorAll(selector)).map((el) => el.textContent?.trim());
    // The first line is unchanged, so it is context; only the second is added.
    expect(rowText(".bg-success\\/10")).toEqual(["+ pub total: u64,"]);
    expect(rowText(".bg-destructive\\/10")).toEqual([]);
    expect(container.querySelector("pre")?.textContent).toContain("pub count: u32,");
    // ...and the raw JSON keys are gone from the surface.
    expect(screen.queryByText(/"new_string"/)).not.toBeInTheDocument();
    expect(screen.queryByText(/\\n/)).not.toBeInTheDocument();
  });

  it("highlights diff rows using the grammar for the file extension", () => {
    const { container } = renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "Edit",
        input: {
          file_path: "/repo/src/lib.rs",
          old_string: "let a = 1;",
          new_string: "let b = 2;",
        },
      },
    ]);

    fireEvent.click(screen.getByRole("button", { name: /Edit/ }));

    // `let` is a Rust keyword, so the highlighter must have marked it up.
    expect(container.querySelector(".hljs-keyword")?.textContent).toBe("let");
  });

  it("leaves an unknown extension unhighlighted rather than guessing", () => {
    const { container } = renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "Edit",
        input: { file_path: "/repo/NOTES", old_string: "let a = 1;", new_string: "let b = 2;" },
      },
    ]);

    fireEvent.click(screen.getByRole("button", { name: /Edit/ }));

    expect(container.querySelector(".hljs-keyword")).toBeNull();
    expect(container.textContent).toContain("let b = 2;");
  });

  it("unwraps a JSON-encoded tool result so it reads as terminal output", () => {
    renderDialog([
      {
        seq: 1,
        type: "tool_result",
        tool: "Bash",
        output: '"total 0\\ndrwxr-xr-x  2 user  staff"',
      },
    ]);

    fireEvent.click(screen.getByRole("button", { name: /^Bash/ }));

    expect(
      screen.getByText("total 0\ndrwxr-xr-x  2 user  staff", {
        selector: "pre",
        // Keep the newline and column spacing the unwrap is meant to restore.
        normalizer: (text) => text,
      }),
    ).toBeInTheDocument();
  });
  it("shows a whole-file write as plain content with a line count", () => {
    const { container } = renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "Write",
        input: { file_path: "/f.rs", content: "alpha\nbeta" },
      },
    ]);

    fireEvent.click(screen.getByRole("button", { name: /Write/ }));

    // The inline outcome summary reports "+2" as well, so scope this to the inline details.
    expect(within(screen.getByRole("region", { name: "Write" })).getByText("+2")).toBeInTheDocument();
    // Plain content: no per-line + gutter and no diff tinting.
    const pre = container.querySelector("pre");
    expect(pre?.textContent).toBe("alpha\nbeta");
    expect(container.querySelector(".bg-success\\/10")).toBeNull();
  });

  it("clamps a long body behind the show-all affordance", () => {
    const content = Array.from({ length: 40 }, (_, i) => `line ${i}`).join("\n");
    const { container } = renderDialog([
      { seq: 1, type: "tool_use", tool: "Write", input: { file_path: "/f.rs", content } },
    ]);

    fireEvent.click(screen.getByRole("button", { name: /Write/ }));

    const pre = container.querySelector("pre");
    expect(pre?.className).toContain("max-h-52");
    expect(pre?.className).toContain("overflow-hidden");
    expect(screen.getByRole("button", { name: "Show all" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Show all" }));
    expect(container.querySelector("pre")?.className).not.toContain("max-h-52");
  });

  it("does not clamp a short diff", () => {
    renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "Edit",
        input: { file_path: "/f.rs", old_string: "a", new_string: "b" },
      },
    ]);

    fireEvent.click(screen.getByRole("button", { name: /Edit/ }));

    expect(screen.queryByRole("button", { name: "Show all" })).not.toBeInTheDocument();
  });

  // The run-details provider row used to carry its own name map. Pointing it at
  // the shared runtime formatter is right for every provider except Claude,
  // whose runtime-list name is "Claude" while this diagnostic row has always
  // said "Claude Code" — and whose legacy `claude-code` slug title-cases into
  // "Claude-code". Both aliases are pinned here so the next cleanup keeps them.
  it.each([
    ["claude", "Claude Code"],
    ["claude-code", "Claude Code"],
    // Everything outside the alias table defers to the shared runtime
    // formatter, so a new provider needs no edit here.
    ["omp", "Oh-My-Pi"],
  ])("names a %s run %s in the run details", async (provider, expected) => {
    const user = userEvent.setup();
    vi.mocked(api.listRuntimes).mockResolvedValue([runtimeFor(provider)]);

    renderDialog(items, { task: { ...baseTask, runtime_id: "runtime-1" } });

    await user.click(await screen.findByRole("button", { name: "Run details" }));
    expect(await screen.findByText(expected)).toBeInTheDocument();
  });
});

// Only the issue execution log hydrates usage onto the task it passes in;
// every other entry point relies on the dialog fetching it.
describe("AgentTranscriptDialog — run usage", () => {
  const usageRow = {
    provider: "anthropic",
    model: "claude-opus-5",
    input_tokens: 1200,
    output_tokens: 300,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    cost_usd_ticks: 1_000_000_000,
  };
  const usageChip = () => screen.queryByTitle("Tokens and estimated cost for this run");

  it("fetches usage the opening surface did not carry", async () => {
    vi.mocked(api.getTaskUsage).mockResolvedValue([usageRow]);
    renderDialog();
    await waitFor(() => expect(usageChip()?.textContent).toContain("1.5K"));
    expect(api.getTaskUsage).toHaveBeenCalledWith("task-1");
  });

  it.each([
    { label: "recorded usage", usage: [usageRow] },
    { label: "an empty list", usage: [] },
  ])("uses $label passed in by the list without fetching", ({ usage }) => {
    renderDialog(items, { task: { ...baseTask, usage } });
    expect(api.getTaskUsage).not.toHaveBeenCalled();
    expect(!!usageChip()).toBe(usage.length > 0);
  });

  it("still renders the transcript when the usage fetch fails", async () => {
    vi.mocked(api.getTaskUsage).mockRejectedValue(new Error("boom"));
    renderDialog();
    await waitFor(() => expect(api.getTaskUsage).toHaveBeenCalled());
    expect(screen.getByRole("button", { name: "Copy all" })).toBeTruthy();
    expect(usageChip()).toBeNull();
  });
});

describe("AgentTranscriptDialog — work directory handoff", () => {
  it("shows and copies the durable project directory after worktree cleanup", async () => {
    renderDialog(items, {
      task: {
        ...baseTask,
        work_dir: "/managed/task/worktree",
        relative_work_dir: "workspace/task/worktree",
        durable_work_dir: "/Users/dev/project",
        relative_durable_work_dir: "project",
      },
    });

    await userEvent.click(screen.getByRole("button", { name: "Run details" }));
    expect(screen.getByText("Project directory")).toBeInTheDocument();
    expect(screen.getByText("project")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^Project directory/ }));
    expect(copyTextMock).toHaveBeenCalledWith("/Users/dev/project");
  });

  it("keeps a live task on its actual workdir", async () => {
    renderDialog(items, {
      task: {
        ...liveTask,
        work_dir: "/managed/task/worktree",
        relative_work_dir: "workspace/task/worktree",
        durable_work_dir: "/Users/dev/project",
        relative_durable_work_dir: "project",
      },
    });

    await userEvent.click(screen.getByRole("button", { name: "Run details" }));
    expect(screen.getByText("Workdir")).toBeInTheDocument();
    expect(screen.getByText("workspace/task/worktree")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^Workdir/ }));
    expect(copyTextMock).toHaveBeenCalledWith("/managed/task/worktree");
  });

  it("keeps a failed-but-preserved task on its worktree", async () => {
    renderDialog(items, {
      task: {
        ...baseTask,
        status: "failed",
        work_dir: "/managed/preserved/worktree",
        relative_work_dir: "workspace/task/worktree",
      },
    });

    await userEvent.click(screen.getByRole("button", { name: "Run details" }));
    expect(screen.getByText("Workdir")).toBeInTheDocument();
    expect(screen.getByText("workspace/task/worktree")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^Workdir/ }));
    expect(copyTextMock).toHaveBeenCalledWith("/managed/preserved/worktree");
  });
});

// A worktree-mode run never touches the user's working copy: the branch is the
// only pointer to what it produced. Showing it in Run details is what makes the
// result findable — including for a run that failed partway, which still
// commits whatever the agent had done.
describe("AgentTranscriptDialog — delivered branch", () => {
  it("shows the branch and copies it", async () => {
    renderDialog(items, {
      task: { ...baseTask, branch_name: "agent/j/abc12345" },
    });

    await userEvent.click(screen.getByRole("button", { name: "Run details" }));

    // Also shown as a produced artifact in the outcome row, hence getAllByText.
    expect(screen.getAllByText("agent/j/abc12345").length).toBeGreaterThan(0);

    await userEvent.click(screen.getByRole("button", { name: /^Branch/ }));
    expect(copyTextMock).toHaveBeenCalledWith("agent/j/abc12345");
  });

  it("renders nothing for tasks that delivered no branch", async () => {
    renderDialog(items, { task: { ...baseTask, branch_name: undefined } });

    await userEvent.click(screen.getByRole("button", { name: "Run details" }));

    expect(screen.queryByRole("button", { name: /^Branch/ })).not.toBeInTheDocument();
  });
});

// A server-cancelled run (worktree claim gate, preserved-work delivery) must
// explain itself: the localized reason rides the status badge and heads the
// "Reason" row in Run details, while the raw persisted diagnostic sits under
// its own "Technical details" heading. A user's own cancel stays a plain
// "Cancelled" for historical rows that predate actor provenance.
describe("AgentTranscriptDialog — cancel reason", () => {
  const gateError = "worktree mode needs daemon version 0.4.24 or newer on that machine";

  it("labels a server-cancelled run and surfaces the persisted reason", async () => {
    renderDialog(items, {
      task: {
        ...baseTask,
        status: "cancelled",
        error: gateError,
        failure_reason: "local_directory_error",
      },
    });

    expect(screen.getByText(/Local directory error/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Run details" }));
    expect(screen.getByText(gateError)).toBeInTheDocument();
  });

  it("localizes server cancellations without exposing the raw error on hover", () => {
    renderDialog(items, {
      locale: "zh-Hans",
      task: {
        ...baseTask,
        status: "cancelled",
        error: gateError,
        failure_reason: "local_directory_error",
      },
    });

    expect(screen.getByText(/本地目录出错/)).toBeInTheDocument();
    expect(
      screen.queryByText(/Local directory error/),
    ).not.toBeInTheDocument();
    expect(screen.queryByTitle(gateError)).not.toBeInTheDocument();
  });

  it("keeps a legacy user-initiated cancel a plain Cancelled", () => {
    renderDialog(items, {
      task: { ...baseTask, status: "cancelled", error: null },
    });

    expect(screen.getByText("Cancelled")).toBeInTheDocument();
    expect(screen.queryByText(/Local directory error/)).not.toBeInTheDocument();
  });

  it("names the actor on a new user-initiated cancellation", () => {
    renderDialog(items, {
      task: {
        ...baseTask,
        status: "cancelled",
        error: null,
        cancelled_by: { type: "member", id: "user-1", name: "Jiayuan" },
      },
    });

    expect(screen.getByText("Cancelled by Jiayuan")).toBeInTheDocument();
  });
});

// The two audiences of a failure, kept apart in Run details: the localized
// reason answers "what happened" for the person who ran the task, the raw
// persisted text answers "what exactly did the runner say" for whoever
// debugs it. Merging them is what made #7411 unfixable by translation alone.
describe("AgentTranscriptDialog — reason vs raw diagnostics", () => {
  const rawError =
    "opencode stream ended on an empty step (no text, no tool call, no reported usage)";

  it("heads the localized reason and the raw text with different labels", async () => {
    renderDialog(items, {
      task: {
        ...baseTask,
        status: "failed",
        error: rawError,
        failure_reason: "agent_error.provider_network",
      },
    });

    await userEvent.click(screen.getByRole("button", { name: "Run details" }));

    expect(screen.getByText("Reason")).toBeInTheDocument();
    expect(screen.getByText("Network error reaching provider")).toBeInTheDocument();
    expect(screen.getByText("Technical details")).toBeInTheDocument();
    expect(screen.getByText(rawError)).toBeInTheDocument();
  });

  it("translates both headings and the reason, leaving the raw text verbatim", async () => {
    renderDialog(items, {
      locale: "zh-Hans",
      task: {
        ...baseTask,
        status: "failed",
        error: rawError,
        failure_reason: "agent_error.provider_network",
      },
    });

    await userEvent.click(screen.getByRole("button", { name: "运行详情" }));

    expect(screen.getByText("技术详情")).toBeInTheDocument();
    expect(screen.queryByText("Technical details")).not.toBeInTheDocument();
    // The diagnostic itself is not translated — it is the runner's own output.
    // Keeping it readable is the point; presenting it as the reason is not.
    expect(screen.getByText(rawError)).toBeInTheDocument();
  });

  it("shows no diagnostics section for a run that persisted no error", async () => {
    renderDialog(items, {
      task: { ...baseTask, status: "completed", error: null },
    });

    await userEvent.click(screen.getByRole("button", { name: "Run details" }));

    expect(screen.queryByText("Technical details")).not.toBeInTheDocument();
    expect(screen.queryByText("Reason")).not.toBeInTheDocument();
  });
});

describe("readable issue references", () => {
  it("searches both the displayed identifier and original UUID", async () => {
    const issueId = "01a07eca-8e82-775e-be06-e4a97ccfa299";
    renderDialog([{ seq: 1, type: "tool_use", tool: "exec_command", input: { command: `multica issue get ${issueId} --output json` } }]);
    expect(screen.getByText("multica issue get DEV-17 --output json")).toBeInTheDocument();
    const search = screen.getByRole("textbox");
    fireEvent.change(search, { target: { value: "DEV-17" } });
    expect(screen.getByText("multica issue get DEV-17 --output json")).toBeInTheDocument();
    fireEvent.change(search, { target: { value: issueId } });
    expect(screen.getByText("multica issue get DEV-17 --output json")).toBeInTheDocument();
  });
});

// Body/pagination behavior is covered in run-file-diff-view.test.tsx.
describe("run file diff takeover", () => {
  const readyWithFile: RunFileChanges = {
    collectionId: "col-1",
    status: "ready",
    reason: "",
    scope: "registered_workdir_roots",
    roots: [{ id: "r1", label: "repo", kind: "git", coverage: "complete", reason: "" }],
    files: [
      {
        id: "f1",
        rootId: "r1",
        path: "src/app.ts",
        change: "modified",
        beforeBytes: 10,
        afterBytes: 20,
        beforeMode: "100644",
        afterMode: "100644",
        binary: false,
        bodyStatus: "available",
        reason: "",
        insertions: 6,
        deletions: 2,
      },
    ],
    filesTotal: 1,
    totalsComplete: true,
    nextCursor: null,
    insertionsTotal: 6,
    deletionsTotal: 2,
    statsComplete: true,
  };

  it("mounts the file chip inside the all-viewport Layer 2 summary strip", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue(readyWithFile);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={() => {}} task={baseTask} items={items} agentName="Cursor" />
      </QueryClientProvider>,
    );

    const strip = screen.getByTestId("transcript-summary-strip");
    const cell = await within(strip).findByTestId("transcript-file-changes-cell");
    const chip = within(cell).getByTestId("transcript-file-changes-chip");
    expect(chip).toHaveTextContent("1 file");
    expect(chip).toHaveTextContent("+6");
    expect(chip).toHaveTextContent("−2");
    for (let el: HTMLElement | null = chip; el; el = el.parentElement) {
      expect(el.className.split(/\s+/)).not.toContain("hidden");
    }
    client.clear();
  });

  it("keeps Layer 2 visible and swaps Layer 3/4 with RunFileDiffView, restoring on back or chip toggle", async () => {
    const onOpenChange = vi.fn();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={onOpenChange} task={baseTask} items={items} agentName="Cursor" />
      </QueryClientProvider>,
    );
    const chip = await screen.findByRole("button", { name: "No baseline" });
    expect(screen.getByLabelText("Search this run...")).toBeInTheDocument();

    fireEvent.click(chip);
    expect(await screen.findByText("This run has no baseline. Final file changes are unavailable.")).toBeInTheDocument();
    expect(screen.getByTestId("transcript-summary-strip")).toBeInTheDocument();
    expect(chip).toHaveAttribute("aria-pressed", "true");
    expect(screen.queryByLabelText("Search this run...")).not.toBeInTheDocument();
    expect(api.listRunFileChanges).toHaveBeenCalledWith(baseTask.id, "0");

    fireEvent.click(screen.getByRole("button", { name: "Back to steps" }));
    expect(screen.queryByTestId("run-file-diff-view")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Search this run...")).toBeInTheDocument();
    expect(chip).toHaveAttribute("aria-pressed", "false");
    expect(chip).toHaveFocus();
    expect(onOpenChange).not.toHaveBeenCalled();

    fireEvent.click(chip);
    expect(await screen.findByTestId("run-file-diff-view")).toBeInTheDocument();
    fireEvent.click(chip);
    expect(screen.queryByTestId("run-file-diff-view")).not.toBeInTheDocument();
    expect(chip).toHaveFocus();
    client.clear();
  });

  it("exits RunFileDiffView back to the waterfall on first Escape, then collapses/closes on subsequent Escapes", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    const timedItems: TimelineItem[] = [
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "echo hi" }, created_at: "2026-06-08T08:00:00Z" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "hi", created_at: "2026-06-08T08:00:02Z" },
    ];
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={onOpenChange} task={baseTask} items={timedItems} agentName="Cursor" />
      </QueryClientProvider>,
    );

    // Expand a step in waterfall first so we verify Layer 2 -> Layer 3a -> Layer 3b.
    const rowBtn = screen.getByRole("button", { name: /^Bash.*echo hi/ });
    await user.click(rowBtn);
    expect(screen.getByRole("region", { name: "Bash" })).toBeInTheDocument();

    const chip = await screen.findByRole("button", { name: "No baseline" });
    await user.click(chip);
    expect(await screen.findByTestId("run-file-diff-view")).toBeInTheDocument();

    // First Escape exits RunFileDiffView and restores focus to the file chip.
    await user.keyboard("{Escape}");
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(screen.queryByTestId("run-file-diff-view")).not.toBeInTheDocument();
    expect(chip).toHaveAttribute("aria-pressed", "false");
    expect(document.activeElement).toBe(chip);
    expect(screen.getByRole("region", { name: "Bash" })).toBeInTheDocument();

    // Second Escape collapses the open inline step details and focuses the row.
    await user.keyboard("{Escape}");
    expect(onOpenChange).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByRole("region", { name: "Bash" })).not.toBeInTheDocument());
    expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Bash.*echo hi/ }));

    // Third Escape closes the dialog itself.
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledTimes(1);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    client.clear();
  });

  it("switches from RunFileDiffView back to waterfall when clicking Slowest step", async () => {
    const timedItems: TimelineItem[] = [
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "echo slowest" }, created_at: "2026-06-08T08:00:00Z" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "done", created_at: "2026-06-08T08:00:05Z" },
    ];
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={() => {}} task={baseTask} items={timedItems} agentName="Cursor" />
      </QueryClientProvider>,
    );

    const chip = await screen.findByRole("button", { name: "No baseline" });
    fireEvent.click(chip);
    expect(await screen.findByTestId("run-file-diff-view")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Jump to slowest step/ }));
    expect(screen.queryByTestId("run-file-diff-view")).not.toBeInTheDocument();
    expect(await screen.findByRole("region", { name: "Bash" })).toBeInTheDocument();
    await waitFor(() =>
      expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Bash.*echo slowest/ })),
    );
    client.clear();
  });

  it("captures and restores Virtuoso state across RunFileDiffView and omits initialTopMostItemIndex", async () => {
    virtuosoMock.reset();
    const savedSnapshot = { ranges: [{ startIndex: 0, endIndex: 1, size: 40 }], scrollTop: 640 };
    virtuosoMock.snapshot = savedSnapshot;
    const user = userEvent.setup();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog
          open
          onOpenChange={vi.fn()}
          task={baseTask}
          items={[
            { seq: 1, type: "tool_use", tool: "Bash", input: { command: "echo hi" }, created_at: "2026-06-08T08:00:00Z" },
            { seq: 2, type: "tool_result", tool: "Bash", output: "hi", created_at: "2026-06-08T08:00:02Z" },
          ]}
          agentName="Cursor"
        />
      </QueryClientProvider>,
    );

    const chip = await screen.findByRole("button", { name: "No baseline" });
    virtuosoMock.propsHistory = [];
    await user.click(chip);
    expect(await screen.findByTestId("run-file-diff-view")).toBeInTheDocument();

    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("run-file-diff-view")).not.toBeInTheDocument();
    expect(virtuosoMock.propsHistory.length).toBeGreaterThan(0);
    const restored = virtuosoMock.propsHistory[0]!;
    expect(restored.restoreStateFrom).toBe(savedSnapshot);
    expect(restored.initialTopMostItemIndex).toBeUndefined();
    client.clear();
    virtuosoMock.reset();
  });

  it("scrolls and focuses an unmounted step trigger when collapsing inline details with Escape", async () => {
    virtuosoMock.reset();
    const user = userEvent.setup();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const items: TimelineItem[] = [
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "echo one" }, created_at: "2026-06-08T08:00:00Z" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "one", created_at: "2026-06-08T08:00:01Z" },
      { seq: 3, type: "tool_use", tool: "Bash", input: { command: "echo target" }, created_at: "2026-06-08T08:00:02Z" },
      { seq: 4, type: "tool_result", tool: "Bash", output: "target", created_at: "2026-06-08T08:00:03Z" },
    ];
    const view = renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={vi.fn()} task={baseTask} items={items} agentName="Cursor" />
      </QueryClientProvider>,
    );

    const rowBtn = screen.getByRole("button", { name: /^Bash.*echo target/ });
    await user.click(rowBtn);
    expect(screen.getByRole("region", { name: "Bash" })).toBeInTheDocument();

    // Simulate Virtuoso having unmounted the expanded row while scrolled away.
    virtuosoMock.omitIndices.add(1);
    view.rerender(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={vi.fn()} task={baseTask} items={items} agentName="Cursor" />
      </QueryClientProvider>,
    );
    expect(screen.queryByRole("button", { name: /^Bash.*echo target/ })).not.toBeInTheDocument();

    virtuosoMock.scrollToIndex.mockImplementationOnce(() => {
      virtuosoMock.omitIndices.delete(1);
      view.rerender(
        <QueryClientProvider client={client}>
          <AgentTranscriptDialog open onOpenChange={vi.fn()} task={baseTask} items={items} agentName="Cursor" />
        </QueryClientProvider>,
      );
    });

    // Focus sits inside the dialog (e.g. on the file chip after returning from diff).
    (await screen.findByRole("button", { name: "No baseline" })).focus();
    await user.keyboard("{Escape}");
    await waitFor(() => {
      expect(virtuosoMock.scrollToIndex).toHaveBeenCalledWith({
        index: 1,
        align: "center",
        behavior: "auto",
      });
    });
    await waitFor(() => {
      expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Bash.*echo target/ }));
    });
    client.clear();
    virtuosoMock.reset();
  });

  it("re-scrolls and restores focus if Virtuoso unmounts the trigger during post-collapse re-measurement", async () => {
    virtuosoMock.reset();
    const user = userEvent.setup();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const items: TimelineItem[] = [
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "echo one" }, created_at: "2026-06-08T08:00:00Z" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "one", created_at: "2026-06-08T08:00:01Z" },
      { seq: 3, type: "tool_use", tool: "Bash", input: { command: "echo target" }, created_at: "2026-06-08T08:00:02Z" },
      { seq: 4, type: "tool_result", tool: "Bash", output: "target", created_at: "2026-06-08T08:00:03Z" },
    ];
    const view = renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={vi.fn()} task={baseTask} items={items} agentName="Cursor" />
      </QueryClientProvider>,
    );

    const rowBtn = screen.getByRole("button", { name: /^Bash.*echo target/ });
    await user.click(rowBtn);
    expect(screen.getByRole("region", { name: "Bash" })).toBeInTheDocument();

    virtuosoMock.scrollToIndex.mockImplementationOnce(() => {
      virtuosoMock.omitIndices.delete(1);
      view.rerender(
        <QueryClientProvider client={client}>
          <AgentTranscriptDialog open onOpenChange={vi.fn()} task={baseTask} items={items} agentName="Cursor" />
        </QueryClientProvider>,
      );
    });

    await user.keyboard("{Escape}");
    expect(document.activeElement).toBe(rowBtn);

    // Simulate Virtuoso unmounting row 1 during height re-measurement right after Escape.
    virtuosoMock.omitIndices.add(1);
    view.rerender(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={vi.fn()} task={baseTask} items={items} agentName="Cursor" />
      </QueryClientProvider>,
    );
    expect(screen.queryByRole("button", { name: /^Bash.*echo target/ })).not.toBeInTheDocument();

    await waitFor(() => {
      expect(virtuosoMock.scrollToIndex).toHaveBeenCalledWith({
        index: 1,
        align: "center",
        behavior: "auto",
      });
    });
    await waitFor(() => {
      expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Bash.*echo target/ }));
    });
    client.clear();
    virtuosoMock.reset();
  });

  it("clears saved snapshot and mounts Virtuoso at slowest step when jumping from RunFileDiffView", async () => {
    virtuosoMock.reset();
    virtuosoMock.snapshot = { ranges: [{ startIndex: 0, endIndex: 1, size: 40 }], scrollTop: 320 };
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const timedItems: TimelineItem[] = [
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "echo fast" }, created_at: "2026-06-08T08:00:00Z" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "fast", created_at: "2026-06-08T08:00:01Z" },
      { seq: 3, type: "tool_use", tool: "Bash", input: { command: "echo slowest" }, created_at: "2026-06-08T08:00:02Z" },
      { seq: 4, type: "tool_result", tool: "Bash", output: "done", created_at: "2026-06-08T08:00:14Z" },
    ];
    const view = renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={() => {}} task={baseTask} items={timedItems} agentName="Cursor" />
      </QueryClientProvider>,
    );

    const chip = await screen.findByRole("button", { name: "No baseline" });
    fireEvent.click(chip);
    expect(await screen.findByTestId("run-file-diff-view")).toBeInTheDocument();

    // Delay mounting row index 1 across animation frames to mimic virtualized mounting.
    virtuosoMock.omitIndices.add(1);
    virtuosoMock.propsHistory = [];
    virtuosoMock.scrollToIndex.mockImplementationOnce(() => {
      setTimeout(() => {
        virtuosoMock.omitIndices.delete(1);
        view.rerender(
          <QueryClientProvider client={client}>
            <AgentTranscriptDialog open onOpenChange={() => {}} task={baseTask} items={timedItems} agentName="Cursor" />
          </QueryClientProvider>,
        );
      }, 20);
    });

    const jumpBtn = screen.getByRole("button", { name: /Jump to slowest step/ });
    jumpBtn.focus();
    fireEvent.click(jumpBtn);

    expect(screen.queryByTestId("run-file-diff-view")).not.toBeInTheDocument();
    expect(virtuosoMock.propsHistory[0]?.restoreStateFrom).toBeUndefined();
    expect(virtuosoMock.propsHistory[0]?.initialTopMostItemIndex).toEqual({
      index: 1,
      align: "center",
    });
    await waitFor(() => {
      expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Bash.*echo slowest/ }));
    });
    client.clear();
    virtuosoMock.reset();
  });

  it("closes the dialog on the first overlay click while the file diff is open", async () => {
    const onOpenChange = vi.fn();
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={onOpenChange} task={baseTask} items={[]} agentName="Cursor" />
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByRole("button", { name: "No baseline" }));
    expect(await screen.findByTestId("run-file-diff-view")).toBeInTheDocument();
    const overlay = document.querySelector<HTMLElement>('[data-slot="dialog-overlay"]');
    expect(overlay).not.toBeNull();
    fireEvent.click(overlay!);
    expect(onOpenChange).toHaveBeenCalledTimes(1);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    client.clear();
  });

  it("never substitutes historical tool edits for an unavailable baseline", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog
          open
          onOpenChange={() => {}}
          task={baseTask}
          items={[{ seq: 1, type: "tool_use", tool: "Edit", input: { file_path: "old.ts", old_string: "old", new_string: "new" } }]}
          agentName="Cursor"
        />
      </QueryClientProvider>,
    );
    fireEvent.click(await screen.findByRole("button", { name: "No baseline" }));
    await screen.findByText("This run has no baseline. Final file changes are unavailable.");
    expect(document.querySelector("[data-github-split-diff]")).toBeNull();
    client.clear();
  });

  it("unwinds Escape strictly from annotation composer -> selection range -> RunFileDiffView -> waterfall step -> dialog", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    const file = {
      id: "f1",
      rootId: "r1",
      path: "src/app.ts",
      change: "modified" as const,
      beforeBytes: 4,
      afterBytes: 9,
      beforeMode: "100644",
      afterMode: "100644",
      binary: false,
      bodyStatus: "available" as const,
      reason: "",
      bodySha256: "digest-1",
      insertions: 1,
      deletions: 1,
    };
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...readyWithFile,
      files: [file],
      insertionsTotal: 1,
      deletionsTotal: 1,
      statsComplete: true,
    });
    vi.mocked(api.getRunFileChangeBody).mockResolvedValue({
      ...file,
      before: "old line 1\nold line 2\n",
      after: "new line 1\nnew line 2\n",
    });
    const timedItems: TimelineItem[] = [
      { seq: 1, type: "tool_use", tool: "Bash", input: { command: "echo hi" }, created_at: "2026-06-08T08:00:00Z" },
      { seq: 2, type: "tool_result", tool: "Bash", output: "hi", created_at: "2026-06-08T08:00:02Z" },
    ];
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={onOpenChange} task={baseTask} items={timedItems} agentName="Cursor" />
      </QueryClientProvider>,
    );

    // Expand a waterfall step first to verify the full 3-layer stack.
    await user.click(screen.getByRole("button", { name: /^Bash.*echo hi/ }));
    expect(screen.getByRole("region", { name: "Bash" })).toBeInTheDocument();

    const chip = await screen.findByTestId("transcript-file-changes-chip");
    await user.click(chip);
    const fileTitle = await screen.findByTitle("repo / src/app.ts");
    await user.click(fileTitle.closest("button")!);

    // Layer 1a: Escape inside annotation composer closes composer and returns focus to the diff line.
    const lineBtn = await screen.findByRole("button", { name: "Annotate new line 1" });
    fireEvent.pointerDown(lineBtn, { button: 0 });
    fireEvent.pointerUp(document);
    const composer = await screen.findByTestId("run-diff-annotation-composer");
    fireEvent.keyDown(within(composer).getByLabelText("Comment"), { key: "Escape" });
    expect(screen.queryByTestId("run-diff-annotation-composer")).not.toBeInTheDocument();
    await waitFor(() => expect(document.activeElement).toBe(lineBtn));
    expect(screen.getByTestId("run-file-diff-view")).toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();

    // Layer 1b: Even if focus moved to Back to steps while composer is open, Escape still closes composer first.
    fireEvent.pointerDown(lineBtn, { button: 0 });
    fireEvent.pointerUp(document);
    await screen.findByTestId("run-diff-annotation-composer");
    const backBtn = screen.getByRole("button", { name: "Back to steps" });
    backBtn.focus();
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("run-diff-annotation-composer")).not.toBeInTheDocument();
    await waitFor(() => expect(document.activeElement).toBe(lineBtn));
    expect(screen.getByTestId("run-file-diff-view")).toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();

    // Selection range Escape: clears range only without exiting RunFileDiffView.
    lineBtn.focus();
    fireEvent.keyDown(lineBtn, { key: "ArrowDown", shiftKey: true });
    expect(lineBtn).toHaveAttribute("aria-pressed", "true");
    const line2Btn = screen.getByRole("button", { name: "Annotate new line 2" });
    expect(line2Btn).toHaveAttribute("aria-pressed", "true");
    fireEvent.keyDown(line2Btn, { key: "Escape" });
    expect(lineBtn).toHaveAttribute("aria-pressed", "false");
    expect(line2Btn).toHaveAttribute("aria-pressed", "false");
    expect(screen.getByTestId("run-file-diff-view")).toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();

    // Layer 2: With no composer or selection open, Escape exits RunFileDiffView and restores focus to the Layer 2 chip.
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("run-file-diff-view")).not.toBeInTheDocument();
    expect(chip).toHaveAttribute("aria-pressed", "false");
    expect(document.activeElement).toBe(chip);
    expect(onOpenChange).not.toHaveBeenCalled();

    // Layer 3a: Next Escape collapses inline step details and returns focus to the step row button.
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("region", { name: "Bash" })).not.toBeInTheDocument());
    expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Bash.*echo hi/ }));
    expect(onOpenChange).not.toHaveBeenCalled();

    // Layer 3b: Final Escape closes the dialog itself.
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledTimes(1);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    client.clear();
  });
});

describe("run file entry presence", () => {
  const readyNoFiles: RunFileChanges = {
    collectionId: "col-empty",
    status: "ready",
    reason: "",
    scope: "registered_workdir_roots",
    roots: [{ id: "r1", label: "repo", kind: "git", coverage: "complete", reason: "" }],
    files: [],
    filesTotal: 0,
    totalsComplete: true,
    nextCursor: null,
  };

  function renderEntry(dialogItems: TimelineItem[] = []) {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderWithI18n(
      <QueryClientProvider client={client}>
        <AgentTranscriptDialog open onOpenChange={() => {}} task={baseTask} items={dialogItems} agentName="Cursor" />
      </QueryClientProvider>,
    );
    return client;
  }

  it("hides the file entry when the snapshot proves the run changed no files", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue(readyNoFiles);
    const client = renderEntry();

    await waitFor(() => expect(api.listRunFileChanges).toHaveBeenCalledWith(baseTask.id, "0"));
    expect(screen.queryByTestId("transcript-file-changes-cell")).not.toBeInTheDocument();
    client.clear();
  });

  it("renders no file entry while the snapshot is still loading", () => {
    vi.mocked(api.listRunFileChanges).mockReturnValue(new Promise<RunFileChanges>(() => {}));
    renderEntry();

    expect(screen.queryByTestId("transcript-file-changes-cell")).not.toBeInTheDocument();
  });

  it("keeps a solid file entry when the snapshot records changes", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...readyNoFiles,
      files: [{
        id: "f1",
        rootId: "r1",
        path: "README.md",
        change: "modified",
        beforeBytes: 4,
        afterBytes: 9,
        beforeMode: "100644",
        afterMode: "100644",
        binary: false,
        bodyStatus: "available",
        reason: "",
      }],
      filesTotal: 1,
    });
    const client = renderEntry();

    const chip = (await screen.findByText("1 file")).closest("button")!;
    expect(chip).toHaveAttribute("aria-pressed", "false");
    expect(chip).toHaveTextContent("1 file");
    expect(screen.queryByText("+9")).not.toBeInTheDocument();
    expect(screen.queryByTestId("file-entry-partial-badge")).not.toBeInTheDocument();
    client.clear();
  });

  it("shows file count and line totals when the snapshot carries them", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...readyNoFiles,
      files: [{
        id: "f1",
        rootId: "r1",
        path: "README.md",
        change: "modified",
        beforeBytes: 4,
        afterBytes: 9,
        beforeMode: "100644",
        afterMode: "100644",
        binary: false,
        bodyStatus: "available",
        reason: "",
        insertions: 9,
        deletions: 4,
      }],
      filesTotal: 1,
      insertionsTotal: 9,
      deletionsTotal: 4,
      statsComplete: true,
    });
    const client = renderEntry();

    const count = await screen.findByText("1 file");
    const chip = count.closest("button")!;
    expect(chip).toHaveTextContent("+9");
    expect(chip).toHaveTextContent("−4");
    client.clear();
  });

  it.each([
    [{}, "fields absent"],
    [{ statsComplete: false, insertionsTotal: 5, deletionsTotal: 2 }, "stats incomplete"],
  ])("hides the line totals when they are not provable (%s)", async (extra: Record<string, unknown>, _label: string) => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...readyNoFiles,
      ...extra,
      files: [{
        id: "f1",
        rootId: "r1",
        path: "README.md",
        change: "modified",
        beforeBytes: 4,
        afterBytes: 9,
        beforeMode: "100644",
        afterMode: "100644",
        binary: false,
        bodyStatus: "available",
        reason: "",
      }],
      filesTotal: 1,
    });
    const client = renderEntry();

    expect(await screen.findByText("1 file")).toBeInTheDocument();
    expect(screen.queryByText("+9")).not.toBeInTheDocument();
    expect(screen.queryByText("−4")).not.toBeInTheDocument();
    client.clear();
  });

  it("marks a partial snapshot's entry with a warning badge", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...readyNoFiles,
      status: "partial",
      files: [{
        id: "f1",
        rootId: "r1",
        path: "README.md",
        change: "modified",
        beforeBytes: 4,
        afterBytes: 9,
        beforeMode: "100644",
        afterMode: "100644",
        binary: false,
        bodyStatus: "available",
        reason: "",
      }],
      filesTotal: 3,
    });
    const client = renderEntry();

    await screen.findByRole("button", { name: "Files this run changed" });
    expect(screen.getByTestId("file-entry-partial-badge")).toBeInTheDocument();
    client.clear();
  });

  it("spins the entry while the run is still collecting", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...readyNoFiles,
      status: "collecting",
    });
    const client = renderEntry();

    await screen.findByRole("button", { name: "Files this run changed" });
    expect(screen.getByTestId("file-entry-collecting-spinner")).toBeInTheDocument();
    client.clear();
  });

  it.each([
    ["legacy_no_baseline", "No baseline"],
    ["interrupted", "Collection interrupted"],
    ["invalid_response", "File changes unavailable"],
  ])("weakens the entry for an unavailable snapshot (%s)", async (reason, label) => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...readyNoFiles,
      status: "unavailable",
      reason,
    });
    const client = renderEntry();

    const chip = await screen.findByRole("button", { name: label });
    expect(chip).toHaveAttribute("aria-pressed", "false");
    client.clear();
  });

  it("still opens the panel from a weakened entry", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...readyNoFiles,
      status: "unavailable",
      reason: "interrupted",
    });
    const client = renderEntry();

    fireEvent.click(await screen.findByRole("button", { name: "Collection interrupted" }));
    expect(await screen.findByText("The run was interrupted; final file changes are temporarily unavailable.")).toBeInTheDocument();
    expect(api.listRunFileChanges).toHaveBeenCalledWith(baseTask.id, "0");
    client.clear();
  });
});

// The completeness indicator, #8182 / #8183. A truncation remark sits at the
// end of the output it describes and waits for the reader to reveal that end;
// unknown-ness belongs to the run, because one daemon produced all of it. The
// state matrix lives in build-timeline.test.ts.
describe("tool output completeness", () => {
  const SHORT = "line one";
  // Past ToolDetailSurface's fade threshold, so the body opens collapsed.
  const LONG = Array.from({ length: 40 }, (_, i) => `line ${i}`).join("\n");

  function run(output: string, output_truncated?: boolean): TimelineItem[] {
    return [
      { seq: 1, type: "tool_use", tool: "exec_command", input: { command: "cat big.log" } },
      { seq: 2, type: "tool_result", tool: "exec_command", output, output_truncated },
    ];
  }

  function openStep(items: TimelineItem[]) {
    renderDialog(items);
    fireEvent.click(screen.getByRole("button", { name: /cat big\.log/ }));
  }

  it("remarks at the end of an output the record could not keep whole", () => {
    openStep(run(SHORT, true));

    expect(screen.getByText(/only the beginning was kept/i)).toBeInTheDocument();
  });

  it("says nothing about an output the daemon measured as complete", () => {
    openStep(run(SHORT, false));

    expect(screen.queryByText(/only the beginning was kept/i)).not.toBeInTheDocument();
  });

  // The remark answers "was that all of it?", which is a question the reader
  // only has at the bottom. Showing it over a faded, half-shown body answers
  // ahead of the question and puts the words nowhere near the end they describe.
  it("waits for the body to be revealed before remarking", () => {
    openStep(run(LONG, true));
    expect(screen.queryByText(/only the beginning was kept/i)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Show all" }));

    expect(screen.getByText(/only the beginning was kept/i)).toBeInTheDocument();
  });

  // Regression guard: a warning badge next to the tool name announced the
  // caveat before the reader had asked the question.
  it("keeps the remark out of the step header", () => {
    openStep(run(SHORT, true));

    const header = screen.getByRole("button", { name: "Copy this step" }).closest("div");
    expect(header).toHaveTextContent("exec_command");
    expect(header).not.toHaveTextContent(/only the beginning was kept/i);
  });

  // A stored tool result is capped at 8192 bytes upstream, so the render clip
  // must never reach it: one remark, not a second reporting the rounding error.
  it("leaves a stored tool result with exactly one remark", () => {
    openStep(run("x".repeat(8192), true));
    fireEvent.click(screen.getByRole("button", { name: "Show all" }));

    expect(screen.getByText(/only the beginning was kept/i)).toBeInTheDocument();
    expect(screen.queryByText(/only the start is displayed/i)).not.toBeInTheDocument();
  });

  // Tool input has no server-side budget and keeps its existing render ceiling.
  // Nothing about how long an input renders is this change's business.
  it("still clips a tool input at its existing length", () => {
    renderDialog([
      {
        seq: 1,
        type: "tool_use",
        tool: "exec_command",
        input: { command: "echo", payload: "y".repeat(9000) },
      },
    ]);
    fireEvent.click(screen.getByRole("button", { name: /exec_command/ }));
    fireEvent.click(screen.getByRole("button", { name: "Show all" }));

    const body = screen.getByText(/only the start is displayed/i);
    expect(body.textContent).not.toMatch(/copy|whole record|everything that was saved/i);
  });

  // A record from before the flag existed says nothing at all. The viewer only
  // speaks when a daemon measured the output and found bytes missing; it never
  // volunteers that it cannot tell, in the transcript or above it.
  it("stays silent on a record whose completeness was never measured", () => {
    openStep(run(LONG, undefined));
    fireEvent.click(screen.getByRole("button", { name: "Show all" }));

    expect(screen.queryByText(/only the beginning was kept/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/cannot be confirmed|completeness/i)).not.toBeInTheDocument();
  });
});

describe("restricted tool details", () => {
  const hiddenRun: TimelineItem[] = [
    { seq: 1, type: "thinking", content: "Checking the deploy config" },
    { seq: 2, type: "tool_use", tool: "Bash", detailsHidden: true },
    { seq: 3, type: "tool_result", tool: "Bash", detailsHidden: true },
    { seq: 4, type: "text", content: "Deploy config looks right." },
  ];

  afterEach(() => {
    vi.mocked(api.getAgent).mockResolvedValue(null as never);
  });

  it("shows a withheld call as hidden, keeping its name and the reasoning around it", () => {
    renderDialog(hiddenRun);

    const row = screen.getByRole("button", { name: /Bash/ });
    expect(row).toHaveTextContent("Hidden");
    expect(screen.getByText("Tool details hidden")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Checking the deploy config/ })).toBeInTheDocument();
  });

  it("explains in the inspector why a withheld call has nothing to show", () => {
    renderDialog(hiddenRun);
    fireEvent.click(screen.getByRole("button", { name: /Bash/ }));

    expect(screen.getByText("Tool input and output are hidden")).toBeInTheDocument();
    expect(screen.getByText("Only this agent's owner and workspace admins can see them.")).toBeInTheDocument();
    expect(screen.queryByText("Input")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Copy this step" })).not.toBeInTheDocument();
  });

  it("marks a folded group of withheld calls as hidden", () => {
    renderDialog(
      [1, 3, 5].flatMap((seq): TimelineItem[] => [
        { seq, type: "tool_use", tool: "Grep", detailsHidden: true },
        { seq: seq + 1, type: "tool_result", tool: "Grep", detailsHidden: true },
      ]),
    );

    const group = screen.getByRole("button", { name: /Grep/, expanded: false });
    expect(group).toHaveTextContent("Hidden");
  });

  it("tells someone allowed the details that others cannot see them", async () => {
    vi.mocked(api.getAgent).mockResolvedValue({ id: "agent-1", tool_details_visibility: "restricted" } as never);
    renderDialog(items, { task: { ...baseTask, agent_id: "agent-1" } });

    expect(await screen.findByText("Tool details visible to owner and admins only")).toBeInTheDocument();
    expect(screen.queryByText("Hidden")).not.toBeInTheDocument();
  });

  it("says nothing for an agent that does not restrict its tool details", () => {
    renderDialog(items);

    expect(screen.queryByText("Tool details hidden")).not.toBeInTheDocument();
    expect(screen.queryByText("Tool details visible to owner and admins only")).not.toBeInTheDocument();
  });
});

describe("file changes under run-log privacy", () => {
  const hiddenChanges: RunFileChanges = {
    collectionId: "col-hidden",
    status: "ready",
    reason: "",
    scope: "registered_workdir_roots",
    roots: [],
    files: [],
    filesTotal: 2,
    totalsComplete: true,
    nextCursor: null,
    insertionsTotal: 5,
    deletionsTotal: 1,
    statsComplete: true,
    detailsHidden: true,
  };

  it("shows a locked count to a viewer who may not see tool details, and a card saying who can", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue(hiddenChanges);
    renderDialog(
      [{ seq: 1, type: "tool_use", tool: "Bash", detailsHidden: true }],
      { task: { ...baseTask, agent_id: "agent-1" } },
    );

    const chip = (await screen.findByText("2 files · Hidden")).closest("button")!;
    expect(chip).not.toHaveTextContent("+5");
    fireEvent.click(chip);

    expect(await screen.findByText("File changes are hidden")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Only Codex's owner and workspace owners and admins can see which files this run changed and how.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Diff layout" })).not.toBeInTheDocument();
  });

  it("shows no file chip once the run's log is cleared", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...hiddenChanges,
      detailsHidden: undefined,
      files: [],
      filesTotal: 2,
    });
    renderDialog(items, {
      task: { ...baseTask, transcript_purged_at: "2026-06-08T09:00:00Z", transcript_purged_by: "user-1" },
    });

    await screen.findByText(/Run log cleared by Ada/);
    await waitFor(() => expect(api.listRunFileChanges).toHaveBeenCalled());
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(screen.queryByText("2 files")).not.toBeInTheDocument();
    // Nothing left to report in the file-changes summary cell.
    expect(screen.queryByTestId("transcript-file-changes-cell")).not.toBeInTheDocument();
  });

  it("shows no file chip when the server reports the log was cleared", async () => {
    vi.mocked(api.listRunFileChanges).mockResolvedValue({
      ...hiddenChanges,
      detailsHidden: undefined,
      status: "unavailable",
      reason: "log_cleared",
      filesTotal: 0,
    });
    renderDialog();

    await waitFor(() => expect(api.listRunFileChanges).toHaveBeenCalled());
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
    expect(screen.queryByText("File changes unavailable")).not.toBeInTheDocument();
  });

  it("warns that clearing the log deletes the run's file changes too", async () => {
    memberRole.current = "admin";
    renderDialog();
    fireEvent.click(screen.getByRole("button", { name: "Clear run log" }));
    expect(
      within(await screen.findByRole("alertdialog")).getByText(/the files the run changed/),
    ).toBeInTheDocument();
  });
});

describe("clearing a run's log", () => {
  it("lets an admin clear a finished run after confirming", async () => {
    memberRole.current = "admin";
    vi.mocked(api.purgeTaskTranscript).mockResolvedValue({
      transcript_purged_at: "2026-06-08T09:00:00Z",
      transcript_purged_by: "user-1",
      messages_deleted: 3,
    });
    const onTranscriptPurged = vi.fn();
    renderDialog(items, { onTranscriptPurged });

    fireEvent.click(screen.getByRole("button", { name: "Clear run log" }));
    const confirm = await screen.findByRole("alertdialog");
    expect(within(confirm).getByText(/can't be undone/)).toBeInTheDocument();
    expect(api.purgeTaskTranscript).not.toHaveBeenCalled();

    fireEvent.click(within(confirm).getByRole("button", { name: "Clear log" }));

    expect(await screen.findByText(/Run log cleared by Ada/)).toBeInTheDocument();
    expect(api.purgeTaskTranscript).toHaveBeenCalledWith("task-1");
    expect(onTranscriptPurged).toHaveBeenCalledOnce();
    expect(screen.queryByTestId("rich-content")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Clear run log" })).not.toBeInTheDocument();
  });

  it("reads a cleared log from a response missing its fields as cleared by the caller", async () => {
    memberRole.current = "admin";
    vi.mocked(api.purgeTaskTranscript).mockResolvedValue({
      transcript_purged_at: null,
      transcript_purged_by: "",
      messages_deleted: 0,
    });
    renderDialog();

    fireEvent.click(screen.getByRole("button", { name: "Clear run log" }));
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Clear log" }));

    const notice = await screen.findByText(/Run log cleared by Ada/);
    expect(notice.textContent).not.toMatch(/Invalid Date/);
  });

  it("forgets a clear when the dialog moves on to another run", async () => {
    memberRole.current = "admin";
    vi.mocked(api.purgeTaskTranscript).mockResolvedValue({
      transcript_purged_at: "2026-06-08T09:00:00Z",
      transcript_purged_by: "user-1",
      messages_deleted: 3,
    });
    const view = renderDialog();
    fireEvent.click(screen.getByRole("button", { name: "Clear run log" }));
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Clear log" }));
    await screen.findByText(/Run log cleared by Ada/);

    view.rerender(
      <QueryClientProvider client={new QueryClient()}>
        <AgentTranscriptDialog open onOpenChange={vi.fn()} task={{ ...baseTask, id: "task-2" }} items={items} agentName="Codex" />
      </QueryClientProvider>,
    );

    expect(screen.queryByText(/Run log cleared by/)).not.toBeInTheDocument();
    expect(screen.getByTestId("rich-content")).toBeInTheDocument();
  });

  it("keeps the log when the confirmation is cancelled", async () => {
    memberRole.current = "owner";
    renderDialog();

    fireEvent.click(screen.getByRole("button", { name: "Clear run log" }));
    const confirm = await screen.findByRole("alertdialog");
    fireEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));

    expect(api.purgeTaskTranscript).not.toHaveBeenCalled();
    expect(screen.getByTestId("rich-content")).toBeInTheDocument();
  });

  it("offers nothing to a plain member or on a run still going", () => {
    renderDialog();
    expect(screen.queryByRole("button", { name: "Clear run log" })).not.toBeInTheDocument();

    cleanup();
    memberRole.current = "admin";
    renderDialog([], { task: liveTask, isLive: true });
    expect(screen.queryByRole("button", { name: "Clear run log" })).not.toBeInTheDocument();
  });

  it("says who cleared a run that was cleared earlier", () => {
    memberRole.current = "admin";
    renderDialog(items, {
      task: { ...baseTask, transcript_purged_at: "2026-06-08T09:00:00Z", transcript_purged_by: "user-1" },
    });

    expect(screen.getByText(/Run log cleared by Ada/)).toBeInTheDocument();
    expect(screen.queryByTestId("rich-content")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Clear run log" })).not.toBeInTheDocument();
  });
});

describe("steering replies in the full log", () => {
  const steer: DeliveredSteer = {
    id: "reply-1", actorType: "user", actorId: "user-1",
    content: "Check the boundary case.\nPreserve the original test.",
    deliveredAt: "2026-06-08T08:00:20Z",
  };
  const orderedItems: TimelineItem[] = [
    { seq: 1, type: "text", content: "Before delivery", created_at: "2026-06-08T08:00:10Z" },
    { seq: 2, type: "text", content: "After delivery", created_at: "2026-06-08T08:00:30Z" },
  ];

  it("shows the full reply, actual author and delivery timestamp between agent steps", () => {
    renderDialog(orderedItems, { steers: [steer] });
    const row = screen.getByText("Message added by Ada").closest("[data-steer-comment]")!;
    expect(row).toHaveTextContent("Check the boundary case. Preserve the original test.");
    expect(row.querySelector("time")).toHaveAttribute("dateTime", steer.deliveredAt);
    const contents = screen.getAllByTestId("rich-content");
    expect(contents.map((node) => node.textContent)).toEqual(["Before delivery", steer.content, "After delivery"]);
  });

  it("searches reply bodies and authors, and offers a separate message facet", () => {
    renderDialog(orderedItems, { steers: [steer] });
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: "Added message" }));
    expect(screen.getAllByTestId("rich-content")).toHaveLength(1);
    fireEvent.change(screen.getByLabelText("Search this run..."), { target: { value: "Ada" } });
    expect(screen.getByText("Message added by Ada")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Search this run..."), { target: { value: "boundary case" } });
    expect(screen.getByText("Message added by Ada")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Search this run..."), { target: { value: "absent word" } });
    expect(screen.queryByText("Message added by Ada")).not.toBeInTheDocument();
  });

  it("copies replies in the chosen order with timestamps, authors and secret redaction", async () => {
    useTranscriptViewStore.setState({ sortDirection: "newest_first" });
    renderDialog(orderedItems, { steers: [{ ...steer, content: `${steer.content}\napi_key=sk-secret-value` }] });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Copy all" })); });
    const copied = copyTextMock.mock.calls[0]![0] as string;
    expect(copied.indexOf("After delivery")).toBeLessThan(copied.indexOf("Message added by Ada"));
    expect(copied.indexOf("Message added by Ada")).toBeLessThan(copied.indexOf("Before delivery"));
    expect(copied).toContain("[2026-06-08T08:00:20.000Z] [Message added by Ada]");
    expect(copied).toContain("Preserve the original test.");
    expect(copied).not.toContain("sk-secret-value");
    expect(screen.queryByText(/sk-secret-value/)).not.toBeInTheDocument();
  });

  it("loads receipts for other entry points and updates an already open log on delivery", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } });
    renderWithI18n(<QueryClientProvider client={client}>
      <AgentTranscriptDialog open onOpenChange={vi.fn()} task={liveTask} items={orderedItems} agentName="Codex" isLive />
    </QueryClientProvider>);
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(api.listTimeline).toHaveBeenCalledWith(baseTask.issue_id, expect.anything());
    const reply: TimelineEntry = {
      type: "comment", id: steer.id, actor_type: steer.actorType, actor_id: steer.actorId,
      content: steer.content, created_at: "2026-06-08T08:00:15Z",
      supplements: [{ task_id: baseTask.id, status: "pending" }],
    };
    act(() => client.setQueryData(issueKeys.timeline(baseTask.issue_id), [reply]));
    expect(screen.queryByText("Message added by Ada")).not.toBeInTheDocument();
    await act(async () => {
      client.setQueryData(issueKeys.timeline(baseTask.issue_id), [{
        ...reply, supplements: [{ task_id: baseTask.id, status: "delivered", delivered_at: steer.deliveredAt }],
      }]);
    });
    await waitFor(() => expect(screen.getByText("Message added by Ada")).toBeInTheDocument());
    expect(screen.getAllByTestId("rich-content")).toHaveLength(3);
    client.clear();
  });

  it("marks only the chronologically latest prose step as streaming while a run is live", () => {
    const items: TimelineItem[] = [
      { seq: 1, type: "text", content: "Earlier prose", created_at: "2026-06-08T08:00:01Z" },
      { seq: 2, type: "tool_use", tool: "Bash", input: { command: "ls" }, created_at: "2026-06-08T08:00:05Z" },
      { seq: 3, type: "tool_result", tool: "Bash", output: "ok", created_at: "2026-06-08T08:00:06Z" },
      { seq: 4, type: "text", content: "Streaming tail", created_at: "2026-06-08T08:00:10Z" },
    ];

    // Newest-first flips visual order, yet the chronologically latest step
    // must still be the only row receiving `phase="streaming"`.
    useTranscriptViewStore.setState({ sortDirection: "newest_first" });
    const live = renderDialog(items, { task: liveTask, isLive: true });
    const liveNodes = screen.getAllByTestId("rich-content");
    expect(
      liveNodes.map((node) => ({ text: node.textContent, phase: node.getAttribute("data-phase") })),
    ).toEqual([
      { text: "Streaming tail", phase: "streaming" },
      { text: "Earlier prose", phase: "settled" },
    ]);
    live.unmount();

    // Once the run settles, every prose row receives `phase="settled"`.
    renderDialog(items, { task: baseTask, isLive: false });
    expect(
      screen.getAllByTestId("rich-content").every((node) => node.getAttribute("data-phase") === "settled"),
    ).toBe(true);
  });

  it("treats prose before a trailing tool_result as settled in both chronological and newest_first order", () => {
    const items: TimelineItem[] = [
      { seq: 1, type: "tool_use", tool: "Bash", callId: "call-1", input: { command: "ls" }, created_at: "2026-06-08T08:00:01Z" },
      { seq: 2, type: "text", content: "```html\n<div>unclosed before result", created_at: "2026-06-08T08:00:03Z" },
      { seq: 3, type: "tool_result", tool: "Bash", callId: "call-1", output: "ok", created_at: "2026-06-08T08:00:05Z" },
    ];

    for (const sortDirection of ["chronological", "newest_first"] as const) {
      useTranscriptViewStore.setState({ sortDirection });
      const view = renderDialog(items, { task: liveTask, isLive: true });
      const node = screen.getByTestId("rich-content");
      expect(node.getAttribute("data-phase"), sortDirection).toBe("settled");
      view.unmount();
    }
  });
});
