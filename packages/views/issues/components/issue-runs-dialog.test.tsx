// @vitest-environment jsdom

import { act, cleanup, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AgentTask, TaskUsage } from "@multica/core/types";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { issueKeys } from "@multica/core/issues/queries";
import { useCustomPricingStore } from "@multica/core/runtimes/custom-pricing-store";
import { setServerPriceResolverForTest } from "@multica/core/runtimes/server-pricing";
import { installDefaultServerPriceResolver } from "../../test/setup";
import { renderWithI18n } from "../../test/i18n";

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));

vi.mock("../../common/task-transcript", () => ({
  TranscriptButton: ({ title }: { title?: string }) => (
    <button type="button">{title ?? "Transcript"}</button>
  ),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Lambda" }),
}));

// The real label loads the issue's wakeup rules; the row only needs to use it.
vi.mock("./wakeup-source-chip", () => ({
  WakeupRunLabel: ({ render }: { render: (label: string) => React.ReactNode }) =>
    render("Wakeup · When CI finishes"),
}));

import { IssueRunsDialog } from "./issue-runs-dialog";

function makeTask(overrides: Partial<AgentTask> = {}): AgentTask {
  return {
    id: "task-1",
    agent_id: "agent-1",
    runtime_id: "runtime-1",
    issue_id: "issue-1",
    status: "completed",
    priority: 0,
    dispatched_at: null,
    started_at: "2026-09-27T09:00:00",
    completed_at: "2026-09-27T09:30:00",
    result: null,
    error: null,
    created_at: "2026-09-27T08:59:00",
    trigger_summary: "Initial run",
    ...overrides,
  };
}

// claude-opus-5 at 5 / 25 / 0.50 / 6.25 per million: 1M output = $25.
function usage(overrides: Partial<TaskUsage> = {}): TaskUsage {
  return {
    provider: "anthropic",
    model: "claude-opus-5",
    input_tokens: 0,
    output_tokens: 1_000_000,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    ...overrides,
  };
}

function open(tasks: AgentTask[], locale?: "zh-Hans") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  queryClient.setQueryData([...issueKeys.tasks("issue-1"), "history"], tasks);
  return renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <IssueRunsDialog
        open
        onOpenChange={() => {}}
        issueId="issue-1"
        identifier="MUL-7680"
        issueTitle="Issue wakeups v2"
      />
    </QueryClientProvider>,
    { locale },
  );
}

beforeEach(() => {
  cleanup();
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date("2026-09-27T18:00:00"));
});

afterEach(() => {
  vi.useRealTimers();
  useCustomPricingStore.setState({ pricings: {} });
  cleanup();
});

