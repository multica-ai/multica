import { useState } from "react";
import { recentProjectIds, recordProjectUse } from "@multica/core/projects";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enProjects from "../../locales/en/projects.json";
import enIssues from "../../locales/en/issues.json";
import { ProjectPicker } from "./project-picker";
import { ClearablePillButton, PillButton } from "../../common/pill-button";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "me" } }),
}));

vi.mock("@tanstack/react-query", () => ({
  useQueryClient: () => ({}),
  useQuery: () => ({
    data: [
      { id: "project-1", title: "Launch Command Center", icon: null },
      { id: "project-2", title: "Mobile Web", icon: null },
      { id: "project-3", title: "数据透明化", icon: null },
      { id: "project-4", title: "Web", icon: null },
      { id: "project-5", title: "Web Portal", icon: null },
    ],
  }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({ queryKey: ["projects"] }),
}));

vi.mock("./project-icon", () => ({
  ProjectIcon: () => <span data-testid="project-icon" />,
}));

function withI18n(children: React.ReactNode) {
  return (
    <I18nProvider locale="en" resources={{ en: { projects: enProjects, issues: enIssues } }}>
      {children}
    </I18nProvider>
  );
}

// Real PropertyPicker (Popover) — do not mock it: clearing now lives inside
// the popover, so the tests have to actually open it.
function renderPicker(props: Partial<React.ComponentProps<typeof ProjectPicker>> = {}) {
  return render(
    withI18n(
      <ProjectPicker
        projectId="project-1"
        onUpdate={props.onUpdate ?? vi.fn()}
        triggerRender={<PillButton />}
        {...props}
      />,
    ),
  );
}

const SEARCH_PLACEHOLDER = "Search projects...";
const rows = () => Array.from(document.querySelectorAll("button[data-picker-item]"), (row) => row.textContent);

beforeEach(() => localStorage.clear());

describe("ProjectPicker", () => {
  it("pins clear, then a visit, and promotes the next pick only on reopening", async () => {
    const user = userEvent.setup();
    recordProjectUse("me", "workspace-1", "project-3");
    render(<CreateDialogHarness onUpdate={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: /no project/i }));
    expect(rows()).toEqual(["No project", "数据透明化", "Launch Command Center", "Mobile Web", "Web", "Web Portal"]);
    await user.click(screen.getByRole("button", { name: /mobile web/i }));
    await expectClosed();
    await user.click(screen.getByRole("button", { name: /mobile web/i }));
    expect(rows()).toEqual(["No project", "Mobile Web", "数据透明化", "Launch Command Center", "Web", "Web Portal"]);
  });

  it("does not record tentative choices when the host owns submission", async () => {
    const user = userEvent.setup();
    renderPicker({ recordPicks: false });
    await user.click(screen.getByRole("button", { name: /launch command center/i }));
    await user.click(screen.getByRole("button", { name: /mobile web/i }));
    expect(recentProjectIds("me", "workspace-1")).toEqual([]);
  });

  it("renders the trigger alone — the pill carries no inline clear control", () => {
    // Regression: the clear × used to be an absolutely-positioned sibling
    // overlaying the trigger, and only the picker's own default trigger
    // reserved right padding for it. Every caller passing `triggerRender`
    // (create dialog pill, table cell, autopilot card) had the × painted on
    // top of the project name. Clearing belongs in the popover instead, which
    // is also where the other property pickers put it.
    renderPicker();

    expect(screen.getAllByRole("button")).toHaveLength(1);
    expect(screen.getByRole("button", { name: /launch command center/i })).toBeInTheDocument();
  });

  it("clears the selection from the No project row", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    renderPicker({ onUpdate });

    await user.click(screen.getByRole("button", { name: /launch command center/i }));
    await user.click(await screen.findByRole("button", { name: /no project/i }));

    expect(onUpdate).toHaveBeenCalledWith({ project_id: null });
  });

  it("keeps the empty row first while searching", async () => {
    // The empty value is the fixed first row of every picker in the app — a
    // typed query must not move or hide it, or "clear this field" lands
    // somewhere different depending on what the user typed.
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    renderPicker({ onUpdate });

    await user.click(screen.getByRole("button", { name: /launch command center/i }));
    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "zzzznomatch");

    await user.click(screen.getByRole("button", { name: /no project/i }));
    expect(onUpdate).toHaveBeenCalledWith({ project_id: null });
  });

  it("keeps the empty row ahead of the filtered matches", async () => {
    const user = userEvent.setup();

    renderPicker({ projectId: null });

    // Unset, the trigger adopts the "No project" label too, so both it and
    // the row match — before and after typing.
    await user.click(screen.getByRole("button", { name: /no project/i }));
    expect(screen.getAllByRole("button", { name: /no project/i })).toHaveLength(2);

    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "mobile");
    expect(screen.getAllByRole("button", { name: /no project/i })).toHaveLength(2);
    expect(screen.getByRole("button", { name: /mobile web/i })).toBeInTheDocument();
  });

  it("shows a truncated project name on keyboard focus, not a fitting one", async () => {
    const user = userEvent.setup();
    renderPicker();
    await user.click(screen.getByRole("button", { name: /launch command center/i }));
    await screen.findByPlaceholderText(SEARCH_PLACEHOLDER);
    const rows = Array.from(document.querySelectorAll<HTMLButtonElement>("button[data-picker-item]"));
    const longRow = rows.find((row) => row.textContent === "Launch Command Center")!;
    const shortRow = rows.find((row) => row.textContent === "Mobile Web")!;

    // jsdom has no layout: clip the long row's label the way `truncate` would.
    const label = within(longRow).getByText("Launch Command Center");
    label.style.overflowX = "hidden";
    Object.defineProperties(label, {
      scrollWidth: { configurable: true, value: 240 },
      clientWidth: { configurable: true, value: 120 },
    });

    // A key press marks the focus that follows as keyboard focus.
    fireEvent.keyDown(document.body, { key: "Tab" });
    await act(async () => {
      shortRow.focus();
    });
    expect(document.querySelector("[data-slot='tooltip-content']")).toBeNull();

    await act(async () => {
      longRow.focus();
    });
    expect(document.querySelector("[data-slot='tooltip-content']")).toHaveTextContent(
      "Launch Command Center",
    );
  });

  it("locks every mutation path when disabled", async () => {
    // Regression (MUL-5150): a keyboard user could Tab to the inline clear
    // button and detach the project while a chat send was in flight,
    // retargeting the lazily-created session. With clearing moved into the
    // popover, `disabled` has a single path to close — the popover.
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    const { unmount } = render(
      withI18n(<ProjectPicker projectId="project-1" onUpdate={onUpdate} disabled />),
    );

    const trigger = screen.getByRole("button", { name: /launch command center/i });
    expect(trigger).toBeDisabled();

    await user.click(trigger);
    expect(screen.queryByPlaceholderText(SEARCH_PLACEHOLDER)).not.toBeInTheDocument();
    expect(onUpdate).not.toHaveBeenCalled();

    // The lock also wins over a controlled `open` — a caller that freezes the
    // picker mid-send cannot leave it hanging open with a live clear row.
    unmount();
    render(withI18n(<ProjectPicker projectId="project-1" onUpdate={onUpdate} disabled open />));
    expect(screen.queryByPlaceholderText(SEARCH_PLACEHOLDER)).not.toBeInTheDocument();
    expect(onUpdate).not.toHaveBeenCalled();
  });
});

