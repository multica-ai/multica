import { cleanup, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import en from "../../locales/en/issues.json";
import type { AgentTask, InboxItem } from "@multica/core/types";

const mockState = vi.hoisted(() => ({
  snapshot: [] as unknown[],
  summaries: [] as unknown[],
  paused: [] as unknown[],
  inbox: [] as InboxItem[],
}));

vi.mock("./wakeup-condition-names", () => ({
  useConditionNames: () => ({ status: (key: string) => key, label: () => undefined, property: () => undefined, actor: (_type: string, id: string) => id }),
}));
vi.mock("../../common/use-viewing-timezone", () => ({
  useViewingTimezone: () => "UTC",
}));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/agents", () => ({
  agentTaskSnapshotOptions: (wsId: string) => ({
    queryKey: ["agents", "task-snapshot", wsId],
  }),
}));

vi.mock("../../agents/components/agent-avatar-stack", () => ({
  AgentAvatarStack: ({ agentIds, className }: { agentIds: string[]; className?: string }) => (
    <div data-testid="agent-avatar-stack" className={className}>{agentIds.length}</div>
  ),
}));

vi.mock("../../agents/components/agent-activity-hover-content", () => ({
  AgentActivityHoverContent: () => <div data-testid="activity-hover" />,
}));

vi.mock("../../i18n", () => {
  const pluralProxy = (obj: Record<string, unknown>): unknown =>
    new Proxy(obj, {
      get(target, prop: string) {
        if (prop in target) {
          const val = target[prop];
          return val && typeof val === "object"
            ? pluralProxy(val as Record<string, unknown>)
            : val;
        }
        if (`${prop}_other` in target || `${prop}_one` in target) {
          return (count: number) =>
            (count === 1 ? target[`${prop}_one`] : target[`${prop}_other`]) ??
            target[`${prop}_other`];
        }
        return undefined;
      },
    });
  const proxiedEn = pluralProxy(en as unknown as Record<string, unknown>) as typeof en;
  return {
    useT: () => ({
      t: (
        selector: (strings: typeof en) => string | ((count: number) => string),
        params: Record<string, unknown> = {},
      ) => {
        const raw = selector(proxiedEn);
        const template = typeof raw === "function" ? raw(Number(params.count ?? 0)) : raw;
        return template.replace(/{{(\w+)}}/g, (_, key: string) =>
          String(params[key] ?? ""),
        );
      },
    }),
    useLocale: () => "en",
  };
});

// The hover card only portals its content once open, so absence of the body
// cannot distinguish "closed" from "not wired up". Mock the primitive instead
// and assert on the wrapper itself.
vi.mock("@multica/ui/components/ui/hover-card", () => ({
  HoverCard: ({ children }: { children: React.ReactNode }) => (
    <div data-testid="hover-card">{children}</div>
  ),
  HoverCardTrigger: ({
    children,
    delay,
    closeDelay,
  }: {
    children: React.ReactNode;
    delay?: number;
    closeDelay?: number;
  }) => (
    <span
      data-testid="hover-card-trigger"
      data-delay={String(delay)}
      data-close-delay={String(closeDelay)}
    >
      {children}
    </span>
  ),
  HoverCardContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
}));

vi.mock("@tanstack/react-query", async () => {
  const actual = await vi.importActual<typeof import("@tanstack/react-query")>(
    "@tanstack/react-query",
  );
  return {
    ...actual,
    useQuery: (opts: {
      queryKey?: readonly unknown[];
      enabled?: boolean;
      select?: (data: unknown) => unknown;
    }) => {
      if (opts.enabled === false) return { data: undefined };
      if (opts.queryKey?.[1] === "task-snapshot") {
        return {
          data: opts.select
            ? opts.select(mockState.snapshot)
            : mockState.snapshot,
        };
      }
      if (opts.queryKey?.[0] === "issue-wakeup-paused")
        return {
          data: opts.select ? opts.select(mockState.paused) : mockState.paused,
        };
      if (opts.queryKey?.[0] === "issue-wakeup-summaries")
        return {
          data: opts.select
            ? opts.select(mockState.summaries)
            : mockState.summaries,
        };
      if (opts.queryKey?.[0] === "inbox" && opts.queryKey?.[2] === "list")
        return {
          data: opts.select ? opts.select(mockState.inbox) : mockState.inbox,
        };
      return { data: undefined };
    },
  };
});

import { IssueAgentActivityIndicator } from "./issue-agent-activity-indicator";

