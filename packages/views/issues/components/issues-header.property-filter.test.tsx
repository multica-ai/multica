// @vitest-environment jsdom

/**
 * The scalar custom-property filter (text / number / date / url), driven
 * against the REAL Base UI menu primitives — not a flattened mock, because the
 * menu popup's typeahead/list-navigation handlers are exactly what break the
 * value input (they stopEvent() every printable key). See
 * issues-header.status-filter.test.tsx for the same rationale on the status
 * section.
 */

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createStore } from "zustand/vanilla";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import {
  type IssueViewState,
  viewStoreSlice,
} from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import type { IssueProperty } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { IssueFilterMenu } from "./issues-header";

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

function textProperty(id: string, name: string): IssueProperty {
  return {
    id,
    workspace_id: "ws-1",
    name,
    type: "text",
    config: {},
    position: 1,
    archived: false,
    created_at: "",
    updated_at: "",
  };
}

function renderFilterMenu(props: IssueProperty[], propertyFilters: IssueViewState["propertyFilters"] = {}, onKeyDown?: React.KeyboardEventHandler) {
  setApiInstance({
    listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    listProperties: async () => ({ properties: props }),
  } as unknown as ApiClient);
  // PropertyFilterOptions reads the signed-in member via useAuthStore to sort
  // actor options; register a minimal store so the menu renders for scalar
  // types too.
  registerAuthStore(
    createAuthStore({
      api: {} as ApiClient,
      storage: {
        getItem: () => null,
        setItem: () => {},
        removeItem: () => {},
      },
    }),
  );

  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  const store = createStore<IssueViewState>()(viewStoreSlice);
  store.setState({ propertyFilters });

  const view = renderWithI18n(
    <QueryClientProvider client={qc}>
      <ViewStoreProvider store={store}>
        <div onKeyDown={onKeyDown}>
          <IssueFilterMenu trigger={<button type="button">Filter</button>} />
        </div>
      </ViewStoreProvider>
    </QueryClientProvider>,
  );
  return { store, ...view };
}

/** The submenu's value input, not the menu's own search box. */
function valueInput() {
  const [input] = screen
    .getAllByRole("textbox")
    .filter((element) => !element.closest("[data-filter-search]"));
  if (!input) throw new Error("value input not found");
  return input;
}

/**
 * A menu row found by its visible label, checked to carry `role`. With 52 rows
 * on screen, every role query recomputes jsdom styles and accessible names for
 * the whole menu after each render; finding rows by text instead halves the
 * cap test's run time.
 */
async function menuRow(role: "menuitem" | "menuitemcheckbox", label: string) {
  const row = (await screen.findByText(label)).closest(`[role="${role}"]`);
  if (!(row instanceof HTMLElement)) throw new Error(`"${label}" is not inside a ${role}`);
  return row;
}

async function openPropertySubmenu(name: string) {
  fireEvent.click(screen.getByRole("button", { name: "Filter" }));
  const trigger = await screen.findByRole("menuitem", { name: new RegExp(name) });
  fireEvent.click(trigger);
  await waitFor(() =>
    expect(valueInput()).toBeInTheDocument(),
  );
}

