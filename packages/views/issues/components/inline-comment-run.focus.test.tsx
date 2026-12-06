// @vitest-environment jsdom

import { cleanup, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { api } from "@multica/core/api";
import type { AgentTask } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { InlineCommentRun } from "./inline-comment-run";

vi.mock("@multica/core/api", () => ({ api: {
  getIssue: vi.fn(), listTaskMessages: vi.fn(), cancelTask: vi.fn(), rerunIssue: vi.fn(),
}, dispatchReasonCode: () => undefined }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace" }));
vi.mock("@multica/core/workspace/hooks", () => ({ useActorName: () => ({ getActorName: () => "Reviewer" }) }));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => <span /> }));
vi.mock("../../editor", () => ({ ReadonlyContent: () => <div /> }));

const id = "4a2e8d1c-7f9b-4e2a-9c1d-123456789abc";
const completed: AgentTask = {
  id, agent_id: "agent", runtime_id: "runtime", issue_id: "issue", status: "completed", priority: 0,
  created_at: "2026-09-07T00:00:00Z", started_at: "2026-09-07T00:00:00Z", dispatched_at: null,
  completed_at: "2026-09-07T00:01:23Z", result: null, error: null,
};

afterEach(() => { cleanup(); vi.clearAllMocks(); });

function renderHeaderRun() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const wrap = (children: ReactNode) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  renderWithI18n(wrap(
    <InlineCommentRun run={{ task: completed, commentId: "comment", hasReply: true }} presentation="header" />,
  ));
  return screen.getByRole("button", { name: /Worked for/ });
}

describe("InlineCommentRun elapsed time disclosure", () => {
  it.each(["{Enter}", " "])("retains keyboard focus when toggled with %s", async (key) => {
    vi.mocked(api.listTaskMessages).mockResolvedValue([]);
    const user = userEvent.setup();
    const trigger = renderHeaderRun();

    await user.tab();
    expect(trigger).toHaveFocus();
    await user.keyboard(key);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(trigger).toHaveFocus();
    await user.keyboard(key);
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger).toHaveFocus();
  });
});
