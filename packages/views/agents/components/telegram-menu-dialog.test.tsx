import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, expect, test, vi } from "vitest";
import { getTestResources, renderWithI18n } from "../../test/i18n";
import { createI18n } from "@multica/core/i18n/react";
import { TelegramMenuDialog } from "./telegram-menu-dialog";

const { getMenu, updateMenu, toastSuccess } = vi.hoisted(() => ({
  getMenu: vi.fn(),
  updateMenu: vi.fn(),
  toastSuccess: vi.fn(),
}));
vi.mock("sonner", () => ({ toast: { success: toastSuccess } }));
vi.mock("@multica/core/api", () => ({
  api: {
    getBaseUrl: () => "",
    getTelegramMenu: getMenu,
    updateTelegramMenu: updateMenu,
  },
}));
const saved = {
  menu: {
    audience: { mode: "selected", user_ids: ["alice"] },
    root_text: "Choose",
    back_text: "Back",
    pages: [
      {
        command: "tasks",
        title: "Tasks",
        actions: [{ id: "status", label: "Status", request: "Show my tasks" }],
      },
    ],
  },
  members: [
    {
      user_id: "alice",
      name: "Alice",
      avatar_url: null,
      bound_at: "2026-01-01T00:00:00Z",
    },
    { user_id: "bob", name: "Bob", avatar_url: null, bound_at: null },
  ],
  sync_results: [],
};
function show() {
  function Harness() {
    const [open, setOpen] = useState(true);
    return (
      <TelegramMenuDialog
        workspaceId="workspace"
        installationId="installation"
        botUsername="example_bot"
        open={open}
        onOpenChange={setOpen}
      />
    );
  }
  return renderWithI18n(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <Harness />
    </QueryClientProvider>,
  );
}
beforeEach(() => {
  vi.clearAllMocks();
  getMenu.mockResolvedValue(structuredClone(saved));
  updateMenu.mockResolvedValue(structuredClone(saved));
});

test("validation marks only the last failed save's fields and clears corrected ARIA errors", async () => {
  getMenu.mockResolvedValue({ ...saved, menu: null });
  show();
  await screen.findByRole("button", { name: "Add page" });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(screen.getByText("Add at least one page (up to 32).")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Add page" }));
  const title = screen.getByLabelText("Page title 1");
  const request = screen.getByLabelText("Preset request 1");
  for (const input of [title, request]) {
    expect(input).toHaveAttribute("aria-invalid", "false");
    expect(input).not.toHaveAttribute("aria-describedby");
  }
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  for (const input of [title, request]) {
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(document.getElementById(input.getAttribute("aria-describedby")!)).toHaveTextContent("This field is required.");
  }
  fireEvent.change(title, { target: { value: "Tasks" } });
  expect(title).toHaveAttribute("aria-invalid", "false");
  expect(title).not.toHaveAttribute("aria-describedby");
  expect(request).toHaveAttribute("aria-invalid", "true");
  fireEvent.change(request, { target: { value: "Show tasks" } });
  expect(request).toHaveAttribute("aria-invalid", "false");
  expect(request).not.toHaveAttribute("aria-describedby");
  fireEvent.change(screen.getByLabelText("Category menu text"), { target: { value: "" } });
  expect(screen.getByLabelText("Category menu text")).toHaveAttribute("aria-invalid", "false");
  expect(updateMenu).not.toHaveBeenCalled();
});

test.each([
  ["Add page", 0], ["Remove page", 0], ["Move down", 0], ["Move up", 3],
  ["Add button", 0], ["Remove button", 0], ["Move down", 1], ["Move up", 2],
])("%s at index %i clears validation without moving errors to other fields", async (name, index) => {
  const fixture = structuredClone(saved);
  fixture.menu.pages[0]!.title = "";
  fixture.menu.pages[0]!.actions[0]!.label = "";
  fixture.menu.pages[0]!.actions.push({ id: "next", label: "Next", request: "Next task" });
  fixture.menu.pages.push({ command: "other", title: "", actions: [{ id: "status", label: "Status", request: "Other tasks" }] });
  getMenu.mockResolvedValue(fixture);
  show();
  await screen.findByLabelText("Page title 1");
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(screen.getByLabelText("Page title 1")).toHaveAttribute("aria-invalid", "true");
  fireEvent.click(screen.getAllByRole("button", { name })[index]!);
  for (const input of screen.getAllByRole("textbox")) {
    expect(input).toHaveAttribute("aria-invalid", "false");
    expect(input).not.toHaveAttribute("aria-describedby");
  }
  expect(screen.queryByText("This field is required.")).not.toBeInTheDocument();
  expect(updateMenu).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(screen.getAllByText("This field is required.").length).toBeGreaterThan(0);
});

test("an empty button list has its own count hint and new buttons wait for Save", async () => {
  show();
  await screen.findByRole("button", { name: "Remove button" });
  fireEvent.click(screen.getByRole("button", { name: "Remove button" }));
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(screen.getByText("Add at least one button (up to 32).")).toBeInTheDocument();
  expect(screen.queryByText(/Limit exceeded/)).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Add button" }));
  expect(screen.queryByText("Add at least one button (up to 32).")).not.toBeInTheDocument();
  expect(screen.getByLabelText("Button label 1")).toHaveAttribute("aria-invalid", "false");
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(screen.getByLabelText("Button label 1")).toHaveAttribute("aria-invalid", "true");
  expect(updateMenu).not.toHaveBeenCalled();
});

test.each([false, true])("successful save closes and toasts with bound members: %s", async (hasMembers) => {
  updateMenu.mockResolvedValue({
    ...saved,
    sync_results: hasMembers
      ? [{ user_id: "alice", operation: "set", ok: true }]
      : [],
  });
  show();
  await screen.findByLabelText("Page title 1");
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
  );
  expect(toastSuccess).toHaveBeenCalledWith("Menu saved");
  expect(screen.queryByText("Menu saved.")).not.toBeInTheDocument();
});