function makeTask(overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id: "task-1",
    agent_id: "agent-1",
    runtime_id: "runtime-1",
    issue_id: "issue-1",
    status: "running",
    priority: 0,
    dispatched_at: null,
    started_at: "2026-06-08T08:00:00Z",
    completed_at: null,
    result: null,
    error: null,
    created_at: "2026-06-08T08:00:00Z",
    ...overrides,
  };
}

beforeEach(() => {
  mockState.paused = [];
  mockState.inbox = [];
  cleanup();
  mockState.snapshot = [makeTask()];
  mockState.summaries = [];
});

describe("IssueAgentActivityIndicator", () => {
  it("wraps the badge in a hover card by default", () => {
    render(<IssueAgentActivityIndicator issueId="issue-1" />);

    expect(screen.getByTestId("hover-card")).not.toBeNull();
    expect(screen.getByTestId("agent-avatar-stack")).not.toBeNull();
  });

  it("opens the card on a deliberate dwell, not on pointer travel", () => {
    render(<IssueAgentActivityIndicator issueId="issue-1" />);

    const trigger = screen.getByTestId("hover-card-trigger");
    expect(Number(trigger.getAttribute("data-delay"))).toBeGreaterThan(600);
    expect(Number(trigger.getAttribute("data-close-delay"))).toBeLessThan(300);
  });

  it("renders the badge without a hover card when hoverCard is false", () => {
    render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);

    expect(screen.queryByTestId("hover-card")).toBeNull();
    expect(screen.queryByTestId("hover-card-trigger")).toBeNull();
    // The cue itself survives — only the popup behind it is dropped.
    expect(screen.getByTestId("agent-avatar-stack")).not.toBeNull();
    expect(screen.getByText("Working", { ignore: '[aria-hidden="true"] *' })).not.toBeNull();
  });

  it("renders nothing when no agent is on the issue", () => {
    mockState.snapshot = [];
    const { container } = render(
      <IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />,
    );

    expect(container.firstChild).toBeNull();
  });
});

const eventSummary = {
  id: "wake-1",
  issue_id: "issue-1",
  agent_id: "agent-1",
  agent_name: "Emacs",
  kind: "event",
  mode: "continuous",
  event_types: ["task.completed"],
  timezone: "UTC",
  next_fire_at: null,
  active_count: 2,
  event_count: 2,
};
it("shows waiting and aggregate count even without an active run", () => {
  mockState.snapshot = [];
  mockState.summaries = [eventSummary];
  render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);
  // The cue says what the issue waits for, in a few words.
  expect(screen.getByText("Waiting for a run to end")).toBeInTheDocument();
  expect(screen.getByText("+1")).toBeInTheDocument();
  expect(screen.queryByTestId("agent-avatar-stack")).toBeNull();
});
it("names the person a reply wait is for", () => {
  mockState.snapshot = [];
  mockState.summaries = [{ ...eventSummary, event_types: ["comment.created"], filter_actor_type: "member", filter_actor_id: "u1", filter_actor_name: "Jiayuan" }];
  render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);
  expect(screen.getByText("Waiting for Jiayuan to reply")).toBeInTheDocument();
});
it("flags a rule the platform paused when nothing else is waiting", () => {
  mockState.snapshot = [];
  mockState.summaries = [];
  mockState.paused = [{ issue_id: "issue-1", id: "wake-9", agent_id: "agent-1", paused_reason: "loop" }];
  render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);
  expect(screen.getByText("Wakeup paused")).toBeInTheDocument();
});
it("prioritizes active runs, marking wakeup origin separately from future count", () => {
  mockState.snapshot = [
    makeTask(),
    makeTask({ id: "task-2", status: "deferred", wakeup_id: "wake-2" }),
  ];
  mockState.summaries = [eventSummary];
  render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);
  expect(screen.getByText("Working", { ignore: '[aria-hidden="true"] *' })).toBeInTheDocument();
  expect(screen.getByLabelText("Triggered by wakeup")).toBeInTheDocument();
  expect(screen.getByText("+2")).toBeInTheDocument();
  expect(screen.queryByText("Waiting for trigger")).toBeNull();
});
it("does not expose another issue's wakeups", () => {
  mockState.snapshot = [];
  mockState.summaries = [{ ...eventSummary, issue_id: "other-issue" }];
  const { container } = render(
    <IssueAgentActivityIndicator issueId="issue-1" />,
  );
  expect(container.firstChild).toBeNull();
});
it("shows deferred wakeup retries as queued", () => {
  mockState.snapshot = [makeTask({ status: "deferred", wakeup_id: "wake-1" })];
  render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);
  expect(screen.getByText("Queued")).toBeInTheDocument();
});
it("lets a waiting label truncate so it cannot push its neighbours out (MUL-12021)", () => {
  mockState.snapshot = [];
  mockState.summaries = [eventSummary];
  const { container } = render(
    <IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />,
  );
  const badge = container.firstElementChild;
  expect(badge).toHaveClass("min-w-0", "shrink-[9999]");
  expect(badge).not.toHaveClass("shrink-0");
  expect(badge?.querySelector("svg")).toHaveClass("shrink-0");
  expect(screen.getByText("+1")).toHaveClass("shrink-0");
  // The full text comes from a tooltip that opens only when it is cut off, not
  // from a native title that would repeat text already in view.
  expect(screen.getByText("Waiting for a run to end")).not.toHaveAttribute("title");
});
it.each([
  ["Working", "running"],
  ["Queued", "queued"],
] as const)("truncates only the text of a %s badge (MUL-12021)", (label, status) => {
  mockState.snapshot = [makeTask({ status })];
  mockState.summaries = [eventSummary];
  const { container } = render(
    <IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />,
  );
  expect(container.firstElementChild).toHaveClass("min-w-0");
  expect(container.firstElementChild).not.toHaveClass("shrink-0");
  // Yields after the waiting sentence and the row's text, not with them.
  expect(container.firstElementChild).not.toHaveClass("shrink-[9999]");
  expect(screen.getByTestId("agent-avatar-stack")).toHaveClass("shrink-0");
  expect(screen.getByText("+2")).toHaveClass("shrink-0");
  expect(
    screen.getByText(label, { ignore: '[aria-hidden="true"] *' }),
  ).toHaveClass("truncate");
});

