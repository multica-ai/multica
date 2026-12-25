import { useState } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import { issueDetailOptions, issueKeys } from "@multica/core/issues/queries";
import { onIssuePropertiesChanged } from "@multica/core/issues/ws-updaters";
import type { Issue, IssueProperty, IssuePropertyValue } from "@multica/core/types";
import enIssues from "../../../locales/en/issues.json";
import { CustomPropertyValueEditor, CustomPropertyValueInput } from "./custom-property-picker";

vi.mock("@multica/core/api", () => ({
  api: { getIssue: vi.fn(), setIssueProperty: vi.fn(), unsetIssueProperty: vi.fn() },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

const property: IssueProperty = {
  id: "p-1", workspace_id: "ws-1", name: "Reference", type: "text",
  config: {}, position: 1, archived: false,
  created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z",
};
const issue: Issue = {
  id: "issue-1", workspace_id: "ws-1", number: 1, identifier: "MUL-1",
  title: "Scalar editing", description: null, status: "todo", priority: "none",
  assignee_type: null, assignee_id: null, creator_type: "member", creator_id: "member-1",
  parent_issue_id: null, project_id: null, position: 1, stage: null,
  start_date: null, due_date: null, labels: [], metadata: {}, revision: 1,
  properties: { [property.id]: "original" },
  created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z",
};

const scalarCases = [
  {
    type: "text", initial: "original", remote: "remote",
    draft: "  local draft  ", submitted: "local draft",
  },
  {
    type: "number", initial: 12, remote: 99,
    draft: "34.50", submitted: 34.5,
  },
  {
    type: "url", initial: "https://old.example", remote: "https://remote.example",
    draft: "  https://draft.example  ", submitted: "https://draft.example",
  },
] as const;

function Locale({ children }: { children: React.ReactNode }) {
  return <I18nProvider locale="en" resources={{ en: { issues: enIssues } }}>{children}</I18nProvider>;
}

function renderInput(type: IssueProperty["type"] = "text", initial: IssuePropertyValue | undefined = "original") {
  const onChange = vi.fn();
  const tree = (value: IssuePropertyValue | undefined) => (
    <Locale>
      <CustomPropertyValueInput property={{ ...property, type }} value={value} onChange={onChange} defaultOpen trigger="Edit" />
      <button>Outside</button>
    </Locale>
  );
  const view = render(tree(initial));
  return { onChange, showValue: (value: IssuePropertyValue | undefined) => view.rerender(tree(value)) };
}

function renderQueryEditor(currentProperty = property, initial = issue) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity }, mutations: { retry: false } } });
  const key = issueKeys.detail("ws-1", initial.id);
  client.setQueryData(key, initial);
  vi.mocked(api.getIssue).mockResolvedValue(initial);
  function Editor() {
    const { data } = useQuery(issueDetailOptions("ws-1", initial.id));
    return data && <CustomPropertyValueEditor issue={data} property={currentProperty} defaultOpen />;
  }
  render(<QueryClientProvider client={client}><Locale><Editor /></Locale></QueryClientProvider>);
  return { client, key };
}

beforeEach(() => vi.resetAllMocks());