test("saves structured edits without sending credentials and retries saved configuration", async () => {
  show();
  const title = await screen.findByLabelText("Page title 1");
  fireEvent.change(title, { target: { value: "My tasks" } });
  updateMenu.mockResolvedValue({
    ...saved,
    sync_results: [
      {
        user_id: "alice",
        operation: "set",
        ok: false,
        error: "chat not found",
        retry_after: 0,
      },
    ],
  });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(updateMenu).toHaveBeenCalledWith(
      "workspace",
      "installation",
      expect.objectContaining({
        menu: expect.objectContaining({
          pages: [expect.objectContaining({ title: "My tasks" })],
        }),
      }),
    ),
  );
  expect(screen.getByRole("dialog")).toBeInTheDocument();
  expect(toastSuccess).not.toHaveBeenCalled();
  expect(screen.queryByText("Menu saved.")).not.toBeInTheDocument();
  fireEvent.click(await screen.findByRole("button", { name: "Retry sync" }));
  await waitFor(() =>
    expect(updateMenu).toHaveBeenLastCalledWith(
      "workspace",
      "installation",
      {},
    ),
  );
  expect(await screen.findByRole("button", { name: "Retry sync" })).toBeEnabled();
  expect(screen.getByText("Alice: chat not found")).toBeInTheDocument();
  expect(toastSuccess).not.toHaveBeenCalled();
  updateMenu.mockResolvedValue(saved);
  fireEvent.click(screen.getByRole("button", { name: "Retry sync" }));
  await waitFor(() =>
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
  );
  expect(toastSuccess).toHaveBeenCalledWith("Menu saved");
});

test("member picker disables unbound people and cancelling writes nothing", async () => {
  show();
  await screen.findByLabelText("Page title 1");
  fireEvent.click(screen.getByRole("button", { name: "Select members" }));
  expect(await screen.findByRole("checkbox", { name: /Bob/ })).toHaveAttribute(
    "aria-disabled",
    "true",
  );
  const unbound = screen.getByRole("checkbox", { name: /Bob/ });
  fireEvent.click(unbound);
  expect(unbound).toHaveAttribute("aria-checked", "false");
  fireEvent.change(screen.getByPlaceholderText("Search members"), {
    target: { value: "Alice" },
  });
  expect(
    screen.queryByRole("checkbox", { name: /Bob/ }),
  ).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Select members" }));
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(updateMenu).not.toHaveBeenCalled();
});

