import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import enBilling from "../locales/en/billing.json";

const apiMock = vi.hoisted(() => ({
  previewStorageCleanup: vi.fn(),
  runStorageCleanup: vi.fn(),
}));
const toastMock = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: apiMock,
}));
vi.mock("sonner", () => ({ toast: toastMock }));

import { StorageCleanupDialog } from "./storage-cleanup-dialog";

const BYTES_BY_DAYS: Record<number, number> = {
  30: 4_200_000_000,
  90: 1_500_000_000,
  180: 0,
  365: 0,
};

function renderDialog(onOpenChange = vi.fn()) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  render(
    <I18nProvider locale="en" resources={{ en: { billing: enBilling } }}>
      <QueryClientProvider client={client}>
        <StorageCleanupDialog wsId="ws-1" open onOpenChange={onOpenChange} />
      </QueryClientProvider>
    </I18nProvider>,
  );
  return onOpenChange;
}

describe("StorageCleanupDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    apiMock.previewStorageCleanup.mockImplementation(async (_ws: string, days: number) => ({
      createdBefore: `cutoff-${days}`,
      attachmentCount: BYTES_BY_DAYS[days] ? 10 : 0,
      totalBytes: BYTES_BY_DAYS[days] ?? 0,
    }));
  });

  afterEach(cleanup);

  it("shows what each age frees and deletes against the chosen preview's cutoff", async () => {
    apiMock.runStorageCleanup
      .mockResolvedValueOnce({ deletedCount: 500, freedBytes: 3_000_000_000, hasMore: true })
      .mockResolvedValueOnce({ deletedCount: 20, freedBytes: 1_200_000_000, hasMore: false });
    const user = userEvent.setup();
    const onOpenChange = renderDialog();

    const ninety = await screen.findByRole("radio", { name: /More than 90 days ago/ });
    expect(ninety).toHaveAttribute("aria-checked", "true");
    expect(await screen.findByText("1.5 GB")).toBeInTheDocument();
    expect(screen.getAllByText("Nothing to free")).toHaveLength(2);

    await user.click(screen.getByRole("radio", { name: /More than 30 days ago/ }));
    await user.click(screen.getByRole("button", { name: "Free 4.2 GB" }));

    // The server stops at its time budget; the dialog calls until done.
    await waitFor(() => expect(apiMock.runStorageCleanup).toHaveBeenCalledTimes(2));
    expect(apiMock.runStorageCleanup).toHaveBeenNthCalledWith(1, "ws-1", "cutoff-30");
    expect(apiMock.runStorageCleanup).toHaveBeenNthCalledWith(2, "ws-1", "cutoff-30");
    await waitFor(() => expect(toastMock.success).toHaveBeenCalledWith("Freed 4.2 GB"));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("cannot run when the chosen age has nothing to free", async () => {
    const user = userEvent.setup();
    renderDialog();

    await user.click(await screen.findByRole("radio", { name: /More than a year ago/ }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Free up space" })).toBeDisabled(),
    );
  });

  it("keeps the dialog open with an error when the cleanup fails", async () => {
    apiMock.runStorageCleanup.mockRejectedValue(new Error("boom"));
    const user = userEvent.setup();
    const onOpenChange = renderDialog();

    await user.click(await screen.findByRole("button", { name: "Free 1.5 GB" }));

    expect(await screen.findByText("Couldn't free up space. Try again.")).toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(toastMock.success).not.toHaveBeenCalled();
  });
});
