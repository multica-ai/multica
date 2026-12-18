import { fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import type { ImportMembersResult } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { MemberImportDialog } from "./member-import-dialog";

vi.mock("@multica/core/api", () => ({
  api: {
    listMemberImportSources: vi.fn(),
    listMemberImportCandidates: vi.fn(),
    importMembers: vi.fn(),
  },
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), warning: vi.fn(), error: vi.fn() } }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => <span /> }));

function renderDialog(onOpenChange = vi.fn()) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <MemberImportDialog wsId="target" open onOpenChange={onOpenChange} />
    </QueryClientProvider>,
  );
}

describe("MemberImportDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(api.listMemberImportSources).mockResolvedValue([
      { id: "source", name: "Source", slug: "source", candidate_count: 2 },
    ]);
    vi.mocked(api.listMemberImportCandidates).mockResolvedValue([
      { user_id: "u1", name: "Ada", email: "ada@example.com", avatar_url: null, source_role: "owner", target_role: "admin" },
      { user_id: "u2", name: "Bob", email: "bob@example.com", avatar_url: null, source_role: "member", target_role: "member" },
    ]);
  });

  it("imports the selected members and still toasts after the dialog unmounts", async () => {
    let finish!: (result: ImportMembersResult) => void;
    vi.mocked(api.importMembers).mockImplementation(() => new Promise((resolve) => (finish = resolve)));
    const { unmount } = renderDialog();

    await screen.findByText("Ada");
    fireEvent.click(screen.getByRole("checkbox", { name: /select all/i }));
    fireEvent.click(screen.getByRole("button", { name: "Import (2)" }));

    await waitFor(() =>
      expect(api.importMembers).toHaveBeenCalledWith("target", {
        source_workspace_id: "source",
        user_ids: ["u1", "u2"],
      }),
    );
    unmount();
    finish({ added: [], skipped: [{ user_id: "u2", reason: "already_member" }] });
    await waitFor(() => expect(toast.warning).toHaveBeenCalledWith("Not imported: 1"));
  });

  it("keeps the dialog open when the import fails", async () => {
    vi.mocked(api.importMembers).mockRejectedValue(new Error("boom"));
    const onOpenChange = vi.fn();
    renderDialog(onOpenChange);

    await screen.findByText("Bob");
    fireEvent.click(screen.getByRole("checkbox", { name: /bob/i }));
    fireEvent.click(screen.getByRole("button", { name: "Import (1)" }));

    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Failed to import members"));
    expect(onOpenChange).not.toHaveBeenCalledWith(false);
  });
});
