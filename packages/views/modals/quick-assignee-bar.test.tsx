import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enModals from "../locales/en/modals.json";
import enIssues from "../locales/en/issues.json";

const MEMBERS = [
  { user_id: "user-1", name: "Alice", role: "admin" },
  { user_id: "user-2", name: "Bob", role: "member" },
];
const AGENTS = [
  { id: "agent-1", name: "Lambda", owner_id: "user-1", runtime_id: "rt-1", archived_at: null, visibility: "workspace" },
  { id: "agent-2", name: "Emacs", owner_id: "user-1", runtime_id: "rt-1", archived_at: null, visibility: "workspace" },
];
const SQUADS = [
  { id: "squad-1", name: "JSquad", leader_id: "agent-1", archived_at: null },
];

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1" } };
  return {
    useAuthStore: Object.assign(
      (selector: (s: typeof state) => unknown) => selector(state),
      { getState: () => state },
    ),
  };
});

vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"], queryFn: () => Promise.resolve(MEMBERS) }),
  agentListOptions: () => ({ queryKey: ["agents"], queryFn: () => Promise.resolve(AGENTS) }),
  squadListOptions: () => ({ queryKey: ["squads"], queryFn: () => Promise.resolve(SQUADS) }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (type: string, id: string) => {
      if (type === "member") return MEMBERS.find((m) => m.user_id === id)?.name ?? id;
      if (type === "agent") return AGENTS.find((a) => a.id === id)?.name ?? id;
      if (type === "squad") return SQUADS.find((s) => s.id === id)?.name ?? id;
      return id;
    },
  }),
}));

vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

vi.mock("../issues/components/pickers/assignee-picker", () => ({
  canAssignAgent: () => true,
  AssigneePicker: ({
    onUpdate,
    trigger,
    triggerRender,
  }: {
    onUpdate: (u: { assignee_type: "member" | "agent" | "squad" | null; assignee_id: string | null }) => void;
    trigger?: ReactNode;
    triggerRender?: ReactNode;
  }) => (
    <div data-testid="full-assignee-picker">
      {triggerRender ? trigger : null}
      <button type="button" onClick={() => onUpdate({ assignee_type: "member", assignee_id: "user-2" })}>
        Pick Bob
      </button>
      <button type="button" onClick={() => onUpdate({ assignee_type: null, assignee_id: null })}>
        Pick Unassigned
      </button>
    </div>
  ),
}));

import { useAssigneePicksStore } from "@multica/core/issues/stores/assignee-picks-store";
import { useQuickCreateStore } from "@multica/core/issues/stores/quick-create-store";
import { QuickAssigneeBar } from "./quick-assignee-bar";

function renderBar(props: {
  shortcutScope?: React.RefObject<HTMLElement | null>;
  assigneeType?: "member" | "agent" | "squad";
  assigneeId?: string;
  onChange?: (type?: "member" | "agent" | "squad", id?: string) => void;
}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(["members"], MEMBERS);
  qc.setQueryData(["agents"], AGENTS);
  qc.setQueryData(["squads"], SQUADS);
  return render(
    <I18nProvider locale="en" resources={{ en: { modals: enModals, issues: enIssues } }}>
      <QueryClientProvider client={qc}>
        <QuickAssigneeBar
          shortcutScope={props.shortcutScope}
          assigneeType={props.assigneeType}
          assigneeId={props.assigneeId}
          onChange={props.onChange ?? vi.fn()}
        />
      </QueryClientProvider>
    </I18nProvider>,
  );
}

