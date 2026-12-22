import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";

const navState = vi.hoisted(() => ({
  search: "tab=taxonomy",
  replace: vi.fn(),
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (opts: { queryKey: unknown[] }) => {
    const key = JSON.stringify(opts.queryKey);
    if (key.includes("skill")) return { data: [{ id: "s1" }] };
    if (key.includes("issue")) return { data: [{ id: "i1" }, { id: "i2" }] };
    return { data: [{ id: "p1", archived: false }, { id: "p2", archived: true }] };
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/labels", () => ({
  labelListOptions: (wsId: string, scope: string) => ({ queryKey: ["labels", wsId, scope] }),
}));
vi.mock("@multica/core/properties", () => ({
  propertyUsageListOptions: (wsId: string) => ({ queryKey: ["properties", wsId] }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    pathname: "/acme/settings",
    searchParams: new URLSearchParams(navState.search),
    replace: navState.replace,
    push: vi.fn(),
  }),
}));
vi.mock("../../labels/label-manager", () => ({
  LabelManager: ({ scope }: { scope: string }) => <div data-testid="label-manager">{scope}</div>,
}));
vi.mock("./properties-tab", () => ({
  PropertiesTab: ({ embedded }: { embedded?: boolean }) => (
    <div data-testid="properties-panel">{String(embedded)}</div>
  ),
}));

import { TaxonomyTab } from "./taxonomy-tab";

beforeEach(() => {
  navState.search = "tab=taxonomy";
  navState.replace.mockClear();
});

describe("TaxonomyTab", () => {
  it("renders a flat 3-segment view with live counts and switches cleanly", () => {
    renderWithI18n(<TaxonomyTab />);

    expect(screen.getAllByRole("tablist")).toHaveLength(1);
    expect(screen.getByRole("tab", { name: /Issue labels/ })).toHaveTextContent("2");
    expect(screen.getByRole("tab", { name: /Skill labels/ })).toHaveTextContent("1");
    expect(screen.getByRole("tab", { name: /Properties/ })).toHaveTextContent("1");
    expect(screen.getByTestId("label-manager")).toHaveTextContent("issue");

    fireEvent.click(screen.getByRole("tab", { name: /Skill labels/ }));
    expect(navState.replace).toHaveBeenCalledWith("/acme/settings?tab=taxonomy&view=skill");

    fireEvent.click(screen.getByRole("tab", { name: /Properties/ }));
    expect(navState.replace).toHaveBeenCalledWith("/acme/settings?tab=taxonomy&view=properties");
  });

  it("opens directly on Skill labels from legacy ?tab=labels&scope=skill", () => {
    navState.search = "tab=labels&scope=skill";
    renderWithI18n(<TaxonomyTab />);

    expect(screen.getByRole("tab", { name: /Skill labels/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByTestId("label-manager")).toHaveTextContent("skill");
  });

  it("opens directly on Properties from legacy ?tab=properties", () => {
    navState.search = "tab=properties";
    renderWithI18n(<TaxonomyTab />);

    expect(screen.getByRole("tab", { name: /Properties/ })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByTestId("properties-panel")).toHaveTextContent("true");
  });
});
