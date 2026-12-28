import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enModals from "../locales/en/modals.json";
import enIssues from "../locales/en/issues.json";

const MEMBERS = [
  { user_id: "user-1", name: "Alice", role: "admin" },
  { user_id: "user-2", name: "Bob", role: "member" },
];

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: (type: string, id: string) => {
      if (type === "member") return MEMBERS.find((m) => m.user_id === id)?.name ?? id;
      if (type === "agent") return `agent:${id}`;
      if (type === "squad") return `squad:${id}`;
      return id;
    },
  }),
}));

vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

vi.mock("../issues/components/pickers/assignee-picker", () => ({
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

import { QuickAssigneeBar } from "./quick-assignee-bar";

function renderBar(props: {
  assigneeType?: "member" | "agent" | "squad";
  assigneeId?: string;
  onChange?: (type?: "member" | "agent" | "squad", id?: string) => void;
}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <I18nProvider locale="en" resources={{ en: { modals: enModals, issues: enIssues } }}>
      <QueryClientProvider client={qc}>
        <QuickAssigneeBar
          assigneeType={props.assigneeType}
          assigneeId={props.assigneeId}
          onChange={props.onChange ?? vi.fn()}
        />
      </QueryClientProvider>
    </I18nProvider>,
  );
}

describe("QuickAssigneeBar", () => {
  it("renders only the selected assignee — no frequent-assignee chips", () => {
    const onChange = vi.fn();
    renderBar({ assigneeType: "member", assigneeId: "user-2", onChange });

    expect(screen.getByRole("button", { name: "Bob", pressed: true })).toBeInTheDocument();
    // Former quick-switch chips never render: anything that is not the
    // current selection is absent, so the row cannot read as "several
    // people are assigned".
    expect(screen.queryByRole("button", { name: "Alice" })).not.toBeInTheDocument();
    expect(document.querySelectorAll('[data-mc="assignee-chip"]')).toHaveLength(1);
    expect(document.querySelector('[data-mc="assignee-track"]')).toBeNull();
  });

  it("clears the selected assignee via the chip's clear button", () => {
    const onChange = vi.fn();
    renderBar({ assigneeType: "member", assigneeId: "user-2", onChange });

    fireEvent.click(screen.getByRole("button", { name: "Clear assignee" }));
    expect(onChange).toHaveBeenCalledWith(undefined, undefined);
  });

  it("shows the pick-affordance label when nothing is selected and maps an unassigned pick to a full clear", () => {
    const onChange = vi.fn();
    renderBar({ onChange });

    expect(screen.getByText("Assign to...")).toBeInTheDocument();
    expect(document.querySelector('[data-mc="assignee-chip"]')).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Pick Unassigned" }));
    expect(onChange).toHaveBeenCalledWith(undefined, undefined);
  });

  it("passes picker updates through as the new selection", () => {
    const onChange = vi.fn();
    renderBar({ onChange });

    fireEvent.click(screen.getByRole("button", { name: "Pick Bob" }));
    expect(onChange).toHaveBeenCalledWith("member", "user-2");
  });
});