function CreateDialogHarness({ onUpdate }: { onUpdate: (u: object) => void }) {
  const [fieldPickerOpen, setFieldPickerOpen] = useState<"project" | null>(null);
  const [projectId, setProjectId] = useState<string | null>(null);
  const commit = (next: string | null) => {
    onUpdate({ project_id: next });
    setProjectId(next);
  };
  return withI18n(
    <ProjectPicker
      projectId={projectId}
      onUpdate={(u) => commit((u as { project_id?: string | null }).project_id ?? null)}
      triggerRender={
        <ClearablePillButton
          onClear={projectId !== null ? () => commit(null) : undefined}
          clearLabel="Clear project"
        />
      }
      align="start"
      open={fieldPickerOpen === "project" ? true : undefined}
      onOpenChange={(open) => setFieldPickerOpen(open ? "project" : null)}
    />,
  );
}

function expectClosed() {
  return waitFor(() => {
    expect(screen.queryByPlaceholderText(SEARCH_PLACEHOLDER)).not.toBeInTheDocument();
  });
}

describe("ProjectPicker open state under create-dialog wiring", () => {
  it("closes the dropdown after selecting a project", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    render(<CreateDialogHarness onUpdate={onUpdate} />);

    await user.click(screen.getByRole("button", { name: /no project/i }));
    const item = await screen.findByRole("button", { name: /mobile web/i });

    await user.click(item);
    expect(onUpdate).toHaveBeenCalledWith({ project_id: "project-2" });
    await expectClosed();
  });

  it("can be reopened and closed again after a selection", async () => {
    const user = userEvent.setup();

    render(<CreateDialogHarness onUpdate={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: /no project/i }));
    await user.click(await screen.findByRole("button", { name: /launch command center/i }));
    await expectClosed();

    await user.click(screen.getByRole("button", { name: /launch command center/i }));
    await user.click(await screen.findByRole("button", { name: /mobile web/i }));
    await expectClosed();
  });
});