function makeInboxMention(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "user-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "mentioned",
    severity: "action_required",
    issue_id: "issue-1",
    title: "Mika mentioned you in PROJ-101",
    body: "Ready for your sign-off on the API schema.",
    issue_status: "in_progress",
    read: false,
    archived: false,
    created_at: "2026-12-31T09:00:00Z",
    details: null,
    ...overrides,
  };
}

describe("IssueAgentActivityIndicator Needs you state", () => {
  it("shows Needs you with hover excerpt when an unsettled mention waits on the viewer", () => {
    mockState.snapshot = [];
    mockState.inbox = [makeInboxMention()];
    render(<IssueAgentActivityIndicator issueId="issue-1" />);
    expect(screen.getByText("Needs you")).toBeInTheDocument();
    expect(screen.getByText("Mika mentioned you in PROJ-101")).toBeInTheDocument();
    expect(screen.getByText("Ready for your sign-off on the API schema.")).toBeInTheDocument();
  });

  it("shows Needs you for an unanswered agent_question card", () => {
    mockState.snapshot = [];
    mockState.inbox = [
      makeInboxMention({
        type: "agent_question",
        title: "Squad leader asked a question",
        body: "Proceed with staging deploy?",
      }),
    ];
    render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);
    expect(screen.getByText("Needs you")).toBeInTheDocument();
  });

  it("keeps Working ahead of Needs you while an agent run is active", () => {
    mockState.snapshot = [makeTask({ status: "running" })];
    mockState.inbox = [makeInboxMention()];
    render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);
    expect(screen.getByText("Working", { ignore: '[aria-hidden="true"] *' })).toBeInTheDocument();
    expect(screen.queryByText("Needs you")).toBeNull();
  });

  it("shows Needs you ahead of scheduled wakeups while keeping the wakeup count", () => {
    mockState.snapshot = [];
    mockState.summaries = [eventSummary];
    mockState.inbox = [makeInboxMention()];
    render(<IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} />);
    expect(screen.getByText("Needs you")).toBeInTheDocument();
    expect(screen.getByText("+2")).toBeInTheDocument();
    expect(screen.queryByText("Waiting for a run to end")).toBeNull();
  });

  it("suppresses Needs you when showNeedsYou is false", () => {
    mockState.snapshot = [];
    mockState.inbox = [makeInboxMention()];
    const { container } = render(
      <IssueAgentActivityIndicator issueId="issue-1" hoverCard={false} showNeedsYou={false} />,
    );
    expect(container.firstChild).toBeNull();
  });
});