test("invalid structured input is shown inline and never saved", async () => {
  show();
  fireEvent.change(await screen.findByLabelText("Page title 1"), {
    target: { value: "" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(screen.getByLabelText("Page title 1")).toHaveAttribute(
    "aria-invalid",
    "true",
  );
  expect(screen.getByText("This field is required.")).toBeInTheDocument();
  expect(updateMenu).not.toHaveBeenCalled();
});

test.each([
  [1, "Removes the page and the menu in members' private chats."],
  [2, "Removes all 2 pages and the menu in members' private chats."],
])("removing a %i-page menu requires confirmation and cancelling preserves it", async (count, description) => {
  getMenu.mockResolvedValue({
    ...saved,
    menu: {
      ...saved.menu,
      pages: Array.from({ length: count }, (_, i) => ({
        ...saved.menu.pages[0],
        command: `page_${i}`,
      })),
    },
    members: [{ ...saved.members[0], bound_at: null }],
  });
  updateMenu.mockResolvedValue({ menu: null, members: [], sync_results: [] });
  show();
  expect(
    await screen.findByText(/Unbound, no longer active/),
  ).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Remove menu" }));
  const confirmation = await screen.findByRole("alertdialog", {
    name: "Remove private-chat menu?",
  });
  expect(confirmation).toHaveTextContent(description);
  expect(document.querySelector('[data-slot="alert-dialog-overlay"]')).toBeInTheDocument();
  expect(updateMenu).not.toHaveBeenCalled();
  fireEvent.click(within(confirmation).getByRole("button", { name: "Cancel" }));
  await waitFor(() =>
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument(),
  );
  expect(updateMenu).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Remove menu" }));
  const reopened = await screen.findByRole("alertdialog");
  fireEvent.click(within(reopened).getByRole("button", { name: "Remove" }));
  await waitFor(() =>
    expect(updateMenu).toHaveBeenCalledWith("workspace", "installation", {
      menu: null,
    }),
  );
  expect(updateMenu).toHaveBeenCalledTimes(1);
  await waitFor(() =>
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument(),
  );
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(toastSuccess).toHaveBeenCalledWith("Menu removed");
  expect(screen.queryByText(/Limit exceeded/)).not.toBeInTheDocument();
});

test("failed save stays open and does not show a success toast", async () => {
  updateMenu.mockRejectedValueOnce(new Error("Save failed"));
  show();
  await screen.findByLabelText("Page title 1");
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Save failed");
  expect(screen.getByRole("dialog")).toBeInTheDocument();
  expect(toastSuccess).not.toHaveBeenCalled();
});

test("all-bound mode with nobody bound explains future bindings without an empty list", async () => {
  getMenu.mockResolvedValue({
    ...saved,
    menu: { ...saved.menu, audience: { mode: "all_bound" } },
    members: [],
  });
  show();
  expect(await screen.findByText(
    "Future bindings are included and receive commands automatically.",
  )).toBeInTheDocument();
  expect(screen.queryByText(/Currently 0/)).not.toBeInTheDocument();
  expect(screen.getByText(/No members have bound @example_bot yet/)).toBeInTheDocument();
});

test("all-bound mode with one bound member keeps its count and name", async () => {
  getMenu.mockResolvedValue({
    ...saved,
    menu: { ...saved.menu, audience: { mode: "all_bound" } },
  });
  show();
  expect(await screen.findByText(
    "Currently 1: Alice. Future bindings are included and receive commands automatically.",
  )).toBeInTheDocument();
});

test.each([
  ["en", "1 menu page", "2 menu pages"],
  ["es", "1 página de menú", "2 páginas de menú"],
  ["fr", "1 page de menu", "2 pages de menu"],
  ["pt-BR", "1 página de menu", "2 páginas de menu"],
  ["ru", "1 страница меню", "2 страницы меню"],
  ["zh-Hans", "1 个菜单页面", "2 个菜单页面"],
  ["zh-Hant", "1 個選單頁面", "2 個選單頁面"],
  ["ja", "メニュー 1 ページ", "メニュー 2 ページ"],
  ["ko", "메뉴 1페이지", "메뉴 2페이지"],
] as const)("menu card summary uses localized singular and plural counts in %s", (locale, one, two) => {
  const t = createI18n(locale, getTestResources(locale)).getFixedT(locale, "settings");
  expect(t(($) => $.telegram.menu.summary, { count: 1 })).toBe(one);
  expect(t(($) => $.telegram.menu.summary, { count: 2 })).toBe(two);
});

test("Russian card summary handles many and compound singular page counts", () => {
  const t = createI18n("ru", getTestResources("ru")).getFixedT("ru", "settings");
  expect(t(($) => $.telegram.menu.summary, { count: 5 })).toBe("5 страниц меню");
  expect(t(($) => $.telegram.menu.summary, { count: 21 })).toBe("21 страница меню");
});

test("removing after a partial save closes both dialogs without stale validation or success text", async () => {
  updateMenu.mockResolvedValueOnce({
    ...saved,
    sync_results: [{ user_id: "alice", ok: false, operation: "set", error: "chat not found" }],
  });
  show();
  await screen.findByLabelText("Page title 1");
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await screen.findByRole("button", { name: "Retry sync" });
  updateMenu.mockResolvedValue({ menu: null, members: [], sync_results: [] });
  fireEvent.click(screen.getByRole("button", { name: "Remove menu" }));
  const confirmation = await screen.findByRole("alertdialog");
  fireEvent.click(within(confirmation).getByRole("button", { name: "Remove" }));
  await waitFor(() => {
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
  expect(screen.queryByText(/Limit exceeded/)).not.toBeInTheDocument();
  expect(screen.queryByText("Menu saved.")).not.toBeInTheDocument();
  expect(toastSuccess).toHaveBeenCalledTimes(1);
  expect(toastSuccess).toHaveBeenCalledWith("Menu removed");
});

test("removal disables both confirmation buttons while pending and preserves errors for retry", async () => {
  let rejectRemoval!: (error: Error) => void;
  const pending = new Promise<never>((_, reject) => {
    rejectRemoval = reject;
  });
  updateMenu.mockResolvedValue({ menu: null, members: [], sync_results: [] });
  updateMenu.mockReturnValueOnce(pending);
  show();
  await screen.findByLabelText("Page title 1");
  fireEvent.click(screen.getByRole("button", { name: "Remove menu" }));
  const confirmation = await screen.findByRole("alertdialog");
  const remove = within(confirmation).getByRole("button", { name: "Remove" });
  const cancel = within(confirmation).getByRole("button", { name: "Cancel" });
  fireEvent.click(remove);
  await waitFor(() => {
    expect(remove).toBeDisabled();
    expect(cancel).toBeDisabled();
  });
  expect(confirmation).toBeInTheDocument();
  rejectRemoval(new Error("Could not remove the menu."));
  expect(await within(confirmation).findByRole("alert")).toHaveTextContent(
    "Could not remove the menu.",
  );
  expect(confirmation).toBeInTheDocument();
  expect(remove).toBeEnabled();
  expect(cancel).toBeEnabled();
  fireEvent.click(remove);
  await waitFor(() =>
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument(),
  );
  expect(updateMenu).toHaveBeenCalledTimes(2);
  expect(updateMenu).toHaveBeenLastCalledWith("workspace", "installation", {
    menu: null,
  });
});

test("cancelling after a failed removal clears the error", async () => {
  updateMenu.mockRejectedValueOnce(new Error("Could not remove the menu."));
  show();
  await screen.findByLabelText("Page title 1");
  fireEvent.click(screen.getByRole("button", { name: "Remove menu" }));
  const confirmation = await screen.findByRole("alertdialog");
  fireEvent.click(within(confirmation).getByRole("button", { name: "Remove" }));
  expect(await within(confirmation).findByRole("alert")).toHaveTextContent(
    "Could not remove the menu.",
  );
  fireEvent.click(within(confirmation).getByRole("button", { name: "Cancel" }));
  await waitFor(() =>
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument(),
  );
  expect(screen.queryByText("Could not remove the menu.")).not.toBeInTheDocument();
  expect(screen.getByLabelText("Page title 1")).toBeInTheDocument();
});

test.each(["Selected bound members", "All bound members"])(
  "partial removal clears old pages, preserves the draft and blocks stale saves in %s mode",
  async (audience) => {
    updateMenu.mockResolvedValue({
      ...saved,
      menu: null,
      sync_results: [{ user_id: "alice", operation: "delete", ok: false, error: "temporary delete failure", retry_after: 0 }],
    });
    show();
    const root = await screen.findByLabelText("Category menu text");
    fireEvent.change(root, { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(screen.getByText("This field is required.")).toBeInTheDocument();
    expect(updateMenu).not.toHaveBeenCalled();
    fireEvent.change(root, { target: { value: "Draft categories" } });
    fireEvent.change(screen.getByLabelText("Back button text"), { target: { value: "Draft back" } });
    fireEvent.click(screen.getByRole("radio", { name: audience }));
    fireEvent.click(screen.getByRole("button", { name: "Remove menu" }));
    const confirmation = await screen.findByRole("alertdialog");
    fireEvent.click(within(confirmation).getByRole("button", { name: "Remove" }));
    expect(await screen.findByText("Alice: temporary delete failure")).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Page title 1")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Category menu text")).toHaveValue("Draft categories");
    expect(screen.getByLabelText("Back button text")).toHaveValue("Draft back");
    expect(screen.getByRole("radio", { name: audience })).toBeChecked();
    if (audience === "Selected bound members") {
      expect(screen.getByRole("button", { name: "Remove Alice" })).toBeInTheDocument();
    }
    expect(screen.queryByText(/Limit exceeded/)).not.toBeInTheDocument();
    expect(toastSuccess).not.toHaveBeenCalled();
    updateMenu.mockClear();
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(updateMenu).not.toHaveBeenCalled();
    expect(screen.getByText("Add at least one page (up to 32).")).toBeInTheDocument();
    updateMenu.mockResolvedValue({ ...saved, menu: null, sync_results: [] });
    fireEvent.click(screen.getByRole("button", { name: "Retry sync" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(updateMenu).toHaveBeenCalledWith("workspace", "installation", {});
    expect(updateMenu).toHaveBeenCalledTimes(1);
    expect(toastSuccess).toHaveBeenCalledWith("Menu removed");
  },
);
