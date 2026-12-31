import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import enBilling from "../locales/en/billing.json";

const apiMock = vi.hoisted(() => ({
  previewStorageCleanup: vi.fn(),
  runStorageCleanup: vi.fn(),
  getStorageUsage: vi.fn(),
}));
const toastMock = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }));

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: apiMock,
}));
vi.mock("sonner", () => ({ toast: toastMock }));

import { StorageCleanupDialog } from "./storage-cleanup-dialog";

const BYTES_BY_DAYS: Record<number, number> = {
  7: 5_000_000_000,
  30: 4_200_000_000,
  90: 1_500_000_000,
  180: 0,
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
    apiMock.previewStorageCleanup.mockImplementation(async (_ws: string, ages: readonly number[]) => ({
      previewId: "preview-1",
      options: ages.map((days) => ({
        olderThanDays: days,
        attachmentCount: BYTES_BY_DAYS[days] ? 10 : 0,
        issueCount: BYTES_BY_DAYS[days] ? 3 : 0,
        unusedCount: 0,
        totalBytes: BYTES_BY_DAYS[days] ?? 0,
      })),
      unusedCheckFailed: false,
    }));
    apiMock.getStorageUsage.mockResolvedValue({
      action: "enforce",
      usedBytes: 9_400_000_000,
      limitBytes: 10_000_000_000,
      reached: false,
    });
  });

  afterEach(cleanup);

  it("shows what each age frees and deletes from the pinned preview", async () => {
    apiMock.runStorageCleanup
      .mockResolvedValueOnce({ deletedCount: 500, freedBytes: 3_000_000_000, hasMore: true, remainingCount: 0 })
      .mockResolvedValueOnce({ deletedCount: 20, freedBytes: 1_200_000_000, hasMore: false, remainingCount: 0 });
    const user = userEvent.setup();
    const onOpenChange = renderDialog();

    const ninety = await screen.findByRole("radio", { name: "90 days ago" });
    expect(ninety).toHaveAttribute("aria-checked", "true");
    expect(await screen.findByText("You're using 9.4 GB of 10 GB. Delete old attachments from done or closed issues, and old files nothing uses, to free space.")).toBeInTheDocument();
    expect(await screen.findByText("1.5 GB")).toBeInTheDocument();
    expect(screen.getByText("10 attachments · from 3 done or closed issues")).toBeInTheDocument();

    await user.click(screen.getByRole("radio", { name: "30 days ago" }));
    expect(await screen.findByText("4.2 GB")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Free 4.2 GB" }));

    // The server stops at its time budget; the dialog calls until done.
    await waitFor(() => expect(apiMock.runStorageCleanup).toHaveBeenCalledTimes(2));
    // One preview covers every age; each request runs the chosen age of it.
    expect(apiMock.previewStorageCleanup).toHaveBeenNthCalledWith(1, "ws-1", [7, 30, 90, 180]);
    const run = { previewId: "preview-1", olderThanDays: 30 };
    expect(apiMock.runStorageCleanup).toHaveBeenNthCalledWith(1, "ws-1", run);
    expect(apiMock.runStorageCleanup).toHaveBeenNthCalledWith(2, "ws-1", run);
    await waitFor(() => expect(toastMock.success).toHaveBeenCalledWith("Freed 4.2 GB"));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("reports a cleanup that left rows behind as partial, not finished", async () => {
    apiMock.runStorageCleanup.mockResolvedValueOnce({
      deletedCount: 9,
      freedBytes: 1_400_000_000,
      hasMore: false,
      remainingCount: 1,
    });
    const user = userEvent.setup();
    renderDialog();

    await user.click(await screen.findByRole("button", { name: "Free 1.5 GB" }));

    await waitFor(() =>
      expect(toastMock.success).toHaveBeenCalledWith(
        "Freed 1.4 GB. Some attachments are left; run the cleanup again to free the rest.",
      ),
    );
    expect(apiMock.runStorageCleanup).toHaveBeenCalledTimes(1);
  });

  it("says how many of the files belong to no issue", async () => {
    const option = { olderThanDays: 7, attachmentCount: 12, issueCount: 3, unusedCount: 4, totalBytes: 2_000_000_000 };
    apiMock.previewStorageCleanup.mockResolvedValue({
      previewId: "preview-1",
      options: [option, { ...option, olderThanDays: 90, attachmentCount: 1, issueCount: 0, unusedCount: 1 }],
      unusedCheckFailed: false,
    });
    const user = userEvent.setup();
    renderDialog();

    expect(await screen.findByText("1 attachment · 1 not in use")).toBeInTheDocument();
    await user.click(screen.getByRole("radio", { name: "7 days ago" }));
    expect(
      await screen.findByText("12 attachments · from 3 done or closed issues · 4 not in use"),
    ).toBeInTheDocument();
  });

  it("cannot run when the chosen age has nothing to free", async () => {
    const user = userEvent.setup();
    renderDialog();

    await user.click(await screen.findByRole("radio", { name: "180 days ago" }));
    expect(await screen.findByText("Nothing to delete in this range.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Free up space" })).toBeDisabled();
  });

  it("says when unused files could not be checked, and checks again", async () => {
    const unchecked = await apiMock.previewStorageCleanup("ws-1", [7, 30, 90, 180]);
    apiMock.previewStorageCleanup.mockResolvedValueOnce({ ...unchecked, unusedCheckFailed: true });
    const user = userEvent.setup();
    renderDialog();
    const notice = "Couldn't check for files not in use, so they aren't included.";

    // What was found can still be deleted.
    expect(await screen.findByText(notice)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Free 1.5 GB" })).toBeEnabled();
    // Finding none is not known, so an empty range does not claim it.
    await user.click(screen.getByRole("radio", { name: "180 days ago" }));
    expect(screen.getByText("No attachments from done or closed issues in this range.")).toBeInTheDocument();
    expect(screen.queryByText("Nothing to delete in this range.")).not.toBeInTheDocument();
    expect(screen.getByText(notice)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Nothing to delete in this range.")).toBeInTheDocument();
    expect(screen.queryByText(notice)).not.toBeInTheDocument();
  });

  // An older server refuses a preview it cannot run safely, so trying again
  // has to run a new one.
  it("keeps the dialog open with an error and previews again when the cleanup fails", async () => {
    const preview = await apiMock.previewStorageCleanup("ws-1", [7, 30, 90, 180]);
    apiMock.previewStorageCleanup
      .mockResolvedValueOnce({ ...preview, previewId: "unused:preview-1" })
      .mockResolvedValueOnce({ ...preview, previewId: "preview-2" });
    apiMock.runStorageCleanup
      .mockRejectedValueOnce(new Error("boom"))
      .mockResolvedValueOnce({ deletedCount: 10, freedBytes: 1_500_000_000, hasMore: false, remainingCount: 0 });
    const user = userEvent.setup();
    const onOpenChange = renderDialog();

    await user.click(await screen.findByRole("button", { name: "Free 1.5 GB" }));

    expect(await screen.findByText("Couldn't free up space. Try again.")).toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(toastMock.success).not.toHaveBeenCalled();

    await waitFor(() => expect(apiMock.previewStorageCleanup).toHaveBeenCalledTimes(3));
    await user.click(await screen.findByRole("button", { name: "Free 1.5 GB" }));
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
    expect(apiMock.runStorageCleanup.mock.calls.map(([, run]) => run.previewId)).toEqual(["unused:preview-1", "preview-2"]);
  });
});
