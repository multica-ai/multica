import { screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { InboxItem } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { AppCallQuotaNotice } from "./app-call-quota-notice";

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ settings: () => "/acme/settings" }),
}));
vi.mock("../../navigation", () => ({ useNavigation: () => ({ push: vi.fn() }) }));

it("formats the reset time in the UI language", () => {
  const item = {
    details: { limit: "100", reset_at: "2026-08-15T12:00:00Z" },
  } as unknown as InboxItem;
  renderWithI18n(<AppCallQuotaNotice item={item} />, { locale: "fr" });
  expect(screen.getByText(/août 2026/)).toBeVisible();
});
