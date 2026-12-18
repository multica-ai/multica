import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { copyText } from "@multica/ui/lib/clipboard";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { issueKeys } from "@multica/core/issues/queries";
import type { AgentTask } from "@multica/core/types/agent";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { CopyTranscriptLinkButton } from "./copy-transcript-link-button";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: vi.fn().mockResolvedValue(true) }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const ISSUE_ID = "cb240efb-154c-42a8-ae92-42b02676feca";
const TASK_ID = "0b7f3c2e-1d4a-4b6e-9f00-123456789abc";
const task = { id: TASK_ID, issue_id: ISSUE_ID } as AgentTask;

const navigation = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/acme/agents/agent-1",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (p: string) => `https://app.multica.com${p}`,
};

describe("CopyTranscriptLinkButton", () => {
  beforeEach(() => vi.mocked(copyText).mockClear());

  function renderButton(ui: React.ReactNode, qc = new QueryClient()) {
    return renderWithI18n(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
  }

  it("copies a link to the run's own issue with the transcript fragment", async () => {
    const qc = new QueryClient();
    qc.setQueryData(issueKeys.detail("ws-1", ISSUE_ID), { id: ISSUE_ID, identifier: "TRS-7" });
    renderButton(
      <WorkspaceSlugProvider slug="acme">
        <NavigationProvider value={navigation}>
          <CopyTranscriptLinkButton task={task} />
        </NavigationProvider>
      </WorkspaceSlugProvider>,
      qc,
    );
    fireEvent.click(screen.getByRole("button", { name: "Copy link to transcript" }));
    await waitFor(() => {
      expect(copyText).toHaveBeenCalledWith(
        `https://app.multica.com/acme/issues/TRS-7#transcript-${TASK_ID}`,
      );
    });
  });

  it("renders nothing for a run without an issue", () => {
    renderButton(
      <WorkspaceSlugProvider slug="acme">
        <NavigationProvider value={navigation}>
          <CopyTranscriptLinkButton task={{ ...task, issue_id: "" }} />
        </NavigationProvider>
      </WorkspaceSlugProvider>,
    );
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("renders nothing outside a workspace route", () => {
    renderButton(
      <NavigationProvider value={navigation}>
        <CopyTranscriptLinkButton task={task} />
      </NavigationProvider>,
    );
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
