import { act, fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import type { IssueAppCall } from "@multica/core/types";
import { describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const callsRef = vi.hoisted(() => ({ current: [] as IssueAppCall[] }));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/config", () => ({
  useFeatureEnabled: () => true,
}));

vi.mock("@multica/core/connected-apps", () => ({
  issueAppCallsOptions: () => ({
    queryKey: ["issue-app-calls"],
    queryFn: () => Promise.resolve(callsRef.current),
  }),
  appCatalogOptions: () => ({
    queryKey: ["app-catalog"],
    queryFn: () => Promise.resolve({ apps: [{ slug: "gmail", name: "Gmail" }] }),
  }),
}));

vi.mock("../../common/composio-toolkit-logo", () => ({
  ComposioToolkitLogo: () => <span data-testid="toolkit-logo" />,
}));

import { AppCallChips } from "./app-call-chips";

describe("AppCallChips", () => {
  it("stacks tool name, outcome, and error vertically inside its tooltip", async () => {
    callsRef.current = [
      {
        id: "call-1",
        task_id: "task-1",
        toolkit_slug: "gmail",
        tool_slug: "GMAIL_SEND_EMAIL",
        outcome: "error",
        account_scope: "personal",
        error: "Rate limit exceeded while sending message to recipient",
        created_at: "2026-12-30T00:00:00Z",
      } as IssueAppCall,
    ];

    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });

    renderWithI18n(
      <QueryClientProvider client={queryClient}>
        <TooltipProvider delay={0}>
          <AppCallChips issueId="issue-1" taskId="task-1" />
        </TooltipProvider>
      </QueryClientProvider>,
    );

    const trigger = (await screen.findByText("Send email")).closest("[data-trigger='tooltip']") as HTMLElement;
    expect(trigger).not.toBeNull();

    await act(async () => {
      fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
      fireEvent.mouseEnter(trigger);
      fireEvent.pointerMove(trigger, { pointerType: "mouse" });
      fireEvent.mouseMove(trigger);
    });

    const popup = document.querySelector("[data-slot='tooltip-content']") as HTMLElement | null;
    expect(popup).not.toBeNull();
    expect(popup).toHaveClass("flex-col", "items-start", "gap-0", "wrap-anywhere");

    const paragraphs = Array.from(popup!.children).filter((el) => el.tagName === "P");
    expect(paragraphs).toHaveLength(3);
    for (const p of paragraphs) {
      expect(p).toHaveClass("max-w-full");
    }
    expect(paragraphs[0]).toHaveTextContent("Gmail · GMAIL_SEND_EMAIL");
    expect(paragraphs[2]).toHaveTextContent("Rate limit exceeded while sending message to recipient");
  });
});
