import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { DropdownMenu, DropdownMenuContent } from "@multica/ui/components/ui/dropdown-menu";
import { commonIssueFields } from "@multica/core/issues/batch";
import type { Issue, IssueProperty } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { dropdownPrimitives } from "../../common/menu-primitives";
import { BatchMenuItems } from "./batch-menu-items";

const PROPERTIES = vi.hoisted(
  () => [{ id: "notes", name: "Notes", type: "text", config: {}, archived: false }] as IssueProperty[],
);

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: PROPERTIES }),
  useQueryClient: () => ({}),
}));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ getShareableUrl: (path: string) => `https://app.example${path}` }),
}));

function issue(
  id: string,
  notes?: string,
  extra: Partial<Pick<Issue, "parent_issue_id" | "stage">> = {},
): Issue {
  return {
    id,
    identifier: id,
    properties: notes === undefined ? {} : { notes },
    parent_issue_id: extra.parent_issue_id ?? null,
    stage: extra.stage ?? null,
  } as Issue;
}

function renderMenu(
  issues: Issue[],
  {
    offersDelete = true,
    editable = true,
    variant = "more",
    maxStage,
    openSubmenu = editable ? "Custom properties" : null,
  }: {
    offersDelete?: boolean;
    editable?: boolean;
    variant?: "more" | "context";
    maxStage?: number;
    openSubmenu?: string | null;
  } = {},
) {
  const onProperties = vi.fn();
  const onEditor = vi.fn();
  const onUpdate = vi.fn();
  renderWithI18n(
    <DropdownMenu open>
      <DropdownMenuContent>
        <BatchMenuItems
          primitives={dropdownPrimitives}
          variant={variant}
          issues={issues}
          common={commonIssueFields(issues)}
          projectId={null}
          allowedStatuses={null}
          disabled={false}
          editable={editable}
          offersDelete={offersDelete}
          canDelete
          maxStage={maxStage}
          onStatus={vi.fn()}
          onAssignee={vi.fn()}
          onUpdate={onUpdate}
          onLabels={vi.fn().mockResolvedValue(true)}
          onProperties={onProperties}
          onEditor={onEditor}
          onSetParent={vi.fn()}
          onClearSelection={variant === "context" || !editable ? vi.fn() : undefined}
          onDelete={vi.fn()}
          onClose={vi.fn()}
        />
      </DropdownMenuContent>
    </DropdownMenu>,
  );
  if (editable && openSubmenu) fireEvent.click(screen.getByRole("menuitem", { name: openSubmenu }));
  return { onProperties, onEditor, onUpdate };
}

describe("BatchMenuItems custom properties", () => {
  it("clears a text property whose values differ across the selection", async () => {
    const { onProperties } = renderMenu([issue("a", "alpha"), issue("b", "beta"), issue("c")]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Notes" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Clear (2 set)" }));
    expect(onProperties).toHaveBeenCalledWith({ unset: ["notes"] });
  });

  it("still offers the editor next to the clear action", async () => {
    const { onEditor } = renderMenu([issue("a", "alpha"), issue("b", "beta")]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Notes" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Set value..." }));
    expect(onEditor).toHaveBeenCalledWith({ kind: "property", property: PROPERTIES[0] });
  });

  it("opens the editor directly when no selected issue has a value", async () => {
    const { onEditor } = renderMenu([issue("a"), issue("b")]);
    fireEvent.click(await screen.findByRole("menuitem", { name: "Notes" }));
    expect(onEditor).toHaveBeenCalledWith({ kind: "property", property: PROPERTIES[0] });
    expect(screen.queryByRole("menuitem", { name: /Clear/ })).not.toBeInTheDocument();
  });
});

describe("BatchMenuItems delete", () => {
  it("offers delete to a viewer who may delete issues", () => {
    renderMenu([issue("a"), issue("b")]);
    expect(screen.getByRole("menuitem", { name: "Delete 2 issues" })).toBeInTheDocument();
  });

  it("leaves delete out for a viewer who can delete nothing (a guest)", () => {
    renderMenu([issue("a"), issue("b")], { offersDelete: false });
    expect(screen.getByRole("menuitem", { name: "Copy links" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /Delete/ })).not.toBeInTheDocument();
  });
});

describe("BatchMenuItems for a guest (MUL-9883)", () => {
  it.each(["more", "context"] as const)("keeps only Copy links and Clear selection in the %s menu", (variant) => {
    renderMenu([issue("a"), issue("b")], { editable: false, offersDelete: false, variant });
    expect(screen.getAllByRole("menuitem").map((item) => item.textContent?.trim())).toEqual([
      "Copy links",
      "Clear selection",
    ]);
  });
});

describe("BatchMenuItems stage", () => {
  it("extends stage options past maxStage and applies the chosen stage", async () => {
    const { onUpdate } = renderMenu(
      [issue("a", undefined, { parent_issue_id: "p-1", stage: null })],
      { maxStage: 5, openSubmenu: "Stage" },
    );

    expect(await screen.findByRole("menuitem", { name: "No stage" })).toBeInTheDocument();
    for (let n = 1; n <= 6; n++) {
      expect(screen.getByRole("menuitem", { name: `Stage ${n}` })).toBeInTheDocument();
    }
    expect(screen.queryByRole("menuitem", { name: "Stage 7" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: "Stage 6" }));
    expect(onUpdate).toHaveBeenCalledWith({ stage: 6 });
  });

  it("falls back to selected issues' stages when maxStage is omitted", async () => {
    renderMenu(
      [issue("a", undefined, { parent_issue_id: "p-1", stage: 4 })],
      { openSubmenu: "Stage" },
    );

    expect(await screen.findByRole("menuitem", { name: "Stage 5" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Stage 6" })).not.toBeInTheDocument();
  });

  it("floors at Stage 1-3 when no sibling or selected stage is higher", async () => {
    renderMenu(
      [issue("a", undefined, { parent_issue_id: "p-1", stage: null })],
      { openSubmenu: "Stage" },
    );

    expect(await screen.findByRole("menuitem", { name: "Stage 3" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Stage 4" })).not.toBeInTheDocument();
  });
});
