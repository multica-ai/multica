import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { DropdownMenu, DropdownMenuContent } from "@multica/ui/components/ui/dropdown-menu";
import { commonIssueFields } from "@multica/core/issues/batch";
import { issueKeys } from "@multica/core/issues/queries";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { dropdownPrimitives } from "../../common/menu-primitives";
import { BatchMenuItems } from "./batch-menu-items";

// The batch Stage submenu reads the selected sub-issues' full sibling lists
// through a real QueryClient, so cache freshness and late responses are
// exercised rather than a synchronously mocked useQuery.

const api = vi.hoisted(() => ({
  listChildIssues: vi.fn(),
  listChildrenByParents: vi.fn(),
  listProperties: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({ api }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/acme/issues/${id}` }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ getShareableUrl: (path: string) => `https://app.example${path}` }),
}));

function issue(id: string, parent: string, stage: number | null): Issue {
  return { id, identifier: id, properties: {}, parent_issue_id: parent, stage } as Issue;
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

function renderStageMenu(qc: QueryClient, issues: Issue[], { open = true } = {}) {
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <DropdownMenu open>
        <DropdownMenuContent>
          <BatchMenuItems
            primitives={dropdownPrimitives}
            variant="more"
            issues={issues}
            common={commonIssueFields(issues)}
            projectId={null}
            allowedStatuses={null}
            disabled={false}
            editable
            offersDelete={false}
            canDelete={false}
            onStatus={vi.fn()}
            onAssignee={vi.fn()}
            onUpdate={vi.fn()}
            onLabels={vi.fn().mockResolvedValue(true)}
            onProperties={vi.fn()}
            onEditor={vi.fn()}
            onSetParent={vi.fn()}
            onDelete={vi.fn()}
            onClose={vi.fn()}
          />
        </DropdownMenuContent>
      </DropdownMenu>
    </QueryClientProvider>,
  );
  if (open) fireEvent.click(screen.getByRole("menuitem", { name: "Stage" }));
}

function newQueryClient() {
  // Mirrors the app: data never goes stale by age.
  return new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
}

afterEach(() => {
  vi.clearAllMocks();
});

describe("BatchMenuItems stage — sibling lists", () => {
  it("extends a cross-parent selection once the cold siblings arrive after the submenu opens", async () => {
    api.listProperties.mockResolvedValue({ properties: [] });
    const response = deferred<{ issues: Issue[] }>();
    api.listChildrenByParents.mockReturnValue(response.promise);
    const qc = newQueryClient();

    renderStageMenu(qc, [issue("a", "p-1", 1), issue("b", "p-2", 1)]);

    expect(await screen.findByRole("menuitem", { name: "Stage 3" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Stage 4" })).not.toBeInTheDocument();
    expect(api.listChildrenByParents).toHaveBeenCalledWith(["p-1", "p-2"]);

    response.resolve({
      issues: [issue("a", "p-1", 1), issue("b", "p-2", 1), issue("hidden-5", "p-2", 5)],
    });

    expect(await screen.findByRole("menuitem", { name: "Stage 6" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Stage 7" })).not.toBeInTheDocument();
  });

  it("refetches a single parent's cached child list on open instead of trusting a stale snapshot", async () => {
    api.listProperties.mockResolvedValue({ properties: [] });
    const qc = newQueryClient();
    // Cached while a Stage 5 sibling was added without a realtime event.
    qc.setQueryData(issueKeys.children("ws-1", "p-1"), [issue("a", "p-1", 1)]);
    api.listChildIssues.mockResolvedValue({ issues: [issue("a", "p-1", 1), issue("s5", "p-1", 5)] });

    renderStageMenu(qc, [issue("a", "p-1", 1)]);

    expect(await screen.findByRole("menuitem", { name: "Stage 6" })).toBeInTheDocument();
    expect(api.listChildIssues).toHaveBeenCalledWith("p-1");
  });

  it("does not fetch sibling lists until the Stage submenu opens", async () => {
    api.listProperties.mockResolvedValue({ properties: [] });
    const qc = newQueryClient();
    renderStageMenu(qc, [issue("a", "p-1", 1)], { open: false });

    expect(await screen.findByRole("menuitem", { name: "Stage" })).toBeInTheDocument();
    expect(api.listChildIssues).not.toHaveBeenCalled();
    expect(api.listChildrenByParents).not.toHaveBeenCalled();
  });
});