describe("QuickAssigneeBar", () => {
  beforeEach(() => {
    useAssigneePicksStore.setState({ byScope: {} });
    useQuickCreateStore.setState({
      lastActorType: null,
      lastActorId: null,
      actorCreateCounts: {},
      keepOpen: false,
    });
  });

  it("ranks mixed members, agents, and squads together into the top 3 quick-switch chips", () => {
    useAssigneePicksStore.setState({
      byScope: {
        "user-1:ws-1": [
          { type: "member", id: "user-1" },
          { type: "member", id: "user-1" },
          { type: "member", id: "user-1" },
          { type: "squad", id: "squad-1" },
          { type: "squad", id: "squad-1" },
          { type: "agent", id: "agent-2" },
        ],
      },
    });
    const onChange = vi.fn();
    renderBar({ assigneeType: "squad", assigneeId: "squad-1", onChange });

    const group = screen.getByRole("group", { name: "Frequently assigned" });
    expect(group).toHaveAttribute("data-mc", "assignee-track");
    expect(group.closest('[data-mc="assignee-bar"]')).not.toBeNull();
    const chips = Array.from(group.querySelectorAll("button[aria-pressed]")).map(
      (b) => b.textContent,
    );
    expect(chips).toEqual(["Alice", "JSquad", "Emacs"]);
    const selected = group.querySelector('[data-mc="assignee-chip"][data-selected="true"]');
    expect(selected).toHaveTextContent("JSquad");
    expect(selected?.querySelectorAll("button")).toHaveLength(2);
    expect(group.querySelectorAll('[data-mc="assignee-chip"][data-selected="false"]')).toHaveLength(2);
    expect(screen.getByRole("button", { name: "JSquad", pressed: true })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Alice", pressed: false }));
    expect(onChange).toHaveBeenCalledWith("member", "user-1");
  });

  it("leaves shortcuts to a dialog while focus is outside the tab", () => {
    const onChange = vi.fn();
    const shortcutScope = { current: null as HTMLElement | null };
    const { container } = renderBar({ shortcutScope, onChange });
    shortcutScope.current = container;
    const shortcut = { key: "1", code: "Digit1", altKey: true };
    fireEvent.keyDown(document, shortcut);
    expect(onChange).not.toHaveBeenCalled();
    const chip = container.querySelector<HTMLButtonElement>("button[aria-pressed]")!;
    chip.focus();
    fireEvent.keyDown(chip, shortcut);
    expect(onChange).toHaveBeenCalledOnce();
  });

  it("supports idempotent Alt+1..3 shortcuts and clearing the selected chip to unassigned", () => {
    useAssigneePicksStore.setState({
      byScope: {
        "user-1:ws-1": [
          { type: "squad", id: "squad-1" },
          { type: "squad", id: "squad-1" },
          { type: "member", id: "user-1" },
        ],
      },
    });
    const onChange = vi.fn();
    renderBar({ assigneeType: "squad", assigneeId: "squad-1", onChange });

    // Alt+2 picks the second frequent chip (Alice, a human member).
    fireEvent.keyDown(document, { key: "2", code: "Digit2", altKey: true });
    expect(onChange).toHaveBeenCalledWith("member", "user-1");

    // Alt+1 on the already-selected first chip stays idempotent (never clears).
    fireEvent.keyDown(document, { key: "1", code: "Digit1", altKey: true });
    expect(onChange).toHaveBeenLastCalledWith("squad", "squad-1");

    // Clicking the explicit clear button unassigns.
    fireEvent.click(screen.getByRole("button", { name: "Clear assignee" }));
    expect(onChange).toHaveBeenLastCalledWith(undefined, undefined);
  });

  it("pins a selected assignee outside the top 3 without shifting the frequent chips", () => {
    const onChange = vi.fn();
    renderBar({ assigneeType: "member", assigneeId: "user-2", onChange });

    // Default top 3 are JSquad, Lambda, Emacs; Bob is pinned separately as selected.
    expect(screen.getByRole("button", { name: "Bob", pressed: true })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "JSquad", pressed: false })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Lambda", pressed: false })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Emacs", pressed: false })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Clear assignee" }));
    expect(onChange).toHaveBeenCalledWith(undefined, undefined);
  });
});