describe("scalar property editing sessions", () => {
  it.each(scalarCases)("preserves a dirty $type draft across live updates, clears and refetches", async ({ type, initial, draft, remote }) => {
    const currentProperty = { ...property, type };
    const { client, key } = renderQueryEditor(currentProperty, {
      ...issue, properties: { [property.id]: initial },
    });
    const input = await screen.findByRole(type === "number" ? "spinbutton" : "textbox");
    fireEvent.change(input, { target: { value: draft } });

    // Exercise the same production handler used by issue_properties:changed.
    const properties = { [property.id]: remote };
    const triggerName = String(remote);
    vi.mocked(api.getIssue).mockResolvedValue({ ...issue, revision: 2, properties });
    await act(async () => onIssuePropertiesChanged(client, "ws-1", issue.id, properties, 2));
    expect(client.getQueryData<Issue>(key)).toMatchObject({ properties, revision: 2 });
    await waitFor(() => expect(screen.getByRole("button", { name: triggerName })).toBeInTheDocument());
    expect(input).toHaveDisplayValue(draft);

    vi.mocked(api.getIssue).mockResolvedValue({ ...issue, revision: 3, properties: {} });
    await act(async () => onIssuePropertiesChanged(client, "ws-1", issue.id, {}, 3));
    expect(client.getQueryData<Issue>(key)).toMatchObject({ properties: {}, revision: 3 });
    await waitFor(() => expect(screen.getByRole("button", { name: "Empty" })).toBeInTheDocument());
    expect(input).toHaveDisplayValue(draft);

    vi.mocked(api.getIssue).mockResolvedValue({ ...issue, revision: 4, properties });
    await act(async () => { await client.refetchQueries({ queryKey: key }); });
    expect(api.getIssue).toHaveBeenCalledWith(issue.id, { workspace: { workspaceId: "ws-1" } });
    expect(client.getQueryData<Issue>(key)).toMatchObject({ properties, revision: 4 });
    await waitFor(() => expect(screen.getByRole("button", { name: triggerName })).toBeInTheDocument());
    expect(input).toHaveDisplayValue(draft);
    expect(api.setIssueProperty).not.toHaveBeenCalled();
    expect(api.unsetIssueProperty).not.toHaveBeenCalled();
    client.clear();
  });

  it.each(scalarCases)("continues syncing a clean open $type editor", async ({ type, initial, remote }) => {
    const { showValue, onChange } = renderInput(type, initial);
    const input = await screen.findByRole(type === "number" ? "spinbutton" : "textbox");
    expect(input).toHaveDisplayValue(String(initial));
    showValue(remote);
    expect(input).toHaveDisplayValue(String(remote));
    showValue(undefined);
    expect(input).toHaveDisplayValue("");
    showValue(initial);
    expect(input).toHaveDisplayValue(String(initial));
    expect(onChange).not.toHaveBeenCalled();
  });

  it("keeps a clean editor live and becomes clean again when reverted to its adopted baseline", async () => {
    const { showValue, onChange } = renderInput();
    const input = await screen.findByRole("textbox");
    showValue("adopted");
    expect(input).toHaveValue("adopted");
    fireEvent.change(input, { target: { value: "local" } });
    showValue("latest");
    expect(input).toHaveValue("local");
    fireEvent.change(input, { target: { value: "adopted" } });
    await waitFor(() => expect(input).toHaveValue("latest"));
    showValue(undefined);
    expect(input).toHaveValue("");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("treats editing whitespace as dirty and does not equate a remote value with the adopted baseline", async () => {
    const { showValue } = renderInput();
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: " original " } });
    showValue(" original ");
    showValue("another remote value");
    expect(input).toHaveValue(" original ");
  });

  it.each([
    ["url", "https://one.example"],
    ["multi_url", ["https://one.example", "https://two.example"]],
  ] as const)("exposes saved %s destinations to the iOS home-screen link menu", async (type, value) => {
    Object.defineProperty(navigator, "standalone", { configurable: true, value: true });
    Object.defineProperty(navigator, "maxTouchPoints", { configurable: true, value: 5 });
    try {
      renderInput(type, typeof value === "string" ? value : [...value]);
      const links = await screen.findAllByRole("link", { name: "Open link" });
      expect(links.map((link) => link.getAttribute("href"))).toEqual([value].flat());
      for (const link of links) {
        expect(link).toHaveAttribute("target", "_blank");
        expect(link).toHaveAttribute("rel", "noopener noreferrer");
      }
    } finally {
      Reflect.deleteProperty(navigator, "standalone");
      Reflect.deleteProperty(navigator, "maxTouchPoints");
    }
  });

  it("keeps a URL draft on internal blur and opens the latest saved URL", async () => {
    const user = userEvent.setup();
    const open = vi.spyOn(window, "open").mockImplementation(() => null);
    const { showValue, onChange } = renderInput("url", "https://old.example");
    const input = await screen.findByRole("textbox");
    await user.clear(input);
    await user.type(input, "https://draft.example");
    await user.tab();
    expect(screen.getByRole("button", { name: "Open link" })).toHaveFocus();
    showValue("https://latest.example");
    await user.click(screen.getByRole("button", { name: "Open link" }));
    expect(open).toHaveBeenCalledWith("https://latest.example", "_blank", "noopener,noreferrer");
    expect(input).toHaveValue("https://draft.example");
    expect(onChange).not.toHaveBeenCalled();
    open.mockRestore();
  });

  it.each(["Escape", "outside"])("discards unsubmitted edits on %s and reopens with the latest value", async (dismiss) => {
    const user = userEvent.setup();
    const { showValue, onChange } = renderInput();
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: "local" } });
    showValue("remote");
    if (dismiss === "Escape") await user.keyboard("{Escape}");
    else await user.click(screen.getByRole("button", { name: "Outside" }));
    await waitFor(() => expect(screen.queryByRole("textbox")).not.toBeInTheDocument());
    showValue("latest");
    await user.click(screen.getByRole("button", { name: "Edit" }));
    expect(await screen.findByRole("textbox")).toHaveValue("latest");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("resets dirty state on a controlled close and synchronizes again after reopening", async () => {
    const onChange = vi.fn();
    function Controlled() {
      const [open, setOpen] = useState(true);
      const [value, setValue] = useState("original");
      return <Locale>
        <CustomPropertyValueInput property={property} value={value} open={open} onOpenChange={setOpen} onChange={onChange} />
        <button onClick={() => { setOpen(false); setValue("remote"); }}>Close</button>
      </Locale>;
    }
    render(<Controlled />);
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: "local" } });
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(screen.queryByRole("textbox")).not.toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "remote" }));
    expect(await screen.findByRole("textbox")).toHaveValue("remote");
    expect(onChange).not.toHaveBeenCalled();
  });

  it.each(["issue", "property"])("isolates a dirty session when switching %s", async (target) => {
    const client = new QueryClient();
    const tree = (currentIssue: Issue, currentProperty = property) => <QueryClientProvider client={client}><Locale>
      <CustomPropertyValueEditor issue={currentIssue} property={currentProperty} defaultOpen />
    </Locale></QueryClientProvider>;
    const view = render(tree(issue));
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: "local" } });
    const nextProperty = target === "property" ? { ...property, id: "p-2" } : property;
    view.rerender(tree({ ...issue, id: target === "issue" ? "issue-2" : issue.id, properties: { [nextProperty.id]: "next" } }, nextProperty));
    expect(await screen.findByRole("textbox")).toHaveValue("next");
    client.clear();
  });

  it("isolates property drafts in the mutation-free create-flow input", async () => {
    const onChange = vi.fn();
    const tree = (id: string) => <Locale>
      <CustomPropertyValueInput property={{ ...property, id }} value="same saved value" onChange={onChange} defaultOpen />
    </Locale>;
    const view = render(tree("p-1"));
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: "local" } });
    view.rerender(tree("p-2"));
    expect(await screen.findByRole("textbox")).toHaveValue("same saved value");
    expect(onChange).not.toHaveBeenCalled();
  });

  it.each(scalarCases)("commits the local $type draft after a remote update and closes", async ({ type, initial, draft, remote, submitted }) => {
    const { showValue, onChange } = renderInput(type, initial);
    const input = await screen.findByRole(type === "number" ? "spinbutton" : "textbox");
    fireEvent.change(input, { target: { value: draft } });
    showValue(remote);
    // user-event does not emulate implicit Enter submission for number inputs.
    if (type === "number") fireEvent.submit(input.closest("form")!);
    else await userEvent.type(input, "{Enter}");
    expect(onChange).toHaveBeenCalledExactlyOnceWith(submitted);
    await waitFor(() => expect(input).not.toBeInTheDocument());
  });

  it.each(["remote", undefined])("uses the current saved value %s to decide whether an empty Enter clears", async (remote) => {
    const { showValue, onChange } = renderInput();
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "   " } });
    showValue(remote);
    await userEvent.type(input, "{Enter}");
    if (remote === undefined) expect(onChange).not.toHaveBeenCalled();
    else expect(onChange).toHaveBeenCalledExactlyOnceWith(undefined);
    await waitFor(() => expect(input).not.toBeInTheDocument());
  });
});

