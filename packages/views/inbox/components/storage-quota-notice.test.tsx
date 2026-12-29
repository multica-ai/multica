import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { InboxItem } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { StorageQuotaNotice } from "./storage-quota-notice";

const push = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspacePaths: () => ({ settings: () => "/acme/settings" }),
}));
vi.mock("../../navigation", () => ({ useNavigation: () => ({ push }) }));

function item(details: Record<string, string>): InboxItem {
  return {
    id: "inbox-1",
    workspace_id: "ws-1",
    recipient_type: "member",
    recipient_id: "member-1",
    actor_type: "system",
    actor_id: null,
    type: "storage_quota_exceeded",
    severity: "attention",
    issue_id: null,
    title: "Attachment storage limit reached",
    body: "Fallback body",
    issue_status: null,
    read: false,
    archived: false,
    created_at: "2026-11-01T00:00:00Z",
    details,
  };
}

beforeEach(() => push.mockReset());

describe("StorageQuotaNotice", () => {
  it("states the figures, what is refused and what still works, without a reset", () => {
    renderWithI18n(
      <StorageQuotaNotice item={item({ used_bytes: "9600000000", limit_bytes: "10000000000" })} />,
    );

    const body = screen.getByText(/has used 9\.6 GB of its 10 GB of attachment storage/);
    expect(body).toHaveTextContent("can't be uploaded");
    expect(body).toHaveTextContent("Existing attachments aren't affected.");
    expect(body).not.toHaveTextContent(/reset/i);
  });

  it("keeps the server's copy when the figures are missing or unreadable", () => {
    renderWithI18n(<StorageQuotaNotice item={item({ used_bytes: "lots", limit_bytes: "1000" })} />);
    expect(screen.getByText("Fallback body")).toBeVisible();
  });

  it("leads to Billing as a storage limit visit", async () => {
    renderWithI18n(<StorageQuotaNotice item={item({ used_bytes: "0", limit_bytes: "0" })} />);
    await userEvent.click(screen.getByRole("button", { name: "Manage billing" }));
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=billing&from=storage_limit");
  });
});