afterEach(() => {
  cleanup();
  // Base UI portals the menu onto document.body; leftovers would duplicate
  // labels across tests.
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("IssueFilterMenu select property filter", () => {
  // Reaching the cap takes 51 real Base UI menu rows, re-rendered on every
  // toggle. Loaded CI shards run this 5-8x slower than a laptop (up to 4s), so
  // the default 5s budget leaves no headroom; nothing here asserts timing.
  const CAP_TEST_TIMEOUT = 15_000;

  it.each(["select", "multi_select"])("caps %s filters at 50 including No value and permits replacement", async (type) => {
    const property = {
      ...textProperty("prop-services", "Services"), type,
      config: {
        options: Array.from({ length: 51 }, (_, i) => ({
          id: `option-${i + 1}`, name: `Service ${i + 1}`, color: "#3b82f6",
        })),
      },
    };
    const selected = property.config.options.slice(0, 50).map((option) => option.id);
    const { store } = renderFilterMenu([property], { [property.id]: selected });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    fireEvent.click(await menuRow("menuitem", "Services"));
    const extra = await menuRow("menuitemcheckbox", "Service 51");
    const noValue = await menuRow("menuitemcheckbox", "No value");
    expect(extra).toHaveAttribute("aria-disabled", "true");
    expect(noValue).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(extra);
    fireEvent.click(noValue);
    expect(store.getState().propertyFilters[property.id]).toEqual(selected);

    const lastSelected = await menuRow("menuitemcheckbox", "Service 50");
    expect(lastSelected).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(lastSelected);
    expect(noValue).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(noValue);
    expect(store.getState().propertyFilters[property.id]).toEqual([...selected.slice(0, 49), "__none__"]);
    expect(extra).toHaveAttribute("aria-disabled", "true");
    expect(noValue).not.toHaveAttribute("aria-disabled", "true");

    fireEvent.click(noValue);
    expect(extra).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(extra);
    expect(store.getState().propertyFilters[property.id]).toEqual([...selected.slice(0, 49), "option-51"]);
    expect(lastSelected).toHaveAttribute("aria-disabled", "true");
  }, CAP_TEST_TIMEOUT);
});

describe("IssueFilterMenu scalar property filter", () => {
  const PROP = "prop-note";

  it.each([
    ["standard", { key: "Enter", isComposing: true, keyCode: 13 }],
    ["Safari", { key: "Enter", isComposing: false, keyCode: 229 }],
  ])("keeps the draft and menu intact on %s IME confirmation", async (_label, event) => {
    const onKeyDown = vi.fn();
    const { store } = renderFilterMenu([textProperty(PROP, "Note")], {}, onKeyDown);
    await openPropertySubmenu("Note");
    const input = valueInput();
    const noValue = screen.getByRole("menuitemcheckbox", { name: "No value" });
    // Highlight the menu action before returning to the input: Enter must
    // neither apply the draft nor reach the menu's selection handlers.
    fireEvent.pointerMove(noValue, { pointerType: "mouse" });
    fireEvent.focus(input);
    fireEvent.compositionStart(input);
    fireEvent.change(input, { target: { value: "zhong" } });
    // Consume propagation without cancelling the IME default action.
    expect(fireEvent.keyDown(input, event)).toBe(true);
    expect(onKeyDown).not.toHaveBeenCalled();
    expect(store.getState().propertyFilters).toEqual({});
    expect(input).toHaveValue("zhong");
    expect(input).toBeInTheDocument();
    expect(noValue).toHaveAttribute("aria-checked", "false");

    fireEvent.compositionEnd(input, { data: "中" });
    fireEvent.change(input, { target: { value: "中" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["中"] });
    expect(noValue).toHaveAttribute("aria-checked", "false");
    expect(input).toBeInTheDocument();
  });

  it("types into the scalar value input", async () => {
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    const input = valueInput();
    await userEvent.type(input, "hello");

    // The regression: Base UI's menu popup stops every printable key, so the
    // input swallowed characters — value stayed "".
    expect(input).toHaveValue("hello");
    // Typing alone must not commit; the filter changes only on Enter/blur.
    expect(store.getState().propertyFilters).toEqual({});
  });

  it("commits the value on Enter", async () => {
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.type(valueInput(), "hello{Enter}");

    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });
  });

  it("commits the value when focus blurs to a non-menu element", async () => {
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    const input = valueInput();
    await userEvent.type(input, "hello");
    fireEvent.blur(input);

    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });
  });

  it("checking and unchecking No value preserves the committed value", async () => {
    // Regression (review round 2): unchecking "No value" used to drop the
    // committed value because the draft effect wiped it when the set changed.
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    const input = valueInput();
    await userEvent.type(input, "hello{Enter}");
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });

    // "No value" composes OR-style with the value, like every other type.
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: /No value/ }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello", "__none__"] });

    // Unchecking removes only the membership — the committed value survives
    // without any draft round-trip.
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: /No value/ }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });
  });

  it("committing a value preserves an existing No-value membership", async () => {
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: /No value/ }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["__none__"] });

    await userEvent.type(valueInput(), "abc{Enter}");
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["abc", "__none__"] });
  });

  it("an uncommitted draft survives checking No value, then commits alongside it", async () => {
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.type(valueInput(), "abc");
    // Clicking the checkbox blurs the input first; the blur guard must skip the
    // premature commit so the checkbox reads the pre-blur state and the draft
    // stays uncommitted in the input.
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: /No value/ }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["__none__"] });
    expect(valueInput()).toHaveValue("abc");

    // Enter commits the draft as another member of the OR-set.
    await userEvent.type(valueInput(), "{Enter}");
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["abc", "__none__"] });
  });

  it("picking contains with an empty draft, then typing commits an operator object", async () => {
    // Regression: killing the pending operator on click downgraded the next
    // commit back to equality — the pick silently did nothing.
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    expect(screen.getByRole("radiogroup", { name: "Filter operator" })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "is" })).toBeChecked();
    const contains = screen.getByRole("radio", { name: "contains" });
    await userEvent.click(contains);
    expect(contains).toBeChecked();
    await userEvent.type(valueInput(), "hello{Enter}");

    expect(store.getState().propertyFilters).toEqual({
      [PROP]: [{ op: "contains", value: "hello" }],
    });
  });

  it("clicking an operator commits the current draft with it immediately", async () => {
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.type(valueInput(), "hello");
    await userEvent.click(screen.getByRole("radio", { name: "contains" }));

    expect(store.getState().propertyFilters).toEqual({
      [PROP]: [{ op: "contains", value: "hello" }],
    });
  });

  it("switching back to is commits a bare string again", async () => {
    const { store } = renderFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.type(valueInput(), "hello");
    await userEvent.click(screen.getByRole("radio", { name: "contains" }));
    expect(store.getState().propertyFilters).toEqual({
      [PROP]: [{ op: "contains", value: "hello" }],
    });

    await userEvent.click(screen.getByRole("radio", { name: "is" }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });
  });
});