describe("ProjectPicker clearable pill", () => {
  it("offers no × until a project is selected", async () => {
    render(<CreateDialogHarness onUpdate={vi.fn()} />);

    expect(screen.queryByRole("button", { name: "Clear project" })).not.toBeInTheDocument();
  });

  it("clears the selection in one click without opening the popover", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    render(<CreateDialogHarness onUpdate={onUpdate} />);

    await user.click(screen.getByRole("button", { name: /no project/i }));
    await user.click(await screen.findByRole("button", { name: /mobile web/i }));
    await expectClosed();

    await user.click(screen.getByRole("button", { name: "Clear project" }));

    expect(onUpdate).toHaveBeenLastCalledWith({ project_id: null });
    expect(screen.getByRole("button", { name: /no project/i })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Clear project" })).not.toBeInTheDocument();
    await expectClosed();
  });
});

describe("ProjectPicker search", () => {
  it("promotes an exact title for Enter and keeps partial matches in recent order", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();
    recordProjectUse("me", "workspace-1", "project-5");
    recordProjectUse("me", "workspace-1", "project-2");
    renderPicker({ onUpdate, projectId: null });

    await user.click(screen.getByRole("button", { name: /no project/i }));
    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "we");
    expect(rows()).toEqual(["No project", "Mobile Web", "Web Portal", "Web"]);

    await user.keyboard("b");
    expect(rows()).toEqual(["No project", "Web", "Mobile Web", "Web Portal"]);
    await user.keyboard("{Enter}");
    expect(onUpdate).toHaveBeenCalledWith({ project_id: "project-4" });
  });

  it("filters the project list by title substring", async () => {
    const user = userEvent.setup();

    render(withI18n(<ProjectPicker projectId={null} onUpdate={vi.fn()} triggerRender={<PillButton />} />));

    await user.click(screen.getByRole("button", { name: /no project/i }));
    const search = await screen.findByPlaceholderText(SEARCH_PLACEHOLDER);

    await user.type(search, "mobile");
    expect(screen.getByRole("button", { name: /mobile web/i })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /launch command center/i })).not.toBeInTheDocument();
  });

  it("matches Chinese project names by pinyin", async () => {
    const user = userEvent.setup();

    render(withI18n(<ProjectPicker projectId={null} onUpdate={vi.fn()} triggerRender={<PillButton />} />));

    await user.click(screen.getByRole("button", { name: /no project/i }));
    const search = await screen.findByPlaceholderText(SEARCH_PLACEHOLDER);

    await user.type(search, "shuju");
    expect(screen.getByText("数据透明化")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /mobile web/i })).not.toBeInTheDocument();
  });

  it("shows an empty state when no project matches", async () => {
    const user = userEvent.setup();

    render(withI18n(<ProjectPicker projectId={null} onUpdate={vi.fn()} triggerRender={<PillButton />} />));

    await user.click(screen.getByRole("button", { name: /no project/i }));
    const search = await screen.findByPlaceholderText(SEARCH_PLACEHOLDER);

    await user.type(search, "zzzznomatch");
    expect(screen.getByText("No results")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /mobile web/i })).not.toBeInTheDocument();
  });

  it("commits the first match on Enter, not the empty row", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    render(<CreateDialogHarness onUpdate={onUpdate} />);

    await user.click(screen.getByRole("button", { name: /no project/i }));
    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "mobile");
    await user.keyboard("{Enter}");

    expect(onUpdate).toHaveBeenCalledWith({ project_id: "project-2" });
    expect(onUpdate).not.toHaveBeenCalledWith({ project_id: null });
  });

  it("leaves Enter inert when the query matches nothing", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    render(<CreateDialogHarness onUpdate={onUpdate} />);

    await user.click(screen.getByRole("button", { name: /no project/i }));
    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "zzzznomatch");
    await user.keyboard("{Enter}");

    expect(onUpdate).not.toHaveBeenCalled();
  });

  it("still reaches the empty row by arrow key while searching", async () => {
    HTMLElement.prototype.scrollIntoView = vi.fn();
    const user = userEvent.setup();
    const onUpdate = vi.fn();

    render(<CreateDialogHarness onUpdate={onUpdate} />);

    await user.click(screen.getByRole("button", { name: /no project/i }));
    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "mobile");
    await user.keyboard("{ArrowUp}{Enter}");

    expect(onUpdate).toHaveBeenCalledWith({ project_id: null });
  });

  it("resets the search term after selecting a match and reopening", async () => {
    const user = userEvent.setup();

    render(<CreateDialogHarness onUpdate={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: /no project/i }));
    await user.type(await screen.findByPlaceholderText(SEARCH_PLACEHOLDER), "mobile");
    await user.click(await screen.findByRole("button", { name: /mobile web/i }));
    await expectClosed();

    await user.click(screen.getByRole("button", { name: /mobile web/i }));
    const reopened = await screen.findByPlaceholderText(SEARCH_PLACEHOLDER);
    expect(reopened).toHaveValue("");
    expect(screen.getByRole("button", { name: /launch command center/i })).toBeInTheDocument();
    expect(screen.getByText("数据透明化")).toBeInTheDocument();
  });
});