describe("select property picker", () => {
  const selectOptions = Array.from({ length: 51 }, (_, i) => ({
    id: `option-${i + 1}`, name: `Service ${i + 1}`, color: "#3b82f6",
  }));
  const selectProperty: IssueProperty = {
    id: "p-1", workspace_id: "ws-1", name: "Services", type: "multi_select",
    config: { options: selectOptions }, position: 1, archived: false,
    created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z",
  };

  function renderSelectPicker(count: number, type: "select" | "multi_select" = "multi_select", optionCount = 8) {
    const onChange = vi.fn();
    function Picker() {
      const [value, setValue] = useState<IssuePropertyValue | undefined>(
        type === "multi_select" ? selectOptions.slice(0, count).map((option) => option.id) : undefined,
      );
      return (
        <I18nProvider locale="en" resources={{ en: { issues: enIssues } }}>
          <CustomPropertyValueInput
            property={{ ...selectProperty, type, config: { options: selectOptions.slice(0, optionCount) } }}
            value={value}
            defaultOpen
            trigger="Services"
            onChange={(next) => { onChange(next); setValue(next); }}
          />
        </I18nProvider>
      );
    }
    render(<Picker />);
    return onChange;
  }

  it("caps multi-select values at 50 while allowing removal and replacement", async () => {
    const user = userEvent.setup();
    const onChange = renderSelectPicker(50, "multi_select", 51);
    const last = await screen.findByRole("button", { name: "Service 51" });
    expect(last).toBeDisabled();
    await user.click(last);
    expect(onChange).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Service 50" }));
    expect(last).toBeEnabled();
    await user.click(last);
    expect(onChange).toHaveBeenLastCalledWith([
      ...selectOptions.slice(0, 49).map((option) => option.id), "option-51",
    ]);
    expect(screen.getByRole("button", { name: "Service 50" })).toBeDisabled();
    expect(last).toBeEnabled();
  });

  it.each(["select", "multi_select"] as const)("searches and selects the last %s option with the keyboard", async (type) => {
    const user = userEvent.setup();
    const onChange = renderSelectPicker(0, type);
    const search = await screen.findByRole("textbox");
    await user.type(search, "SERVICE 8{Enter}");
    expect(onChange).toHaveBeenLastCalledWith(type === "select" ? "option-8" : ["option-8"]);
  });

  it("does not clear the value when a search has no matches", async () => {
    const user = userEvent.setup();
    const onChange = renderSelectPicker(1);
    await user.type(await screen.findByRole("textbox"), "no such service{Enter}");
    expect(screen.queryByRole("button", { name: "Service 1" })).not.toBeInTheDocument();
    expect(onChange).not.toHaveBeenCalled();
  });

  it("resets the search when reopened after selection", async () => {
    const user = userEvent.setup();
    renderSelectPicker(0, "select");
    await user.type(await screen.findByRole("textbox"), "Service 8{Enter}");
    await user.click(screen.getByRole("button", { name: "Services" }));
    expect(await screen.findByRole("textbox")).toHaveValue("");
    expect(screen.getByRole("button", { name: "Service 1" })).toBeInTheDocument();
  });
});

