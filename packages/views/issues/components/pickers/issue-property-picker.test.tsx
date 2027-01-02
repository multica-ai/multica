import { useState } from "react";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { searchIssuesLite } from "@multica/core/search-index";
import type { IssuePropertyValue } from "@multica/core/types";
import { NavigationProvider } from "../../../navigation";
import { renderWithI18n } from "../../../test/i18n";
import { CustomPropertyValueInput } from "./custom-property-picker";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "studio" }));
vi.mock("@multica/core/api", () => ({ api: { listIssueReferences: vi.fn() } }));
vi.mock("@multica/core/search-index", () => ({ searchIssuesLite: vi.fn() }));

const match = {
  id: "target", identifier: "DEV-7", number: 7, title: "Welcome screen",
  status: "todo" as const, project_id: null, parent_issue_id: null, duplicate_of: null,
};

function editor(type: string, initial?: IssuePropertyValue) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const push = vi.fn();
  const change = vi.fn();
  function Draft() {
    const [value, setValue] = useState(initial);
    return (
      <CustomPropertyValueInput
        property={{
          id: "p", name: "Related", type, workspace_id: "studio", archived: false,
          config: {}, position: 0, created_at: "", updated_at: "",
        }}
        value={value}
        defaultOpen
        onChange={(next) => { change(next); setValue(next); }}
      />
    );
  }
  renderWithI18n(
    <QueryClientProvider client={client}>
      <WorkspaceSlugProvider slug="studio">
        <NavigationProvider value={{
          push, replace: vi.fn(), back: vi.fn(), pathname: "/", hash: "",
          searchParams: new URLSearchParams(), getShareableUrl: (path) => path,
        }}>
          <Draft />
        </NavigationProvider>
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return { change, push };
}

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(searchIssuesLite).mockResolvedValue({ issues: [match] });
  vi.mocked(api.listIssueReferences).mockResolvedValue([match]);
});

it("selects the first key match with Enter and navigates via the current issue key", async () => {
  const { change, push } = editor("issue");
  const input = await screen.findByPlaceholderText("Search issues...");
  fireEvent.change(input, { target: { value: "DEV-7" } });
  await screen.findByText("Welcome screen");
  fireEvent.keyDown(input, { key: "Enter" });
  expect(change).toHaveBeenCalledWith("target");
  const link = await screen.findByRole("link", { name: "DEV-7 Welcome screen" });
  await userEvent.click(link);
  expect(push).toHaveBeenCalledWith("/studio/issues/DEV-7");
});

it("retains an unavailable ID while adding by title, then removes and clears", async () => {
  const { change } = editor("multi_issue", ["gone"]);
  const input = await screen.findByPlaceholderText("Search issues...");
  fireEvent.change(input, { target: { value: "Welcome" } });
  await userEvent.click(await screen.findByText("Welcome screen"));
  expect(searchIssuesLite).toHaveBeenCalledWith(expect.objectContaining({ q: "Welcome" }));
  expect(change).toHaveBeenLastCalledWith(["gone", "target"]);
  fireEvent.change(input, { target: { value: "" } });
  await userEvent.click(await screen.findByRole("button", { name: "Unavailable" }));
  expect(change).toHaveBeenLastCalledWith(["target"]);
  expect(screen.queryByText("gone")).toBeNull();
  await userEvent.click(screen.getByText("No value"));
  await waitFor(() => expect(change).toHaveBeenLastCalledWith(undefined));
});
