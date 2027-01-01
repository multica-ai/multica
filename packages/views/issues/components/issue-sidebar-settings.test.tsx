import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import {
  ISSUE_SIDEBAR_SECTIONS,
  useIssueSidebarSectionsStore,
  type IssueSidebarSection,
} from "@multica/core/issues/stores";
import enCommon from "../../locales/en/common.json";
import enIssues from "../../locales/en/issues.json";
import { IssueSidebarSections, letSidebarSettingsDragKeysThrough } from "./issue-sidebar-settings";

const TEST_RESOURCES = { en: { common: enCommon, issues: enIssues } };

// Every section renders its id, except Apps, which has nothing on this issue.
const sections = Object.fromEntries(
  ISSUE_SIDEBAR_SECTIONS.map((id) => [id, id === "apps" ? null : <section>{`body:${id}`}</section>]),
) as Record<IssueSidebarSection, React.ReactNode>;
const available = ISSUE_SIDEBAR_SECTIONS.filter((id) => id !== "plugins");

function renderSections() {
  return render(
    <I18nProvider resources={TEST_RESOURCES} locale="en">
      <IssueSidebarSections sections={sections} available={available} />
    </I18nProvider>,
  );
}

const renderedOrder = () => screen.getAllByText(/^body:/).map((el) => el.textContent!.slice("body:".length));

async function openSettings() {
  fireEvent.click(screen.getByRole("button", { name: "Customize sidebar" }));
  return screen.findByRole("dialog");
}

describe("IssueSidebarSections", () => {
  beforeEach(() => useIssueSidebarSectionsStore.getState().reset());

  it("renders the available sections in the default order", () => {
    renderSections();
    expect(renderedOrder()).toEqual(available.filter((id) => id !== "apps"));
  });

  it("follows the saved order and leaves hidden sections out", () => {
    act(() => {
      useIssueSidebarSectionsStore.getState().setOrder(["execution_log", ...ISSUE_SIDEBAR_SECTIONS]);
      useIssueSidebarSectionsStore.getState().setHidden("deliverables", true);
      useIssueSidebarSectionsStore.getState().setHidden("metadata", true);
    });
    renderSections();

    expect(renderedOrder().slice(0, 2)).toEqual(["execution_log", "properties"]);
    expect(screen.queryByText("body:deliverables")).toBeNull();
    expect(screen.getByRole("button", { name: /2 sections hidden/ })).toBeInTheDocument();
  });

  it("lists the available sections, marks the empty and locked ones, and hides on toggle", async () => {
    renderSections();
    const dialog = await openSettings();

    expect(within(dialog).queryByRole("switch", { name: "Plugins" })).toBeNull();
    expect(within(dialog).getByRole("switch", { name: "Properties" })).toHaveAttribute("aria-disabled", "true");
    expect(within(dialog).getByRole("switch", { name: "Parent issue" })).toBeChecked();
    expect(within(dialog).getByText("Always shown")).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole("switch", { name: "Parent issue" }));
    expect(useIssueSidebarSectionsStore.getState().hidden).toEqual(["parent"]);
    expect(screen.queryByText("body:parent")).toBeNull();
    fireEvent.click(within(dialog).getByRole("switch", { name: "Parent issue" }));
    expect(useIssueSidebarSectionsStore.getState().hidden).toEqual([]);
    expect(screen.getByText("body:parent")).toBeInTheDocument();
    expect(within(dialog).getByRole("switch", { name: "Apps" }).closest("li")).toHaveTextContent("None on this issue");

    expect(within(dialog).queryByRole("switch", { name: "Details" })).toBeNull();
    expect(within(dialog).queryByRole("switch", { name: "Sub-issues" })).toBeNull();

    fireEvent.click(within(dialog).getByRole("switch", { name: "Deliverables" }));
    expect(useIssueSidebarSectionsStore.getState().hidden).toEqual(["deliverables"]);
    expect(screen.queryByText("body:deliverables")).toBeNull();

    fireEvent.click(within(dialog).getByRole("button", { name: /Reset/ }));
    expect(useIssueSidebarSectionsStore.getState().hidden).toEqual([]);
    expect(screen.getByText("body:deliverables")).toBeInTheDocument();
  });

  it("opens settings from the hidden-sections hint", async () => {
    act(() => useIssueSidebarSectionsStore.getState().setHidden("metadata", true));
    renderSections();

    fireEvent.click(screen.getByRole("button", { name: /1 section hidden/ }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByRole("switch", { name: "Metadata" })).not.toBeChecked();
  });
});

describe("IssueSidebarSections extras", () => {
  beforeEach(() => useIssueSidebarSectionsStore.getState().reset());

  const page = (loading?: Partial<Record<IssueSidebarSection, boolean>>) => (
    <I18nProvider resources={TEST_RESOURCES} locale="en">
      <IssueSidebarSections sections={sections} available={available} loading={loading} footer={<p>footer</p>} />
    </I18nProvider>
  );
  const shown = (id: IssueSidebarSection) =>
    !document.querySelector(`[data-issue-sidebar-section="${id}"]`)!.classList.contains("invisible");

  it("renders the footer last", () => {
    render(page());
    expect(
      screen.getByText("body:metadata").compareDocumentPosition(screen.getByText("footer")) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("shows sections from the top down, holding everything below one that is loading", () => {
    useIssueSidebarSectionsStore.getState().setHidden("metadata", true);
    const { rerender } = render(page({ wakeups: true, deliverables: true }));
    // Mounted all the same, so that they load.
    expect(screen.getByText("body:relations")).toBeInTheDocument();
    expect([shown("properties"), shown("quick_actions")]).toEqual([true, true]);
    expect([shown("wakeups"), shown("relations"), shown("deliverables")]).toEqual([false, false, false]);
    expect(screen.queryByText("footer")).toBeNull();
    expect(screen.queryByRole("button", { name: /1 section hidden/ })).toBeNull();

    rerender(page({ deliverables: true }));
    expect([shown("wakeups"), shown("relations"), shown("deliverables")]).toEqual([true, true, false]);

    rerender(page({}));
    expect(shown("execution_log")).toBe(true);
    expect(screen.getByText("footer")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /1 section hidden/ })).toBeInTheDocument();
  });
});

describe("letSidebarSettingsDragKeysThrough", () => {
  const keyDownOn = (target: EventTarget) => {
    const preventBaseUIHandler = vi.fn();
    letSidebarSettingsDragKeysThrough({ target, preventBaseUIHandler } as unknown as Parameters<
      typeof letSidebarSettingsDragKeysThrough
    >[0]);
    return preventBaseUIHandler;
  };

  it("lets keys out of the dialog only while a settings row is held", () => {
    const handle = document.createElement("button");
    handle.setAttribute("data-sidebar-settings-handle", "");
    expect(keyDownOn(handle)).not.toHaveBeenCalled();

    handle.setAttribute("aria-pressed", "true");
    expect(keyDownOn(handle)).toHaveBeenCalledOnce();
    expect(keyDownOn(document.createElement("button"))).not.toHaveBeenCalled();
  });
});