describe("IssueRunsDialog", () => {
  it("names the issue and sums what the runs spent and took", () => {
    open([
      makeTask({ id: "a", usage: [usage()] }),
      makeTask({
        id: "b",
        status: "failed",
        started_at: "2026-09-26T10:00:00",
        completed_at: "2026-09-26T10:15:00",
        usage: [usage({ output_tokens: 200_000 })],
      }),
    ]);

    expect(screen.getByRole("heading", { name: "Runs" })).toBeInTheDocument();
    expect(screen.getByText("MUL-7680 · Issue wakeups v2")).toBeInTheDocument();
    // $25 + $5, 1.2M output tokens, 30m + 15m of agent time over 23h 30m.
    const stat = (label: string) => screen.getByRole("group", { name: label });
    expect(stat("Spent")).toHaveTextContent("$30.00");
    expect(stat("Tokens")).toHaveTextContent("1.2M");
    expect(stat("Output")).toHaveTextContent("1.2M");
    expect(stat("Agent time")).toHaveTextContent("45m· 23h 30m elapsed");
    expect(screen.getByText(/1 failed/)).toBeInTheDocument();
    expect(
      screen.getByRole("img", { name: "Run activity: $30.00 across 2 runs" }),
    ).toBeInTheDocument();
  });

  it("splits the spend by agent and by model", () => {
    open([makeTask({ usage: [usage()] })]);

    const byModel = screen.getByRole("region", { name: "By model" });
    expect(within(byModel).getByText("Opus 5")).toBeInTheDocument();
    expect(within(byModel).getByTitle("claude-opus-5")).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "By agent" })).getByText("Lambda")).toBeInTheDocument();
  });

  it("groups runs by day, newest first, with each day's total", () => {
    open([
      makeTask({ id: "old", trigger_summary: "Older run", started_at: "2026-09-26T10:00:00", completed_at: "2026-09-26T10:15:00", usage: [usage({ output_tokens: 200_000 })] }),
      makeTask({ id: "new", trigger_summary: "Newer run", usage: [usage()] }),
    ]);

    const today = screen.getByRole("region", { name: "Today" });
    const yesterday = screen.getByRole("region", { name: "Yesterday" });
    expect(within(today).getByText("Newer run")).toBeInTheDocument();
    expect(within(today).getByText("1 run · 30m · 1M tokens · $25.00")).toBeInTheDocument();
    expect(within(yesterday).getByText("Older run")).toBeInTheDocument();
    expect(
      today.compareDocumentPosition(yesterday) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("quotes what a person said and cleans the snapshot's markdown", () => {
    open([
      makeTask({
        trigger_comment_id: "comment-1",
        trigger_summary: "@Lambda fix conflicts &amp; ci",
        usage: [usage()],
      }),
    ]);

    expect(screen.getByText("“@Lambda fix conflicts & ci”")).toBeInTheDocument();
  });

  it("shows no figure — not $0 — for a run without usage", () => {
    open([
      makeTask({ id: "priced", usage: [usage()] }),
      makeTask({ id: "unpriced", status: "cancelled", started_at: "2026-09-27T10:00:00", completed_at: "2026-09-27T10:00:05" }),
    ]);

    expect(screen.getByTitle("No usage recorded")).toHaveTextContent("—");
    expect(screen.queryByText("$0.00")).not.toBeInTheDocument();
    expect(screen.getByText("Cancelled")).toBeInTheDocument();
  });

  it("gives every terminal run a status a screen reader can read", () => {
    // Completed rows show their duration; the status word must still be there.
    open([
      makeTask({ id: "ok", usage: [usage()] }),
      makeTask({ id: "bad", status: "failed", started_at: "2026-09-27T11:00:00", completed_at: "2026-09-27T11:05:00", usage: [usage()] }),
    ]);

    expect(screen.getByText("Completed")).toHaveClass("sr-only");
    expect(screen.getByText("Failed")).toBeInTheDocument();
  });

  it("flags models with no price on file", () => {
    open([makeTask({ usage: [usage({ provider: "acme", model: "made-up-model" })] })]);

    expect(screen.getByText(/No price on file for acme\/made-up-model/)).toBeInTheDocument();
  });

  it("re-prices when a custom model rate is saved", () => {
    // `estimateCost` reads the custom-rate store imperatively, so nothing
    // re-renders the dialog on a rate change unless it subscribes.
    open([
      makeTask({
        usage: [usage({ provider: "acme", model: "made-up-model", output_tokens: 0, input_tokens: 1_000_000 })],
      }),
    ]);
    expect(screen.queryByText("$7.00")).not.toBeInTheDocument();

    act(() => {
      useCustomPricingStore.getState().setCustomPricing("acme/made-up-model", {
        input: 7,
        output: 0,
        cacheRead: 0,
        cacheWrite: 0,
      });
    });

    expect(screen.getAllByText("$7.00").length).toBeGreaterThan(0);
  });

  // jsdom does not lay out; give the plot a width so pointer x maps to a run.
  function layOut(plot: HTMLElement) {
    plot.getBoundingClientRect = () => ({ left: 0, width: 1000, top: 0, height: 200, right: 1000, bottom: 200, x: 0, y: 0, toJSON: () => ({}) });
  }
  const plotOf = () => screen.getByRole("img").children[0] as HTMLElement;
  const hoverCard = (plot: HTMLElement) => plot.querySelector("[data-hover-card]") as HTMLElement | null;
  const twoRuns = () => [
    makeTask({ id: "early", trigger_summary: "Early run", started_at: "2026-09-26T09:00:00", completed_at: "2026-09-26T09:30:00", usage: [usage()] }),
    makeTask({ id: "late", trigger_summary: "Late run", started_at: "2026-09-27T15:00:00", completed_at: "2026-09-27T15:10:00", usage: [usage({ output_tokens: 200_000 })] }),
  ];

  it("draws one bar per run, oldest first, with days as dividers", () => {
    open([
      ...twoRuns(),
      makeTask({ id: "failed", status: "failed", started_at: "2026-09-27T16:00:00", completed_at: "2026-09-27T16:05:00" }),
    ]);
    const plot = plotOf();

    expect(Array.from(plot.querySelectorAll("[data-run]"), (el) => el.getAttribute("data-run"))).toEqual([
      "early",
      "late",
      "failed",
    ]);
    // $25 against $5: heights follow cost, and a run with no usage is a stub.
    const height = (id: string) => (plot.querySelector(`[data-run="${id}"]`) as HTMLElement).style.height;
    expect(parseFloat(height("early"))).toBeGreaterThan(parseFloat(height("late")));
    expect(height("failed")).toBe("4px");
    expect(within(plot).getByText("Sep 26")).toBeInTheDocument();
    expect(within(plot).getByText("Today")).toBeInTheDocument();
  });

  it("names the run under the pointer, anywhere in the chart row", () => {
    open(twoRuns());
    const chart = screen.getByRole("img");
    const plot = plotOf();
    layOut(plot);

    fireEvent.pointerMove(plot, { clientX: 750 });
    expect(within(hoverCard(plot)!).getByText("Late run")).toBeInTheDocument();
    expect(within(hoverCard(plot)!).getByText("$5.00")).toBeInTheDocument();

    fireEvent.pointerMove(plot, { clientX: 250 });
    expect(within(hoverCard(plot)!).getByText("Early run")).toBeInTheDocument();

    // Drifting onto the y scale clamps to the newest run instead of dropping the hover.
    fireEvent.pointerMove(chart.children[1] as HTMLElement, { clientX: 1030 });
    expect(within(hoverCard(plot)!).getByText("Late run")).toBeInTheDocument();

    fireEvent.pointerLeave(chart);
    expect(hoverCard(plot)).not.toBeInTheDocument();
  });

  it("switches the chart between cost, tokens and agent time", () => {
    open(twoRuns());
    const plot = plotOf();
    layOut(plot);

    expect(screen.getByRole("button", { name: "Cost" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "Tokens" })).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(screen.getByRole("button", { name: "Tokens" }));
    expect(screen.getByText("per run · by token type")).toBeInTheDocument();
    // In the token view the hover splits the run's tokens by type.
    fireEvent.pointerMove(plot, { clientX: 750 });
    expect(within(hoverCard(plot)!).getByText("Output")).toBeInTheDocument();
    expect(within(hoverCard(plot)!).getByText("200K")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Agent time" }));
    expect(screen.getByText("per run · by agent")).toBeInTheDocument();
  });

  // Review repro (PR #9288): segments used dollar amounts as flex-grow, and
  // grow factors summing below 1 leave free space unfilled — a $0.10 bar drew
  // a tenth of its height. jsdom does not lay out, so pin the factors instead.
  it("splits bars by share, so costs under $1 still fill them", () => {
    open([
      makeTask({ id: "a", agent_id: "agent-a", usage: [usage({ output_tokens: 4_000 })] }),
      makeTask({ id: "b", agent_id: "agent-b", started_at: "2026-09-27T11:00:00", usage: [usage({ output_tokens: 16_000 })] }),
    ]);
    const grow = (el: Element) => Number((el as HTMLElement).style.flexGrow);

    const bar = screen.getByRole("img").querySelector('[data-run="a"]')!;
    expect(Array.from(bar.children, grow)).toEqual([1]);

    // $0.40 and $0.10 of $0.50.
    const band = within(screen.getByRole("region", { name: "By agent" })).getByText("By agent").nextElementSibling!;
    expect(Array.from(band.children, grow)).toEqual([0.8, 0.2]);

    const toggle = screen.getAllByRole("button", { name: "Run details" })[0]!;
    fireEvent.click(toggle);
    const details = document.getElementById(toggle.getAttribute("aria-controls")!)!;
    const split = details.querySelector('[aria-hidden="true"]')!;
    expect(Array.from(split.children, grow)).toEqual([1]);
  });

  // The cumulative view's x axis is time over the runs' padded span.
  function layOutTime(plot: HTMLElement, first: string, last: string) {
    layOut(plot);
    const [d0, d1] = [new Date(first).getTime(), new Date(last).getTime()];
    const pad = (d1 - d0) * 0.02;
    return (iso: string) => ((new Date(iso).getTime() - (d0 - pad)) / (d1 - d0 + 2 * pad)) * 1000;
  }
  const showCumulative = () => fireEvent.click(screen.getByRole("button", { name: "Cumulative" }));

  it("keeps the cumulative cost curve as a second view", () => {
    open(twoRuns());
    expect(screen.getByRole("button", { name: "Per run" })).toHaveAttribute("aria-pressed", "true");

    showCumulative();
    expect(screen.getByRole("img", { name: "Cumulative cost over time: $30.00 across 2 runs" })).toBeInTheDocument();
    expect(screen.getByText("Cumulative cost")).toBeInTheDocument();
    // The metric switch belongs to the per-run bars.
    expect(screen.queryByRole("button", { name: "Tokens" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Per run" }));
    expect(screen.getByRole("button", { name: "Tokens" })).toBeInTheDocument();
  });

  it("follows the pointer: the run under it answers, a gap says so", () => {
    open([
      makeTask({ id: "early", trigger_summary: "Early run", started_at: "2026-09-27T09:00:00", completed_at: "2026-09-27T09:30:00", usage: [usage()] }),
      makeTask({ id: "late", trigger_summary: "Late run", started_at: "2026-09-27T15:00:00", completed_at: "2026-09-27T15:10:00", usage: [usage({ output_tokens: 200_000 })] }),
    ]);
    showCumulative();
    const plot = screen.getByRole("img").children[1] as HTMLElement;
    const x = layOutTime(plot, "2026-09-27T09:00:00", "2026-09-27T15:10:00");

    fireEvent.pointerMove(plot, { clientX: x("2026-09-27T15:05:00") });
    expect(within(hoverCard(plot)!).getByText("Late run")).toBeInTheDocument();
    expect(within(hoverCard(plot)!).getByText(/Total so far \$30\.00/)).toBeInTheDocument();

    // Review repro (MUL-7780): between runs the crosshair used to snap to the
    // nearest run's end, hundreds of pixels away. Now it stays put and the
    // card says nothing ran here, for how long, and what was spent by then.
    fireEvent.pointerMove(plot, { clientX: x("2026-09-27T12:00:00") });
    const idle = within(hoverCard(plot)!);
    expect(idle.getByText("No run")).toBeInTheDocument();
    expect(idle.getByText("09:30 → 15:00 · Idle 5h 30m")).toBeInTheDocument();
    expect(idle.getByText("Total so far $25.00")).toBeInTheDocument();
    expect(within(plot).getByText("12:00")).toBeInTheDocument();

    fireEvent.pointerMove(plot, { clientX: x("2026-09-27T09:15:00") });
    expect(within(hoverCard(plot)!).getByText("Early run")).toBeInTheDocument();

    fireEvent.pointerLeave(plot);
    expect(hoverCard(plot)).not.toBeInTheDocument();
  });

  it("keeps the hover when the pointer drifts off the plot onto the lane labels", () => {
    open([
      makeTask({ id: "early", trigger_summary: "Early run", started_at: "2026-09-27T09:00:00", completed_at: "2026-09-27T09:30:00", usage: [usage()] }),
      makeTask({ id: "late", trigger_summary: "Late run", started_at: "2026-09-27T15:00:00", completed_at: "2026-09-27T15:10:00", usage: [usage()] }),
    ]);
    showCumulative();
    const chart = screen.getByRole("img");
    const plot = chart.children[1] as HTMLElement;
    layOutTime(plot, "2026-09-27T09:00:00", "2026-09-27T15:10:00");

    // Left of the plot: clamped to where the runs begin.
    fireEvent.pointerMove(chart.children[0] as HTMLElement, { clientX: -40 });
    expect(within(hoverCard(plot)!).getByText("Early run")).toBeInTheDocument();
  });

  it("picks the run on the lane under the pointer when runs overlap", () => {
    // Review repro: a short Emacs run inside a long Lambda run.
    open([
      makeTask({ id: "long", agent_id: "agent-lambda", trigger_summary: "Long run", started_at: "2026-09-27T09:00:00", completed_at: "2026-09-27T12:00:00", usage: [usage()] }),
      makeTask({ id: "short", agent_id: "agent-emacs", trigger_summary: "Short run", started_at: "2026-09-27T10:00:00", completed_at: "2026-09-27T11:00:00", usage: [usage({ output_tokens: 200_000 })] }),
    ]);
    showCumulative();
    const plot = screen.getByRole("img").children[1] as HTMLElement;
    const x = layOutTime(plot, "2026-09-27T09:00:00", "2026-09-27T12:00:00");
    const lane = (agentId: string) => plot.querySelector(`[data-lane="${agentId}"]`) as HTMLElement;

    fireEvent.pointerMove(lane("agent-lambda"), { clientX: x("2026-09-27T10:30:00") });
    expect(within(hoverCard(plot)!).getByText("Long run")).toBeInTheDocument();

    fireEvent.pointerMove(lane("agent-emacs"), { clientX: x("2026-09-27T10:30:00") });
    expect(within(hoverCard(plot)!).getByText("Short run")).toBeInTheDocument();
  });

  it("expands a run's details from a real button", () => {
    open([makeTask({ usage: [usage()] })]);

    const toggle = screen.getByRole("button", { name: "Run details" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(document.getElementById(toggle.getAttribute("aria-controls")!)).toBeNull();

    fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "true");
    const details = document.getElementById(toggle.getAttribute("aria-controls")!)!;
    expect(within(details).getByText("claude-opus-5")).toBeInTheDocument();
    expect(within(details).getByText("Total")).toBeInTheDocument();
  });

  it("names a wakeup run by its rule, not as a quote", () => {
    // A wakeup run carries the thread's comment id and the rule's instruction
    // as its summary; neither is something a person said.
    open([
      makeTask({
        wakeup_id: "wakeup-1",
        trigger_comment_id: "comment-1",
        trigger_summary: "Wakeup: check CI and fix it",
        usage: [usage()],
      }),
    ]);

    expect(screen.getByText("Wakeup · When CI finishes")).toBeInTheDocument();
    expect(screen.queryByText(/“/)).not.toBeInTheDocument();
  });

  it("keeps the whole trigger reachable when one line truncates it", () => {
    const long = "把之前拆出去的三个子任务都合并回这个 PR，conditions / history / runaway protection 一起做完再提交";
    open([makeTask({ trigger_comment_id: "comment-1", trigger_summary: long, usage: [usage()] })]);

    // jsdom has no layout: give the line the clipped box a browser would.
    const line = screen.getByText(`“${long}”`);
    line.style.overflowX = "hidden";
    Object.defineProperties(line, {
      scrollWidth: { configurable: true, value: 600 },
      clientWidth: { configurable: true, value: 200 },
    });
    vi.useFakeTimers();
    fireEvent.pointerEnter(line, { pointerType: "mouse" });
    act(() => {
      vi.advanceTimersByTime(550);
    });
    expect(document.querySelector("[data-slot='tooltip-content']")).toHaveTextContent(`“${long}”`);
  });

  it("renders in the member's language", () => {
    open([makeTask({ usage: [usage()] })], "zh-Hans");

    expect(screen.getByRole("heading", { name: "运行记录" })).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "今天" })).toBeInTheDocument();
  });

  it("keeps authoritative run cost complete while marking pending cache savings unavailable", () => {
    setServerPriceResolverForTest(() => ({ state: "pending" }));
    try {
      open([
        makeTask({
          usage: [
            {
              provider: "grok",
              model: "grok-composer-2.5-fast",
              input_tokens: 1_000,
              output_tokens: 0,
              cache_read_tokens: 1_000,
              cache_write_tokens: 0,
              cost_usd_ticks: 10_000_000_000, // $1.00 authoritative
            },
          ],
        }),
      ]);

      const toggle = screen.getByRole("button", { name: "Run details" });
      fireEvent.click(toggle);
      const details = document.getElementById(toggle.getAttribute("aria-controls")!)!;
      expect(within(details).getAllByText("$1.00").length).toBeGreaterThanOrEqual(1);
      // Cache savings depends on the server rate table (pending), so it must
      // show — rather than $0.00.
      expect(within(details).getByText("50% · saved —")).toBeInTheDocument();
      expect(within(details).queryByText(/saved \$0\.00/)).not.toBeInTheDocument();
    } finally {
      installDefaultServerPriceResolver();
    }
  });

  it("merges mixed priced and unpriced overflow items in Others as partial and hides the share bar", () => {
    const models = [
      { model: "claude-opus-4-6", output_tokens: 200_000 }, // $5.00
      { model: "claude-sonnet-4-6", output_tokens: 200_000 }, // $3.00
      { model: "gpt-5.4", output_tokens: 200_000 }, // $3.00
      { model: "claude-haiku-4-5", output_tokens: 400_000 }, // $2.00
      // Overflow into "Others" (index 4 and 5): one priced ($1.50) + one unpriced
      { model: "claude-sonnet-5", output_tokens: 150_000 }, // $1.50
      { model: "unknown-model-z", output_tokens: 100_000 }, // unpriced
    ];
    open([
      makeTask({
        usage: models.map((m) => ({
          provider: "acme",
          model: m.model,
          input_tokens: 0,
          output_tokens: m.output_tokens,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
        })),
      }),
    ]);

    const byModel = screen.getByRole("region", { name: "By model" });
    expect(within(byModel).getByText("Others")).toBeInTheDocument();
    expect(within(byModel).getByText("≥$1.50")).toBeInTheDocument();
    // Proportional share bar must stay hidden while total cost is partial.
    expect(byModel.querySelector(".h-1\\.5")).toBeNull();
  });

  it("shows unavailable total so far on cumulative hover before the first priced run completes", () => {
    open([
      makeTask({
        id: "unpriced-early",
        trigger_summary: "Unpriced early run",
        started_at: "2026-09-27T09:00:00",
        completed_at: "2026-09-27T09:30:00",
        usage: [
          {
            provider: "acme",
            model: "unknown-model-x",
            input_tokens: 1_000_000,
            output_tokens: 0,
            cache_read_tokens: 0,
            cache_write_tokens: 0,
          },
        ],
      }),
      makeTask({
        id: "priced-late",
        trigger_summary: "Priced late run",
        started_at: "2026-09-27T15:00:00",
        completed_at: "2026-09-27T15:10:00",
        usage: [usage({ output_tokens: 200_000 })], // $5.00
      }),
    ]);

    showCumulative();
    const plot = screen.getByRole("img").children[1] as HTMLElement;
    const x = layOutTime(plot, "2026-09-27T09:00:00", "2026-09-27T15:10:00");

    // First run (unpriced): must show "Total so far —", not "≥$0.00".
    fireEvent.pointerMove(plot, { clientX: x("2026-09-27T09:15:00") });
    expect(within(hoverCard(plot)!).getByText(/Total so far —/)).toBeInTheDocument();
    expect(within(hoverCard(plot)!).queryByText(/≥\$0\.00/)).not.toBeInTheDocument();

    // Idle stretch between them: still only the unpriced run finished -> "Total so far —".
    fireEvent.pointerMove(plot, { clientX: x("2026-09-27T12:00:00") });
    expect(within(hoverCard(plot)!).getByText("Total so far —")).toBeInTheDocument();
    expect(within(hoverCard(plot)!).queryByText(/≥\$0\.00/)).not.toBeInTheDocument();

    // Second run (priced): cumulative total is now partial ("≥$5.00").
    fireEvent.pointerMove(plot, { clientX: x("2026-09-27T15:05:00") });
    expect(within(hoverCard(plot)!).getByText(/Total so far ≥\$5\.00/)).toBeInTheDocument();
  });

  it("hides the expanded run detail breakdown bar when run cost is incomplete", () => {
    open([
      makeTask({
        id: "partial-run",
        usage: [
          usage({ output_tokens: 200_000 }), // $5.00 priced
          {
            provider: "acme",
            model: "unknown-model-z",
            input_tokens: 1_000_000,
            output_tokens: 0,
            cache_read_tokens: 0,
            cache_write_tokens: 0,
          },
        ],
      }),
    ]);

    const toggle = screen.getByRole("button", { name: "Run details" });
    fireEvent.click(toggle);
    const details = document.getElementById(toggle.getAttribute("aria-controls")!)!;
    expect(within(details).getAllByText("≥$5.00").length).toBeGreaterThanOrEqual(1);
    expect(details.querySelector(".h-1\\.5")).toBeNull();
  });
});
