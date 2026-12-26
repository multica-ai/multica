import { render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { InboxItem } from "@multica/core/types";
import en from "../../locales/en/inbox.json";
import zhHansIssues from "../../locales/zh-Hans/issues.json";
import { InboxDetailLabel } from "./inbox-detail-label";

vi.mock("../../issues/components/status-icon", () => ({ StatusIcon: () => null }));
vi.mock("../../issues/components/priority-icon", () => ({ PriorityIcon: () => null }));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Someone" }),
}));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  // Leaf render test: stub the catalog the same way the other data hooks are
  // stubbed, so the component can be mounted without a QueryClientProvider.
  useIssueStatuses: () => ({
    statuses: [],
    activeStatuses: [],
    categoryOf: (key: string) => key,
    iconOf: () => null,
    colorOf: () => null,
    labelOf: (key: string) => key,
    entryOf: (key: string) =>
      key === "in_progress" ? { key, name: "In Progress" } : undefined,
    inCategory: () => [],
    isLoaded: true,
  }),
}));
// Scope note: stubbing the resolver keeps this suite about the ONE thing this
// component owns — which resolver it asks. The catalog stub above still hands
// back the English seed name for `in_progress`, so a component that went back
// to reading `entryOf(...).name` renders "In Progress" and fails here. What
// the real `useStatusLabel` does with a key (built-in through i18n, custom
// through the catalog) is its own contract, covered by `run-confirm.test.tsx`
// and `issues/utils/status-options.test.tsx`.
vi.mock("../../issues/utils/status-label", () => ({
  useStatusLabel: () => (key: string) =>
    key === "in_progress" ? "进行中" : key,
}));

// Resolve accessors against the REAL en locale rather than a stub, so this
// test fails if the unconfirmed case is ever re-pointed at a label that
// carries failure wording.
vi.mock("../../i18n", () => ({
  useLocale: () => "zh-Hans",
  useT: (namespace: string) => ({
    t: (accessor: (dict: unknown) => string, params?: Record<string, string>) => {
      const template = accessor(namespace === "issues" ? zhHansIssues : en);
      if (!params) return template;
      return template.replace(/\{\{(\w+)\}\}/g, (_, key: string) => params[key] ?? "");
    },
  }),
}));

function item(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "workspace-1",
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "agent",
    actor_id: "agent-1",
    type: "new_comment",
    severity: "info",
    issue_id: null,
    title: "Quick create needs a check",
    body: null,
    issue_status: null,
    read: false,
    archived: false,
    created_at: "2026-07-27T08:00:00Z",
    details: null,
    ...overrides,
  };
}

describe("InboxDetailLabel quick-create outcomes", () => {
  const detail = "Couldn't confirm whether the issue was created.";

  it("does not frame an unconfirmed outcome as a failure", () => {
    // GH #5885 follow-up: reusing quick_create_failed rendered this row as
    // "Failed: Couldn't confirm...", asserting a failure never observed.
    const { container } = render(
      <InboxDetailLabel item={item({ type: "quick_create_unconfirmed", details: { error: detail } })} />,
    );

    expect(container.textContent).toBe(detail);
    expect(container.textContent).not.toMatch(/failed/i);
  });

  it("labels a confirmed failure as a failure without the raw runtime error", () => {
    // The raw error (stderr, colour codes) moved to the detail
    // pane's folded "Technical details"; the row only says it failed.
    const { container } = render(
      <InboxDetailLabel
        item={item({
          type: "quick_create_failed",
          details: { error: "codex app-server no progress timeout after 1m0s: [2mERROR[0m" },
        })}
      />,
    );

    expect(container.textContent).toBe(en.types.quick_create_failed);
  });

  it("falls back to the neutral type label when an unconfirmed row has no detail", () => {
    const { container } = render(
      <InboxDetailLabel item={item({ type: "quick_create_unconfirmed" })} />,
    );

    expect(container.textContent).toBe(en.types.quick_create_unconfirmed);
    expect(container.textContent).not.toMatch(/failed/i);
  });
});