describe("list property editing", () => {
  const listProperty: IssueProperty = {
    id: "p-1", workspace_id: "ws-1", name: "Related links", type: "multi_url",
    config: {}, position: 1, archived: false,
    created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z",
  };
  const listIssue: Issue = {
    ...issue,
    title: "Related links",
    properties: { [listProperty.id]: ["https://existing.example"] },
  };

  function renderListEditor() {
    const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
    const editor = (currentIssue: Issue, currentProperty = listProperty) => (
      <QueryClientProvider client={client}>
        <I18nProvider locale="en" resources={{ en: { issues: enIssues } }}>
          <CustomPropertyValueEditor issue={currentIssue} property={currentProperty} defaultOpen />
        </I18nProvider>
      </QueryClientProvider>
    );
    const view = render(editor(listIssue));
    return {
      ...view,
      showIssue: (next: Issue, nextProperty = listProperty) => view.rerender(editor(next, nextProperty)),
    };
  }

  beforeEach(() => vi.resetAllMocks());

  it("explains a missing URL scheme and keeps the draft editable", async () => {
    const user = userEvent.setup();
    renderListEditor();
    const input = await screen.findByPlaceholderText("https://...");
    await user.type(input, "example.com{Enter}");

    expect(await screen.findByRole("alert")).toHaveTextContent("http:// or https://");
    expect(input).toHaveValue("example.com");
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(api.setIssueProperty).not.toHaveBeenCalled();

    await user.clear(input);
    await user.type(input, "https://example.com");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("retains a server-rejected URL and clears it only after a successful retry", async () => {
    const user = userEvent.setup();
    vi.mocked(api.setIssueProperty).mockRejectedValueOnce(new Error("URL must have a host"));
    renderListEditor();
    const input = await screen.findByPlaceholderText("https://...");
    await user.type(input, "https://{Enter}");

    expect(await screen.findByRole("alert")).toHaveTextContent("URL must have a host");
    expect(input).toHaveValue("https://");
    expect(api.setIssueProperty).toHaveBeenCalledWith(listIssue.id, listProperty.id, [
      "https://existing.example", "https://",
    ]);

    vi.mocked(api.setIssueProperty).mockResolvedValueOnce({
      properties: { [listProperty.id]: ["https://existing.example", "https://example.com"] },
      issue_revision: 2,
    });
    await user.type(input, "example.com{Enter}");
    await waitFor(() => expect(input).toHaveValue(""));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps the draft but clears the old error when reopened", async () => {
    const user = userEvent.setup();
    renderListEditor();
    await user.type(await screen.findByRole("textbox", { name: listProperty.name }), "example.com{Enter}");
    expect(await screen.findByRole("alert")).toBeInTheDocument();

    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "https://existing.example" }));

    const input = await screen.findByRole("textbox", { name: listProperty.name });
    expect(input).toHaveValue("example.com");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(input).toHaveAttribute("aria-invalid", "false");
    expect(input).not.toHaveAttribute("aria-describedby");
  });

  it.each(["issue", "property"])("resets the draft and error when switching %s in the same editor", async (target) => {
    const user = userEvent.setup();
    const { showIssue } = renderListEditor();
    await user.type(await screen.findByRole("textbox", { name: listProperty.name }), "example.com{Enter}");
    expect(await screen.findByRole("alert")).toBeInTheDocument();

    const nextProperty = target === "property" ? { ...listProperty, id: "p-2" } : listProperty;
    showIssue({
      ...listIssue,
      id: target === "issue" ? "issue-2" : listIssue.id,
      properties: { [nextProperty.id]: ["https://next.example"] },
    }, nextProperty);

    expect(await screen.findByRole("textbox", { name: listProperty.name })).toHaveValue("");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remove https://next.example" })).toBeEnabled();
  });

  it("does not carry an in-flight failure into another issue's draft", async () => {
    const user = userEvent.setup();
    let fail!: (error: Error) => void;
    vi.mocked(api.setIssueProperty).mockImplementationOnce(() => new Promise((_resolve, reject) => {
      fail = reject;
    }));
    const { showIssue } = renderListEditor();
    await user.type(await screen.findByRole("textbox", { name: listProperty.name }), "https://old.example{Enter}");
    await waitFor(() => expect(api.setIssueProperty).toHaveBeenCalledTimes(1));

    showIssue({ ...listIssue, id: "issue-2" });
    const input = await screen.findByRole("textbox", { name: listProperty.name });
    expect(input).toHaveValue("");
    expect(input).not.toHaveAttribute("readonly");
    await user.type(input, "https://new.example");

    await act(async () => fail(new Error("Previous issue write failed")));
    expect(input).toHaveValue("https://new.example");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps the draft and prevents overlapping add/remove requests while saving", async () => {
    const user = userEvent.setup();
    let finish!: () => void;
    vi.mocked(api.setIssueProperty).mockImplementationOnce(() => new Promise((resolve) => {
      finish = () => resolve({ properties: {}, issue_revision: 2 });
    }));
    renderListEditor();
    const input = await screen.findByPlaceholderText("https://...");
    await user.type(input, "https://example.com{Enter}");
    await waitFor(() => expect(api.setIssueProperty).toHaveBeenCalledTimes(1));

    expect(input).toHaveValue("https://example.com");
    expect(screen.getByRole("button", { name: "Remove https://existing.example" })).toBeDisabled();
    fireEvent.submit(input.closest("form")!);
    expect(api.setIssueProperty).toHaveBeenCalledTimes(1);

    await act(async () => finish());
    await waitFor(() => expect(input).toHaveValue(""));
  });

  it("still appends and clears a synchronous issue-creation draft", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <I18nProvider locale="en" resources={{ en: { issues: enIssues } }}>
        <CustomPropertyValueInput
          property={{ ...listProperty, type: "multi_text" }} value={["alpha"]}
          onChange={onChange} defaultOpen
        />
      </I18nProvider>,
    );
    const input = await screen.findByPlaceholderText("Enter value...");
    await user.type(input, "Smith, John{Enter}");
    expect(onChange).toHaveBeenCalledWith(["alpha", "Smith, John"]);
    await waitFor(() => expect(input).toHaveValue(""));
  });
});