describe("InboxDetailLabel sub-issues", () => {
  const label = (details: Record<string, unknown>) =>
    render(<InboxDetailLabel item={item({ type: "children_done", details: details as Record<string, string> })} />)
      .container.textContent;

  it("tells delivered sub-issues from closed ones", () => {
    expect(label({ total: 3 })).toBe(en.types.children_done);
    expect(label({ timing: "delivered", total: 3, undelivered: 0 })).toBe(en.labels.children_delivered);
    expect(label({ timing: "delivered", total: 3, undelivered: 1 })).toBe("Sub-issues stopped, 1 without delivering");
  });
});

describe("InboxDetailLabel localized values", () => {
  it("uses the localized built-in status instead of the English catalog seed", () => {
    const { container } = render(
      <InboxDetailLabel
        item={item({ type: "status_changed", details: { to: "in_progress" } })}
      />,
    );

    expect(container.textContent).toContain("进行中");
    expect(container.textContent).not.toContain("In Progress");
  });

  it("uses the translated priority label", () => {
    const { container } = render(
      <InboxDetailLabel
        item={item({ type: "priority_changed", details: { to: "high" } })}
      />,
    );

    expect(container.textContent).toContain("高");
    expect(container.textContent).not.toContain("High");
  });

  it("formats calendar dates with the selected UI locale", () => {
    const { container } = render(
      <InboxDetailLabel
        item={item({ type: "due_date_changed", details: { to: "2026-08-21" } })}
      />,
    );

    expect(container.textContent).toContain("8月21日");
    expect(container.textContent).not.toContain("Aug");
  });
});

describe("InboxDetailLabel in a truncated row", () => {
  // MUL-9407: an inline-flex wrapper is one atomic box. In a one-line row with
  // text-overflow: ellipsis the browser hides the whole box once it does not
  // fit, so the row read "Fy …". The label must stay plain inline text that
  // truncates character by character.
  it.each([
    ["status_changed", "in_progress"],
    ["priority_changed", "high"],
  ] as const)("renders %s as plain inline text with spaced words", (type, to) => {
    const { container } = render(<InboxDetailLabel item={item({ type, details: { to } })} />);
    const label = container.firstElementChild as HTMLElement;

    expect(label.className).not.toMatch(/\b(inline-)?flex\b/);
    expect(label.textContent).toMatch(/\S\s+\S/);
  });
});

describe("InboxDetailLabel Telepathy", () => {
  it("leads with Telepathy's icon, accent and the kind, then the message", () => {
    const { container, getByTestId } = render(
      <InboxDetailLabel
        item={item({ type: "telepathy", severity: "action_required", body: "Which region?" })}
      />,
    );
    const label = getByTestId("telepathy-inbox-label");
    expect(label.getAttribute("data-telepathy-kind")).toBe("ask");
    expect(container.textContent).toBe(`${en.labels.telepathy_ask} · Which region?`);
    expect(label.querySelector("svg")?.getAttribute("class")).toContain("text-pr-merged");
    expect(label.querySelector("span")?.className).toContain("text-pr-merged-text");
  });

  it("reads a share from the kind detail or the info severity", () => {
    const { container, unmount } = render(
      <InboxDetailLabel item={item({ type: "telepathy", severity: "action_required", details: { kind: "share" } })} />,
    );
    expect(container.textContent).toBe(en.labels.telepathy_share);
    unmount();
    const second = render(<InboxDetailLabel item={item({ type: "telepathy", severity: "info" })} />);
    expect(second.container.textContent).toBe(en.labels.telepathy_share);
  });

  it("says plain Telepathy when nothing names the kind", () => {
    const { container } = render(
      <InboxDetailLabel item={item({ type: "telepathy", severity: "attention" })} />,
    );
    expect(container.textContent).toBe(en.labels.telepathy);
  });
});
